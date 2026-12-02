/**
 * VOIE WEB - live_sncf.js
 * Client temps réel 100% direct vers l'API Open Data / GTFS-RT (api.trainnomade.fr)
 * et synchronisation stricte sur l'heure légale française (Europe/Paris).
 */
(function (global) {
    'use strict';

    const API_BASE = 'https://api.trainnomade.fr';
    const PARIS_TZ = 'Europe/Paris';
    const PAST_GRACE_SEC = 180;

    const parisFormatter = new Intl.DateTimeFormat('fr-FR', {
        timeZone: PARIS_TZ,
        year: 'numeric',
        month: '2-digit',
        day: '2-digit',
        hour: '2-digit',
        minute: '2-digit',
        second: '2-digit',
        hourCycle: 'h23'
    });

    function getParisNowParts(date = new Date()) {
        const parts = parisFormatter.formatToParts(date);
        const map = {};
        for (const p of parts) {
            if (p.type !== 'literal') map[p.type] = p.value;
        }
        let hh = parseInt(map.hour || '0', 10);
        if (hh === 24) hh = 0;
        const mm = parseInt(map.minute || '0', 10);
        const ss = parseInt(map.second || '0', 10);
        const hStr = String(hh).padStart(2, '0');
        const mStr = String(mm).padStart(2, '0');
        const sStr = String(ss).padStart(2, '0');
        return {
            dateStr: `${map.year}-${map.month}-${map.day}`,
            timeStr: `${hStr}:${mStr}:${sStr}`,
            secondsSinceMidnight: hh * 3600 + mm * 60 + ss
        };
    }

    function formatParisTime(date = new Date()) {
        return getParisNowParts(date).timeStr;
    }

    function formatSecondsToHHMM(sec) {
        let s = Number(sec);
        if (!Number.isFinite(s) || s < 0) s = 0;
        s = Math.floor(s) % 86400;
        const h = Math.floor(s / 3600);
        const m = Math.floor((s % 3600) / 60);
        return `${String(h).padStart(2, '0')}:${String(m).padStart(2, '0')}`;
    }

    function formatDelayMinutes(m) {
        const mins = Math.trunc(Number(m) || 0);
        if (mins <= 0) return '0 min';
        if (mins < 60) return `${mins} min`;
        const h = Math.floor(mins / 60);
        const rem = mins % 60;
        return rem === 0 ? `${h}h00` : `${h}h${String(rem).padStart(2, '0')}`;
    }

    function mapProductType(p) {
        switch (String(p || '').toLowerCase().trim()) {
            case 'highspeedrail':
            case 'tgv':
            case 'inoui':
            case 'ouigo':
                return { key: 'TGV', label: 'TGV INOUI / OUIGO' };
            case 'regionalrail':
            case 'ter':
            case 'crosscountryrail':
            case 'railshuttle':
            case 'local':
                return { key: 'TER', label: 'TER Régional' };
            case 'interregionalrail':
                return { key: 'TER', label: 'TER Interrégional' };
            case 'longdistance':
            case 'intercites':
                return { key: 'INTERCITES', label: 'Intercités' };
            case 'suburbanrailway':
            case 'rer':
            case 'transilien':
                return { key: 'TRANSILIEN', label: 'RER / Transilien' };
            case 'tramtrain':
                return { key: 'TRANSILIEN', label: 'Tram-Train / Périurbain' };
            case 'international':
                return { key: 'EUROSTAR', label: 'Eurostar / Lyria' };
            default:
                return { key: 'TRAIN', label: 'Train Voyageurs' };
        }
    }

    function extractSubStationLabel(subName, stationName) {
        const sub = String(subName || '').trim();
        const base = String(stationName || '').trim();
        if (!sub || sub.toLowerCase() === base.toLowerCase()) return '';
        const lower = sub.toLowerCase();
        if (lower.includes('banlieue')) return 'Banlieue';
        if (lower.includes('surface')) return 'Surface';
        if (lower.includes('hall 1 & 2')) return 'Hall 1 & 2';
        if (lower.includes('hall 3') || lower.includes('vaugirard')) return 'Hall 3 Vaugirard';
        const idx = sub.lastIndexOf(' - ');
        if (idx > 0 && idx + 3 < sub.length) {
            const suffix = sub.slice(idx + 3).trim();
            if (suffix && suffix.toLowerCase() !== base.toLowerCase()) return suffix;
        }
        return '';
    }

    function haversineKm(lat1, lon1, lat2, lon2) {
        if (global.RailCorridors && global.RailCorridors.haversineKm) {
            return global.RailCorridors.haversineKm(lat1, lon1, lat2, lon2);
        }
        const R = 6371.0;
        const dLat = (lat2 - lat1) * Math.PI / 180;
        const dLon = (lon2 - lon1) * Math.PI / 180;
        const a = Math.sin(dLat / 2) ** 2 +
            Math.cos(lat1 * Math.PI / 180) * Math.cos(lat2 * Math.PI / 180) * Math.sin(dLon / 2) ** 2;
        return R * 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
    }

    function calculateBearing(lat1, lon1, lat2, lon2) {
        const rLat1 = lat1 * Math.PI / 180;
        const rLat2 = lat2 * Math.PI / 180;
        const dLon = (lon2 - lon1) * Math.PI / 180;
        const y = Math.sin(dLon) * Math.cos(rLat2);
        const x = Math.cos(rLat1) * Math.sin(rLat2) - Math.sin(rLat1) * Math.cos(rLat2) * Math.cos(dLon);
        return (Math.atan2(y, x) * 180 / Math.PI + 360) % 360;
    }

    const state = {
        stationsList: [],
        stationsByUIC: new Map(),
        loadPromise: null
    };

    function indexStation(st) {
        if (!st || !st.uic) return;
        const primary = String(st.uic).trim();
        if (primary) state.stationsByUIC.set(primary, st);
        if (st.query_uic) {
            String(st.query_uic).split(',').forEach(part => {
                const u = part.trim();
                if (u && !state.stationsByUIC.has(u)) {
                    state.stationsByUIC.set(u, st);
                }
            });
        }
    }

    function setStations(stations, foreignHubs) {
        state.stationsList = Array.isArray(stations) ? stations.slice() : [];
        state.stationsByUIC.clear();
        state.stationsList.forEach(indexStation);
        if (Array.isArray(foreignHubs)) {
            foreignHubs.forEach(hub => {
                if (hub && hub.uic) {
                    state.stationsByUIC.set(String(hub.uic).trim(), { ...hub, foreign: true });
                }
            });
        }
    }

    async function ensureStationsLoaded() {
        if (state.stationsList.length > 0) return state.stationsList;
        if (state.loadPromise) return state.loadPromise;

        state.loadPromise = (async () => {
            try {
                const resp = await fetch('data/stations.json', { cache: 'no-cache' });
                if (resp.ok) {
                    const data = await resp.json();
                    setStations(data.stations || [], data.foreign_hubs || []);
                    if (global.App && (!global.App.allStationsCache || global.App.allStationsCache.length < state.stationsList.length)) {
                        global.App.allStationsCache = state.stationsList;
                    }
                    return state.stationsList;
                }
            } catch (e) {
                console.warn('[LiveSNCF] Impossible de charger data/stations.json:', e);
            } finally {
                if (state.stationsList.length === 0) state.loadPromise = null;
            }
            return state.stationsList;
        })();

        return state.loadPromise;
    }

    function getStationByUIC(uic) {
        const clean = String(uic || '').trim();
        if (!clean) return null;
        if (state.stationsByUIC.has(clean)) return state.stationsByUIC.get(clean);
        if (clean.startsWith('87')) {
            const stripped = clean.slice(2);
            if (state.stationsByUIC.has(stripped)) return state.stationsByUIC.get(stripped);
        } else {
            const prefixed = '87' + clean;
            if (state.stationsByUIC.has(prefixed)) return state.stationsByUIC.get(prefixed);
        }
        return null;
    }

    function resolveQueryUIC(uic) {
        const raw = String(uic || '').trim();
        if (!raw) return raw;
        if (raw.includes(',')) return raw;
        const st = getStationByUIC(raw);
        return (st && st.query_uic) ? st.query_uic : raw;
    }

    function buildMultiStopPolyline(stops) {
        if (stops.length === 0) return { fullPath: [], stopIdx: [] };
        if (stops.length === 1) return { fullPath: [[stops[0].lat, stops[0].lon]], stopIdx: [0] };

        const fullPath = [];
        const stopIdx = new Array(stops.length);
        const appendPt = (pt) => {
            const last = fullPath[fullPath.length - 1];
            if (last && Math.abs(last[0] - pt[0]) < 1e-6 && Math.abs(last[1] - pt[1]) < 1e-6) return;
            fullPath.push(pt);
        };

        appendPt([stops[0].lat, stops[0].lon]);
        stopIdx[0] = 0;

        for (let i = 0; i < stops.length - 1; i++) {
            const a = stops[i];
            const b = stops[i + 1];
            if (haversineKm(a.lat, a.lon, b.lat, b.lon) > 25.0 && global.RailCorridors) {
                const wps = global.RailCorridors.findWaypoints(a.lat, a.lon, a.name, b.lat, b.lon, b.name);
                for (const wp of wps) appendPt(wp);
            }
            appendPt([b.lat, b.lon]);
            stopIdx[i + 1] = fullPath.length - 1;
        }

        return { fullPath, stopIdx };
    }

    function positionOnPolyline(path, targetDistKm) {
        if (path.length === 0) return { lat: 0, lon: 0, bearing: 0 };
        if (path.length === 1) return { lat: path[0][0], lon: path[0][1], bearing: 0 };

        let accum = 0;
        for (let i = 0; i < path.length - 1; i++) {
            const d = haversineKm(path[i][0], path[i][1], path[i + 1][0], path[i + 1][1]);
            if (accum + d >= targetDistKm || i === path.length - 2) {
                let ratio = d > 1e-6 ? (targetDistKm - accum) / d : 0;
                ratio = Math.max(0, Math.min(1, ratio));
                return {
                    lat: path[i][0] + (path[i + 1][0] - path[i][0]) * ratio,
                    lon: path[i][1] + (path[i + 1][1] - path[i][1]) * ratio,
                    bearing: calculateBearing(path[i][0], path[i][1], path[i + 1][0], path[i + 1][1])
                };
            }
            accum += d;
        }
        const n = path.length;
        return {
            lat: path[n - 1][0],
            lon: path[n - 1][1],
            bearing: calculateBearing(path[n - 2][0], path[n - 2][1], path[n - 1][0], path[n - 1][1])
        };
    }

    function buildLiveTrainsFromFeed(feed, nowDate = new Date()) {
        const nowParis = getParisNowParts(nowDate);
        const nowSec = nowParis.secondsSinceMidnight;
        const todayFR = nowParis.dateStr;
        const rawTrains = (feed && feed.trains) || {};

        const liveList = [];
        let onTime = 0;
        let delayed = 0;
        let cancelled = 0;
        let maxDelay = 0;

        for (const [trainNum, t] of Object.entries(rawTrains)) {
            const cleanNum = String(trainNum || '').trim();
            if (!cleanNum) continue;

            const ar = Array.isArray(t.ar) ? t.ar : [];
            let hasFrench = String(t.o || '').startsWith('87') || String(t.de || '').startsWith('87');
            if (!hasFrench) {
                for (const s of ar) {
                    const su = String(s.s || '');
                    if (su.startsWith('87')) {
                        hasFrench = true;
                        break;
                    }
                    const st = getStationByUIC(su);
                    if (st && !st.foreign) {
                        hasFrench = true;
                        break;
                    }
                }
            }
            if (!hasFrench) continue;

            let effNowSec = nowSec;
            if (t.j && t.j !== todayFR && nowSec < 6 * 3600) {
                effNowSec += 86400;
            }

            const isCancelled = t.an === 1;
            const resolved = [];
            const allStops = [];
            let firstDepSec = 0;
            let lastArrSec = 0;
            let anyPassed = false;
            let allPassed = ar.length > 0;

            for (let idx = 0; idx < ar.length; idx++) {
                const rawStop = ar[idx];
                const ra = rawStop.ra != null ? Number(rawStop.ra) : 0;
                const rd = rawStop.rd != null ? Number(rawStop.rd) : 0;
                const hasArr = rawStop.a != null;
                const hasDep = rawStop.d != null;
                const arrEff = hasArr ? Number(rawStop.a) + ra : 0;
                const depEff = hasDep ? Number(rawStop.d) + rd : 0;
                const schedSec = hasDep ? Number(rawStop.d) : (hasArr ? Number(rawStop.a) : 0);
                const stopDelaySec = hasDep ? rd : (hasArr ? ra : 0);

                if (idx === 0) {
                    firstDepSec = hasDep ? depEff : (hasArr ? arrEff : 0);
                }
                if (hasArr) lastArrSec = arrEff;
                else if (hasDep) lastArrSec = depEff;

                if (rawStop.p === 1) anyPassed = true;
                else allPassed = false;

                const st = getStationByUIC(rawStop.s);
                const fallbackName = rawStop.s === t.o ? t.on : (rawStop.s === t.de ? t.dn : '');
                const stopName = (st && st.name) || fallbackName || `Gare ${rawStop.s}`;

                allStops.push({
                    uic: rawStop.s,
                    name: stopName,
                    scheduled_time: formatSecondsToHHMM(schedSec),
                    estimated_time: formatSecondsToHHMM(schedSec + stopDelaySec),
                    delay_minutes: Math.trunc(stopDelaySec / 60),
                    track: rawStop.v ? String(rawStop.v).trim() : '',
                    passed: rawStop.p === 1,
                    cancelled: isCancelled || rawStop.x === 1
                });

                if (st && st.lat && st.lon) {
                    resolved.push({
                        station: { uic: st.uic, name: stopName, lat: st.lat, lon: st.lon },
                        arrEffSec: arrEff,
                        depEffSec: depEff,
                        hasArr,
                        hasDep,
                        isPassed: rawStop.p === 1,
                        isCancelled: isCancelled || rawStop.x === 1
                    });
                }
            }

            if (ar.length > 0) {
                if (allPassed) continue;
                if (!isCancelled && lastArrSec > 0 && effNowSec > lastArrSec + PAST_GRACE_SEC) continue;
                if (!anyPassed && firstDepSec > 0 && effNowSec < firstDepSec - 1800) continue;
            }

            let origSt = getStationByUIC(t.o);
            let destSt = getStationByUIC(t.de);
            if ((!origSt || !origSt.lat) && resolved.length > 0) origSt = resolved[0].station;
            if ((!destSt || !destSt.lat) && resolved.length > 0) destSt = resolved[resolved.length - 1].station;
            if (!origSt || !destSt || !origSt.lat || !destSt.lat) continue;

            const origName = t.on || origSt.name;
            const destName = t.dn || destSt.name;

            const polyStations = [];
            if (resolved.length === 0) {
                polyStations.push({ lat: origSt.lat, lon: origSt.lon, name: origName });
                polyStations.push({ lat: destSt.lat, lon: destSt.lon, name: destName });
            } else {
                if (haversineKm(origSt.lat, origSt.lon, resolved[0].station.lat, resolved[0].station.lon) > 0.1) {
                    polyStations.push({ lat: origSt.lat, lon: origSt.lon, name: origName });
                }
                for (const rs of resolved) polyStations.push(rs.station);
                const lastRes = resolved[resolved.length - 1].station;
                if (haversineKm(destSt.lat, destSt.lon, lastRes.lat, lastRes.lon) > 0.1) {
                    polyStations.push({ lat: destSt.lat, lon: destSt.lon, name: destName });
                }
            }

            const { fullPath, stopIdx } = buildMultiStopPolyline(polyStations);
            if (fullPath.length < 2) continue;

            const cumDist = [0];
            for (let i = 1; i < fullPath.length; i++) {
                cumDist[i] = cumDist[i - 1] + haversineKm(fullPath[i - 1][0], fullPath[i - 1][1], fullPath[i][0], fullPath[i][1]);
            }
            const totalDistKm = cumDist[cumDist.length - 1];

            const prod = mapProductType(t.p);
            const delaySec = Number(t.r) || 0;
            const delayMin = Math.trunc(delaySec / 60);

            if (isCancelled) cancelled++;
            else if (delayMin > 3) delayed++;
            else onTime++;
            if (delayMin > maxDelay) maxDelay = delayMin;

            let speedKmh = 130;
            if (prod.key === 'TGV') speedKmh = 260;
            else if (prod.key === 'TER') speedKmh = 110;
            else if (prod.key === 'TRANSILIEN') speedKmh = 65;
            else if (prod.key === 'INTERCITES') speedKmh = 140;
            else if (prod.key === 'EUROSTAR') speedKmh = 270;

            let curLat, curLon, bearing, progress;
            let isStationary = false;
            const nextStop = allStops.find(s => !s.passed && !s.cancelled) || null;

            if (resolved.length >= 2 && totalDistKm > 0) {
                const offset = (polyStations.length > resolved.length &&
                    haversineKm(polyStations[0].lat, polyStations[0].lon, resolved[0].station.lat, resolved[0].station.lon) > 0.05) ? 1 : 0;

                if (!anyPassed && firstDepSec > 0 && effNowSec < firstDepSec) {
                    isStationary = true;
                    progress = 0;
                    ({ lat: curLat, lon: curLon, bearing } = positionOnPolyline(fullPath, 0));
                } else {
                    let prevIdx = 0;
                    for (let i = 0; i < resolved.length; i++) {
                        const rs = resolved[i];
                        const refT = rs.hasDep ? rs.depEffSec : rs.arrEffSec;
                        if (rs.isPassed || (refT > 0 && refT <= effNowSec)) prevIdx = i;
                    }
                    if (prevIdx >= resolved.length - 1) prevIdx = resolved.length - 2;
                    const nextIdx = prevIdx + 1;
                    const pStop = resolved[prevIdx];
                    const nStop = resolved[nextIdx];
                    const segStart = (pStop.hasDep ? pStop.depEffSec : pStop.arrEffSec) || firstDepSec;
                    const segEnd = nStop.hasArr ? nStop.arrEffSec : nStop.depEffSec;

                    let segRatio = 0.5;
                    if (segEnd > segStart) {
                        segRatio = Math.max(0, Math.min(1, (effNowSec - segStart) / (segEnd - segStart)));
                    }

                    const dStart = cumDist[stopIdx[prevIdx + offset]];
                    const dEnd = cumDist[stopIdx[nextIdx + offset]];
                    const targetDist = dStart + segRatio * (dEnd - dStart);
                    progress = Math.max(0, Math.min(0.99, targetDist / totalDistKm));
                    ({ lat: curLat, lon: curLon, bearing } = positionOnPolyline(fullPath, targetDist));
                }
            } else {
                const distKm = Math.max(10, totalDistKm);
                const travelSec = Math.max(900, Math.trunc((distKm / speedKmh) * 3600));
                progress = Math.max(0.05, Math.min(0.95, (((Number(t.t) || 0) + effNowSec) % travelSec) / travelSec));
                ({ lat: curLat, lon: curLon, bearing } = positionOnPolyline(fullPath, progress * totalDistKm));
            }

            const depTimeStr = allStops.length > 0 ? allStops[0].scheduled_time : '';
            const arrTimeStr = allStops.length > 0 ? allStops[allStops.length - 1].scheduled_time : '';

            let status = 'A_L_HEURE';
            let statusText = 'À l\'heure';
            if (isCancelled) {
                status = 'SUPPRIME';
                statusText = 'Train supprimé';
            } else if (isStationary) {
                if (delayMin > 0) {
                    status = 'RETARDE';
                    statusText = `Départ ${depTimeStr} (+${formatDelayMinutes(delayMin)})`;
                } else if (depTimeStr) {
                    statusText = `Départ prévu ${depTimeStr}`;
                }
            } else if (delayMin > 0) {
                status = 'RETARDE';
                statusText = `Retard +${formatDelayMinutes(delayMin)}`;
            }

            liveList.push({
                train_number: cleanNum,
                product: prod.key,
                product_label: prod.label,
                origin_uic: origSt.uic,
                origin_name: origName,
                origin_lat: Math.round(origSt.lat * 1e5) / 1e5,
                origin_lon: Math.round(origSt.lon * 1e5) / 1e5,
                dest_uic: destSt.uic,
                dest_name: destName,
                dest_lat: Math.round(destSt.lat * 1e5) / 1e5,
                dest_lon: Math.round(destSt.lon * 1e5) / 1e5,
                current_lat: Math.round(curLat * 1e5) / 1e5,
                current_lon: Math.round(curLon * 1e5) / 1e5,
                bearing: Math.round(bearing * 10) / 10,
                progress: Math.round(progress * 1000) / 1000,
                delay_seconds: delaySec,
                delay_minutes: delayMin,
                is_cancelled: isCancelled,
                is_stationary: isStationary,
                status,
                status_text: statusText,
                estimated_speed_kmh: speedKmh,
                departure_time: depTimeStr,
                arrival_time: arrTimeStr,
                next_stop_name: nextStop ? nextStop.name : '',
                next_stop_time: nextStop ? nextStop.estimated_time : '',
                next_stop_track: nextStop ? nextStop.track : '',
                last_update: nowParis.timeStr,
                waypoints: fullPath.length > 2 ? fullPath.slice(1, -1) : undefined,
                stops: allStops
            });
        }

        liveList.sort((a, b) => a.train_number.localeCompare(b.train_number));
        const total = liveList.length;
        const punctuality = total > 0 ? Math.round((onTime / total) * 1000) / 10 : 100.0;

        return {
            total,
            stats: {
                total_trains: total,
                on_time_trains: onTime,
                delayed_trains: delayed,
                cancelled_trains: cancelled,
                punctuality_rate: punctuality,
                max_delay_minutes: maxDelay,
                median_delay_sec: Number(feed && feed.retard_median_s) || 0,
                updated_at: nowParis.timeStr
            },
            trains: liveList,
            feed_timestamp: (feed && feed.donnee_du) || ''
        };
    }

    async function fetchLiveTrains() {
        await ensureStationsLoaded();
        const resp = await fetch(`${API_BASE}/sncf.json`, { cache: 'no-store' });
        if (!resp.ok) {
            throw new Error(`HTTP ${resp.status}`);
        }
        const feed = await resp.json();
        return buildLiveTrainsFromFeed(feed, new Date());
    }

    async function fetchStationTimetable(uic, stationName) {
        await ensureStationsLoaded();
        const queryUIC = resolveQueryUIC(uic);
        const safeUIC = String(queryUIC).split(',').map(s => encodeURIComponent(s.trim())).filter(Boolean).join(',');
        const resp = await fetch(`${API_BASE}/gare/${safeUIC}.json`, { cache: 'no-store' });
        if (!resp.ok) {
            throw new Error(`HTTP ${resp.status}`);
        }
        const raw = await resp.json();
        const noms = raw.noms || {};
        const refSec = Number(raw.maintenant_s) || 0;
        const isMulti = String(queryUIC).includes(',');
        const stObj = getStationByUIC(String(uic).split(',')[0]);
        const resolvedName = stationName || (stObj && stObj.name) || noms[String(uic).split(',')[0]] || `Gare ${uic}`;

        const getStationName = (code) => {
            if (noms[code]) return noms[code];
            const found = getStationByUIC(code);
            return (found && found.name) || `Gare ${code}`;
        };

        const departures = [];
        const arrivals = [];

        const buildPassage = (direction, schedSec, delaySec, p) => {
            const estSec = schedSec + delaySec;
            const isFullCancelled = p.an === 1;
            const isStopCancelled = p.x === 1 && !isFullCancelled;
            if (refSec > 0) {
                const checkSec = (isFullCancelled || isStopCancelled) ? schedSec : estSec;
                if (checkSec < refSec - PAST_GRACE_SEC) return null;
            }
            const prod = mapProductType(p.pr);
            const delayMin = Math.trunc(delaySec / 60);
            let status = 'ON_TIME';
            let statusText = 'À l\'heure';
            if (isFullCancelled) {
                status = 'CANCELLED';
                statusText = 'Supprimé';
            } else if (isStopCancelled) {
                status = 'CANCELLED';
                statusText = 'Arrêt supprimé';
            } else if (delayMin > 0) {
                status = 'DELAYED';
                statusText = `Retard +${formatDelayMinutes(delayMin)}`;
            } else if (delayMin < -1) {
                statusText = `Avance ${-delayMin} min`;
            }

            return {
                train_number: String(p.n || '').trim(),
                type: prod.key,
                type_label: prod.label,
                direction,
                origin_uic: p.o || '',
                origin_name: getStationName(p.o),
                dest_uic: p.de || '',
                dest_name: getStationName(p.de),
                scheduled_time: formatSecondsToHHMM(schedSec),
                estimated_time: formatSecondsToHHMM(estSec),
                delay_minutes: delayMin,
                track: p.v ? String(p.v).trim() : '',
                sub_station: isMulti ? extractSubStationLabel(noms[p.s], resolvedName) : '',
                status,
                status_text: statusText,
                raw_timestamp: schedSec,
                effective_timestamp: estSec
            };
        };

        for (const p of (raw.passages || [])) {
            if (p.p === 1) continue;
            if (p.d != null) {
                const item = buildPassage('departure', Number(p.d), Number(p.rd) || 0, p);
                if (item) departures.push(item);
            }
            if (p.a != null) {
                const item = buildPassage('arrival', Number(p.a), Number(p.ra) || 0, p);
                if (item) arrivals.push(item);
            }
        }

        const sortPassages = (arr) => arr.sort((a, b) =>
            (a.effective_timestamp - b.effective_timestamp) ||
            (a.raw_timestamp - b.raw_timestamp) ||
            a.train_number.localeCompare(b.train_number)
        );
        sortPassages(departures);
        sortPassages(arrivals);

        return {
            station: { uic: String(uic), query_uic: queryUIC, name: resolvedName },
            departures,
            arrivals,
            source: raw.source || '',
            reference_time: formatParisTime(new Date()),
            feed_timestamp: raw.donnee_du || ''
        };
    }

    global.LiveSNCF = {
        API_BASE,
        PARIS_TZ,
        getParisNowParts,
        formatParisTime,
        formatSecondsToHHMM,
        formatDelayMinutes,
        mapProductType,
        ensureStationsLoaded,
        setStations,
        getStationByUIC,
        resolveQueryUIC,
        buildLiveTrainsFromFeed,
        fetchLiveTrains,
        fetchStationTimetable
    };
})(window);
