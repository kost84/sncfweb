/**
 * SNCFWeb - app.js
 * Agent 1 : Orchestrateur principal de l'application frontend
 */

window.App = {
    currentView: 'map', // 'map' ou 'board'
    liveTrains: [],
    allStationsCache: [],
    searchDebounce: null,
    sseSource: null,
    sseConnected: false,
    fallbackInterval: null,
    isStaticHost: window.location.hostname.endsWith('github.io'),

    init() {
        console.log('[Agent 1 - Frontend] Initialisation de SNCFWeb...');
        this.hydrateFromServer();
        this.registerServiceWorker();
        TrainMap.init();
        Boards.init();
        this.bindNavigation();
        this.bindSearch();
        this.bindFilters();
        this.bindQuickStations();

        // 1. Connexion au flux SSE en direct (Server-Sent Events)
        this.connectSSE();

        // 2. Fallback de sécurité (polling si SSE indisponible ou coupé)
        this.startPollingFallback();
    },

    // Connexion au flux Server-Sent Events pour réception instantanée des positions
    connectSSE() {
        const pillText = document.getElementById('livePillText');

        // Mode autonome statique (ex: GitHub Pages)
        if (this.isStaticHost) {
            console.log('[Agent 1 - Static] Environnement GitHub Pages détecté : bascule en mode autonome');
            if (pillText) pillText.textContent = 'DIRECT (WEB)';
            this.refreshLiveData();
            return;
        }

        if (!window.EventSource) {
            console.warn('[Agent 1 - SSE] EventSource non supporté, repli sur le polling standard');
            this.refreshLiveData();
            return;
        }

        if (this.sseSource) {
            this.sseSource.close();
        }

        try {
            console.log('[Agent 1 - SSE] Connexion au flux persistant /api/trains/stream...');
            this.sseSource = new EventSource('/api/trains/stream');

            this.sseSource.addEventListener('trains', (e) => {
                try {
                    const data = JSON.parse(e.data);
                    if (data && data.trains) {
                        this.liveTrains = data.trains;
                        TrainMap.updateTrains(this.liveTrains);
                    }
                    if (data && data.stats) {
                        this.updateKPIs(data.stats);
                    }
                    this.sseConnected = true;
                    if (pillText) pillText.textContent = 'SSE DIRECT';
                } catch (err) {
                    console.error('[Agent 1 - SSE] Erreur traitement paquet SSE:', err);
                }
            });

            this.sseSource.onerror = (err) => {
                this.sseConnected = false;
                if (pillText) pillText.textContent = 'DIRECT (WEB)';
                // Requête ponctuelle de secours pendant la reconnexion
                this.refreshLiveData(true);
            };

            this.sseSource.onopen = () => {
                console.log('[Agent 1 - SSE] Flux SSE connecté');
                this.sseConnected = true;
                if (pillText) pillText.textContent = 'SSE DIRECT';
            };
        } catch (err) {
            console.error('[Agent 1 - SSE] Impossible d\'établir la connexion SSE:', err);
            this.refreshLiveData();
        }
    },

    startPollingFallback() {
        if (this.fallbackInterval) clearInterval(this.fallbackInterval);
        this.fallbackInterval = setInterval(() => {
            if (!this.sseConnected) {
                this.refreshLiveData(true);
            }
        }, 25000);
    },

    // Hydratation immédiate depuis le rendu serveur dynamique
    hydrateFromServer() {
        const el = document.getElementById('server-initial-data');
        if (!el || !el.textContent.trim()) return;
        try {
            const data = JSON.parse(el.textContent.trim());
            if (data && data.stats) {
                this.updateKPIs(data.stats);
            }
        } catch (e) {
            // Ignorer si pas de payload ou si static
        }
    },

    // Enregistrement PWA Service Worker (Cache offline & mode standalone)
    registerServiceWorker() {
        if ('serviceWorker' in navigator) {
            window.addEventListener('load', () => {
                navigator.serviceWorker.register('sw.js')
                    .then((reg) => console.log('[Agent 2 - PWA] Service Worker actif (scope: ' + reg.scope + ')'))
                    .catch((err) => console.warn('[Agent 2 - PWA] Erreur enregistrement Service Worker:', err));
            });
        }
    },

    bindNavigation() {
        const btnMap = document.getElementById('btnViewMap');
        const btnBoard = document.getElementById('btnViewBoard');
        const btnRefresh = document.getElementById('btnRefresh');

        if (btnMap && btnBoard) {
            btnMap.addEventListener('click', () => this.switchView('map'));
            btnBoard.addEventListener('click', () => this.switchView('board'));
        }

        if (btnRefresh) {
            btnRefresh.addEventListener('click', () => {
                btnRefresh.classList.add('loading');
                this.refreshLiveData().then(() => {
                    setTimeout(() => btnRefresh.classList.remove('loading'), 400);
                });
            });
        }
    },

    switchView(viewName) {
        this.currentView = viewName;
        const btnMap = document.getElementById('btnViewMap');
        const btnBoard = document.getElementById('btnViewBoard');
        const viewMap = document.getElementById('mapView');
        const viewBoard = document.getElementById('boardView');

        if (viewName === 'map') {
            btnMap.classList.add('active');
            btnBoard.classList.remove('active');
            viewMap.classList.add('active');
            viewBoard.classList.remove('active');
            // Leaflet nécessite un resize quand le conteneur redevient visible
            setTimeout(() => {
                if (TrainMap.map) {
                    TrainMap.map.invalidateSize();
                    TrainMap.cullAndRenderVisibleTrains();
                }
            }, 100);
        } else {
            btnBoard.classList.add('active');
            btnMap.classList.remove('active');
            viewBoard.classList.add('active');
            viewMap.classList.remove('active');
        }
    },

    bindFilters() {
        const filterChips = document.querySelectorAll('.filter-chip');
        filterChips.forEach(chip => {
            chip.addEventListener('click', () => {
                filterChips.forEach(c => c.classList.remove('active'));
                chip.classList.add('active');
                const type = chip.getAttribute('data-type');
                TrainMap.setFilter(type);
                TrainMap.updateTrains(this.liveTrains);
            });
        });
    },

    bindQuickStations() {
        const stationChips = document.querySelectorAll('.station-chip');
        stationChips.forEach(chip => {
            chip.addEventListener('click', () => {
                const uic = chip.getAttribute('data-uic');
                const name = chip.getAttribute('data-name');
                this.selectStation(uic, name);
            });
        });
    },

    bindSearch() {
        const input = document.getElementById('stationSearchInput');
        const dropdown = document.getElementById('autocompleteDropdown');
        const clearBtn = document.getElementById('btnClearSearch');

        if (!input || !dropdown) return;

        input.addEventListener('input', (e) => {
            const query = e.target.value.trim();
            if (clearBtn) {
                clearBtn.style.display = query ? 'block' : 'none';
            }

            if (this.searchDebounce) clearTimeout(this.searchDebounce);
            if (query.length < 2) {
                dropdown.style.display = 'none';
                return;
            }

            this.searchDebounce = setTimeout(async () => {
                try {
                    let results = [];
                    if (!this.isStaticHost) {
                        try {
                            const resp = await fetch(`/api/stations?q=${encodeURIComponent(query)}&limit=8`);
                            if (resp.ok) {
                                const data = await resp.json();
                                results = data.stations || [];
                            }
                        } catch (e) {
                            // Repli sur le cache local
                        }
                    }

                    // Recherche locale si le serveur dynamique n'est pas joignable (ex: GitHub Pages)
                    if (results.length === 0 && this.allStationsCache.length > 0) {
                        const q = query.toLowerCase();
                        results = this.allStationsCache
                            .filter(s => s.name && s.name.toLowerCase().includes(q))
                            .slice(0, 8);
                    }

                    this.renderAutocomplete(results);
                } catch (err) {
                    console.error('Erreur recherche de gare:', err);
                }
            }, 250);
        });

        if (clearBtn) {
            clearBtn.addEventListener('click', () => {
                input.value = '';
                clearBtn.style.display = 'none';
                dropdown.style.display = 'none';
                input.focus();
            });
        }

        // Fermer le menu lors d'un clic extérieur
        document.addEventListener('click', (e) => {
            if (!e.target.closest('.search-box-wrapper')) {
                dropdown.style.display = 'none';
            }
        });
    },

    renderAutocomplete(stations) {
        const dropdown = document.getElementById('autocompleteDropdown');
        if (!dropdown) return;

        if (stations.length === 0) {
            dropdown.innerHTML = `<div style="padding:12px; font-size:12px; color:#94a3b8; text-align:center;">Aucune gare trouvée</div>`;
            dropdown.style.display = 'block';
            return;
        }

        let html = '';
        stations.forEach(s => {
            const uicCode = s.query_uic || s.uic;
            html += `
                <div class="autocomplete-item" onclick="window.App.selectStation('${uicCode}', '${this.escapeHtml(s.name)}', ${s.lat}, ${s.lon})">
                    <span class="autocomplete-item-name">${this.escapeHtml(s.name)}</span>
                    <span class="autocomplete-item-badge">UIC ${s.uic}</span>
                </div>
            `;
        });

        dropdown.innerHTML = html;
        dropdown.style.display = 'block';
    },

    selectStation(uic, name, lat, lon) {
        // Cacher l'autocomplétion
        const dropdown = document.getElementById('autocompleteDropdown');
        if (dropdown) dropdown.style.display = 'none';

        // Mettre à jour l'afficheur de gare
        Boards.loadStationTimetable(uic, name);

        // Si des coordonnées sont présentes, zoomer dessus sur la carte
        if (lat && lon) {
            TrainMap.flyToCoords(lat, lon, 12);
        }

        // Basculer vers la vue panneau pour voir immédiatement les horaires de cette gare
        this.switchView('board');
    },

    async refreshLiveData(silent = false) {
        try {
            let data = null;
            if (!this.isStaticHost) {
                try {
                    const resp = await fetch('/api/trains/live');
                    if (resp.ok) data = await resp.json();
                } catch (e) {
                    // Repli autonome
                }
            }

            // Chargement autonome des données snapshot si environnement statique (GitHub Pages)
            if (!data) {
                const resp = await fetch('data/trains.json');
                if (resp.ok) data = await resp.json();
            }

            if (!data) return;

            this.liveTrains = data.trains || [];
            
            // 1. Mettre à jour la carte ferroviaire
            TrainMap.updateTrains(this.liveTrains);

            // 2. Mettre à jour les KPIs réseau
            if (data.stats) {
                this.updateKPIs(data.stats);
            }
        } catch (err) {
            console.error('Erreur rafraîchissement temps réel:', err);
        }
    },

    updateKPIs(stats) {
        const elTotal = document.getElementById('kpiTotal');
        const elPunctuality = document.getElementById('kpiPunctuality');
        const elDelayed = document.getElementById('kpiDelayed');
        const elMaxDelay = document.getElementById('kpiMaxDelay');

        if (elTotal) elTotal.textContent = stats.total_trains || '--';
        if (elPunctuality) elPunctuality.textContent = `${stats.punctuality_rate || 0}%`;
        if (elDelayed) elDelayed.textContent = stats.delayed_trains || '0';
        if (elMaxDelay) elMaxDelay.textContent = `${stats.max_delay_minutes || 0} min`;
    },

    escapeHtml(text) {
        if (!text) return '';
        const div = document.createElement('div');
        div.textContent = text;
        return div.innerHTML;
    }
};

// Démarrer l'application au chargement de la page
document.addEventListener('DOMContentLoaded', () => {
    window.App.init();
});
