const { test, expect } = require('@playwright/test');
const path = require('path');
const fs = require('fs');

test.describe('VOIE WEB E2E', () => {
  test('chargement local sans dépendance externe ni erreur console', async ({ page }) => {
    const consoleErrors = [];
    const failedLocalReqs = [];
    const externalDisallowed = [];

    page.on('console', (msg) => {
      if (msg.type() === 'error') consoleErrors.push(msg.text());
    });
    page.on('pageerror', (err) => consoleErrors.push(err.message));
    page.on('response', (res) => {
      const url = res.url();
      if (url.includes('unpkg.com') || url.includes('fonts.googleapis.com') || url.includes('fonts.gstatic.com') || url.includes('mt0.google.com') || url.includes('mt1.google.com')) {
        externalDisallowed.push(url);
      }
      if (url.startsWith('http://127.0.0.1') || url.startsWith('http://localhost')) {
        if (res.status() >= 400) failedLocalReqs.push(`${res.status()} ${url}`);
      }
    });

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.leaflet-container');
    await page.waitForFunction(() => window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0, { timeout: 20000 });

    const canvasCount = await page.locator('.leaflet-pane canvas').count();
    expect(canvasCount).toBeGreaterThanOrEqual(2);
    expect(externalDisallowed).toEqual([]);
    expect(failedLocalReqs).toEqual([]);
    expect(consoleErrors).toEqual([]);
  });

  test('recherche train par numéro, tiroir et fermeture par Escape', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0, { timeout: 20000 });

    const sampleNum = await page.evaluate(() => String(window.TrainMap.allTrains[0].train_number));
    await page.fill('#trainSearchInput', sampleNum);
    await page.press('#trainSearchInput', 'Enter');

    const drawer = page.locator('#trainDetailsDrawer');
    await expect(drawer).toBeVisible();
    await expect(page.locator('#drawerTrainTitle')).toContainText(sampleNum);
    await expect(page.locator('.leaflet-overlay-pane canvas')).toHaveCount(1);
    const hasStops = await page.evaluate(() => {
      const t = window.TrainMap.selectedTrain;
      return !t || !t.stops || t.stops.length === 0 || document.querySelectorAll('.drawer-stops-list .drawer-stop-item').length > 0;
    });
    expect(hasStops).toBe(true);

    const followBtn = page.locator('#btnToggleFollow');
    await expect(followBtn).toContainText('Suivi Caméra Actif');
    await followBtn.click();
    await expect(followBtn).toContainText('Suivre ce train');
    await followBtn.click();
    await expect(followBtn).toContainText('Suivi Caméra Actif');

    await page.keyboard.press('Escape');
    await expect(drawer).toBeHidden();
  });

  test('bascule Satellite Esri et légende repliable au clavier', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('.leaflet-container');

    await page.click('#btnLayerSatellite');
    await expect(page.locator('#btnLayerSatellite')).toHaveAttribute('aria-pressed', 'true');
    const usesEsriImagery = await page.evaluate(() =>
      window.TrainMap.map.hasLayer(window.TrainMap.satelliteLayer) &&
      window.TrainMap.satelliteLayer._url.includes('arcgisonline.com')
    );
    expect(usesEsriImagery).toBe(true);

    await page.click('#btnLayerDark');
    await expect(page.locator('#btnLayerDark')).toHaveAttribute('aria-pressed', 'true');

    const toggle = page.locator('.legend-toggle');
    await toggle.focus();
    await page.keyboard.press('Enter');
    await expect(toggle).toHaveAttribute('aria-expanded', 'false');
    await page.keyboard.press('Space');
    await expect(toggle).toHaveAttribute('aria-expanded', 'true');

    // Masquer complètement la légende puis la faire réapparaître
    await page.click('#btnHideLegend');
    await expect(page.locator('.map-legend')).toBeHidden();
    await expect(page.locator('#btnShowLegend')).toBeVisible();
    await page.click('#btnShowLegend');
    await expect(page.locator('.map-legend')).toBeVisible();
    await expect(page.locator('#btnShowLegend')).toBeHidden();
  });

  test('code couleur trains par type, points gares régionales cliquables et 1 seul canvas overlay', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() =>
      window.TrainMap &&
      window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0 &&
      window.TrainMap.allStations && window.TrainMap.allStations.length > 2000 &&
      window.TrainMap.visibleStationMarkers && window.TrainMap.visibleStationMarkers.size > 50,
      { timeout: 20000 }
    );

    const initColor = await page.evaluate(() => window.TrainMap.colorMode);
    expect(initColor).toBe('type');
    await expect(page.locator('#btnColorType')).toHaveAttribute('aria-pressed', 'true');

    await page.click('#btnColorStatus');
    await expect(page.locator('#btnColorStatus')).toHaveAttribute('aria-pressed', 'true');
    expect(await page.evaluate(() => window.TrainMap.colorMode)).toBe('status');

    await page.click('#btnColorType');
    expect(await page.evaluate(() => window.TrainMap.colorMode)).toBe('type');

    await page.click('#btnToggleStations');
    await expect(page.locator('#btnToggleStations')).toHaveAttribute('aria-pressed', 'false');
    expect(await page.evaluate(() => window.TrainMap.stationsLayer.getLayers().length)).toBe(0);
    await page.click('#btnToggleStations');
    await expect(page.locator('#btnToggleStations')).toHaveAttribute('aria-pressed', 'true');

    // Zoom sur une zone régionale et vérifier présence de gares TER + popup temps réel
    const regionalCheck = await page.evaluate(() => {
      window.TrainMap.map.setView([48.1, -1.7], 9, { animate: false });
      window.TrainMap.cullAndRenderVisibleStations();
      const markers = Array.from(window.TrainMap.visibleStationMarkers.values());
      const terCount = markers.filter(m => m.stationData && m.stationData._category === 'TER').length;
      const sample = markers.find(m => m.stationData && m.stationData._active) || markers[0];
      if (sample) sample.fire('click');
      return {
        totalVisible: markers.length,
        terCount,
        overlayCanvases: document.querySelectorAll('.leaflet-overlay-pane canvas').length
      };
    });
    expect(regionalCheck.totalVisible).toBeGreaterThan(20);
    expect(regionalCheck.terCount).toBeGreaterThan(0);
    expect(regionalCheck.overlayCanvases).toBe(1);
    await expect(page.locator('.station-live-popup')).toBeVisible();
    await expect(page.locator('.station-live-popup .station-cat-badge')).toBeVisible();
    await expect(page.locator('.station-live-popup .station-popup-board')).toBeVisible();
  });

  test('vue perturbations en direct, filtres panneau de gare, mode kiosque et deep-linking', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0, { timeout: 20000 });

    // 3e vue Perturbations
    await page.click('#btnViewDisruptions');
    await expect(page.locator('#disruptionsView')).toHaveClass(/active/);
    await expect(page.locator('#disrPunctuality')).toContainText('%');
    await page.click('.disr-severity-chip[data-severity="delay15"]');
    await expect(page.locator('.disr-severity-chip[data-severity="delay15"]')).toHaveAttribute('aria-pressed', 'true');
    await page.click('.disr-severity-chip[data-severity="all"]');

    // Filtres du panneau de gare et mode Kiosque
    await page.click('#btnViewBoard');
    await page.waitForSelector('#boardSyncTime', { timeout: 10000 });
    await page.click('.board-filter-chip[data-board-type="TER"]');
    await expect(page.locator('.board-filter-chip[data-board-type="TER"]')).toHaveAttribute('aria-pressed', 'true');
    await page.fill('#boardQuickFilter', 'zzz_introuvable_xyz');
    await expect(page.locator('#boardTableBody')).toContainText('Réinitialiser');
    await page.click('.btn-reset-board-filters');
    await expect(page.locator('#boardQuickFilter')).toHaveValue('');

    await page.click('#btnKioskMode');
    await expect(page.locator('body')).toHaveClass(/kiosk-mode/);
    await expect(page.locator('#kioskBar')).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.locator('body')).not.toHaveClass(/kiosk-mode/);

    // Deep-linking ?gare= et ?vue=perturbations
    await page.goto('/?gare=87723197', { waitUntil: 'domcontentloaded' });
    await expect(page.locator('#boardView')).toHaveClass(/active/);
    await expect(page.locator('#boardStationName')).toContainText('Lyon');

    await page.goto('/?vue=perturbations', { waitUntil: 'domcontentloaded' });
    await expect(page.locator('#disruptionsView')).toHaveClass(/active/);
  });

  test('panneau de gare, favoris persistants et autocomplétion clavier', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.click('#btnViewBoard');
    await expect(page.locator('#boardView')).toHaveClass(/active/);

    await page.click('#btnToggleFavorite');
    await expect(page.locator('#btnToggleFavorite')).toHaveAttribute('aria-pressed', 'true');
    await expect(page.locator('#favoritesBar')).toBeVisible();

    await page.reload({ waitUntil: 'domcontentloaded' });
    await expect(page.locator('#favoritesBar')).toBeVisible();
    await expect(page.locator('.fav-chip')).toHaveCount(1);

    await page.fill('#stationSearchInput', 'Lyon');
    await page.waitForSelector('#autocompleteDropdown .autocomplete-item', { timeout: 10000 });
    await page.press('#stationSearchInput', 'ArrowDown');
    await page.press('#stationSearchInput', 'Enter');
    await expect(page.locator('#boardStationName')).toContainText('Lyon');
    await expect(page.locator('#boardSyncTime')).toContainText('(Paris)');

    const clockDeltaOk = await page.evaluate(() => {
      const shown = document.getElementById('liveClock').textContent.trim();
      const parts = shown.split(':').map(Number);
      if (parts.length !== 3 || parts.some(isNaN)) return false;
      const shownSec = parts[0] * 3600 + parts[1] * 60 + parts[2];
      const paris = window.LiveSNCF.getParisNowParts(new Date());
      let diff = Math.abs(shownSec - paris.secondsSinceMidnight);
      if (diff > 43200) diff = 86400 - diff;
      return diff <= 10;
    });
    expect(clockDeltaOk).toBe(true);
  });

  test('clic matricule depuis panneau de gare ouvre le suivi train', async ({ page }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForFunction(() => window.TrainMap && window.TrainMap.allTrains && window.TrainMap.allTrains.length > 0, { timeout: 20000 });
    await page.click('#btnViewBoard');
    await page.waitForSelector('#boardSyncTime', { timeout: 10000 });
    const hasTrackable = await page.locator('#boardTableBody .board-train-link').count();
    if (hasTrackable > 0) {
      const firstBtn = page.locator('#boardTableBody .board-train-link').first();
      const num = (await firstBtn.getAttribute('data-train')) || '';
      await firstBtn.click();
      await expect(page.locator('#trainDetailsDrawer')).toBeVisible();
      await expect(page.locator('#drawerTrainTitle')).toContainText(num);
    }
  });

  test('indicateur hors ligne lorsque la connexion est coupée', async ({ page, context }) => {
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#livePill');

    await context.setOffline(true);
    await page.evaluate(() => window.dispatchEvent(new Event('offline')));
    await expect(page.locator('#offlineBanner')).toBeVisible();
    await expect(page.locator('#livePillText')).toHaveText('HORS LIGNE');

    await context.setOffline(false);
    await page.evaluate(() => window.dispatchEvent(new Event('online')));
    await expect(page.locator('#offlineBanner')).toBeHidden();
  });

  test('viewport mobile 375x812 sans débordement ni chevauchement', async ({ page }) => {
    await page.setViewportSize({ width: 375, height: 812 });
    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.waitForSelector('#trainSearchBox');

    const metrics = await page.evaluate(() => {
      const sw = document.documentElement.scrollWidth;
      const cw = document.documentElement.clientWidth;
      const switcher = document.querySelector('.map-layer-switcher').getBoundingClientRect();
      const search = document.getElementById('trainSearchBox').getBoundingClientRect();
      const overlap = !(switcher.bottom <= search.top || search.bottom <= switcher.top || switcher.right <= search.left || search.right <= switcher.left);
      const leg = document.querySelector('.map-legend').getBoundingClientRect();
      const attr = document.querySelector('.leaflet-control-attribution').getBoundingClientRect();
      const legOverlap = !(leg.bottom <= attr.top || attr.bottom <= leg.top || leg.right <= attr.left || attr.right <= leg.left);
      document.getElementById('btnViewBoard').click();
      const tbl = document.querySelector('.sncf-board-table').getBoundingClientRect();
      const ref = document.querySelector('.board-refresh-info').getBoundingClientRect();
      const swBoard = document.documentElement.scrollWidth;
      document.getElementById('btnViewDisruptions').click();
      const swDisr = document.documentElement.scrollWidth;
      return { sw, cw, swBoard, swDisr, overlap, legOverlap, tblRight: tbl.right, refRight: ref.right };
    });

    expect(metrics.sw).toBeLessThanOrEqual(metrics.cw);
    expect(metrics.swBoard).toBeLessThanOrEqual(metrics.cw);
    expect(metrics.swDisr).toBeLessThanOrEqual(metrics.cw);
    expect(metrics.overlap).toBe(false);
    expect(metrics.legOverlap).toBe(false);
    expect(metrics.tblRight).toBeLessThanOrEqual(375);
    expect(metrics.refRight).toBeLessThanOrEqual(375);
  });

  test('HTML statique brut sans {{ ni mode démo et CSP temps réel valide', async () => {
    const rawHtml = fs.readFileSync(path.resolve(__dirname, '../../web/index.html'), 'utf8');
    const boardsJs = fs.readFileSync(path.resolve(__dirname, '../../web/js/boards.js'), 'utf8');
    const appJs = fs.readFileSync(path.resolve(__dirname, '../../web/js/app.js'), 'utf8');
    expect(rawHtml).not.toContain('{{');
    expect(rawHtml).not.toContain('}}');
    expect(rawHtml).not.toContain('demoBanner');
    expect(rawHtml).toContain('https://api.trainnomade.fr');
    expect(rawHtml.toLowerCase()).not.toContain('mode démo');
    expect(boardsJs.toLowerCase()).not.toContain('mode démo');
    expect(appJs.toLowerCase()).not.toContain('mode démo');
  });
});
