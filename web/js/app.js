/**
 * VOIE WEB - app.js
 * Orchestrateur principal de l'application frontend (100% temps réel)
 */

window.App = {
    currentView: 'map', // 'map', 'board' ou 'disruptions'
    liveTrains: [],
    allStationsCache: [],
    searchDebounce: null,
    sseSource: null,
    sseConnected: false,
    sseEverConnected: false,
    fallbackInterval: null,
    isStaticHost: window.location.hostname.endsWith('github.io'),
    backendAvailable: !window.location.hostname.endsWith('github.io'),
    favoriteStations: [],
    activeAutocompleteIdx: -1,
    pendingTrainFocus: null,
    serverInitialData: null,
    currentStationMeta: {
        uic: '87686006',
        name: 'Paris - Gare de Lyon',
        lat: 48.8443,
        lon: 2.3734
    },

    init() {
        console.log('[Agent 1 - Frontend] Initialisation de VOIE WEB (Temps Réel Beta)...');
        this.hydrateFromServer();
        if (window.LiveSNCF) {
            LiveSNCF.ensureStationsLoaded();
        }
        this.loadFavorites();
        this.renderFavoritesBar();
        this.bindFavorites();
        this.bindOfflineEvents();
        this.bindKeyboardShortcuts();
        this.registerServiceWorker();
        if (window.Disruptions) Disruptions.init();
        TrainMap.init();
        Boards.init();
        this.updateFavoriteButton(this.currentStationMeta.uic);
        this.bindNavigation();
        this.bindSearch();
        this.bindFilters();
        this.bindQuickStations();
        this.applyInitialRoute();

        // 1. Connexion au flux temps réel (SSE backend Go ou API SNCF directe)
        this.connectSSE();

        // 2. Rafraîchissement périodique temps réel toutes les 30 secondes (hors SSE actif)
        this.startPollingFallback();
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
                    pillText.textContent = this.sseConnected ? 'SSE DIRECT' : 'DIRECT TEMPS RÉEL';
                }
            }
        };

        window.addEventListener('offline', () => updateStatus(true));
        window.addEventListener('online', () => {
            updateStatus(false);
            this.refreshLiveData(true);
            if (!this.isStaticHost && this.backendAvailable) {
                this.connectSSE();
            }
            if (typeof Boards !== 'undefined' && Boards.currentUIC) {
                Boards.loadStationTimetable(Boards.currentUIC, Boards.currentStationName, true);
            }
        });

        if (typeof navigator !== 'undefined' && navigator.onLine === false) {
            updateStatus(true);
        }
    },

    bindKeyboardShortcuts() {
        document.addEventListener('keydown', (e) => {
            if (e.key === 'Escape') {
                if (typeof Boards !== 'undefined' && Boards.kioskMode) {
                    Boards.exitKioskMode();
                    return;
                }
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

    // Connexion au flux Server-Sent Events (si serveur Go actif) sinon temps réel direct
    connectSSE() {
        const pillText = document.getElementById('livePillText');

        if (this.isStaticHost || !this.backendAvailable) {
            if (pillText && navigator.onLine !== false) pillText.textContent = 'DIRECT TEMPS RÉEL';
            this.refreshLiveData();
            return;
        }

        if (!window.EventSource) {
            this.refreshLiveData();
            return;
        }

        if (this.sseSource) {
            this.sseSource.close();
        }

        try {
            this.sseSource = new EventSource('/api/trains/stream');

            this.sseSource.addEventListener('trains', (e) => {
                try {
                    const data = JSON.parse(e.data);
                    this.sseConnected = true;
                    this.sseEverConnected = true;
                    this.backendAvailable = true;
                    if (data && data.trains) {
                        this.liveTrains = data.trains;
                        TrainMap.updateTrains(this.liveTrains);
                        if (window.Disruptions) Disruptions.updateFromTrains(this.liveTrains);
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
                if (!this.sseEverConnected) {
                    // Hébergement statique sans backend Go : fermer SSE et basculer sur l'API directe
                    this.backendAvailable = false;
                    if (this.sseSource) {
                        this.sseSource.close();
                        this.sseSource = null;
                    }
                }
                if (pillText && navigator.onLine !== false) pillText.textContent = 'DIRECT TEMPS RÉEL';
                this.refreshLiveData(true);
            };

            this.sseSource.onopen = () => {
                this.sseConnected = true;
                this.sseEverConnected = true;
                this.backendAvailable = true;
                if (pillText && navigator.onLine !== false) pillText.textContent = 'SSE DIRECT';
            };
        } catch (err) {
            this.backendAvailable = false;
            this.refreshLiveData();
        }
    },

    startPollingFallback() {
        if (this.fallbackInterval) clearInterval(this.fallbackInterval);
        this.fallbackInterval = setInterval(() => {
            if (!this.sseConnected) {
                this.refreshLiveData(true);
            }
        }, 30000);
    },

    // Hydratation immédiate depuis le rendu serveur dynamique
    hydrateFromServer() {
        const el = document.getElementById('server-initial-data');
        if (!el || !el.textContent.trim()) return;
        try {
            const data = JSON.parse(el.textContent.trim());
            this.serverInitialData = data;
            if (data && data.stats) {
                this.updateKPIs(data.stats);
            }
        } catch (e) {
            // Ignorer si pas de payload serveur
        }
    },

    // Enregistrement PWA Service Worker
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
        const btnDisr = document.getElementById('btnViewDisruptions');
        const btnRefresh = document.getElementById('btnRefresh');

        if (btnMap) btnMap.addEventListener('click', () => this.switchView('map'));
        if (btnBoard) btnBoard.addEventListener('click', () => this.switchView('board'));
        if (btnDisr) btnDisr.addEventListener('click', () => this.switchView('disruptions'));

        if (btnRefresh) {
            btnRefresh.addEventListener('click', () => {
                btnRefresh.classList.add('loading');
                const tasks = [this.refreshLiveData()];
                if (typeof Boards !== 'undefined' && Boards.currentUIC) {
                    tasks.push(Boards.loadStationTimetable(Boards.currentUIC, Boards.currentStationName, true));
                }
                Promise.allSettled(tasks).then(() => {
                    setTimeout(() => btnRefresh.classList.remove('loading'), 400);
                });
            });
        }
    },

    getBasePathname() {
        const p = window.location.pathname || '/';
        if (p.startsWith('/gare/') || p.startsWith('/train/')) {
            return '/';
        }
        return p;
    },

    buildShareURL(params = {}) {
        const url = new URL(window.location.href);
        url.pathname = this.getBasePathname();
        url.hash = '';
        ['gare', 'train', 'vue', 'view', 'tab', 'kiosk'].forEach(k => url.searchParams.delete(k));
        Object.entries(params || {}).forEach(([k, v]) => {
            if (v !== null && v !== undefined && String(v).trim() !== '') {
                url.searchParams.set(k, String(v).trim());
            }
        });
        return url;
    },

    syncURL(params = {}) {
        try {
            const url = this.buildShareURL(params);
            window.history.replaceState(null, '', url.pathname + url.search);
        } catch (e) {
            // Ignorer si history API restreint
        }
    },

    async copyShareLink(params = {}, btnEl = null) {
        const shareUrl = this.buildShareURL(params).toString();
        let copied = false;
        try {
            if (navigator.clipboard && navigator.clipboard.writeText) {
                await navigator.clipboard.writeText(shareUrl);
                copied = true;
            }
        } catch (e) {
            // Repli textarea
        }

        if (!copied) {
            try {
                const ta = document.createElement('textarea');
                ta.value = shareUrl;
                ta.setAttribute('readonly', '');
                ta.style.position = 'fixed';
                ta.style.opacity = '0';
                document.body.appendChild(ta);
                ta.select();
                copied = document.execCommand('copy');
                document.body.removeChild(ta);
            } catch (e) {
                // Ignorer
            }
        }

        if (btnEl) {
            if (!btnEl.dataset.origLabel) {
                btnEl.dataset.origLabel = btnEl.textContent;
            }
            btnEl.textContent = copied ? 'Lien copié \u2713' : shareUrl;
            btnEl.classList.add('copied');
            if (btnEl._copyTimer) clearTimeout(btnEl._copyTimer);
            btnEl._copyTimer = setTimeout(() => {
                btnEl.textContent = btnEl.dataset.origLabel || 'Copier le lien';
                btnEl.classList.remove('copied');
            }, 1800);
        }
        return shareUrl;
    },

    async applyInitialRoute() {
        const sp = new URLSearchParams(window.location.search);
        const sData = this.serverInitialData || {};

        const vueParam = (sp.get('vue') || sp.get('view') || '').toLowerCase();
        const trainParam = (sp.get('train') || sData.train_number || '').trim();
        const gareParam = (sp.get('gare') || sData.station_uic || '').trim();
        const tabParam = (sp.get('tab') || '').toLowerCase();
        const kioskParam = sp.get('kiosk') === '1';

        if (vueParam === 'perturbations' || vueParam === 'disruptions') {
            this.switchView('disruptions', false);
            return;
        }

        if (trainParam) {
            this.pendingTrainFocus = trainParam;
            this.switchView('map', false);
            if (window.TrainMap && TrainMap.focusTrainByNumber(trainParam)) {
                this.pendingTrainFocus = null;
            }
            return;
        }

        if (gareParam) {
            Boards.currentUIC = gareParam;
            this.switchView('board', false);
            if (tabParam === 'arrivals') {
                Boards.setTab('arrivals', false);
            }
            if (kioskParam) {
                Boards.enterKioskMode();
            }

            let stationName = (sData.station_uic === gareParam && sData.station_name) ? sData.station_name : '';
            let lat = null;
            let lon = null;
            if (!stationName && window.LiveSNCF && LiveSNCF.ensureStationsLoaded) {
                const list = await LiveSNCF.ensureStationsLoaded();
                if (this.allStationsCache.length === 0 && Array.isArray(list)) {
                    this.allStationsCache = list;
                }
                const found = LiveSNCF.getStationByUIC ? LiveSNCF.getStationByUIC(gareParam) : null;
                if (found) {
                    stationName = found.name || '';
                    lat = found.lat || null;
                    lon = found.lon || null;
                }
            }
            this.selectStation(gareParam, stationName || `Gare SNCF (${gareParam})`, lat, lon, false);
        }
    },

    switchView(viewName, syncUrl = true) {
        if (viewName !== 'board' && typeof Boards !== 'undefined' && Boards.kioskMode) {
            Boards.exitKioskMode();
        }

        this.currentView = viewName;
        const btnMap = document.getElementById('btnViewMap');
        const btnBoard = document.getElementById('btnViewBoard');
        const btnDisr = document.getElementById('btnViewDisruptions');
        const viewMap = document.getElementById('mapView');
        const viewBoard = document.getElementById('boardView');
        const viewDisr = document.getElementById('disruptionsView');

        const pairs = [
            ['map', btnMap, viewMap],
            ['board', btnBoard, viewBoard],
            ['disruptions', btnDisr, viewDisr]
        ];
        pairs.forEach(([key, btn, panel]) => {
            const active = key === viewName;
            if (btn) {
                btn.classList.toggle('active', active);
                btn.setAttribute('aria-pressed', String(active));
            }
            if (panel) {
                panel.classList.toggle('active', active);
            }
        });

        if (viewName === 'map') {
            setTimeout(() => {
                if (TrainMap.map) {
                    TrainMap.map.invalidateSize();
                    TrainMap.cullAndRenderVisibleTrains();
                    TrainMap.cullAndRenderVisibleStations();
                }
            }, 100);
        }

        if (syncUrl) {
            if (viewName === 'map') {
                const sel = window.TrainMap && TrainMap.selectedTrain ? { train: TrainMap.selectedTrain.train_number } : {};
                this.syncURL(sel);
            } else if (viewName === 'board') {
                const primaryUIC = this.normalizeFavKey((typeof Boards !== 'undefined' && Boards.currentUIC) || this.currentStationMeta.uic);
                this.syncURL({
                    gare: primaryUIC || null,
                    tab: (typeof Boards !== 'undefined' && Boards.currentTab !== 'departures') ? Boards.currentTab : null,
                    kiosk: (typeof Boards !== 'undefined' && Boards.kioskMode) ? '1' : null
                });
            } else if (viewName === 'disruptions') {
                this.syncURL({ vue: 'perturbations' });
            }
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

    searchStationsLocally(query, limit = 8) {
        const q = this.normalizeSearchStr(query);
        if (!q) return [];
        const tokens = q.split(' ').filter(Boolean);
        const segRank = (seg) => (seg === 'A' ? 0 : seg === 'B' ? 1 : seg === 'C' ? 2 : 3);
        const byNorm = new Map();

        for (const s of this.allStationsCache) {
            if (!s || !s.name) continue;
            const norm = this.normalizeSearchStr(s.name);
            if (!norm) continue;
            let tier = -1;
            if (norm === q || s.uic === query.trim()) {
                tier = 0;
            } else if (norm.startsWith(q)) {
                tier = 1;
            } else if (tokens.every(t => norm.includes(t))) {
                const words = norm.split(' ');
                tier = tokens.every(t => words.includes(t)) ? 2 : 3;
            }
            if (tier < 0) continue;

            const candidate = { s, norm, tier, sr: segRank(s.segment) };
            const prev = byNorm.get(norm);
            if (!prev || candidate.tier < prev.tier || (candidate.tier === prev.tier && candidate.sr < prev.sr)) {
                byNorm.set(norm, candidate);
            }
        }

        return Array.from(byNorm.values())
            .sort((a, b) => (a.tier - b.tier) || (a.sr - b.sr) || (a.norm.length - b.norm.length) || a.norm.localeCompare(b.norm))
            .slice(0, limit)
            .map(c => c.s);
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
                    if (!this.isStaticHost && this.backendAvailable) {
                        try {
                            const resp = await fetch(`/api/stations?q=${encodeURIComponent(query)}&limit=8`);
                            if (resp.ok) {
                                const data = await resp.json();
                                results = data.stations || [];
                            }
                        } catch (err) {
                            // Repli sur l'annuaire local complet
                        }
                    }

                    if (results.length === 0) {
                        if (this.allStationsCache.length === 0 && window.LiveSNCF) {
                            this.allStationsCache = await LiveSNCF.ensureStationsLoaded();
                        }
                        if (this.allStationsCache.length > 0) {
                            results = this.searchStationsLocally(query, 8);
                        }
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
            dropdown.innerHTML = `<div class="autocomplete-empty">Aucune gare trouvée</div>`;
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

    selectStation(uic, name, lat, lon, syncUrl = true) {
        const dropdown = document.getElementById('autocompleteDropdown');
        const input = document.getElementById('stationSearchInput');
        if (dropdown) dropdown.style.display = 'none';
        this.activeAutocompleteIdx = -1;
        if (input) {
            input.setAttribute('aria-expanded', 'false');
            input.removeAttribute('aria-activedescendant');
        }

        const resolvedUIC = (window.LiveSNCF && LiveSNCF.resolveQueryUIC)
            ? LiveSNCF.resolveQueryUIC(uic)
            : uic;

        this.currentStationMeta = { uic: resolvedUIC, name, lat: lat || null, lon: lon || null };
        this.updateFavoriteButton(resolvedUIC);

        Boards.loadStationTimetable(resolvedUIC, name);

        if (lat && lon) {
            TrainMap.flyToCoords(lat, lon, 12);
        }

        this.switchView('board', syncUrl);
    },

    async refreshLiveData(silent = false) {
        const pillText = document.getElementById('livePillText');
        try {
            let data = null;

            if (!this.isStaticHost && this.backendAvailable) {
                try {
                    const resp = await fetch('/api/trains/live', { cache: 'no-store' });
                    if (resp.ok) {
                        data = await resp.json();
                    } else {
                        this.backendAvailable = false;
                    }
                } catch (e) {
                    this.backendAvailable = false;
                }
            }

            if (!data && window.LiveSNCF) {
                data = await LiveSNCF.fetchLiveTrains();
                if (pillText && navigator.onLine !== false && !this.sseConnected) {
                    pillText.textContent = 'DIRECT TEMPS RÉEL';
                }
            }

            if (!data) return;

            this.liveTrains = data.trains || [];
            TrainMap.updateTrains(this.liveTrains);
            if (window.Disruptions) Disruptions.updateFromTrains(this.liveTrains);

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

        if (elTotal) elTotal.textContent = stats.total_trains != null ? stats.total_trains : '--';
        if (elPunctuality) elPunctuality.textContent = `${stats.punctuality_rate != null ? stats.punctuality_rate : 0}%`;
        if (elDelayed) elDelayed.textContent = stats.delayed_trains != null ? stats.delayed_trains : '0';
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

document.addEventListener('DOMContentLoaded', () => {
    window.App.init();
});
