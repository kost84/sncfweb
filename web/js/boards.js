/*
 * VOIE WEB - boards.js
 * Panneau d'affichage des départs et arrivées en gare (100% temps réel & heure de France)
 */

const Boards = {
    currentUIC: '87686006', // Gare de Lyon par défaut
    currentStationName: 'Paris - Gare de Lyon',
    currentTab: 'departures', // 'departures' ou 'arrivals'
    filterType: 'ALL',
    filterSector: 'ALL',
    filterQuery: '',
    kioskMode: false,
    kioskAutoSwap: false,
    kioskSwapInterval: null,
    kioskFullscreenRequested: false,
    timetableData: null,
    refreshInterval: null,
    requestSeq: 0,

    init() {
        const bv = document.getElementById('boardView');
        if (bv) bv.dataset.mode = this.currentTab;
        this.startClock();
        this.bindEvents();
        this.loadStationTimetable(this.currentUIC, this.currentStationName);

        // Actualisation automatique temps réel toutes les 30 secondes
        this.refreshInterval = setInterval(() => {
            if (this.currentUIC) {
                this.loadStationTimetable(this.currentUIC, this.currentStationName, true);
            }
        }, 30000);
    },

    startClock() {
        const clockEl = document.getElementById('liveClock');
        const update = () => {
            if (!clockEl) return;
            if (window.LiveSNCF && LiveSNCF.formatParisTime) {
                clockEl.textContent = LiveSNCF.formatParisTime(new Date());
            } else {
                clockEl.textContent = new Date().toLocaleTimeString('fr-FR', {
                    timeZone: 'Europe/Paris',
                    hour12: false
                });
            }
        };
        update();
        setInterval(update, 1000);
    },

    syncBoardURL() {
        if (!window.App || !App.syncURL) return;
        const primaryUIC = App.normalizeFavKey
            ? App.normalizeFavKey(this.currentUIC)
            : String(this.currentUIC || '').split(',')[0].trim();
        App.syncURL({
            gare: primaryUIC,
            tab: this.currentTab !== 'departures' ? this.currentTab : null,
            kiosk: this.kioskMode ? '1' : null
        });
    },

    setTab(tabName, syncUrl = true) {
        const mode = tabName === 'arrivals' ? 'arrivals' : 'departures';
        this.currentTab = mode;

        const bv = document.getElementById('boardView');
        if (bv) bv.dataset.mode = mode;

        const tabDep = document.getElementById('tabDepartures');
        const tabArr = document.getElementById('tabArrivals');
        if (tabDep) {
            tabDep.classList.toggle('active', mode === 'departures');
            tabDep.setAttribute('aria-selected', String(mode === 'departures'));
        }
        if (tabArr) {
            tabArr.classList.toggle('active', mode === 'arrivals');
            tabArr.setAttribute('aria-selected', String(mode === 'arrivals'));
        }

        const thDest = document.getElementById('thDestination');
        if (thDest) {
            thDest.textContent = mode === 'arrivals' ? 'Provenance' : 'Destination';
        }

        this.renderTable();
        if (syncUrl && window.App && App.currentView === 'board') {
            this.syncBoardURL();
        }
    },

    resetFilters() {
        this.filterType = 'ALL';
        this.filterSector = 'ALL';
        this.filterQuery = '';

        document.querySelectorAll('.board-filter-chip[data-board-type]').forEach(btn => {
            const active = btn.dataset.boardType === 'ALL';
            btn.classList.toggle('active', active);
            btn.setAttribute('aria-pressed', String(active));
        });
        document.querySelectorAll('.board-sector-chip[data-sector]').forEach(btn => {
            const active = btn.dataset.sector === 'ALL';
            btn.classList.toggle('active', active);
            btn.setAttribute('aria-pressed', String(active));
        });

        const input = document.getElementById('boardQuickFilter');
        if (input) input.value = '';
        this.renderTable();
    },

    bindEvents() {
        const tabDep = document.getElementById('tabDepartures');
        const tabArr = document.getElementById('tabArrivals');
        if (tabDep) tabDep.addEventListener('click', () => this.setTab('departures'));
        if (tabArr) tabArr.addEventListener('click', () => this.setTab('arrivals'));

        document.querySelectorAll('.board-filter-chip[data-board-type]').forEach(btn => {
            btn.addEventListener('click', () => {
                this.filterType = btn.dataset.boardType || 'ALL';
                document.querySelectorAll('.board-filter-chip[data-board-type]').forEach(b => {
                    const active = b === btn;
                    b.classList.toggle('active', active);
                    b.setAttribute('aria-pressed', String(active));
                });
                this.renderTable();
            });
        });

        document.querySelectorAll('.board-sector-chip[data-sector]').forEach(btn => {
            btn.addEventListener('click', () => {
                this.filterSector = btn.dataset.sector || 'ALL';
                document.querySelectorAll('.board-sector-chip[data-sector]').forEach(b => {
                    const active = b === btn;
                    b.classList.toggle('active', active);
                    b.setAttribute('aria-pressed', String(active));
                });
                this.renderTable();
            });
        });

        const quickInput = document.getElementById('boardQuickFilter');
        if (quickInput) {
            quickInput.addEventListener('input', (e) => {
                this.filterQuery = e.target.value.trim();
                this.renderTable();
            });
        }

        const btnShare = document.getElementById('btnShareStation');
        if (btnShare) {
            btnShare.addEventListener('click', () => {
                if (window.App && App.copyShareLink) {
                    const primaryUIC = App.normalizeFavKey
                        ? App.normalizeFavKey(this.currentUIC)
                        : String(this.currentUIC || '').split(',')[0].trim();
                    App.copyShareLink({
                        gare: primaryUIC,
                        tab: this.currentTab !== 'departures' ? this.currentTab : null,
                        kiosk: this.kioskMode ? '1' : null
                    }, btnShare);
                }
            });
        }

        const btnKiosk = document.getElementById('btnKioskMode');
        if (btnKiosk) btnKiosk.addEventListener('click', () => this.enterKioskMode());

        const btnExitKiosk = document.getElementById('btnExitKiosk');
        if (btnExitKiosk) btnExitKiosk.addEventListener('click', () => this.exitKioskMode());

        const btnAutoSwap = document.getElementById('btnKioskAutoSwap');
        if (btnAutoSwap) btnAutoSwap.addEventListener('click', () => this.toggleKioskAutoSwap());

        document.addEventListener('fullscreenchange', () => {
            if (this.kioskFullscreenRequested && !document.fullscreenElement) {
                this.kioskFullscreenRequested = false;
                if (this.kioskMode) {
                    this.exitKioskMode(false);
                }
            }
        });

        const tbody = document.getElementById('boardTableBody');
        if (tbody) {
            tbody.addEventListener('click', (e) => {
                const resetBtn = e.target.closest('.btn-reset-board-filters');
                if (resetBtn) {
                    this.resetFilters();
                    return;
                }
                const btn = e.target.closest('.board-train-link');
                if (btn && btn.dataset.train && window.TrainMap) {
                    TrainMap.focusTrainByNumber(btn.dataset.train);
                }
            });
        }
    },

    isBanlieuePassage(p) {
        if (!p) return false;
        if (p.type === 'TRANSILIEN') return true;
        const sub = String(p.sub_station || '').toLowerCase();
        return sub.includes('banlieue') || sub.includes('rer') || sub.includes('souterraine');
    },

    updateSectorVisibility() {
        const sectorGroup = document.getElementById('boardSectorGroup');
        if (!sectorGroup || !this.timetableData) return;

        const all = []
            .concat(Array.isArray(this.timetableData.departures) ? this.timetableData.departures : [])
            .concat(Array.isArray(this.timetableData.arrivals) ? this.timetableData.arrivals : []);

        let hasGL = false;
        let hasBanlieue = false;
        for (const p of all) {
            if (this.isBanlieuePassage(p)) {
                hasBanlieue = true;
            } else if (p && ['TGV', 'OUIGO', 'INTERCITES', 'TER', 'EUROSTAR'].includes(p.type)) {
                hasGL = true;
            }
            if (hasGL && hasBanlieue) break;
        }

        const show = hasGL && hasBanlieue;
        sectorGroup.hidden = !show;
        if (!show && this.filterSector !== 'ALL') {
            this.filterSector = 'ALL';
            document.querySelectorAll('.board-sector-chip[data-sector]').forEach(btn => {
                const active = btn.dataset.sector === 'ALL';
                btn.classList.toggle('active', active);
                btn.setAttribute('aria-pressed', String(active));
            });
        }
    },

    enterKioskMode() {
        if (window.App && App.currentView !== 'board') {
            App.switchView('board', false);
        }
        this.kioskMode = true;
        this.kioskFullscreenRequested = false;
        document.body.classList.add('kiosk-mode');
        const kioskBar = document.getElementById('kioskBar');
        if (kioskBar) kioskBar.hidden = false;

        try {
            const el = document.documentElement;
            if (el && el.requestFullscreen && !document.fullscreenElement) {
                const p = el.requestFullscreen();
                if (p && typeof p.then === 'function') {
                    p.then(() => {
                        if (this.kioskMode) this.kioskFullscreenRequested = true;
                    }).catch(() => {});
                }
            }
        } catch (e) {
            // Repli mode CSS plein écran seul
        }
        this.syncBoardURL();
    },

    exitKioskMode(exitNativeFs = true) {
        if (!this.kioskMode && !document.body.classList.contains('kiosk-mode')) return;
        this.kioskMode = false;
        this.kioskFullscreenRequested = false;
        document.body.classList.remove('kiosk-mode');
        const kioskBar = document.getElementById('kioskBar');
        if (kioskBar) kioskBar.hidden = true;

        if (this.kioskSwapInterval) {
            clearInterval(this.kioskSwapInterval);
            this.kioskSwapInterval = null;
        }
        this.kioskAutoSwap = false;
        const swapBtn = document.getElementById('btnKioskAutoSwap');
        if (swapBtn) {
            swapBtn.classList.remove('active');
            swapBtn.setAttribute('aria-pressed', 'false');
        }

        if (exitNativeFs && document.fullscreenElement && document.exitFullscreen) {
            try {
                document.exitFullscreen().catch(() => {});
            } catch (e) {
                // Ignorer
            }
        }
        if (window.App && App.currentView === 'board') {
            this.syncBoardURL();
        }
    },

    toggleKioskAutoSwap() {
        this.kioskAutoSwap = !this.kioskAutoSwap;
        const swapBtn = document.getElementById('btnKioskAutoSwap');
        if (swapBtn) {
            swapBtn.classList.toggle('active', this.kioskAutoSwap);
            swapBtn.setAttribute('aria-pressed', String(this.kioskAutoSwap));
        }

        if (this.kioskSwapInterval) {
            clearInterval(this.kioskSwapInterval);
            this.kioskSwapInterval = null;
        }
        if (this.kioskAutoSwap) {
            this.kioskSwapInterval = setInterval(() => {
                const nextTab = this.currentTab === 'departures' ? 'arrivals' : 'departures';
                this.setTab(nextTab, false);
            }, 20000);
        }
    },

    async loadStationTimetable(uic, stationName, silent = false) {
        const reqId = ++this.requestSeq;
        if (window.LiveSNCF && LiveSNCF.ensureStationsLoaded) {
            await LiveSNCF.ensureStationsLoaded();
            if (reqId !== this.requestSeq) return;
        }
        const resolvedUIC = (window.LiveSNCF && LiveSNCF.resolveQueryUIC)
            ? LiveSNCF.resolveQueryUIC(uic)
            : uic;
        const safePathUIC = String(resolvedUIC).split(',').map(s => encodeURIComponent(s.trim())).filter(Boolean).join(',');

        this.currentUIC = resolvedUIC;
        if (stationName) {
            this.currentStationName = stationName;
            document.getElementById('boardStationName').textContent = stationName;
            document.getElementById('boardStationUIC').textContent = `UIC: ${String(resolvedUIC).split(',')[0]}`;
        }
        if (window.App && window.App.updateFavoriteButton) {
            window.App.updateFavoriteButton(resolvedUIC);
        }

        const tbody = document.getElementById('boardTableBody');
        if (!silent && tbody) {
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Chargement des données en temps réel...</td></tr>`;
        }

        try {
            let data = null;
            const tryBackend = !window.App || (!window.App.isStaticHost && window.App.backendAvailable);

            if (tryBackend) {
                try {
                    const resp = await fetch(`/api/stations/${safePathUIC}/timetable`, { cache: 'no-store' });
                    if (resp.ok) {
                        data = await resp.json();
                    } else if (resp.status === 404 && window.App) {
                        window.App.backendAvailable = false;
                    }
                } catch (e) {
                    // Repli direct vers l'API temps réel SNCF
                }
            }

            if (!data && window.LiveSNCF) {
                data = await LiveSNCF.fetchStationTimetable(resolvedUIC, stationName);
            }

            if (reqId !== this.requestSeq) return;
            if (!data) {
                throw new Error('Flux temps réel temporairement indisponible');
            }

            this.timetableData = data;

            if (this.currentStationName && !this.currentStationName.startsWith('Gare SNCF (')) {
                document.getElementById('boardStationName').textContent = this.currentStationName;
            } else if (data.station && data.station.name && !data.station.name.startsWith('Gare SNCF (')) {
                this.currentStationName = data.station.name;
                document.getElementById('boardStationName').textContent = data.station.name;
            }

            document.getElementById('countDepartures').textContent = data.departures ? data.departures.length : 0;
            document.getElementById('countArrivals').textContent = data.arrivals ? data.arrivals.length : 0;

            const parisNow = (window.LiveSNCF && LiveSNCF.formatParisTime)
                ? LiveSNCF.formatParisTime(new Date())
                : new Date().toLocaleTimeString('fr-FR', { timeZone: 'Europe/Paris', hour12: false });
            document.getElementById('boardSyncTime').textContent = `Mis à jour à ${parisNow} (Paris)`;

            this.updateSectorVisibility();
            this.renderTable();
        } catch (err) {
            if (reqId !== this.requestSeq) return;
            console.error('Erreur chargement horaires:', err);
            if (tbody) {
                const safeErr = this.escapeHtml(err && err.message ? err.message : 'erreur inconnue');
                tbody.innerHTML = `<tr><td colspan="6" class="loading-cell loading-error">Impossible de charger les horaires temps réel pour cette gare (${safeErr})</td></tr>`;
            }
        }
    },

    renderTable() {
        const tbody = document.getElementById('boardTableBody');
        if (!tbody) return;

        if (!this.timetableData) {
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Aucune donnée disponible.</td></tr>`;
            return;
        }

        const passages = this.currentTab === 'departures'
            ? this.timetableData.departures
            : this.timetableData.arrivals;

        if (!passages || passages.length === 0) {
            const label = this.currentTab === 'departures' ? 'départ' : 'arrivée';
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Aucun train au ${label} dans la prochaine fenêtre horaire.</td></tr>`;
            return;
        }

        const normStr = (s) => (window.App && App.normalizeSearchStr)
            ? App.normalizeSearchStr(s)
            : String(s || '').toLowerCase().trim();
        const qNorm = normStr(this.filterQuery);

        const filtered = passages.filter(p => {
            if (this.filterType !== 'ALL') {
                if (this.filterType === 'TGV') {
                    if (!['TGV', 'OUIGO', 'EUROSTAR'].includes(p.type)) return false;
                } else if (p.type !== this.filterType) {
                    return false;
                }
            }

            if (this.filterSector === 'BANLIEUE' && !this.isBanlieuePassage(p)) {
                return false;
            }
            if (this.filterSector === 'GL' && this.isBanlieuePassage(p)) {
                return false;
            }

            if (qNorm) {
                const target = this.currentTab === 'departures'
                    ? (p.dest_name || `Gare ${p.dest_uic || ''}`)
                    : (p.origin_name || `Gare ${p.origin_uic || ''}`);
                const haystack = normStr(`${target} ${p.train_number || ''} ${p.track || ''} ${p.sub_station || ''} ${p.type || ''} ${p.type_label || ''}`);
                if (!haystack.includes(qNorm)) return false;
            }

            return true;
        });

        if (filtered.length === 0) {
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Aucun train ne correspond aux filtres sélectionnés. <button type="button" class="hero-tool-btn btn-reset-board-filters">Réinitialiser les filtres</button></td></tr>`;
            return;
        }

        let html = '';
        filtered.forEach(p => {
            const isCancelled = p.status === 'CANCELLED';
            const delayMin = Number(p.delay_minutes) || 0;
            const isDelayed = delayMin > 0;
            const delayLabel = (window.LiveSNCF && LiveSNCF.formatDelayMinutes)
                ? LiveSNCF.formatDelayMinutes(delayMin)
                : `${delayMin} min`;

            let statusBadge = '';
            if (isCancelled) {
                const cancelText = this.escapeHtml(p.status_text || 'Supprimé');
                statusBadge = `<span class="status-badge cancelled">${cancelText}</span>`;
            } else if (isDelayed) {
                statusBadge = `<span class="status-badge delayed">Retard +${this.escapeHtml(delayLabel)}</span>`;
            } else if (delayMin < 0) {
                statusBadge = `<span class="status-badge on-time">Avance ${-delayMin} min</span>`;
            } else {
                statusBadge = `<span class="status-badge on-time">À l'heure</span>`;
            }

            // Affichage de la vraie voie / quai (sans jamais en inventer)
            const trackBox = p.track
                ? `<span class="track-box" title="Voie ${this.escapeHtml(p.track)}">${this.escapeHtml(p.track)}</span>`
                : `<span class="track-empty" title="Voie annoncée environ 20 min avant le départ">--</span>`;
            const subHall = p.sub_station
                ? `<span class="track-hall">${this.escapeHtml(p.sub_station)}</span>`
                : '';
            const trackHtml = `<div class="track-cell">${trackBox}${subHall}</div>`;

            // Destination ou Origine
            const stationTarget = this.currentTab === 'departures'
                ? (p.dest_name || `Gare ${p.dest_uic || ''}`)
                : (p.origin_name || `Gare ${p.origin_uic || ''}`);

            // Heure estimée si retard
            let timeHtml = `<span class="time-scheduled">${this.escapeHtml(p.scheduled_time)}</span>`;
            if (isDelayed) {
                timeHtml += ` <span class="time-estimated">${this.escapeHtml(p.estimated_time)}</span>`;
            }

            const safeTrainNum = this.escapeHtml(p.train_number);
            const safeTypeClass = String(p.type || '').replace(/[^A-Za-z0-9_-]/g, '');
            const safeTypeText = this.escapeHtml(p.type);
            const isTrackable = window.TrainMap && TrainMap.hasTrain && TrainMap.hasTrain(p.train_number);
            const trainCellHtml = isTrackable
                ? `<button type="button" class="board-train-link" data-train="${safeTrainNum}" title="Suivre le train ${safeTrainNum} sur la carte">N° ${safeTrainNum}</button>`
                : `N° ${safeTrainNum}`;

            html += `
                <tr class="board-row ${isCancelled ? 'row-cancelled' : ''}">
                    <td class="col-time"><div class="time-box">${timeHtml}</div></td>
                    <td class="col-train">${trainCellHtml}</td>
                    <td class="col-type"><span class="type-pill ${safeTypeClass}">${safeTypeText}</span></td>
                    <td class="col-dest">
                        <span class="dest-name">${this.escapeHtml(stationTarget)}</span>
                        <span class="mobile-train-num">${safeTypeText} &bull; N° ${safeTrainNum}</span>
                    </td>
                    <td class="col-track">${trackHtml}</td>
                    <td class="col-status">${statusBadge}</td>
                </tr>
            `;
        });

        tbody.innerHTML = html;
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

window.Boards = Boards;
