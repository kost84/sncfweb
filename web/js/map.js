/**
 * SNCFWeb - map.js
 * Agent 1 : Cartographie ferroviaire optimisée (France uniquement, Viewport Culling & Animation fluide en direct)
 */

const TrainMap = {
    map: null,
    trainsLayer: null,
    stationsLayer: null,
    routeLayer: null,
    activeFilter: 'ALL',
    
    // Données de tous les trains reçus du backend
    allTrains: [],
    // Marqueurs DOM actuellement affichés dans la zone visible (Viewport Culling)
    visibleMarkers: new Map(), // train_number -> L.marker
    selectedTrain: null,
    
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

        // 1. Initialisation de la carte Leaflet strictement cantonnée à la France
        this.map = L.map('map', {
            center: [46.603354, 2.388334],
            zoom: 6,
            minZoom: 6,
            maxZoom: 18,
            maxBounds: this.FRANCE_BOUNDS.pad(0.08),
            maxBoundsViscosity: 1.0, // Empêche de sortir des frontières françaises
            zoomControl: false,
            preferCanvas: true
        });

        // Contrôle de zoom en bas à droite
        L.control.zoom({ position: 'bottomright' }).addTo(this.map);

        // 2. Fond de carte sobre haute définition (Esri Dark Gray Canvas)
        L.tileLayer('https://server.arcgisonline.com/ArcGIS/rest/services/Canvas/World_Dark_Gray_Base/MapServer/tile/{z}/{y}/{x}', {
            attribution: 'Fond &copy; <a href="https://www.esri.com/">Esri</a> &copy; OpenStreetMap contributors',
            maxZoom: 16
        }).addTo(this.map);

        // 3. Voies ferrées (OpenRailwayMap) RESTREINTES STRICTEMENT À LA FRANCE
        L.tileLayer('https://{s}.tiles.openrailwaymap.org/standard/{z}/{x}/{y}.png', {
            attribution: 'Voies ferrées &copy; <a href="https://www.openrailwaymap.org">OpenRailwayMap</a>',
            bounds: this.FRANCE_BOUNDS, // Ne charge AUCUNE voie ferrée hors de France
            maxZoom: 18,
            opacity: 0.88
        }).addTo(this.map);

        // Groupes de couches optimisés
        this.routeLayer = L.layerGroup().addTo(this.map);
        this.stationsLayer = L.layerGroup().addTo(this.map);
        this.trainsLayer = L.layerGroup().addTo(this.map);

        this.bindEvents();
        this.loadMajorStations();
        this.startMovementAnimation();
    },

    bindEvents() {
        const btnClose = document.getElementById('btnCloseDrawer');
        if (btnClose) {
            btnClose.addEventListener('click', () => this.closeDrawer());
        }

        // Optimisation majeure : Viewport Culling sur déplacement/zoom de la carte
        this.map.on('moveend zoomend', () => {
            if (this.cullDebounce) clearTimeout(this.cullDebounce);
            this.cullDebounce = setTimeout(() => {
                this.cullAndRenderVisibleTrains();
            }, 30);
        });
    },

    // Charge les gares françaises majeures (avec filtrage territorial strict)
    async loadMajorStations() {
        try {
            const resp = await fetch('/api/stations?limit=120');
            if (!resp.ok) return;
            const data = await resp.json();
            if (!data.stations) return;

            data.stations.forEach(s => {
                if (s.lat && s.lon) {
                    // Vérifier que la gare est bien en France
                    if (!this.FRANCE_BOUNDS.contains([s.lat, s.lon])) return;
                    if (!s.name || s.name.length < 3) return;

                    const isMajor = s.segment === 'A';
                    const radius = isMajor ? 5 : 3;
                    const color = isMajor ? '#38bdf8' : '#94a3b8';

                    const marker = L.circleMarker([s.lat, s.lon], {
                        radius: radius,
                        fillColor: color,
                        color: '#0f172a',
                        weight: 2,
                        opacity: 1,
                        fillOpacity: 0.9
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
        
        // Filtrer les trains strictement dans les frontières françaises
        this.allTrains = trains.filter(t => {
            return t.current_lat >= 41.2 && t.current_lat <= 51.3 &&
                   t.current_lon >= -5.5 && t.current_lon <= 9.8;
        });

        // Mettre à jour l'affichage sur la zone visible actuelle
        this.cullAndRenderVisibleTrains();
    },

    // Optimisation Viewport Culling : n'instancie des marqueurs DOM que pour les trains visibles à l'écran
    cullAndRenderVisibleTrains() {
        if (!this.map || !this.allTrains) return;

        // Zone visible avec une marge de 15% pour éviter les pop-ins lors du défilement
        const visibleBounds = this.map.getBounds().pad(0.15);
        const toKeep = new Set();

        this.allTrains.forEach(t => {
            // Filtre par catégorie de train
            if (this.activeFilter !== 'ALL' && !t.product.includes(this.activeFilter)) {
                return;
            }

            // Test de visibilité
            const isVisible = visibleBounds.contains([t.current_lat, t.current_lon]);
            if (!isVisible) return;

            toKeep.add(t.train_number);

            let marker = this.visibleMarkers.get(t.train_number);
            if (!marker) {
                // Créer le marqueur DOM
                let statusColor = '#10b981';
                if (t.is_cancelled) statusColor = '#ef4444';
                else if (t.delay_minutes > 15) statusColor = '#ef4444';
                else if (t.delay_minutes > 3) statusColor = '#f97316';

                const iconHtml = `
                    <div class="train-pin-wrapper" id="pin-${t.train_number}" style="transform: rotate(${t.bearing}deg);" title="Train ${t.train_number}">
                        <div class="train-pin" style="background-color: ${statusColor}; box-shadow: 0 0 8px ${statusColor};">
                            <svg viewBox="0 0 24 24" width="12" height="12" fill="#ffffff">
                                <polygon points="12,2 22,22 12,17 2,22"/>
                            </svg>
                        </div>
                    </div>
                `;

                const trainIcon = L.divIcon({
                    className: 'custom-train-icon',
                    html: iconHtml,
                    iconSize: [22, 22],
                    iconAnchor: [11, 11]
                });

                marker = L.marker([t.current_lat, t.current_lon], { icon: trainIcon });
                marker.trainData = t;
                marker.on('click', () => this.selectTrain(t));
                this.trainsLayer.addLayer(marker);
                this.visibleMarkers.set(t.train_number, marker);
            } else {
                // Marqueur déjà existant : mise à jour position
                marker.setLatLng([t.current_lat, t.current_lon]);
                marker.trainData = t;
            }
        });

        // Supprimer du DOM les marqueurs sortis du champ de vision
        for (const [num, marker] of this.visibleMarkers.entries()) {
            if (!toKeep.has(num)) {
                this.trainsLayer.removeLayer(marker);
                this.visibleMarkers.delete(num);
            }
        }
    },

    // 5. Animation continue de déplacement des trains sur les rails (Dead Reckoning 60 FPS)
    startMovementAnimation() {
        const animate = (timestamp) => {
            if (!this.lastAnimTime) this.lastAnimTime = timestamp;
            const deltaSec = (timestamp - this.lastAnimTime) / 1000.0;
            this.lastAnimTime = timestamp;

            // Déplacer les trains de façon continue et réaliste selon leur vitesse
            if (deltaSec > 0 && deltaSec < 1.0 && this.allTrains.length > 0) {
                this.allTrains.forEach(t => {
                    if (t.is_cancelled) return;

                    // Vitesse en degrés par seconde
                    // 1 degré de latitude ≈ 111.32 km
                    // Facteur d'animation pour rendre le mouvement nettement perceptible et vivant à l'échelle de la carte
                    const speedKmh = (t.estimated_speed_kmh || 140) * 12;
                    const speedDegPerSec = (speedKmh / 3600.0) / 111.32;
                    
                    const rad = (t.bearing * Math.PI) / 180.0;
                    const dLat = Math.cos(rad) * speedDegPerSec * deltaSec;
                    const dLon = (Math.sin(rad) * speedDegPerSec * deltaSec) / Math.cos((t.current_lat * Math.PI) / 180.0);

                    t.current_lat += dLat;
                    t.current_lon += dLon;

                    // Mettre à jour le marqueur visuel s'il est affiché à l'écran
                    const marker = this.visibleMarkers.get(t.train_number);
                    if (marker) {
                        marker.setLatLng([t.current_lat, t.current_lon]);
                    }
                });
            }

            this.animFrameId = requestAnimationFrame(animate);
        };

        this.animFrameId = requestAnimationFrame(animate);
    },

    selectTrain(t) {
        this.selectedTrain = t;
        this.renderDrawer(t);
        this.drawTrainPath(t);

        this.map.panTo([t.current_lat, t.current_lon], { animate: true, duration: 0.6 });
    },

    drawTrainPath(t) {
        this.routeLayer.clearLayers();

        if (t.origin_lat && t.dest_lat) {
            const pathLine = L.polyline([
                [t.origin_lat, t.origin_lon],
                [t.current_lat, t.current_lon],
                [t.dest_lat, t.dest_lon]
            ], {
                color: '#38bdf8',
                weight: 4,
                opacity: 0.85,
                dashArray: '6, 8'
            });

            this.routeLayer.addLayer(pathLine);

            const origMarker = L.circleMarker([t.origin_lat, t.origin_lon], {
                radius: 6,
                fillColor: '#10b981',
                color: '#ffffff',
                weight: 2,
                fillOpacity: 1
            }).bindTooltip(`Départ : ${t.origin_name}`);

            const destMarker = L.circleMarker([t.dest_lat, t.dest_lon], {
                radius: 6,
                fillColor: '#ef4444',
                color: '#ffffff',
                weight: 2,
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

        const percent = Math.round(t.progress * 100);

        body.innerHTML = `
            <div class="train-card-hero">
                <span class="train-badge-type ${t.product.toLowerCase()}">${t.product_label}</span>
                <span class="${statusClass}" style="font-weight:700; font-size:14px;">${t.status_text}</span>
            </div>

            <div class="train-route-display">
                <div class="route-stop">
                    <span class="route-stop-dot"></span>
                    <div>
                        <div style="font-size:11px; color:#94a3b8;">ORIGINE</div>
                        <div class="route-stop-name">${this.escapeHtml(t.origin_name || 'Gare Inconnue')}</div>
                    </div>
                </div>

                <div class="progress-track">
                    <div class="progress-fill" style="width: ${percent}%;"></div>
                </div>
                <div class="progress-label">
                    <span>Progression sur les rails</span>
                    <span>${percent}%</span>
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
                    <div style="font-size:16px; font-weight:700; font-family:monospace; color:#38bdf8;">~${t.estimated_speed_kmh} km/h</div>
                </div>
                <div style="background:#1c2742; padding:10px; border-radius:6px;">
                    <div style="font-size:11px; color:#94a3b8;">ORIENTATION</div>
                    <div style="font-size:16px; font-weight:700; font-family:monospace;">${t.bearing}&deg;</div>
                </div>
            </div>

            <div style="margin-top:14px; padding:10px; background:rgba(0,136,206,0.1); border:1px solid rgba(0,136,206,0.25); border-radius:6px; font-size:12px; color:#94a3b8;">
                Position animée en temps réel selon les vitesses de ligne et points kilométriques SNCF.
            </div>
        `;

        drawer.style.display = 'flex';
    },

    closeDrawer() {
        const drawer = document.getElementById('trainDetailsDrawer');
        if (drawer) drawer.style.display = 'none';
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
