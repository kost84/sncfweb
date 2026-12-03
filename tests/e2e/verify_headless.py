"""
Vérification E2E locale sans dépendance externe (Python 3 stdlib + Chrome DevTools Protocol).
Usage: python tests/e2e/verify_headless.py
"""

import base64
import functools
import hashlib
import http.server
import json
import os
import shutil
import socket
import subprocess
import sys
import tempfile
import threading
import time
import urllib.request

ROOT_DIR = os.path.abspath(os.path.join(os.path.dirname(__file__), "..", ".."))
WEB_DIR = os.path.join(ROOT_DIR, "web")


def free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as s:
        s.bind(("127.0.0.1", 0))
        return s.getsockname()[1]


def find_browser():
    candidates = [
        r"C:\Program Files\Google\Chrome\Application\chrome.exe",
        r"C:\Program Files (x86)\Google\Chrome\Application\chrome.exe",
        r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
        r"C:\Program Files\Microsoft\Edge\Application\msedge.exe",
        shutil.which("google-chrome"),
        shutil.which("chromium"),
        shutil.which("chrome"),
    ]
    for c in candidates:
        if c and os.path.exists(c):
            return c
    raise RuntimeError("Aucun navigateur Chrome/Chromium/Edge trouvé")


class CDPClient:
    """Client WebSocket minimal RFC 6455 pour Chrome DevTools Protocol (stdlib pure)."""

    def __init__(self, ws_url):
        assert ws_url.startswith("ws://"), ws_url
        rest = ws_url[5:]
        host_port, path = rest.split("/", 1)
        path = "/" + path
        host, port = host_port.split(":")
        self.sock = socket.create_connection((host, int(port)), timeout=20)
        key = base64.b64encode(os.urandom(16)).decode()
        req = (
            f"GET {path} HTTP/1.1\r\n"
            f"Host: {host_port}\r\n"
            f"Upgrade: websocket\r\n"
            f"Connection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\n"
            f"Sec-WebSocket-Version: 13\r\n\r\n"
        )
        self.sock.sendall(req.encode())
        buf = b""
        while b"\r\n\r\n" not in buf:
            buf += self.sock.recv(4096)
        assert b"101 " in buf.split(b"\r\n", 1)[0], f"Handshake WS échoué: {buf[:200]}"
        self.buf = buf.split(b"\r\n\r\n", 1)[1]
        self.msg_id = 0
        self.events = []

    def _recv_exact(self, n):
        while len(self.buf) < n:
            chunk = self.sock.recv(65536)
            if not chunk:
                raise EOFError("WebSocket fermé")
            self.buf += chunk
        out, self.buf = self.buf[:n], self.buf[n:]
        return out

    def _recv_frame(self):
        while True:
            b1, b2 = self._recv_exact(2)
            opcode = b1 & 0x0F
            masked = (b2 & 0x80) != 0
            length = b2 & 0x7F
            if length == 126:
                length = int.from_bytes(self._recv_exact(2), "big")
            elif length == 127:
                length = int.from_bytes(self._recv_exact(8), "big")
            mask = self._recv_exact(4) if masked else b""
            payload = self._recv_exact(length)
            if masked:
                payload = bytes(b ^ mask[i % 4] for i, b in enumerate(payload))
            if opcode == 0x8:
                raise EOFError("WebSocket close")
            if opcode == 0x9:  # ping -> pong
                self._send_raw(payload, opcode=0xA)
                continue
            return json.loads(payload.decode("utf-8"))

    def _send_raw(self, data: bytes, opcode=0x1):
        mask = os.urandom(4)
        header = bytearray([0x80 | opcode])
        n = len(data)
        if n < 126:
            header.append(0x80 | n)
        elif n < 65536:
            header.append(0x80 | 126)
            header.extend(n.to_bytes(2, "big"))
        else:
            header.append(0x80 | 127)
            header.extend(n.to_bytes(8, "big"))
        header.extend(mask)
        masked = bytes(b ^ mask[i % 4] for i, b in enumerate(data))
        self.sock.sendall(bytes(header) + masked)

    def call(self, method, params=None):
        self.msg_id += 1
        cid = self.msg_id
        msg = json.dumps({"id": cid, "method": method, "params": params or {}}).encode()
        self._send_raw(msg)
        while True:
            frame = self._recv_frame()
            if frame.get("id") == cid:
                if "error" in frame:
                    raise RuntimeError(f"CDP {method} error: {frame['error']}")
                return frame.get("result", {})
            self.events.append(frame)

    def drain_events(self, timeout=0.2):
        self.sock.settimeout(timeout)
        try:
            while True:
                self.events.append(self._recv_frame())
        except (socket.timeout, TimeoutError, EOFError):
            pass
        finally:
            self.sock.settimeout(20)

    def eval_js(self, expr):
        res = self.call("Runtime.evaluate", {
            "expression": expr,
            "returnByValue": True,
            "awaitPromise": True,
        })
        if "exceptionDetails" in res:
            raise RuntimeError(f"JS exception: {json.dumps(res['exceptionDetails'])}")
        return res.get("result", {}).get("value")

    def close(self):
        try:
            self.sock.close()
        except Exception:
            pass


