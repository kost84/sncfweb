/*
 * VOIE WEB - boards.js
 * Panneau d'affichage des départs et arrivées en gare (100% temps réel & heure de France)
 */

const Boards = {
    currentUIC: '87686006', // Gare de Lyon par défaut
    currentStationName: 'Paris - Gare de Lyon',
    currentTab: 'departures', // 'departures' ou 'arrivals'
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

    bindEvents() {
        const tabDep = document.getElementById('tabDepartures');
        const tabArr = document.getElementById('tabArrivals');

        if (tabDep && tabArr) {
            tabDep.addEventListener('click', () => {
                this.currentTab = 'departures';
                const bv = document.getElementById('boardView');
                if (bv) bv.dataset.mode = 'departures';
                tabDep.classList.add('active');
                tabDep.setAttribute('aria-selected', 'true');
                tabArr.classList.remove('active');
                tabArr.setAttribute('aria-selected', 'false');
                document.getElementById('thDestination').textContent = 'Destination';
                this.renderTable();
            });

            tabArr.addEventListener('click', () => {
                this.currentTab = 'arrivals';
                const bv = document.getElementById('boardView');
                if (bv) bv.dataset.mode = 'arrivals';
                tabArr.classList.add('active');
                tabArr.setAttribute('aria-selected', 'true');
                tabDep.classList.remove('active');
                tabDep.setAttribute('aria-selected', 'false');
                document.getElementById('thDestination').textContent = 'Provenance';
                this.renderTable();
            });
        }

        const tbody = document.getElementById('boardTableBody');
        if (tbody) {
            tbody.addEventListener('click', (e) => {
                const btn = e.target.closest('.board-train-link');
                if (btn && btn.dataset.train && window.TrainMap) {
                    TrainMap.focusTrainByNumber(btn.dataset.train);
                }
            });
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

        let html = '';
        passages.forEach(p => {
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
