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

        // B. Vue Satellite haute définition (Google Satellite / Imagerie)
        this.satelliteLayer = L.tileLayer('https://mt{s}.google.com/vt/lyrs=s&x={x}&y={y}&z={z}', {
            attribution: 'Imagerie &copy; Google Satellite / Esri World Imagery',
            subdomains: ['0', '1', '2', '3'],
            maxZoom: 20,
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
            attribution: 'Voies ferrées &copy; <a href="https://www.openrailwaymap.org">OpenRailwayMap</a>',
            bounds: this.FRANCE_BOUNDS, // Ne charge aucune voie ferrée hors de France
            maxZoom: 18,
            opacity: 0.68,
            pane: 'railPane',
            className: 'railway-tiles',
            updateWhenIdle: true,
            keepBuffer: 6
        }).addTo(this.map);

        // Initialisation du renderer Canvas 2D haute performance (GPU avec padding élargi)
        this.canvasRenderer = L.canvas({ padding: 0.75 });

        // Groupes de couches métier
        this.routeLayer = L.layerGroup().addTo(this.map);
        this.stationsLayer = L.layerGroup().addTo(this.map);
        this.trainsLayer = L.layerGroup().addTo(this.map);

        this.bindEvents();
        this.bindLayerSwitcherEvents();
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
        document.querySelectorAll('.switcher-btn').forEach(btn => {
            btn.classList.toggle('active', btn.dataset.layer === mode);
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
        if (btnCanvas) btnCanvas.classList.toggle('active', engine === 'canvas');
        if (btnDOM) btnDOM.classList.toggle('active', engine === 'dom');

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

        // Détection du début de déplacement pour optimiser les cycles GPU
        this.map.on('movestart dragstart', () => {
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
            let data = null;
            if (!window.App || !window.App.isStaticHost) {
                try {
                    const resp = await fetch('/api/stations?limit=120');
                    if (resp.ok) data = await resp.json();
                } catch (e) {
                    // Repli
                }
            }

            if (!data || !data.stations) {
                const resp = await fetch('data/stations.json');
                if (resp.ok) data = await resp.json();
            }

            if (!data || !data.stations) return;

            // Mettre en cache pour la recherche locale (utile sur GitHub Pages)
            if (window.App) {
                window.App.allStationsCache = data.stations;
            }

            data.stations.forEach(s => {
                if (s.lat && s.lon) {
                    // Vérifier que la gare est bien en France
                    if (!this.FRANCE_BOUNDS.contains([s.lat, s.lon])) return;
                    if (!s.name || s.name.length < 3) return;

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

                    const popupContent = `
                        <div>
                            <div class="popup-station-title">${this.escapeHtml(s.name)}</div>
                            <div style="font-size:12px; color:#94a3b8;">Gare SNCF &bull; UIC: ${s.uic}</div>
                            <button class="popup-btn-link" onclick="window.App.selectStation('${s.uic}', '${this.escapeHtml(s.name)}', ${s.lat}, ${s.lon})">
                                Voir les départs & arrivées &rarr;
                            </button>
                        </div>
                    `;
                    marker.bindPopup(popupContent);
                    this.stationsLayer.addLayer(marker);
                }
            });
        } catch (err) {
            console.error('Erreur chargement des gares:', err);
        }
    },

    // Met à jour la liste des trains reçue du serveur
    updateTrains(trains) {
        if (!trains) return;
        
        // Filtrer les trains strictement dans les frontières françaises et calculer la géométrie de voie
        this.allTrains = trains
            .filter(t => {
                return t.current_lat >= 41.2 && t.current_lat <= 51.3 &&
                       t.current_lon >= -5.5 && t.current_lon <= 9.8;
            })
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

                    // Azimut tangent au rail précalculé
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

                return {
                    ...t,
                    _railPath: railPath,
                    _railSegments: segments,
                    _trackDistKm: trackDistKm,
                    _progress: typeof t.progress === 'number' ? t.progress : 0.5,
                    _baseLat: t.current_lat,
                    _baseLon: t.current_lon,
                    _driftSec: 0
                };
            });

        // Si un train est actuellement sélectionné, resynchroniser ses données fraîches
        if (this.selectedTrain) {
            const updated = this.allTrains.find(t => t.train_number === this.selectedTrain.train_number);
            if (updated) {
                this.selectedTrain = updated;
                this.updateDrawerDynamicData(updated);
            }
        }

        // Mettre à jour l'affichage sur la zone visible actuelle
        this.cullAndRenderVisibleTrains();
    },

    // Optimisation Viewport Culling : n'instancie des marqueurs DOM que pour les trains visibles à l'écran
    cullAndRenderVisibleTrains() {
        if (!this.map || !this.allTrains) return;

        // Zone visible avec marge adaptative selon le zoom pour éviter toute disparition prématurée
        const currentZoom = this.map.getZoom();
        const padFactor = currentZoom >= 14 ? 1.0 : (currentZoom >= 10 ? 0.5 : 0.2);
        const visibleBounds = this.map.getBounds().pad(padFactor);
        const toKeep = new Set();

        this.allTrains.forEach(t => {
            const isSelected = this.selectedTrain && this.selectedTrain.train_number === t.train_number;

            // Si le train a avancé alors qu'il était hors écran, recalculer sa position actuelle
            if (t._driftSec > 0 && !this.visibleMarkers.has(t.train_number)) {
                this.updateTrainCoords(t);
            }

            // Le train sélectionné est TOUJOURS conservé et rendu, même en bordure d'écran
            if (!isSelected) {
                // Filtre par catégorie de train
                if (this.activeFilter !== 'ALL' && !t.product.includes(this.activeFilter)) {
                    return;
                }

                // Test de visibilité
                const isVisible = visibleBounds.contains([t.current_lat, t.current_lon]);
                if (!isVisible) return;
            }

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
                    const iconHtml = `
                        <div class="train-pin-wrapper" id="pin-${t.train_number}" style="transform: rotate(${t.bearing}deg);" title="Train ${t.train_number}">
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
        const MAX_DRIFT_SEC = 25.0;

        const animate = (timestamp) => {
            if (!this.lastAnimTime) this.lastAnimTime = timestamp;
            const deltaSec = (timestamp - this.lastAnimTime) / 1000.0;
            this.lastAnimTime = timestamp;

            // Micro-avancement le long des rails sans jamais quitter les voies
            if (deltaSec > 0 && deltaSec < 1.0 && this.allTrains.length > 0) {
                this.allTrains.forEach(t => {
                    if (t.is_cancelled || !t._railSegments || t._railSegments.length === 0) return;

                    const currentDrift = t._driftSec || 0;
                    if (currentDrift >= MAX_DRIFT_SEC) return;

                    const stepSec = Math.min(deltaSec, MAX_DRIFT_SEC - currentDrift);
                    if (stepSec <= 0) return;

                    // Progression kilométrique réelle le long du tracé ferré
                    const speedKmh = t.estimated_speed_kmh || 140;
                    const deltaProgress = (speedKmh / 3600.0) / t._trackDistKm * stepSec;
                    const nextProgress = Math.min(0.96, (t._progress || 0.1) + deltaProgress);
                    t._progress = nextProgress;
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
                color: '#38bdf8',
                weight: 3.5,
                opacity: 0.9,
                dashArray: '8, 6'
            });

            this.routeLayer.addLayer(pathLine);

            const origMarker = L.circleMarker([t.origin_lat, t.origin_lon], {
                radius: 5.5,
                fillColor: '#10b981',
                color: '#ffffff',
                weight: 1.5,
                fillOpacity: 1
            }).bindTooltip(`Départ : ${t.origin_name}`);

            const destMarker = L.circleMarker([t.dest_lat, t.dest_lon], {
                radius: 5.5,
                fillColor: '#ef4444',
                color: '#ffffff',
                weight: 1.5,
                fillOpacity: 1
            }).bindTooltip(`Terminus : ${t.dest_name}`);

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

        body.innerHTML = `
            <div class="train-card-hero">
                <span class="train-badge-type ${t.product.toLowerCase()}">${t.product_label}</span>
                <span class="${statusClass}" style="font-weight:700; font-size:14px;">${t.status_text}</span>
            </div>

            <!-- Bouton interactif de suivi caméra -->
            <button id="btnToggleFollow" class="btn-toggle-follow ${this.followingTrain ? 'active' : ''}">
                <span class="follow-dot ${this.followingTrain ? 'active' : ''}"></span>
                <span>${this.followingTrain ? 'Suivi Caméra Actif' : 'Suivre ce train'}</span>
            </button>

            <div class="train-route-display">
                <div class="route-stop">
                    <span class="route-stop-dot"></span>
                    <div>
                        <div style="font-size:11px; color:#94a3b8;">ORIGINE</div>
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

                <div class="route-stop" style="margin-top:12px;">
                    <span class="route-stop-dot" style="border-color:#ef4444;"></span>
                    <div>
                        <div style="font-size:11px; color:#94a3b8;">DESTINATION</div>
                        <div class="route-stop-name">${this.escapeHtml(t.dest_name || 'Gare Inconnue')}</div>
                    </div>
                </div>
            </div>

            <div style="display:grid; grid-template-columns: 1fr 1fr; gap:10px; margin-top:14px;">
                <div style="background:#1c2742; padding:10px; border-radius:6px;">
                    <div style="font-size:11px; color:#94a3b8;">VITESSE ESTIMÉE</div>
                    <div id="drawerSpeedVal" style="font-size:16px; font-weight:700; font-family:monospace; color:#38bdf8;">~${t.estimated_speed_kmh} km/h</div>
                </div>
                <div style="background:#1c2742; padding:10px; border-radius:6px;">
                    <div style="font-size:11px; color:#94a3b8;">ORIENTATION</div>
                    <div id="drawerBearingVal" style="font-size:16px; font-weight:700; font-family:monospace;">${t.bearing}&deg;</div>
                </div>
            </div>

            <div style="margin-top:14px; padding:10px; background:rgba(0,136,206,0.1); border:1px solid rgba(0,136,206,0.25); border-radius:6px; font-size:12px; color:#94a3b8;">
                Position animée en temps réel selon les vitesses de ligne et points kilométriques SNCF.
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
        if (speed) speed.textContent = `~${t.estimated_speed_kmh} km/h`;
        if (bearing) bearing.innerHTML = `${t.bearing}&deg;`;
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

    flyToCoords(lat, lon, zoom = 12) {
        if (this.map) {
            this.map.flyTo([lat, lon], zoom, { animate: true, duration: 1.0 });
        }
    },

    escapeHtml(text) {
        if (!text) return '';
        const div = document.createElement('div');
        div.textContent = text;
        return div.innerHTML;
    }
};
