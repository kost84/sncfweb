/**
 * SNCFWeb - map.js
 * Agent 1 : Cartographie ferroviaire optimisée (France uniquement, Viewport Culling & Animation fluide en direct)
 */

const TrainMap = {
    map: null,
    darkBaseLayer: null,
    satelliteLayer: null,
    currentBase: 'dark', // 'dark' | 'satellite'
    railLayer: null,
    maskLayer: null,
    trainsLayer: null,
    stationsLayer: null,
    routeLayer: null,
    activeFilter: 'ALL',
    renderEngine: 'canvas', // 'canvas' (Accéléré 60 FPS) | 'dom' (Marqueurs HTML)
    canvasRenderer: null,
    maskRenderer: null,
    isMoving: false,
    
    // Données de tous les trains reçus du backend
    allTrains: [],
    // Marqueurs DOM actuellement affichés dans la zone visible (Viewport Culling)
    visibleMarkers: new Map(), // train_number -> L.marker
    selectedTrain: null,
    followingTrain: false,
    
    // Animation de déplacement en direct (Dead Reckoning à 60 FPS)
    lastAnimTime: null,
    animFrameId: null,
    cullDebounce: null,
    MAX_DRIFT_LIVE_SEC: 35.0,       // Flux temps réel : resynchronisé toutes les 30s
    MAX_PROGRESS: 0.99,             // Les trains s'arrêtent à destination

    // Frontières de la France métropolitaine et Corse
    FRANCE_BOUNDS: L.latLngBounds(
        [41.0, -5.8],  // Sud-Ouest (Pyrénées, Océan Atlantique)
        [51.5, 10.2]   // Nord-Est (Dunkerque, Strasbourg, Corse)
    ),

    init() {
        const mapContainer = document.getElementById('map');
        if (!mapContainer) return;

        // 1. Initialisation de la carte Leaflet strictement cantonnée à la France avec inertie fluide
        this.map = L.map('map', {
            center: [46.603354, 2.388334],
            zoom: 6,
            minZoom: 6,
            maxZoom: 18,
            maxBounds: this.FRANCE_BOUNDS.pad(0.08),
            maxBoundsViscosity: 1.0, // Empêche de sortir des frontières françaises
            zoomControl: false,
            preferCanvas: true,
            inertia: true,
            inertiaDeceleration: 3400,
            inertiaMaxSpeed: 2000,
            easeLinearity: 0.2,
            wheelDebounceTime: 25
        });

        // Contrôle de zoom en bas à droite
        L.control.zoom({ position: 'bottomright' }).addTo(this.map);

        // 2. Création de panneaux Leaflet ordonnés (Z-Index optimisé)
        // Les voies ferrées sont au z-index 350
        this.map.createPane('railPane');
        this.map.getPane('railPane').style.zIndex = 350;
        this.map.getPane('railPane').style.pointerEvents = 'none';

        // Le masque territorial est au z-index 380 (strictement au-dessus des rails étrangers pour les masquer)
        this.map.createPane('maskPane');
        this.map.getPane('maskPane').style.zIndex = 380;
        this.map.getPane('maskPane').style.pointerEvents = 'none';

        // Renderer Canvas GPU dédié pour le masque territorial (évite tout coût SVG lourd lors du déplacement)
        this.maskRenderer = L.canvas({ pane: 'maskPane', padding: 0.75 });

        // 3. Couches de fond de carte avec cache tampon étendu et pas de saturation réseau au déplacement
        // A. Fond sombre haute définition sans filigrane (Esri Dark Gray Canvas)
        this.darkBaseLayer = L.tileLayer('https://server.arcgisonline.com/ArcGIS/rest/services/Canvas/World_Dark_Gray_Base/MapServer/tile/{z}/{y}/{x}', {
            attribution: 'Fond &copy; <a href="https://www.esri.com/">Esri</a> &copy; OpenStreetMap contributors',
            maxNativeZoom: 16,
            maxZoom: 18,
            updateWhenIdle: true,
            keepBuffer: 6
        });

        // B. Vue Satellite haute définition (Esri World Imagery)
        this.satelliteLayer = L.tileLayer('https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}', {
            attribution: 'Tiles &copy; Esri &mdash; Source: Esri, Maxar, Earthstar Geographics, and the GIS User Community',
            maxNativeZoom: 19,
            maxZoom: 18,
            updateWhenIdle: true,
            keepBuffer: 6
        });

        // Activation de la couche sombre par défaut
        this.darkBaseLayer.addTo(this.map);

        // 4. Masque territorial inversé de la France (Accéléré par Canvas GPU)
        if (window.FRANCE_MASK_GEOJSON) {
            this.maskLayer = L.geoJSON(window.FRANCE_MASK_GEOJSON, {
                pane: 'maskPane',
                renderer: this.maskRenderer,
                style: () => this.getMaskStyle(),
                interactive: false
            }).addTo(this.map);
        }

        // 5. Voies ferrées (OpenRailwayMap - rendu sobre et lisible : LGV/TGV, Intercités, TER, périurbaines)
        this.railLayer = L.tileLayer('https://{s}.tiles.openrailwaymap.org/standard/{z}/{x}/{y}.png', {
            attribution: 'Voies ferrées &copy; <a href="https://www.openrailwaymap.org">OpenRailwayMap</a> (<a href="https://www.openstreetmap.org/copyright">OSM</a>)',
            bounds: this.FRANCE_BOUNDS, // Ne charge aucune voie ferrée hors de France
            maxNativeZoom: 16,
            maxZoom: 18,
            opacity: 0.68,
            pane: 'railPane',
            className: 'railway-tiles',
            updateWhenIdle: true,
            updateWhenZooming: false,
            keepBuffer: 2
        }).addTo(this.map);

        // Initialisation du renderer Canvas 2D haute performance (GPU avec padding élargi)
        this.canvasRenderer = L.canvas({ padding: 0.75 });

        // Groupes de couches métier
        this.routeLayer = L.layerGroup().addTo(this.map);
        this.stationsLayer = L.layerGroup().addTo(this.map);
        this.trainsLayer = L.layerGroup().addTo(this.map);

        this.bindEvents();
        this.bindLayerSwitcherEvents();
        this.createSearchControl();
        this.initLegendToggle();
        this.loadMajorStations();
        this.startMovementAnimation();
    },

    // Style dynamique du masque territorial
    getMaskStyle() {
        if (this.currentBase === 'satellite') {
            return {
                fillColor: '#070a0f',
                fillOpacity: 0.92, // Masque obscurcissant les pays voisins en vue satellite
                color: '#334155',
                weight: 1.5,
                opacity: 0.8
            };
        } else {
            return {
                fillColor: '#090d16', // Fond sombre 100% opaque masquant totalement les pays limitrophes
                fillOpacity: 1.0,
                color: '#334155',
                weight: 1.5,
                opacity: 0.8
            };
        }
    },

    // Bascule entre Fond Sombre (Sans route) et Vue Satellite
    setBaseLayer(mode) {
        if (mode === this.currentBase) return;
        this.currentBase = mode;

        if (mode === 'satellite') {
            if (this.map.hasLayer(this.darkBaseLayer)) {
                this.map.removeLayer(this.darkBaseLayer);
            }
            this.satelliteLayer.addTo(this.map);
        } else {
            if (this.map.hasLayer(this.satelliteLayer)) {
                this.map.removeLayer(this.satelliteLayer);
            }
            this.darkBaseLayer.addTo(this.map);
        }

        // Mettre à jour le masque pour correspondre à la vue
        if (this.maskLayer) {
            this.maskLayer.setStyle(this.getMaskStyle());
        }

        // Mettre à jour les boutons d'interface
        document.querySelectorAll('.switcher-btn[data-layer]').forEach(btn => {
            const active = btn.dataset.layer === mode;
            btn.classList.toggle('active', active);
            btn.setAttribute('aria-pressed', String(active));
        });
    },

    // Bascule entre Moteur Canvas 2D (Accéléré 60 FPS) et Marqueurs DOM standards
    setRenderEngine(engine) {
        if (engine === this.renderEngine) return;
        this.renderEngine = engine;

        // Vider les marqueurs actuels
        this.trainsLayer.clearLayers();
        this.visibleMarkers.clear();

        // Mettre à jour les boutons d'interface
        const btnCanvas = document.getElementById('btnEngineCanvas');
        const btnDOM = document.getElementById('btnEngineDOM');
        if (btnCanvas) {
            btnCanvas.classList.toggle('active', engine === 'canvas');
            btnCanvas.setAttribute('aria-pressed', String(engine === 'canvas'));
        }
        if (btnDOM) {
            btnDOM.classList.toggle('active', engine === 'dom');
            btnDOM.setAttribute('aria-pressed', String(engine === 'dom'));
        }

        // Réafficher immédiatement avec le nouveau moteur
        this.cullAndRenderVisibleTrains();
    },

    bindLayerSwitcherEvents() {
        const btnDark = document.getElementById('btnLayerDark');
        const btnSat = document.getElementById('btnLayerSatellite');
        const btnCanvas = document.getElementById('btnEngineCanvas');
        const btnDOM = document.getElementById('btnEngineDOM');

        if (btnDark) btnDark.addEventListener('click', () => this.setBaseLayer('dark'));
        if (btnSat) btnSat.addEventListener('click', () => this.setBaseLayer('satellite'));
        if (btnCanvas) btnCanvas.addEventListener('click', () => this.setRenderEngine('canvas'));
        if (btnDOM) btnDOM.addEventListener('click', () => this.setRenderEngine('dom'));
    },

    bindEvents() {
        const btnClose = document.getElementById('btnCloseDrawer');
        if (btnClose) {
            btnClose.addEventListener('click', () => this.closeDrawer());
        }

        // Détection du déplacement : seul le glisser manuel (dragstart) coupe le suivi caméra automatique
        this.map.on('movestart', () => {
            this.isMoving = true;
        });

        this.map.on('dragstart', () => {
            this.isMoving = true;
            if (this.followingTrain) {
                this.setFollowState(false);
            }
        });

        // Optimisation majeure : Viewport Culling synchronisé au taux de rafraîchissement d'écran (rAF)
        this.map.on('moveend zoomend dragend', () => {
            this.isMoving = false;
            if (this.cullDebounce) cancelAnimationFrame(this.cullDebounce);
            this.cullDebounce = requestAnimationFrame(() => {
                this.cullAndRenderVisibleTrains();
            });
        });
    },

    // Charge les gares françaises majeures (avec filtrage territorial strict et rendu Canvas GPU)
    async loadMajorStations() {
        try {
            let stations = null;
            if (window.LiveSNCF && LiveSNCF.ensureStationsLoaded) {
                stations = await LiveSNCF.ensureStationsLoaded();
            }

            if (!stations || stations.length === 0) {
                if (!window.App || (!window.App.isStaticHost && window.App.backendAvailable)) {
                    try {
                        const resp = await fetch('/api/stations?limit=500');
                        if (resp.ok) {
                            const data = await resp.json();
                            stations = data.stations;
                        }
                    } catch (e) {
                        // Repli
                    }
                }
            }

            if (!stations || stations.length === 0) {
                const resp = await fetch('data/stations.json');
                if (resp.ok) {
                    const data = await resp.json();
                    stations = data.stations;
                }
            }

            if (!stations || stations.length === 0) return;

            if (window.App && (!window.App.allStationsCache || window.App.allStationsCache.length < stations.length)) {
                window.App.allStationsCache = stations;
            }

            // Limiter l'affichage des marqueurs sur carte aux gares majeures (A/B, max 150) pour préserver la fluidité
            const validStations = stations.filter(s =>
                !s.foreign &&
                s.lat && s.lon &&
                this.FRANCE_BOUNDS.contains([s.lat, s.lon]) &&
                s.name && s.name.length >= 3
            );
            const majorStations = validStations.filter(s => s.segment === 'A' || s.segment === 'B');
            const displayStations = (majorStations.length > 0 ? majorStations : validStations).slice(0, 150);

            displayStations.forEach(s => {
                const isMajor = s.segment === 'A';
                const radius = isMajor ? 4.5 : 2.5;
                const color = isMajor ? '#cbd5e1' : '#64748b';

                const marker = L.circleMarker([s.lat, s.lon], {
                    renderer: this.canvasRenderer,
                    radius: radius,
                    fillColor: color,
                    color: '#0f172a',
                    weight: 1.5,
                    opacity: 1,
                    fillOpacity: 0.85
                });

                const popupEl = document.createElement('div');
                const titleEl = document.createElement('div');
                titleEl.className = 'popup-station-title';
                titleEl.textContent = s.name || '';
                const metaEl = document.createElement('div');
                metaEl.className = 'popup-station-meta';
                metaEl.textContent = `Gare SNCF \u2022 UIC: ${s.uic || ''}`;
                const btnEl = document.createElement('button');
                btnEl.className = 'popup-btn-link';
                btnEl.type = 'button';
                btnEl.textContent = 'Voir les d\u00e9parts & arriv\u00e9es \u2192';
                btnEl.addEventListener('click', () => {
                    window.App.selectStation(s.query_uic || s.uic, s.name, s.lat, s.lon);
                });
                popupEl.append(titleEl, metaEl, btnEl);
                marker.bindPopup(popupEl);
                this.stationsLayer.addLayer(marker);
            });
        } catch (err) {
            console.error('Erreur chargement des gares:', err);
        }
    },

    // Met à jour la liste des trains reçue du flux temps réel
    updateTrains(trains) {
        if (!trains) return;

        const baseTimeMs = Date.now();

        this.allTrains = trains
            .filter(t => t && t.current_lat != null && t.current_lon != null && t.origin_lat && t.dest_lat)
            .map(t => {
                const railPath = [[t.origin_lat, t.origin_lon]];
                if (t.waypoints && Array.isArray(t.waypoints) && t.waypoints.length > 0) {
                    railPath.push(...t.waypoints);
                }
                railPath.push([t.dest_lat, t.dest_lon]);

                // Précalcul haute performance des segments et de l'azimut (exécuté 1 seule fois à la réception)
                const segments = [];
                let trackDistKm = 0;
                for (let i = 0; i < railPath.length - 1; i++) {
                    const p1 = railPath[i];
                    const p2 = railPath[i + 1];
                    const lat1 = p1[0], lon1 = p1[1];
                    const lat2 = p2[0], lon2 = p2[1];
                    const dLat = (lat2 - lat1) * 111.32;
                    const dLon = (lon2 - lon1) * 111.32 * Math.cos(lat1 * Math.PI / 180);
                    const lenKm = Math.hypot(dLat, dLon);
                    trackDistKm += lenKm;

                    const radLat1 = lat1 * Math.PI / 180;
                    const radLat2 = lat2 * Math.PI / 180;
                    const radDLon = (lon2 - lon1) * Math.PI / 180;
                    const y = Math.sin(radDLon) * Math.cos(radLat2);
                    const x = Math.cos(radLat1) * Math.sin(radLat2) - Math.sin(radLat1) * Math.cos(radLat2) * Math.cos(radDLon);
                    const bearing = Math.round(((Math.atan2(y, x) * 180 / Math.PI + 360) % 360) * 10) / 10;

                    segments.push({
                        lat1, lon1, lat2, lon2,
                        lenKm,
                        cumDistKm: trackDistKm,
                        bearing
                    });
                }
                if (trackDistKm < 5) trackDistKm = 30;

                const startProgress = typeof t.progress === 'number' ? t.progress : 0.5;

                return {
                    ...t,
                    _railPath: railPath,
                    _railSegments: segments,
                    _trackDistKm: trackDistKm,
                    _progress: startProgress,
                    _baseLat: t.current_lat,
                    _baseLon: t.current_lon,
                    _driftSec: 0,
                    _baseProgress: startProgress,
                    _baseTime: baseTimeMs
                };
            });

        // Si un train est actuellement sélectionné, resynchroniser ses données fraîches
        if (this.selectedTrain) {
            const updated = this.allTrains.find(t => t.train_number === this.selectedTrain.train_number);
            if (updated) {
                this.selectedTrain = updated;
                this.updateDrawerDynamicData(updated);
                this.drawTrainPath(updated);
            }
        }

        // Mettre à jour les liens cliquables du panneau de gare si actif
        if (window.Boards && Boards.timetableData && window.App && window.App.currentView === 'board') {
            Boards.renderTable();
        }

        // Mettre à jour l'affichage sur la zone visible actuelle
        this.cullAndRenderVisibleTrains();
    },

    // Optimisation Viewport Culling : n'instancie des marqueurs DOM que pour les trains visibles à l'écran
    cullAndRenderVisibleTrains() {
        if (!this.map || !this.allTrains) return;

        const currentZoom = this.map.getZoom();
        const padFactor = currentZoom >= 14 ? 1.0 : (currentZoom >= 10 ? 0.5 : 0.2);
        const visibleBounds = this.map.getBounds().pad(padFactor);
        const franceClip = this.FRANCE_BOUNDS.pad(0.02);
        const toKeep = new Set();
        const MAX_DOM_MARKERS = 250;

        let candidates = [];
        this.allTrains.forEach(t => {
            const isSelected = this.selectedTrain && this.selectedTrain.train_number === t.train_number;

            if (t._driftSec > 0 && !this.visibleMarkers.has(t.train_number)) {
                this.updateTrainCoords(t);
            }

            if (!isSelected) {
                if (this.activeFilter !== 'ALL' && !t.product.includes(this.activeFilter)) {
                    return;
                }
                if (!franceClip.contains([t.current_lat, t.current_lon])) return;
                if (!visibleBounds.contains([t.current_lat, t.current_lon])) return;
            }
            candidates.push(t);
        });

        // En mode DOM, plafonner à MAX_DOM_MARKERS (en priorisant sélectionné, grandes lignes et retards) pour rester fluide
        if (this.renderEngine === 'dom' && candidates.length > MAX_DOM_MARKERS) {
            const score = (t) => {
                if (this.selectedTrain && this.selectedTrain.train_number === t.train_number) return 100;
                let s = 0;
                if (t.product === 'TGV' || t.product === 'OUIGO' || t.product === 'INTERCITES') s += 4;
                else if (t.product === 'TER') s += 2;
                if (t.is_cancelled || t.delay_minutes > 3) s += 3;
                return s;
            };
            candidates.sort((a, b) => score(b) - score(a));
            candidates = candidates.slice(0, MAX_DOM_MARKERS);
        }

        candidates.forEach(t => {
            const isSelected = this.selectedTrain && this.selectedTrain.train_number === t.train_number;
            toKeep.add(t.train_number);

            let marker = this.visibleMarkers.get(t.train_number);
            if (!marker) {
                let statusColor = '#10b981';
                if (t.is_cancelled || t.delay_minutes > 15) statusColor = '#ef4444';
                else if (t.delay_minutes > 3) statusColor = '#f59e0b';

                if (this.renderEngine === 'canvas') {
                    // Moteur matériel Canvas 2D (Dessin GPU direct sans impact sur le DOM)
                    marker = L.circleMarker([t.current_lat, t.current_lon], {
                        renderer: this.canvasRenderer,
                        radius: isSelected ? 8 : 5.5,
                        fillColor: statusColor,
                        color: isSelected ? '#38bdf8' : '#ffffff',
                        weight: isSelected ? 3 : 1.5,
                        opacity: 1,
                        fillOpacity: 0.95
                    });
                } else {
                    // Moteur standard DOM HTML/SVG avec flèche directionnelle
                    const safeNum = this.escapeHtml(t.train_number);
                    const safeBearing = Number(t.bearing) || 0;
                    const iconHtml = `
                        <div class="train-pin-wrapper" id="pin-${safeNum}" style="transform: rotate(${safeBearing}deg);" title="Train ${safeNum}">
                            <div class="train-pin" style="background-color: ${statusColor};">
                                <svg viewBox="0 0 24 24" width="9" height="9" fill="#ffffff" aria-hidden="true">
                                    <polygon points="12,3 20,20 12,16 4,20"/>
                                </svg>
                            </div>
                        </div>
                    `;

                    const trainIcon = L.divIcon({
                        className: 'custom-train-icon',
                        html: iconHtml,
                        iconSize: [18, 18],
                        iconAnchor: [9, 9]
                    });

                    marker = L.marker([t.current_lat, t.current_lon], { icon: trainIcon });
                }

                marker.trainData = t;
                marker.on('click', () => this.selectTrain(marker.trainData));
                this.trainsLayer.addLayer(marker);
                this.visibleMarkers.set(t.train_number, marker);
            } else {
                // Marqueur déjà existant : mise à jour position et style
                marker.setLatLng([t.current_lat, t.current_lon]);
                marker.trainData = t;

                if (this.renderEngine === 'canvas') {
                    let statusColor = '#10b981';
                    if (t.is_cancelled || t.delay_minutes > 15) statusColor = '#ef4444';
                    else if (t.delay_minutes > 3) statusColor = '#f59e0b';

                    marker.setStyle({
                        radius: isSelected ? 8 : 5.5,
                        fillColor: statusColor,
                        color: isSelected ? '#38bdf8' : '#ffffff',
                        weight: isSelected ? 3 : 1.5
                    });
                } else {
                    const pin = document.getElementById(`pin-${t.train_number}`);
                    if (pin) {
                        pin.style.transform = `rotate(${t.bearing}deg)`;
                    }
                }
            }
        });

        // Supprimer du DOM les marqueurs sortis du champ de vision (sauf le train sélectionné)
        for (const [num, marker] of this.visibleMarkers.entries()) {
            if (this.selectedTrain && num === this.selectedTrain.train_number) {
                continue;
            }
            if (!toKeep.has(num)) {
                this.trainsLayer.removeLayer(marker);
                this.visibleMarkers.delete(num);
            }
        }
    },

    // 5. Interpolation mathématique ultra-rapide sans allocation mémoire (Sub-nanoseconde)
    interpolateAlongTrack(t, progress) {
        const segments = t._railSegments;
        if (!segments || segments.length === 0) {
            return { lat: t.current_lat, lon: t.current_lon, bearing: t.bearing || 0 };
        }

        const totalDist = t._trackDistKm || 30;
        const targetDist = Math.max(0, Math.min(1, progress)) * totalDist;

        for (let i = 0; i < segments.length; i++) {
            const seg = segments[i];
            if (targetDist <= seg.cumDistKm || i === segments.length - 1) {
                const segStartDist = seg.cumDistKm - seg.lenKm;
                const ratio = seg.lenKm > 0.001 ? Math.max(0, Math.min(1, (targetDist - segStartDist) / seg.lenKm)) : 0;
                const lat = seg.lat1 + (seg.lat2 - seg.lat1) * ratio;
                const lon = seg.lon1 + (seg.lon2 - seg.lon1) * ratio;
                return { lat, lon, bearing: seg.bearing };
            }
        }

        const lastSeg = segments[segments.length - 1];
        return { lat: lastSeg.lat2, lon: lastSeg.lon2, bearing: lastSeg.bearing };
    },

    updateTrainCoords(t) {
        if (!t._railSegments || t._railSegments.length === 0) return;
        const pos = this.interpolateAlongTrack(t, t._progress || 0.5);
        if (pos) {
            t.current_lat = pos.lat;
            t.current_lon = pos.lon;
            t.bearing = pos.bearing;
        }
    },

    // Micro-animation fluide à 60 FPS optimisée pour le GPU (Seuls les trains visibles sont calculés)
    startMovementAnimation() {
        const animate = (timestamp) => {
            const MAX_DRIFT_SEC = this.MAX_DRIFT_LIVE_SEC;
            if (!this.lastAnimTime) this.lastAnimTime = timestamp;
            const deltaSec = (timestamp - this.lastAnimTime) / 1000.0;
            this.lastAnimTime = timestamp;

            // Micro-avancement le long des rails sans jamais quitter les voies
            if (deltaSec > 0 && deltaSec < 1.0 && this.allTrains.length > 0) {
                this.allTrains.forEach(t => {
                    if (t.is_cancelled || t.is_stationary || !t._railSegments || t._railSegments.length === 0) return;

                    const currentDrift = t._driftSec || 0;
                    if (currentDrift >= MAX_DRIFT_SEC) return;

                    const stepSec = Math.min(deltaSec, MAX_DRIFT_SEC - currentDrift);
                    if (stepSec <= 0) return;

                    // Progression kilométrique réelle le long du tracé ferré
                    const speedKmh = t.estimated_speed_kmh || 140;
                    const deltaProgress = (speedKmh / 3600.0) / t._trackDistKm * stepSec;
                    const nextProgress = Math.min(this.MAX_PROGRESS, (t._progress || 0.1) + deltaProgress);
                    t._progress = nextProgress;
                    t.progress = nextProgress;
                    t._driftSec = currentDrift + stepSec;

                    const isSelected = this.selectedTrain && this.selectedTrain.train_number === t.train_number;
                    const isVisible = this.visibleMarkers.has(t.train_number);

                    // Optimisation majeure : Ne calculer la géométrie et les marqueurs que pour les trains affichés
                    if (!isVisible && !isSelected) {
                        return;
                    }

                    // Calcul instantané de la position exacte sur le rail (zéro trigonométrie à 60 FPS)
                    const nextPos = this.interpolateAlongTrack(t, nextProgress);
                    if (!nextPos) return;

                    t.current_lat = nextPos.lat;
                    t.current_lon = nextPos.lon;
                    t.bearing = nextPos.bearing;

                    // Si ce train est actuellement suivi, recentrer la caméra au fur et à mesure
                    if (this.followingTrain && isSelected) {
                        this.selectedTrain.current_lat = nextPos.lat;
                        this.selectedTrain.current_lon = nextPos.lon;
                        this.map.panTo([nextPos.lat, nextPos.lon], { animate: false });
                    }

                    // Mettre à jour le marqueur visuel
                    const marker = this.visibleMarkers.get(t.train_number);
                    if (marker) {
                        marker.setLatLng([nextPos.lat, nextPos.lon]);
                        if (this.renderEngine === 'dom') {
                            const pin = document.getElementById(`pin-${t.train_number}`);
                            if (pin) pin.style.transform = `rotate(${t.bearing}deg)`;
                        }
                    }
                });
            }

            this.animFrameId = requestAnimationFrame(animate);
        };

        this.animFrameId = requestAnimationFrame(animate);
    },

    selectTrain(t) {
        this.selectedTrain = t;
        this.setFollowState(true);
        this.renderDrawer(t);
        this.drawTrainPath(t);

        // Assurer que le marqueur du train sélectionné est rendu
        this.cullAndRenderVisibleTrains();

        const targetZoom = Math.max(this.map.getZoom(), 12);
        this.map.flyTo([t.current_lat, t.current_lon], targetZoom, { animate: true, duration: 0.7 });
    },

    setFollowState(active) {
        this.followingTrain = !!active;
        const btn = document.getElementById('btnToggleFollow');
        if (btn) {
            btn.classList.toggle('active', this.followingTrain);
            btn.innerHTML = this.followingTrain
                ? `<span class="follow-dot active"></span><span>Suivi Caméra Actif</span>`
                : `<span class="follow-dot"></span><span>Suivre ce train</span>`;
        }
    },

    drawTrainPath(t) {
        this.routeLayer.clearLayers();

        if (t.origin_lat && t.dest_lat) {
            // Tracé fidèle le long de tous les waypoints de la voie ferrée
            const trackPoints = [[t.origin_lat, t.origin_lon]];
            if (t.waypoints && Array.isArray(t.waypoints) && t.waypoints.length > 0) {
                trackPoints.push(...t.waypoints);
            }
            trackPoints.push([t.dest_lat, t.dest_lon]);

            const pathLine = L.polyline(trackPoints, {
                renderer: this.canvasRenderer,
                interactive: false,
                color: '#38bdf8',
                weight: 3.5,
                opacity: 0.9,
                dashArray: '8, 6'
            });

            this.routeLayer.addLayer(pathLine);

            const origMarker = L.circleMarker([t.origin_lat, t.origin_lon], {
                renderer: this.canvasRenderer,
                radius: 5.5,
                fillColor: '#10b981',
                color: '#ffffff',
                weight: 1.5,
                fillOpacity: 1
            }).bindTooltip(`Départ : ${this.escapeHtml(t.origin_name)}`);

            const destMarker = L.circleMarker([t.dest_lat, t.dest_lon], {
                renderer: this.canvasRenderer,
                radius: 5.5,
                fillColor: '#ef4444',
                color: '#ffffff',
                weight: 1.5,
                fillOpacity: 1
            }).bindTooltip(`Terminus : ${this.escapeHtml(t.dest_name)}`);

            this.routeLayer.addLayer(origMarker);
            this.routeLayer.addLayer(destMarker);
        }
    },

    renderDrawer(t) {
        const drawer = document.getElementById('trainDetailsDrawer');
        const body = document.getElementById('drawerBody');
        const title = document.getElementById('drawerTrainTitle');
        if (!drawer || !body) return;

        title.textContent = `Train ${t.product} ${t.train_number}`;

        let statusClass = 'highlight-green';
        if (t.is_cancelled) statusClass = 'highlight-red';
        else if (t.delay_minutes > 3) statusClass = 'highlight-orange';

        const percent = Math.round((t.progress || 0) * 100);
        const safeProductClass = String(t.product || '').toLowerCase().replace(/[^a-z0-9_-]/g, '');
        const safeProductLabel = this.escapeHtml(t.product_label);
        const safeStatusText = this.escapeHtml(t.status_text);
        const safeSpeed = Number(t.estimated_speed_kmh) || 0;
        const safeBearing = Number(t.bearing) || 0;
        const depTime = t.departure_time ? `<span class="route-stop-time">${this.escapeHtml(t.departure_time)}</span>` : '';
        const arrTime = t.arrival_time ? `<span class="route-stop-time">${this.escapeHtml(t.arrival_time)}</span>` : '';

        let nextStopHtml = '';
        if (t.next_stop_name) {
            const trackBadge = t.next_stop_track
                ? `<span class="drawer-track-pill">Voie ${this.escapeHtml(t.next_stop_track)}</span>`
                : '';
            const timeBadge = t.next_stop_time ? `à ${this.escapeHtml(t.next_stop_time)}` : '';
            nextStopHtml = `
                <div class="drawer-next-stop">
                    <div class="drawer-next-label">PROCHAIN ARRÊT</div>
                    <div class="drawer-next-row">
                        <span class="drawer-next-name">${this.escapeHtml(t.next_stop_name)} ${timeBadge}</span>
                        ${trackBadge}
                    </div>
                </div>
            `;
        }

        let stopsHtml = '';
        if (Array.isArray(t.stops) && t.stops.length > 0) {
            const rows = t.stops.map(s => {
                const cls = s.cancelled ? 'is-cancelled' : (s.passed ? 'is-passed' : 'is-upcoming');
                const trackTxt = s.track ? `<span class="stop-track-chip">${this.escapeHtml(s.track)}</span>` : '<span class="stop-track-empty">--</span>';
                const timeTxt = s.delay_minutes > 0 && !s.cancelled
                    ? `${this.escapeHtml(s.estimated_time)} <small>(+${s.delay_minutes}m)</small>`
                    : this.escapeHtml(s.scheduled_time);
                return `
                    <li class="drawer-stop-item ${cls}">
                        <span class="stop-time">${timeTxt}</span>
                        <span class="stop-name">${this.escapeHtml(s.name)}</span>
                        ${trackTxt}
                    </li>
                `;
            }).join('');
            stopsHtml = `
                <div class="drawer-stops-section">
                    <div class="drawer-stops-title">Desserte temps réel (${t.stops.length} arrêts)</div>
                    <ul class="drawer-stops-list">${rows}</ul>
                </div>
            `;
        }

        body.innerHTML = `
            <div class="train-card-hero">
                <span class="train-badge-type ${safeProductClass}">${safeProductLabel}</span>
                <span class="drawer-status ${statusClass}">${safeStatusText}</span>
            </div>

            <!-- Bouton interactif de suivi caméra -->
            <button id="btnToggleFollow" class="btn-toggle-follow ${this.followingTrain ? 'active' : ''}">
                <span class="follow-dot ${this.followingTrain ? 'active' : ''}"></span>
                <span>${this.followingTrain ? 'Suivi Caméra Actif' : 'Suivre ce train'}</span>
            </button>

            <div class="train-route-display">
                <div class="route-stop">
                    <span class="route-stop-dot"></span>
                    <div class="route-stop-info">
                        <div class="route-stop-label">ORIGINE ${depTime}</div>
                        <div class="route-stop-name">${this.escapeHtml(t.origin_name || 'Gare Inconnue')}</div>
                    </div>
                </div>

                <div class="progress-track">
                    <div class="progress-fill" id="drawerProgressFill" style="width: ${percent}%;"></div>
                </div>
                <div class="progress-label">
                    <span>Progression sur les rails</span>
                    <span id="drawerProgressVal">${percent}%</span>
                </div>

                <div class="route-stop route-stop--dest">
                    <span class="route-stop-dot route-stop-dot--dest"></span>
                    <div class="route-stop-info">
                        <div class="route-stop-label">DESTINATION ${arrTime}</div>
                        <div class="route-stop-name">${this.escapeHtml(t.dest_name || 'Gare Inconnue')}</div>
                    </div>
                </div>
            </div>

            ${nextStopHtml}

            <div class="drawer-metrics-grid">
                <div class="drawer-metric-card">
                    <div class="drawer-metric-label">VITESSE ESTIMÉE</div>
                    <div id="drawerSpeedVal" class="drawer-metric-val">~${safeSpeed} km/h</div>
                </div>
                <div class="drawer-metric-card">
                    <div class="drawer-metric-label">ORIENTATION</div>
                    <div id="drawerBearingVal" class="drawer-metric-val">${safeBearing}&deg;</div>
                </div>
            </div>

            ${stopsHtml}

            <div class="drawer-note">
                Horaires, voies et positions synchronisés en heure de France (Paris) via l'Open Data SNCF.
            </div>
        `;

        const btnFollow = document.getElementById('btnToggleFollow');
        if (btnFollow) {
            btnFollow.addEventListener('click', () => {
                this.setFollowState(!this.followingTrain);
                if (this.followingTrain && this.selectedTrain) {
                    this.map.panTo([this.selectedTrain.current_lat, this.selectedTrain.current_lon], { animate: true });
                }
            });
        }

        drawer.style.display = 'flex';
    },

    updateDrawerDynamicData(t) {
        const fill = document.getElementById('drawerProgressFill');
        const val = document.getElementById('drawerProgressVal');
        const speed = document.getElementById('drawerSpeedVal');
        const bearing = document.getElementById('drawerBearingVal');
        if (!fill || !val) return;
        const percent = Math.round((t.progress || 0) * 100);
        fill.style.width = `${percent}%`;
        val.textContent = `${percent}%`;
        if (speed) speed.textContent = `~${Number(t.estimated_speed_kmh) || 0} km/h`;
        if (bearing) bearing.textContent = `${Number(t.bearing) || 0}\u00b0`;
    },

    closeDrawer() {
        const drawer = document.getElementById('trainDetailsDrawer');
        if (drawer) drawer.style.display = 'none';
        this.setFollowState(false);
        this.selectedTrain = null;
        this.routeLayer.clearLayers();
    },

    setFilter(productType) {
        this.activeFilter = productType;
        this.cullAndRenderVisibleTrains();
    },

    findTrainByNumber(num) {
        const wanted = String(num == null ? '' : num).trim().replace(/\s+/g, '').toUpperCase();
        if (!wanted || !this.allTrains) return null;

        // 1. Correspondance exacte (insensible à la casse)
        let t = this.allTrains.find(x => String(x.train_number || '').toUpperCase() === wanted);
        if (t) return t;

        // 2. Correspondance avec un segment d'un train couplé (ex: 126676 dans 126676-126677)
        t = this.allTrains.find(x =>
            String(x.train_number || '').toUpperCase().split('-').some(part => part === wanted)
        );
        if (t) return t;

        // 3. Correspondance partielle unique
        const partial = this.allTrains.filter(x => String(x.train_number || '').toUpperCase().includes(wanted));
        return partial.length === 1 ? partial[0] : null;
    },

    hasTrain(num) {
        return !!this.findTrainByNumber(num);
    },

    // Recherche et focus d'un train par numéro (API publique). Retourne true si trouvé.
    focusTrainByNumber(num) {
        if (!this.map) return false;
        const t = this.findTrainByNumber(num);
        if (!t) return false;
        if (window.App && window.App.currentView !== 'map') {
            window.App.switchView('map');
        }
        // Recalculer la position à jour avant de centrer
        this.updateTrainCoords(t);
        this.selectTrain(t);
        return true;
    },

    // Petit champ flottant de recherche de train par numéro (créé en JS dans la pile haut-gauche)
    createSearchControl() {
        const container = document.getElementById('mapTopLeftControls') || document.getElementById('map');
        if (!container || document.getElementById('trainSearchBox')) return;

        const box = document.createElement('form');
        box.id = 'trainSearchBox';
        box.className = 'train-search-box';
        box.setAttribute('role', 'search');
        box.innerHTML = `
            <input id="trainSearchInput" class="train-search-input" type="search" inputmode="text"
                   placeholder="N° train (ex: 9830)" autocomplete="off" aria-label="Rechercher un train par matricule">
            <button type="submit" class="train-search-btn" aria-label="Rechercher le train">
                <svg aria-hidden="true" width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4"><circle cx="11" cy="11" r="8"></circle><line x1="21" y1="21" x2="16.65" y2="16.65"></line></svg>
            </button>
            <span id="trainSearchMsg" class="train-search-msg" role="status" aria-live="polite"></span>
        `;
        container.appendChild(box);
        L.DomEvent.disableClickPropagation(box);
        L.DomEvent.disableScrollPropagation(box);

        const input = box.querySelector('#trainSearchInput');
        const msg = box.querySelector('#trainSearchMsg');
        box.addEventListener('submit', (e) => {
            e.preventDefault();
            const ok = this.focusTrainByNumber(input.value);
            msg.textContent = ok ? '' : (input.value.trim() ? 'Hors circulation actuellement' : '');
            if (!ok && msg.textContent) setTimeout(() => { msg.textContent = ''; }, 3000);
        });
    },

    // Légende des rails repliable (+ légende compacte repliée par défaut sur mobile <= 768px)
    initLegendToggle() {
        const legend = document.querySelector('.map-legend');
        if (!legend || legend.dataset.collapsible) return;
        legend.dataset.collapsible = '1';
        const headers = legend.querySelectorAll('.legend-header');
        const mainHeader = headers[0];
        const railHeader = headers.length > 1 ? headers[headers.length - 1] : headers[0];

        if (mainHeader) {
            const isMobile = window.innerWidth <= 768;
            if (isMobile) {
                legend.classList.add('legend-mobile-collapsed');
            }
            mainHeader.classList.add('legend-main-toggle');
            mainHeader.setAttribute('role', 'button');
            mainHeader.setAttribute('tabindex', '0');
            mainHeader.setAttribute('aria-expanded', String(!isMobile));
            const toggleAll = () => {
                const collapsed = legend.classList.toggle('legend-mobile-collapsed');
                mainHeader.setAttribute('aria-expanded', String(!collapsed));
            };
            mainHeader.addEventListener('click', toggleAll);
            mainHeader.addEventListener('keydown', (e) => {
                if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggleAll(); }
            });
        }

        if (!railHeader || railHeader === mainHeader) return;
        const startCollapsed = window.innerWidth <= 768;
        if (startCollapsed) legend.classList.add('rails-collapsed');
        railHeader.setAttribute('role', 'button');
        railHeader.setAttribute('tabindex', '0');
        railHeader.setAttribute('aria-expanded', String(!startCollapsed));
        railHeader.classList.add('legend-toggle');
        const toggle = () => {
            const collapsed = legend.classList.toggle('rails-collapsed');
            railHeader.setAttribute('aria-expanded', String(!collapsed));
        };
        railHeader.addEventListener('click', toggle);
        railHeader.addEventListener('keydown', (e) => {
            if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); toggle(); }
        });
    },

    flyToCoords(lat, lon, zoom = 12) {
        if (this.map) {
            this.map.flyTo([lat, lon], zoom, { animate: true, duration: 1.0 });
        }
    },

    escapeHtml(text) {
        if (text === null || text === undefined) return '';
        const div = document.createElement('div');
        div.textContent = String(text);
        return div.innerHTML
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }
};

window.TrainMap = TrainMap;
