/**
 * SNCFWeb - map.js
 * Agent 1 : Cartographie interactive ferroviaire & affichage des trains sur les rails
 */

const TrainMap = {
    map: null,
    trainsLayer: null,
    stationsLayer: null,
    routeLayer: null,
    activeFilter: 'ALL',
    trainMarkers: new Map(), // trainNumber -> marker
    selectedTrain: null,

    init() {
        const mapContainer = document.getElementById('map');
        if (!mapContainer) return;

        // 1. Initialisation de la carte Leaflet centrée sur la France
        this.map = L.map('map', {
            center: [46.603354, 2.388334],
            zoom: 6,
            minZoom: 5,
            maxZoom: 18,
            zoomControl: false
        });

        // Repositionner le contrôle de zoom en bas à droite
        L.control.zoom({ position: 'bottomright' }).addTo(this.map);

        // 2. Fond de carte sombre Esri World Dark Gray Canvas (haute définition, sans filigrane ni clé requise)
        L.tileLayer('https://server.arcgisonline.com/ArcGIS/rest/services/Canvas/World_Dark_Gray_Base/MapServer/tile/{z}/{y}/{x}', {
            attribution: 'Fond de carte &copy; <a href="https://www.esri.com/">Esri</a> &copy; OpenStreetMap contributors',
            maxZoom: 16
        }).addTo(this.map);

        // 3. Couche OpenRailwayMap (tracé exact des voies ferrées de France et d'Europe)
        L.tileLayer('https://{s}.tiles.openrailwaymap.org/standard/{z}/{x}/{y}.png', {
            attribution: 'Données ferroviaires: &copy; <a href="https://www.openrailwaymap.org">OpenRailwayMap</a> (ODbL)',
            maxZoom: 18,
            opacity: 0.85
        }).addTo(this.map);

        // Groupes de couches
        this.routeLayer = L.layerGroup().addTo(this.map);
        this.stationsLayer = L.layerGroup().addTo(this.map);
        this.trainsLayer = L.layerGroup().addTo(this.map);

        this.bindDrawerEvents();
        this.loadMajorStations();
    },

    bindDrawerEvents() {
        const btnClose = document.getElementById('btnCloseDrawer');
        if (btnClose) {
            btnClose.addEventListener('click', () => {
                this.closeDrawer();
            });
        }
    },

    // Charge les gares clés pour les afficher sur la carte
    async loadMajorStations() {
        try {
            const resp = await fetch('/api/stations?limit=120');
            if (!resp.ok) return;
            const data = await resp.json();
            if (!data.stations) return;

            data.stations.forEach(s => {
                if (s.lat && s.lon) {
                    // Filtrer pour ne garder que la France métropolitaine
                    if (s.lat < 41.3 || s.lat > 51.5 || s.lon < -5.5 || s.lon > 10.0) {
                        return;
                    }
                    // Ignorer les codes étranges ou abréviations courtes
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
                            <button class="popup-btn-link" onclick="window.App.selectStation('${s.uic}', '${this.escapeHtml(s.name)}')">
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

    // Met à jour les marqueurs de trains en circulation
    updateTrains(trains) {
        if (!trains || !this.map) return;

        const currentNumbers = new Set();

        trains.forEach(t => {
            currentNumbers.add(t.train_number);

            // Filtrage par type
            if (this.activeFilter !== 'ALL' && !t.product.includes(this.activeFilter)) {
                if (this.trainMarkers.has(t.train_number)) {
                    this.trainsLayer.removeLayer(this.trainMarkers.get(t.train_number));
                    this.trainMarkers.delete(t.train_number);
                }
                return;
            }

            // Déterminer la couleur et l'état
            let statusColor = '#10b981'; // Vert à l'heure
            if (t.is_cancelled) {
                statusColor = '#ef4444'; // Rouge supprimé
            } else if (t.delay_minutes > 15) {
                statusColor = '#ef4444'; // Grand retard
            } else if (t.delay_minutes > 3) {
                statusColor = '#f97316'; // Retard modéré
            }

            // Création de l'icône SVG animée orientée selon le cap (bearing)
            const iconHtml = `
                <div class="train-pin-wrapper" style="transform: rotate(${t.bearing}deg);" title="Train ${t.train_number}">
                    <div class="train-pin" style="background-color: ${statusColor}; box-shadow: 0 0 10px ${statusColor};">
                        <svg viewBox="0 0 24 24" width="14" height="14" fill="#ffffff">
                            <polygon points="12,2 22,22 12,17 2,22"/>
                        </svg>
                    </div>
                </div>
            `;

            const trainIcon = L.divIcon({
                className: 'custom-train-icon',
                html: iconHtml,
                iconSize: [26, 26],
                iconAnchor: [13, 13]
            });

            if (this.trainMarkers.has(t.train_number)) {
                // Mise à jour de la position et de l'icône
                const marker = this.trainMarkers.get(t.train_number);
                marker.setLatLng([t.current_lat, t.current_lon]);
                marker.setIcon(trainIcon);
                marker.trainData = t;
            } else {
                // Nouveau marqueur
                const marker = L.marker([t.current_lat, t.current_lon], { icon: trainIcon });
                marker.trainData = t;
                marker.on('click', () => {
                    this.selectTrain(t);
                });
                this.trainsLayer.addLayer(marker);
                this.trainMarkers.set(t.train_number, marker);
            }
        });

        // Supprimer les trains qui ne circulent plus
        for (const [num, marker] of this.trainMarkers.entries()) {
            if (!currentNumbers.has(num)) {
                this.trainsLayer.removeLayer(marker);
                this.trainMarkers.delete(num);
            }
        }

        // Si le train actuellement ouvert dans le tiroir a changé de position, rafraîchir
        if (this.selectedTrain) {
            const updated = trains.find(t => t.train_number === this.selectedTrain.train_number);
            if (updated) {
                this.selectedTrain = updated;
                this.renderDrawer(updated);
            }
        }
    },

    selectTrain(t) {
        this.selectedTrain = t;
        this.renderDrawer(t);
        this.drawTrainPath(t);

        // Centrer doucement sur le train
        this.map.panTo([t.current_lat, t.current_lon], { animate: true, duration: 0.8 });
    },

    drawTrainPath(t) {
        this.routeLayer.clearLayers();

        if (t.origin_lat && t.dest_lat) {
            // Ligne de tracé ferroviaire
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

            // Marqueurs origine et terminus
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
                Position calculée par approximation dynamique selon les points kilométriques et les horaires temps réel du réseau ferré national.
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
    },

    flyToCoords(lat, lon, zoom = 12) {
        if (this.map) {
            this.map.flyTo([lat, lon], zoom, { animate: true, duration: 1.2 });
        }
    },

    escapeHtml(text) {
        if (!text) return '';
        const div = document.createElement('div');
        div.textContent = text;
        return div.innerHTML;
    }
};