def wait_http(url, timeout=30):
    deadline = time.time() + timeout
    while time.time() < deadline:
        try:
            with urllib.request.urlopen(url, timeout=2) as r:
                if r.status == 200:
                    return r.read().decode("utf-8", "ignore")
        except Exception:
            time.sleep(0.3)
    raise RuntimeError(f"Timeout HTTP sur {url}")


def wait_js(cdp, expr, timeout=20, desc="condition"):
    deadline = time.time() + timeout
    while time.time() < deadline:
        if cdp.eval_js(expr):
            return
        time.sleep(0.25)
    cdp.drain_events()
    errs = [
        ev.get("params")
        for ev in cdp.events
        if ev.get("method") in ("Runtime.exceptionThrown", "Runtime.consoleAPICalled")
    ]
    raise AssertionError(f"Timeout en attente de: {desc} | console/exceptions: {errs[:10]}")


def main():
    go_port = free_port()
    static_port = free_port()
    cdp_port = free_port()
    tmp_dir = tempfile.mkdtemp(prefix="voieweb_e2e_")
    bin_path = os.path.join(ROOT_DIR, "sncfweb.exe" if os.name == "nt" else "sncfweb")
    if not os.path.exists(bin_path):
        bin_path = os.path.join(tmp_dir, "sncfweb_test.exe" if os.name == "nt" else "sncfweb_test")
        print("[E2E] Compilation du binaire de test...")
        subprocess.check_call(["go", "build", "-o", bin_path, "."], cwd=ROOT_DIR)

    # Serveur statique simulant GitHub Pages
    handler = functools.partial(http.server.SimpleHTTPRequestHandler, directory=WEB_DIR)
    httpd = http.server.ThreadingHTTPServer(("127.0.0.1", static_port), handler)
    threading.Thread(target=httpd.serve_forever, daemon=True).start()

    env = os.environ.copy()
    env["PORT"] = str(go_port)
    srv_proc = subprocess.Popen([bin_path], cwd=ROOT_DIR, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    chrome_proc = None
    cdp = None

    try:
        print(f"[E2E] Attente serveur Go sur 127.0.0.1:{go_port}...")
        wait_http(f"http://127.0.0.1:{go_port}/api/health", timeout=25)
        for _ in range(40):
            raw = wait_http(f"http://127.0.0.1:{go_port}/api/trains/live?limit=5", timeout=5)
            if json.loads(raw).get("trains"):
                break
            time.sleep(0.5)

        browser = find_browser()
        chrome_proc = subprocess.Popen([
            browser,
            "--headless=new",
            "--disable-gpu",
            "--no-first-run",
            "--no-default-browser-check",
            f"--remote-debugging-port={cdp_port}",
            f"--user-data-dir={os.path.join(tmp_dir, 'profile')}",
            "--window-size=1366,900",
            "about:blank",
        ], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

        targets_raw = wait_http(f"http://127.0.0.1:{cdp_port}/json/list", timeout=15)
        ws_url = json.loads(targets_raw)[0]["webSocketDebuggerUrl"]
        cdp = CDPClient(ws_url)

        cdp.call("Page.enable")
        cdp.call("Runtime.enable")
        cdp.call("Network.enable")

        base_url = f"http://127.0.0.1:{go_port}"
        print(f"[E2E] Navigation sur {base_url}/ ...")
        cdp.call("Page.navigate", {"url": f"{base_url}/"})
        wait_js(cdp, "document.readyState === 'complete' && window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0", timeout=20, desc="TrainMap.allTrains > 0")
        time.sleep(0.8)
        cdp.drain_events()

        # Vérification des requêtes & erreurs console
        console_errors = []
        external_bad = []
        failed_local = []
        for ev in cdp.events:
            m = ev.get("method")
            p = ev.get("params", {})
            if m == "Runtime.exceptionThrown":
                console_errors.append(str(p.get("exceptionDetails", {}).get("text")))
            elif m == "Runtime.consoleAPICalled" and p.get("type") == "error":
                console_errors.append(" ".join(str(a.get("value", a.get("description", ""))) for a in p.get("args", [])))
            elif m == "Network.requestWillBeSent":
                u = p.get("request", {}).get("url", "")
                if any(bad in u for bad in ("unpkg.com", "fonts.googleapis.com", "fonts.gstatic.com", "mt0.google.com", "mt1.google.com")):
                    external_bad.append(u)
            elif m == "Network.responseReceived":
                r = p.get("response", {})
                u = r.get("url", "")
                if u.startswith(base_url) and r.get("status", 200) >= 400:
                    failed_local.append(f"{r.get('status')} {u}")

        assert not console_errors, f"Erreurs console JS: {console_errors}"
        assert not external_bad, f"Dépendances externes interdites détectées: {external_bad}"
        assert not failed_local, f"Requêtes locales en erreur: {failed_local}"

        # Assertion 1 : Canvas + non-chevauchement contrôles carte
        metrics = cdp.eval_js("""(() => {
            const canvases = document.querySelectorAll('.leaflet-pane canvas').length;
            const sw = document.querySelector('.map-layer-switcher').getBoundingClientRect();
            const sb = document.getElementById('trainSearchBox').getBoundingClientRect();
            const overlap = !(sw.bottom <= sb.top || sb.bottom <= sw.top || sw.right <= sb.left || sb.right <= sw.left);
            const hasLeaflet = typeof L !== 'undefined' && !!document.querySelector('.leaflet-container');
            return { canvases, overlap, hasLeaflet, trains: window.TrainMap.allTrains.length };
        })()""")
        assert metrics["hasLeaflet"] and metrics["canvases"] >= 2, f"Canvas/Leaflet KO: {metrics}"
        assert not metrics["overlap"], f"Chevauchement détecté entre switcher et recherche train: {metrics}"
        print(f"[E2E] OK Desktop Leaflet + {metrics['canvases']} Canvas + {metrics['trains']} trains")

        # Assertion 2 : Recherche train + 1 seul <canvas> overlay + desserte + bouton Suivi caméra + Escape
        train_ok = cdp.eval_js("""(() => {
            const n = String(window.TrainMap.allTrains[0].train_number);
            const input = document.getElementById('trainSearchInput');
            input.value = n;
            document.getElementById('trainSearchBox').dispatchEvent(new Event('submit', { cancelable: true }));
            const vis = getComputedStyle(document.getElementById('trainDetailsDrawer')).display !== 'none';
            const title = document.getElementById('drawerTrainTitle').textContent;
            const overlayCanvases = document.querySelectorAll('.leaflet-overlay-pane canvas').length;
            const t = window.TrainMap.selectedTrain;
            const stopsOk = !t || !t.stops || t.stops.length === 0 || document.querySelectorAll('.drawer-stops-list .drawer-stop-item').length > 0;
            const followBtn = document.getElementById('btnToggleFollow');
            const followInitText = followBtn ? followBtn.textContent.trim() : '';
            if (followBtn) followBtn.click();
            const followOffText = followBtn ? followBtn.textContent.trim() : '';
            if (followBtn) followBtn.click();
            const followOnText = followBtn ? followBtn.textContent.trim() : '';
            document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
            const closed = getComputedStyle(document.getElementById('trainDetailsDrawer')).display === 'none';
            return { n, vis, title, overlayCanvases, stopsOk, followInitText, followOffText, followOnText, closed };
        })()""")
        assert train_ok["vis"] and train_ok["n"] in train_ok["title"] and train_ok["closed"] and train_ok["stopsOk"], f"Recherche train / Escape KO: {train_ok}"
        assert train_ok["overlayCanvases"] == 1, f"2e canvas bloquant détecté dans overlay-pane: {train_ok}"
        assert "Actif" in train_ok["followInitText"] and "Suivre ce train" in train_ok["followOffText"] and "Actif" in train_ok["followOnText"], f"Suivi caméra KO: {train_ok}"
        print(f"[E2E] OK Recherche train {train_ok['n']}, desserte, 1 seul canvas overlay, suivi caméra & Escape")

        # Assertion 2c : Horloge Europe/Paris et horodatage panneau sur le serveur Go
        clock_go = cdp.eval_js("""(() => {
            const shown = document.getElementById('liveClock').textContent.trim();
            const parts = shown.split(':').map(Number);
            const shownSec = parts[0] * 3600 + parts[1] * 60 + parts[2];
            const paris = window.LiveSNCF.getParisNowParts(new Date());
            let diff = Math.abs(shownSec - paris.secondsSinceMidnight);
            if (diff > 43200) diff = 86400 - diff;
            const syncTxt = document.getElementById('boardSyncTime').textContent;
            return { shown, parisTime: paris.timeStr, diff, syncTxt };
        })()""")
        assert clock_go["diff"] <= 10 and "(Paris)" in clock_go["syncTxt"], f"Horloge/sync Paris KO sur Go: {clock_go}"
        print(f"[E2E] OK Horloge Paris ({clock_go['shown']} ~ {clock_go['parisTime']}) + sync '{clock_go['syncTxt']}'")

        # Assertion 2b : Mode DOM sous Tous plafonné (<= 250 marqueurs)
        dom_ok = cdp.eval_js("""(() => {
            document.getElementById('btnEngineDOM').click();
            const count = document.querySelectorAll('.custom-train-icon').length;
            document.getElementById('btnEngineCanvas').click();
            return { count, backCanvas: window.TrainMap.renderEngine };
        })()""")
        assert dom_ok["count"] <= 250 and dom_ok["backCanvas"] == "canvas", f"Plafond DOM KO: {dom_ok}"
        print(f"[E2E] OK Mode DOM plafonné à {dom_ok['count']} marqueurs (<= 250)")

        # Assertion 3 : Bascule Satellite Esri + Légende repliable
        sat_ok = cdp.eval_js("""(() => {
            document.getElementById('btnLayerSatellite').click();
            const isEsri = window.TrainMap.map.hasLayer(window.TrainMap.satelliteLayer) &&
                           window.TrainMap.satelliteLayer._url.includes('arcgisonline.com');
            document.getElementById('btnLayerDark').click();
            const tg = document.querySelector('.legend-toggle');
            tg.click();
            const c1 = tg.getAttribute('aria-expanded') === 'false';
            tg.click();
            const c2 = tg.getAttribute('aria-expanded') === 'true';

            document.getElementById('btnHideLegend').click();
            const legHidden = document.querySelector('.map-legend').classList.contains('legend-hidden') && !document.getElementById('btnShowLegend').hidden;
            document.getElementById('btnShowLegend').click();
            const legRestored = !document.querySelector('.map-legend').classList.contains('legend-hidden') && document.getElementById('btnShowLegend').hidden;
            return { isEsri, c1, c2, legHidden, legRestored };
        })()""")
        assert sat_ok["isEsri"] and sat_ok["c1"] and sat_ok["c2"], f"Satellite / légende KO: {sat_ok}"
        assert sat_ok["legHidden"] and sat_ok["legRestored"], f"Masquage/réaffichage légende KO: {sat_ok}"
        print("[E2E] OK Satellite Esri + Légende repliable & masquable/réaffichable")

        # Assertion 3b : Couleurs par type de train (défaut) + bascule État + Points gares régionales cliquables + 1 canvas overlay
        wait_js(cdp, "window.TrainMap && window.TrainMap.allStations && window.TrainMap.allStations.length > 2000 && window.TrainMap.visibleStationMarkers && window.TrainMap.visibleStationMarkers.size > 50", timeout=20, desc="Stations > 2000 et marqueurs gares visibles")
        map_v21 = cdp.eval_js("""(() => {
            const initColor = window.TrainMap.colorMode;
            document.getElementById('btnColorStatus').click();
            const statusMode = window.TrainMap.colorMode;
            document.getElementById('btnColorType').click();
            const typeMode = window.TrainMap.colorMode;

            document.getElementById('btnToggleStations').click();
            const hiddenCount = window.TrainMap.stationsLayer.getLayers().length;
            document.getElementById('btnToggleStations').click();

            window.TrainMap.map.setView([48.1, -1.7], 9, { animate: false });
            window.TrainMap.cullAndRenderVisibleStations();
            const markers = Array.from(window.TrainMap.visibleStationMarkers.values());
            const terCount = markers.filter(m => m.stationData && m.stationData._category === 'TER').length;
            const sample = markers.find(m => m.stationData && m.stationData._active) || markers[0];
            if (sample) sample.fire('click');
            const popupVis = !!document.querySelector('.station-live-popup .station-cat-badge') && !!document.querySelector('.station-live-popup .station-popup-board');
            if (window.TrainMap.map) window.TrainMap.map.closePopup();
            const overlayCanvases = document.querySelectorAll('.leaflet-overlay-pane canvas').length;
            window.TrainMap.map.setView([46.603354, 2.388334], 6, { animate: false });
            return { initColor, statusMode, typeMode, hiddenCount, totalStations: window.TrainMap.allStations.length, visCount: markers.length, terCount, popupVis, overlayCanvases };
        })()""")
        assert map_v21["initColor"] == "type" and map_v21["statusMode"] == "status" and map_v21["typeMode"] == "type", f"ColorMode KO: {map_v21}"
        assert map_v21["hiddenCount"] == 0 and map_v21["totalStations"] > 2000 and map_v21["terCount"] > 0, f"Stations régionales KO: {map_v21}"
        assert map_v21["popupVis"] and map_v21["overlayCanvases"] == 1, f"Popup gare / canvas KO: {map_v21}"
        print(f"[E2E] OK Couleur par type, {map_v21['totalStations']} gares ({map_v21['terCount']} TER visibles zoom 9), popup gare & 1 canvas overlay")

        # Assertion 3c : 3e vue Perturbations + Filtres panneau de gare + Mode Kiosque & Escape
        v21_views = cdp.eval_js("""(() => {
            document.getElementById('btnViewDisruptions').click();
            const disrActive = document.getElementById('disruptionsView').classList.contains('active');
            const disrPunct = document.getElementById('disrPunctuality').textContent.trim();
            document.querySelector('.disr-severity-chip[data-severity="delay15"]').click();
            const sevFiltered = window.Disruptions.severityFilter;
            document.querySelector('.disr-severity-chip[data-severity="all"]').click();

            document.getElementById('btnViewBoard').click();
            document.querySelector('.board-filter-chip[data-board-type="TER"]').click();
            const bType = window.Boards.filterType;
            const qInput = document.getElementById('boardQuickFilter');
            qInput.value = 'zzz_introuvable_xyz';
            qInput.dispatchEvent(new Event('input', { bubbles: true }));
            const hasReset = !!document.querySelector('#boardTableBody .btn-reset-board-filters');
            if (hasReset) document.querySelector('#boardTableBody .btn-reset-board-filters').click();

            document.getElementById('btnKioskMode').click();
            const kioskOn = document.body.classList.contains('kiosk-mode') && !document.getElementById('kioskBar').hidden;
            document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
            const kioskOff = !document.body.classList.contains('kiosk-mode');
            return { disrActive, disrPunct, sevFiltered, bType, hasReset, qAfterReset: qInput.value, kioskOn, kioskOff };
        })()""")
        assert v21_views["disrActive"] and "%" in v21_views["disrPunct"] and v21_views["sevFiltered"] == "delay15", f"Vue Perturbations KO: {v21_views}"
        assert v21_views["bType"] == "TER" and v21_views["hasReset"] and v21_views["qAfterReset"] == "", f"Filtres panneau de gare KO: {v21_views}"
        assert v21_views["kioskOn"] and v21_views["kioskOff"], f"Mode Kiosque / Escape KO: {v21_views}"
        print("[E2E] OK Vue Perturbations, filtres panneau de gare & Mode Kiosque")

        # Assertion 3d : Deep-linking /?gare=87723197 et /?vue=perturbations
        cdp.call("Page.navigate", {"url": f"{base_url}/?gare=87723197"})
        wait_js(cdp, "Boolean(window.location.search.includes('87723197') && document.getElementById('boardView') && document.getElementById('boardView').classList.contains('active') && document.getElementById('boardStationName').textContent.includes('Lyon'))", timeout=15, desc="Deep-link ?gare=87723197")
        cdp.call("Page.navigate", {"url": f"{base_url}/?vue=perturbations"})
        wait_js(cdp, "Boolean(window.location.search.includes('perturbations') && document.getElementById('disruptionsView') && document.getElementById('disruptionsView').classList.contains('active'))", timeout=15, desc="Deep-link ?vue=perturbations")
        cdp.call("Page.navigate", {"url": f"{base_url}/"})
        wait_js(cdp, "Boolean(window.location.search === '' && document.readyState === 'complete' && window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0)", timeout=20, desc="Retour accueil après deep-link")
        print("[E2E] OK Deep-linking ?gare= & ?vue=perturbations")

        # Assertion 4 : Favoris + persistance localStorage
        cdp.eval_js("""(() => {
            document.getElementById('btnViewBoard').click();
            document.getElementById('btnToggleFavorite').click();
        })()""")
        fav_before = cdp.eval_js("JSON.parse(localStorage.getItem('voieweb_favorite_stations') || '[]').length")
        assert fav_before == 1, f"Favori non enregistré: {fav_before}"
        cdp.call("Page.reload", {"ignoreCache": True})
        wait_js(cdp, "document.readyState === 'complete' && document.querySelectorAll('.fav-chip').length === 1", timeout=15, desc="Persistance favori après reload")
        print("[E2E] OK Favoris persistés en localStorage")

        # Assertion 5 : État hors ligne
        cdp.call("Network.emulateNetworkConditions", {"offline": True, "latency": 0, "downloadThroughput": 0, "uploadThroughput": 0})
        off_state = cdp.eval_js("""(() => {
            window.dispatchEvent(new Event('offline'));
            return {
                hidden: document.getElementById('offlineBanner').hidden,
                pill: document.getElementById('livePillText').textContent.trim()
            };
        })()""")
        assert off_state["hidden"] is False and off_state["pill"] == "HORS LIGNE", f"Mode hors ligne KO: {off_state}"
        cdp.call("Network.emulateNetworkConditions", {"offline": False, "latency": 0, "downloadThroughput": -1, "uploadThroughput": -1})
        on_state = cdp.eval_js("""(() => {
            window.dispatchEvent(new Event('online'));
            return document.getElementById('offlineBanner').hidden;
        })()""")
        assert on_state is True, "Bannière hors ligne non masquée au retour réseau"
        print("[E2E] OK Indicateur hors ligne / retour en ligne")

        # Assertion 6 : Mobile 375x812 (Carte + Panneau + Perturbations sans débordement ni chevauchement)
        cdp.call("Emulation.setDeviceMetricsOverride", {"width": 375, "height": 812, "deviceScaleFactor": 2, "mobile": True})
        cdp.call("Page.navigate", {"url": f"{base_url}/"})
        wait_js(cdp, "Boolean(window.location.search === '' && document.readyState === 'complete' && window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0)", timeout=20, desc="Navigation mobile 375x812")
        time.sleep(0.3)
        mob = cdp.eval_js("""(() => {
            const sw = document.documentElement.scrollWidth;
            const cw = document.documentElement.clientWidth;
            const lsw = document.querySelector('.map-layer-switcher').getBoundingClientRect();
            const sb = document.getElementById('trainSearchBox').getBoundingClientRect();
            const overlap = !(lsw.bottom <= sb.top || sb.bottom <= lsw.top || lsw.right <= sb.left || sb.right <= lsw.left);
            const leg = document.querySelector('.map-legend').getBoundingClientRect();
            const attr = document.querySelector('.leaflet-control-attribution').getBoundingClientRect();
            const legOverlap = !(leg.bottom <= attr.top || attr.bottom <= leg.top || leg.right <= attr.left || attr.right <= leg.left);
            const legendCollapsed = document.querySelector('.map-legend').classList.contains('legend-mobile-collapsed');

            document.getElementById('btnViewBoard').click();
            const swBoard = document.documentElement.scrollWidth;
            const tbl = document.querySelector('.sncf-board-table').getBoundingClientRect();
            const ref = document.querySelector('.board-refresh-info').getBoundingClientRect();

            document.getElementById('btnViewDisruptions').click();
            const disrActive = document.getElementById('disruptionsView').classList.contains('active');
            const swDisr = document.documentElement.scrollWidth;
            return { sw, cw, swBoard, swDisr, disrActive, overlap, legOverlap, legendCollapsed, tblRight: Math.round(tbl.right), refRight: Math.round(ref.right) };
        })()""")
        assert mob["sw"] <= mob["cw"] and not mob["overlap"], f"Mobile 375x812 carte KO: {mob}"
        assert mob["legendCollapsed"] and not mob["legOverlap"], f"Mobile 375x812 légende/attribution KO: {mob}"
        assert mob["swBoard"] <= mob["cw"] and mob["tblRight"] <= 375 and mob["refRight"] <= 375, f"Mobile 375x812 panneau rogné: {mob}"
        assert mob["disrActive"] and mob["swDisr"] <= mob["cw"], f"Mobile 375x812 vue Perturbations KO: {mob}"
        cdp.call("Emulation.clearDeviceMetricsOverride")
        print(f"[E2E] OK Viewport mobile 375x812 (légende repliée, 0 chevauchement, 3 vues sans débordement)")

        # Assertion 7 : Mode statique 100% temps réel (sans {{, sans snapshots, sans mode démo), annuaire complet & gare hors top-60
        with open(os.path.join(WEB_DIR, "index.html"), "r", encoding="utf-8") as f:
            raw_html = f.read()
        assert "{{" not in raw_html and "}}" not in raw_html, "Tags {{ }} encore présents dans web/index.html !"
        assert "https://api.trainnomade.fr" in raw_html, "CSP api.trainnomade.fr absente de web/index.html !"
        assert not os.path.exists(os.path.join(WEB_DIR, "data", "trains.json")), "Snapshot obsolète web/data/trains.json encore présent !"
        assert not os.path.exists(os.path.join(WEB_DIR, "data", "timetables.json")), "Snapshot obsolète web/data/timetables.json encore présent !"
        for fname in ("index.html", os.path.join("js", "app.js"), os.path.join("js", "boards.js")):
            with open(os.path.join(WEB_DIR, fname), "r", encoding="utf-8") as f:
                assert "mode démo" not in f.read().lower(), f"Texte 'mode démo' encore présent dans {fname}"

        cdp.call("Page.navigate", {"url": f"http://127.0.0.1:{static_port}/"})
        wait_js(cdp, "Boolean(document.readyState === 'complete' && window.App && window.TrainMap && window.TrainMap.allTrains.length > 0 && window.App.allStationsCache.length > 2000 && window.Boards && window.Boards.timetableData !== null)", timeout=20, desc="Chargement temps réel direct en mode statique")
        stat = cdp.eval_js("""(() => {
            const syncTxt = document.getElementById('boardSyncTime').textContent;
            const pillTxt = document.getElementById('livePillText').textContent.trim();
            const demoBannerRemoved = document.getElementById('demoBanner') === null;
            const bodyNoDemo = !document.body.innerText.toLowerCase().includes('mode démo');
            const hasQuimper = window.App.allStationsCache.some(s => window.App.normalizeSearchStr(s.name).includes('quimper'));
            const hasBiarritz = window.App.allStationsCache.some(s => window.App.normalizeSearchStr(s.name).includes('biarritz'));
            const hasStEtienne = window.App.allStationsCache.some(s => window.App.normalizeSearchStr(s.name).includes('saint etienne'));
            const shown = document.getElementById('liveClock').textContent.trim();
            const parts = shown.split(':').map(Number);
            const shownSec = parts[0] * 3600 + parts[1] * 60 + parts[2];
            const paris = window.LiveSNCF.getParisNowParts(new Date());
            let clockDiff = Math.abs(shownSec - paris.secondsSinceMidnight);
            if (clockDiff > 43200) clockDiff = 86400 - clockDiff;
            return { totalStations: window.App.allStationsCache.length, trains: window.TrainMap.allTrains.length, syncTxt, pillTxt, demoBannerRemoved, bodyNoDemo, hasQuimper, hasBiarritz, hasStEtienne, clockDiff };
        })()""")
        assert stat["demoBannerRemoved"] and stat["bodyNoDemo"], f"Traces de mode démo détectées: {stat}"
        assert stat["pillTxt"] == "DIRECT TEMPS RÉEL", f"Badge attendu 'DIRECT TEMPS RÉEL', obtenu {stat}"
        assert "(Paris)" in stat["syncTxt"], f"Horodatage Paris attendu en mode statique: {stat}"
        assert stat["clockDiff"] <= 10, f"Écart horloge Paris trop grand: {stat}"
        assert stat["hasQuimper"] and stat["hasBiarritz"] and stat["hasStEtienne"], f"Annuaire/normalisation KO: {stat}"

        # Vérifier qu'une gare hors ancien top-60 (Quimper 87474007) charge en temps réel direct sans mode démo
        cdp.eval_js("window.Boards.timetableData = null; window.App.selectStation('87474007', 'Quimper');")
        wait_js(cdp, "Boolean(window.Boards && window.Boards.timetableData && window.Boards.timetableData.station && window.Boards.timetableData.station.uic.includes('87474007'))", timeout=15, desc="Chargement direct Quimper en mode statique")
        quimper_ok = cdp.eval_js("""(() => ({
            name: document.getElementById('boardStationName').textContent,
            sync: document.getElementById('boardSyncTime').textContent,
            noDemo: !document.getElementById('boardTableBody').innerText.toLowerCase().includes('mode démo')
        }))()""")
        assert quimper_ok["noDemo"] and "(Paris)" in quimper_ok["sync"], f"Quimper en mode statique KO: {quimper_ok}"
        print(f"[E2E] OK Mode statique 100% temps réel ({stat['trains']} trains, {stat['totalStations']} gares, Quimper OK, sync='{stat['syncTxt']}')")

        print("\n>>> TOUS LES TESTS E2E HEADLESS SONT PASSÉS <<<")
    finally:
        if cdp:
            cdp.close()
        if chrome_proc:
            chrome_proc.terminate()
            try:
                chrome_proc.wait(timeout=5)
            except Exception:
                chrome_proc.kill()
        if srv_proc:
            srv_proc.terminate()
            try:
                srv_proc.wait(timeout=5)
            except Exception:
                srv_proc.kill()
        httpd.shutdown()
        shutil.rmtree(tmp_dir, ignore_errors=True)


if __name__ == "__main__":
    main()
