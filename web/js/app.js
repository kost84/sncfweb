/**
 * VOIE WEB - app.js
 * Orchestrateur principal de l'application frontend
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
    snapshotTime: null,
    favoriteStations: [],
    activeAutocompleteIdx: -1,
    currentStationMeta: {
        uic: '87686006',
        name: 'Paris - Gare de Lyon',
        lat: 48.8443,
        lon: 2.3734
    },

    init() {
        console.log('[Agent 1 - Frontend] Initialisation de VOIE WEB...');
        if (this.isStaticHost) {
            this.showDemoBanner();
        }
        this.hydrateFromServer();
        this.loadFavorites();
        this.renderFavoritesBar();
        this.bindFavorites();
        this.bindOfflineEvents();
        this.bindKeyboardShortcuts();
        this.registerServiceWorker();
        TrainMap.init();
        Boards.init();
        this.updateFavoriteButton(this.currentStationMeta.uic);
        this.bindNavigation();
        this.bindSearch();
        this.bindFilters();
        this.bindQuickStations();

        // 1. Connexion au flux SSE en direct (Server-Sent Events)
        this.connectSSE();

        // 2. Fallback de sécurité / rafraîchissement périodique statique
        this.startPollingFallback();
    },

    formatSnapshotTime(isoOrDate) {
        const d = isoOrDate instanceof Date ? isoOrDate : new Date(isoOrDate);
        if (isNaN(d.getTime())) return '';
        const dd = String(d.getDate()).padStart(2, '0');
        const mm = String(d.getMonth() + 1).padStart(2, '0');
        const hh = String(d.getHours()).padStart(2, '0');
        const mi = String(d.getMinutes()).padStart(2, '0');
        return `${dd}/${mm} à ${hh}:${mi}`;
    },

    showDemoBanner() {
        const el = document.getElementById('demoBanner');
        if (!el) return;
        el.hidden = false;
        if (this.snapshotTime) {
            const formatted = this.formatSnapshotTime(this.snapshotTime);
            el.textContent = formatted
                ? `Mode démo (GitHub Pages) : données SNCF du ${formatted} — mise à jour auto toutes les 10 min, hors temps réel continu.`
                : 'Mode démo : données instantanées (sans serveur temps réel).';
        } else {
            el.textContent = 'Mode démo : données instantanées (sans serveur temps réel).';
        }
    },

    bindOfflineEvents() {
        const updateStatus = (isOffline) => {
            const banner = document.getElementById('offlineBanner');
            const pill = document.getElementById('livePill');
            const pillText = document.getElementById('livePillText');
            if (isOffline) {
                if (banner) banner.hidden = false;
                if (pill) pill.classList.add('offline');
                if (pillText) pillText.textContent = 'HORS LIGNE';
            } else {
                if (banner) banner.hidden = true;
                if (pill) pill.classList.remove('offline');
                if (pillText) {
                    pillText.textContent = this.isStaticHost
                        ? 'DIRECT (WEB)'
                        : (this.sseConnected ? 'SSE DIRECT' : 'DIRECT (WEB)');
                }
            }
        };

        window.addEventListener('offline', () => updateStatus(true));
        window.addEventListener('online', () => {
            updateStatus(false);
            this.refreshLiveData(true);
            if (!this.isStaticHost) {
                this.connectSSE();
            }
        });

        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
            updateStatus(true);
        }
    },

    bindKeyboardShortcuts() {
        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                const dropdown = document.getElementById('autocompleteDropdown');
                const input = document.getElementById('stationSearchInput');
                if (dropdown && dropdown.style.display === 'block') {
                    dropdown.style.display = 'none';
                    this.activeAutocompleteIdx = -1;
                    if (input) {
                        input.setAttribute('aria-expanded', 'false');
                        input.removeAttribute('aria-activedescendant');
                    }
                }
                const drawer = document.getElementById('trainDetailsDrawer');
                if (drawer && drawer.style.display && drawer.style.display !== 'none') {
                    TrainMap.closeDrawer();
                }
            }
        });
    },

    // Connexion au flux Server-Sent Events pour réception instantanée des positions
    connectSSE() {
        const pillText = document.getElementById('livePillText');

        // Mode autonome statique (ex: GitHub Pages)
        if (this.isStaticHost) {
            console.log('[Agent 1 - Static] Environnement GitHub Pages détecté : bascule en mode autonome');
            if (pillText && navigator.onLine !== false) pillText.textContent = 'DIRECT (WEB)';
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
                    this.sseConnected = true;
                    this.snapshotTime = null;
                    if (data && data.trains) {
                        this.liveTrains = data.trains;
                        TrainMap.updateTrains(this.liveTrains);
                    }
                    if (data && data.stats) {
                        this.updateKPIs(data.stats);
                    }
                    if (pillText && navigator.onLine !== false) pillText.textContent = 'SSE DIRECT';
                } catch (err) {
                    console.error('[Agent 1 - SSE] Erreur traitement paquet SSE:', err);
                }
            });

            this.sseSource.onerror = () => {
                this.sseConnected = false;
                if (pillText && navigator.onLine !== false) pillText.textContent = 'DIRECT (WEB)';
                this.refreshLiveData(true);
            };

            this.sseSource.onopen = () => {
                console.log('[Agent 1 - SSE] Flux SSE connecté');
                this.sseConnected = true;
                if (pillText && navigator.onLine !== false) pillText.textContent = 'SSE DIRECT';
            };
        } catch (err) {
            console.error('[Agent 1 - SSE] Impossible d\'établir la connexion SSE:', err);
            this.refreshLiveData();
        }
    },

    startPollingFallback() {
        if (this.fallbackInterval) clearInterval(this.fallbackInterval);
        const intervalMs = this.isStaticHost ? 120000 : 25000;
        this.fallbackInterval = setInterval(() => {
            if (this.isStaticHost || !this.sseConnected) {
                this.refreshLiveData(true);
            }
        }, intervalMs);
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
            // Ignorer si pas de payload ou si statique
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
            if (btnMap) {
                btnMap.classList.add('active');
                btnMap.setAttribute('aria-pressed', 'true');
            }
            if (btnBoard) {
                btnBoard.classList.remove('active');
                btnBoard.setAttribute('aria-pressed', 'false');
            }
            if (viewMap) viewMap.classList.add('active');
            if (viewBoard) viewBoard.classList.remove('active');
            setTimeout(() => {
                if (TrainMap.map) {
                    TrainMap.map.invalidateSize();
                    TrainMap.cullAndRenderVisibleTrains();
                }
            }, 100);
        } else {
            if (btnBoard) {
                btnBoard.classList.add('active');
                btnBoard.setAttribute('aria-pressed', 'true');
            }
            if (btnMap) {
                btnMap.classList.remove('active');
                btnMap.setAttribute('aria-pressed', 'false');
            }
            if (viewBoard) viewBoard.classList.add('active');
            if (viewMap) viewMap.classList.remove('active');
        }
    },

    bindFilters() {
        const filterChips = document.querySelectorAll('.filter-chip');
        filterChips.forEach(chip => {
            chip.addEventListener('click', () => {
                filterChips.forEach(c => {
                    c.classList.remove('active');
                    c.setAttribute('aria-pressed', 'false');
                });
                chip.classList.add('active');
                chip.setAttribute('aria-pressed', 'true');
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

    // --- Favoris de gares (localStorage) ---
    loadFavorites() {
        try {
            const raw = localStorage.getItem('voieweb_favorite_stations');
            const parsed = raw ? JSON.parse(raw) : [];
            this.favoriteStations = Array.isArray(parsed) ? parsed.filter(f => f && f.uic && f.name).slice(0, 12) : [];
        } catch (e) {
            this.favoriteStations = [];
        }
    },

    saveFavorites() {
        try {
            localStorage.setItem('voieweb_favorite_stations', JSON.stringify(this.favoriteStations));
        } catch (e) {
            // Ignorer si stockage indisponible
        }
    },

    normalizeFavKey(uic) {
        return String(uic || '').split(',')[0].trim();
    },

    isFavorite(uic) {
        const key = this.normalizeFavKey(uic);
        if (!key) return false;
        return this.favoriteStations.some(f => this.normalizeFavKey(f.uic) === key);
    },

    toggleFavorite(uic, name, lat, lon) {
        const key = this.normalizeFavKey(uic);
        if (!key) return;
        const idx = this.favoriteStations.findIndex(f => this.normalizeFavKey(f.uic) === key);
        if (idx >= 0) {
            this.favoriteStations.splice(idx, 1);
        } else {
            const cleanName = name || `Gare ${key}`;
            this.favoriteStations.unshift({
                uic: String(uic),
                name: cleanName,
                lat: lat || null,
                lon: lon || null
            });
            if (this.favoriteStations.length > 12) {
                this.favoriteStations.length = 12;
            }
        }
        this.saveFavorites();
        this.renderFavoritesBar();
        this.updateFavoriteButton(uic);
    },

    updateFavoriteButton(uic) {
        const btn = document.getElementById('btnToggleFavorite');
        if (!btn) return;
        const fav = this.isFavorite(uic || (this.currentStationMeta && this.currentStationMeta.uic));
        btn.classList.toggle('active', fav);
        btn.textContent = fav ? '★' : '☆';
        btn.setAttribute('aria-pressed', String(fav));
        btn.setAttribute('aria-label', fav ? 'Retirer cette gare des favoris' : 'Ajouter cette gare aux favoris');
        btn.title = fav ? 'Retirer des favoris' : 'Ajouter aux favoris';
    },

    bindFavorites() {
        const btn = document.getElementById('btnToggleFavorite');
        if (btn) {
            btn.addEventListener('click', () => {
                const uic = (typeof Boards !== 'undefined' && Boards.currentUIC) || this.currentStationMeta.uic;
                const nameEl = document.getElementById('boardStationName');
                const name = (nameEl && nameEl.textContent.trim()) ||
                    (typeof Boards !== 'undefined' && Boards.currentStationName) ||
                    this.currentStationMeta.name;
                let lat = this.currentStationMeta.lat;
                let lon = this.currentStationMeta.lon;
                if ((!lat || !lon) && this.allStationsCache.length > 0) {
                    const key = this.normalizeFavKey(uic);
                    const found = this.allStationsCache.find(s => this.normalizeFavKey(s.uic) === key || this.normalizeFavKey(s.query_uic) === key);
                    if (found) {
                        lat = found.lat;
                        lon = found.lon;
                    }
                }
                this.toggleFavorite(uic, name, lat, lon);
            });
        }
    },

    renderFavoritesBar() {
        const bar = document.getElementById('favoritesBar');
        const list = document.getElementById('favoritesList');
        if (!bar || !list) return;

        if (!this.favoriteStations || this.favoriteStations.length === 0) {
            bar.hidden = true;
            list.innerHTML = '';
            return;
        }

        bar.hidden = false;
        list.innerHTML = '';
        this.favoriteStations.forEach(fav => {
            const chip = document.createElement('span');
            chip.className = 'fav-chip';

            const openBtn = document.createElement('button');
            openBtn.type = 'button';
            openBtn.className = 'fav-chip-open';
            openBtn.textContent = fav.name;
            openBtn.addEventListener('click', () => this.selectStation(fav.uic, fav.name, fav.lat, fav.lon));

            const rmBtn = document.createElement('button');
            rmBtn.type = 'button';
            rmBtn.className = 'fav-chip-remove';
            rmBtn.setAttribute('aria-label', `Retirer ${fav.name} des favoris`);
            rmBtn.textContent = '×';
            rmBtn.addEventListener('click', (e) => {
                e.stopPropagation();
                this.toggleFavorite(fav.uic, fav.name, fav.lat, fav.lon);
            });

            chip.appendChild(openBtn);
            chip.appendChild(rmBtn);
            list.appendChild(chip);
        });
    },

    // --- Recherche de gares & Navigation clavier ---
    bindSearch() {
        const input = document.getElementById('stationSearchInput');
        const dropdown = document.getElementById('autocompleteDropdown');
        const clearBtn = document.getElementById('btnClearSearch');

        if (!input || !dropdown) return;

        const closeDropdown = () => {
            dropdown.style.display = 'none';
            this.activeAutocompleteIdx = -1;
            input.setAttribute('aria-expanded', 'false');
            input.removeAttribute('aria-activedescendant');
        };

        const highlightOption = (newIdx) => {
            const items = dropdown.querySelectorAll('.autocomplete-item[role="option"]');
            if (items.length === 0) {
                this.activeAutocompleteIdx = -1;
                input.removeAttribute('aria-activedescendant');
                return;
            }
            if (newIdx < 0) newIdx = items.length - 1;
            if (newIdx >= items.length) newIdx = 0;
            this.activeAutocompleteIdx = newIdx;
            items.forEach((el, idx) => {
                const selected = idx === newIdx;
                el.classList.toggle('selected', selected);
                el.setAttribute('aria-selected', String(selected));
                if (selected) {
                    input.setAttribute('aria-activedescendant', el.id);
                    el.scrollIntoView({ block: 'nearest' });
                }
            });
        };

        const pickOption = (el) => {
            if (!el) return;
            const uic = el.dataset.uic;
            const name = el.dataset.name;
            const lat = parseFloat(el.dataset.lat);
            const lon = parseFloat(el.dataset.lon);
            closeDropdown();
            this.selectStation(uic, name, isNaN(lat) ? null : lat, isNaN(lon) ? null : lon);
        };

        dropdown.addEventListener('click', (e) => {
            const item = e.target.closest('.autocomplete-item[role="option"]');
            if (item) pickOption(item);
        });

        input.addEventListener('keydown', (e) => {
            const isOpen = dropdown.style.display === 'block';
            const items = dropdown.querySelectorAll('.autocomplete-item[role="option"]');
            if (e.key === 'ArrowDown') {
                if (!isOpen || items.length === 0) return;
                e.preventDefault();
                highlightOption(this.activeAutocompleteIdx + 1);
            } else if (e.key === 'ArrowUp') {
                if (!isOpen || items.length === 0) return;
                e.preventDefault();
                highlightOption(this.activeAutocompleteIdx - 1);
            } else if (e.key === 'Enter') {
                if (isOpen && items.length > 0) {
                    e.preventDefault();
                    const idx = this.activeAutocompleteIdx >= 0 ? this.activeAutocompleteIdx : 0;
                    pickOption(items[idx]);
                }
            } else if (e.key === 'Escape') {
                if (isOpen) {
                    e.preventDefault();
                    closeDropdown();
                }
            }
        });

        input.addEventListener('input', (e) => {
            const query = e.target.value.trim();
            if (clearBtn) {
                clearBtn.style.display = query ? 'block' : 'none';
            }

            if (this.searchDebounce) clearTimeout(this.searchDebounce);
            if (query.length < 2) {
                closeDropdown();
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
                        } catch (err) {
                            // Repli sur le cache local
                        }
                    }

                    // Recherche locale normalisée (sans accents ni tirets) pour GitHub Pages / hors ligne
                    if (results.length === 0 && this.allStationsCache.length > 0) {
                        const q = this.normalizeSearchStr(query);
                        results = this.allStationsCache
                            .filter(s => s.name && this.normalizeSearchStr(s.name).includes(q))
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
                closeDropdown();
                input.focus();
            });
        }

        // Fermer le menu lors d'un clic extérieur
        document.addEventListener('click', (e) => {
            if (!e.target.closest('.search-box-wrapper')) {
                closeDropdown();
            }
        });
    },

    renderAutocomplete(stations) {
        const dropdown = document.getElementById('autocompleteDropdown');
        const input = document.getElementById('stationSearchInput');
        if (!dropdown) return;

        this.activeAutocompleteIdx = -1;
        if (input) input.removeAttribute('aria-activedescendant');

        if (stations.length === 0) {
            dropdown.innerHTML = `<div style="padding:12px; font-size:12px; color:#cbd5e1; text-align:center;">Aucune gare trouvée</div>`;
            dropdown.style.display = 'block';
            if (input) input.setAttribute('aria-expanded', 'true');
            return;
        }

        let html = '';
        stations.forEach((s, idx) => {
            const uicCode = s.query_uic || s.uic;
            html += `
                <div class="autocomplete-item" id="ac-opt-${idx}" role="option" aria-selected="false"
                     data-uic="${this.escapeHtml(uicCode)}"
                     data-name="${this.escapeHtml(s.name)}"
                     data-lat="${s.lat || ''}"
                     data-lon="${s.lon || ''}">
                    <span class="autocomplete-item-name">${this.escapeHtml(s.name)}</span>
                    <span class="autocomplete-item-badge">UIC ${this.escapeHtml(s.uic)}</span>
                </div>
            `;
        });

        dropdown.innerHTML = html;
        dropdown.style.display = 'block';
        if (input) input.setAttribute('aria-expanded', 'true');
    },

    selectStation(uic, name, lat, lon) {
        const dropdown = document.getElementById('autocompleteDropdown');
        const input = document.getElementById('stationSearchInput');
        if (dropdown) dropdown.style.display = 'none';
        this.activeAutocompleteIdx = -1;
        if (input) {
            input.setAttribute('aria-expanded', 'false');
            input.removeAttribute('aria-activedescendant');
        }

        this.currentStationMeta = { uic, name, lat: lat || null, lon: lon || null };
        this.updateFavoriteButton(uic);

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
            let fromSnapshot = false;

            if (!this.isStaticHost) {
                try {
                    const resp = await fetch('/api/trains/live');
                    if (resp.ok) {
                        data = await resp.json();
                        this.snapshotTime = null;
                    }
                } catch (e) {
                    // Repli autonome sur snapshot
                }
            }

            // Chargement autonome des données snapshot si environnement statique (GitHub Pages ou repli)
            if (!data) {
                const resp = await fetch(`data/trains.json?t=${Date.now()}`, { cache: 'no-store' });
                if (resp.ok) {
                    data = await resp.json();
                    fromSnapshot = true;
                }
            }

            if (!data) return;

            if (fromSnapshot) {
                this.snapshotTime = data.generated_at || new Date().toISOString();
                this.showDemoBanner();
                const syncEl = document.getElementById('boardSyncTime');
                if (syncEl && this.snapshotTime && typeof Boards !== 'undefined' && Boards.currentUIC) {
                    syncEl.textContent = `Données du ${this.formatSnapshotTime(this.snapshotTime)}`;
                }
            }

            this.liveTrains = data.trains || [];
            TrainMap.updateTrains(this.liveTrains);

            if (data.stats) {
                this.updateKPIs(data.stats);
            }
        } catch (err) {
            if (!silent) {
                console.error('Erreur rafraîchissement temps réel:', err);
            }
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

    normalizeSearchStr(str) {
        return String(str || '')
            .normalize('NFD')
            .replace(/[\u0300-\u036f]/g, '')
            .toLowerCase()
            .replace(/[-'’]/g, ' ')
            .replace(/\s+/g, ' ')
            .trim();
    },

    escapeHtml(text) {
        if (!text) return '';
        const div = document.createElement('div');
        div.textContent = String(text);
        return div.innerHTML
            .replace(/"/g, '&quot;')
            .replace(/'/g, '&#39;');
    }
};

// Démarrer l'application au chargement de la page
document.addEventListener('DOMContentLoaded', () => {
    window.App.init();
});
