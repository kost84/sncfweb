/*
 * VOIE WEB - boards.js
 * Gestion du panneau d'affichage des départs et arrivées en gare
 */

const Boards = {
    currentUIC: '87686006', // Gare de Lyon par défaut
    currentStationName: 'Paris - Gare de Lyon',
    currentTab: 'departures', // 'departures' ou 'arrivals'
    timetableData: null,
    refreshInterval: null,

    init() {
        const bv = document.getElementById('boardView');
        if (bv) bv.dataset.mode = this.currentTab;
        this.startClock();
        this.bindEvents();
        this.loadStationTimetable(this.currentUIC, this.currentStationName);

        // Actualisation automatique toutes les 30 secondes
        this.refreshInterval = setInterval(() => {
            if (this.currentUIC) {
                this.loadStationTimetable(this.currentUIC, this.currentStationName, true);
            }
        }, 30000);
    },

    startClock() {
        const clockEl = document.getElementById('liveClock');
        const update = () => {
            const now = new Date();
            const h = String(now.getHours()).padStart(2, '0');
            const m = String(now.getMinutes()).padStart(2, '0');
            const s = String(now.getSeconds()).padStart(2, '0');
            if (clockEl) {
                clockEl.textContent = `${h}:${m}:${s}`;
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
    },

    async loadStationTimetable(uic, stationName, silent = false) {
        this.currentUIC = uic;
        if (stationName) {
            this.currentStationName = stationName;
            document.getElementById('boardStationName').textContent = stationName;
            document.getElementById('boardStationUIC').textContent = `UIC: ${uic}`;
        }
        if (window.App && window.App.updateFavoriteButton) {
            window.App.updateFavoriteButton(uic);
        }

        const tbody = document.getElementById('boardTableBody');
        if (!silent && tbody) {
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Chargement des données en temps réel...</td></tr>`;
        }

        try {
            let data = null;
            let fromSnapshot = false;
            if (!window.App || !window.App.isStaticHost) {
                try {
                    const resp = await fetch(`/api/stations/${uic}/timetable`);
                    if (resp.ok) data = await resp.json();
                } catch (e) {
                    // Repli autonome
                }
            }

            // Mode statique (GitHub Pages ou repli local) : horaires réels du snapshot, jamais inventés
            if (!data) {
                fromSnapshot = true;
                data = await this.loadSnapshotTimetable(uic);
                if (!data) {
                    this.timetableData = null;
                    document.getElementById('countDepartures').textContent = 0;
                    document.getElementById('countArrivals').textContent = 0;
                    document.getElementById('boardSyncTime').textContent = '';
                    if (tbody) {
                        tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Horaires indisponibles en mode démo</td></tr>`;
                    }
                    return;
                }
                data = { station: { uic: data.uic, name: data.name }, departures: data.departures || [], arrivals: data.arrivals || [] };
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
            const snapT = fromSnapshot
                ? ((this.snapshotTimetables && this.snapshotTimetables.generated_at) || (window.App && window.App.snapshotTime))
                : null;
            document.getElementById('boardSyncTime').textContent = snapT
                ? `Données du ${window.App.formatSnapshotTime(snapT)}`
                : `Mis à jour à ${new Date().toLocaleTimeString('fr-FR')}`;

            this.renderTable();
        } catch (err) {
            console.error('Erreur chargement horaires:', err);
            if (tbody) {
                const safeErr = this.escapeHtml(err && err.message ? err.message : 'erreur inconnue');
                tbody.innerHTML = `<tr><td colspan="6" class="loading-cell loading-error">Impossible de charger les horaires en direct pour cette gare (${safeErr})</td></tr>`;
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
            
            let statusBadge = '';
            if (isCancelled) {
                statusBadge = `<span class="status-badge cancelled">Supprimé</span>`;
            } else if (isDelayed) {
                statusBadge = `<span class="status-badge delayed">Retard +${delayMin} min</span>`;
            } else if (delayMin < 0) {
                statusBadge = `<span class="status-badge on-time">Avance ${-delayMin} min</span>`;
            } else {
                statusBadge = `<span class="status-badge on-time">À l'heure</span>`;
            }

            // Affichage de la voie / quai
            const trackHtml = p.track 
                ? `<span class="track-box">${this.escapeHtml(p.track)}</span>`
                : `<span class="track-empty">--</span>`;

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

            html += `
                <tr class="board-row ${isCancelled ? 'row-cancelled' : ''}">
                    <td class="col-time"><div class="time-box">${timeHtml}</div></td>
                    <td class="col-train">N° ${safeTrainNum}</td>
                    <td class="col-type"><span class="type-pill ${safeTypeClass}">${safeTypeText}</span></td>
                    <td class="col-dest">${this.escapeHtml(stationTarget)}</td>
                    <td class="col-track">${trackHtml}</td>
                    <td class="col-status">${statusBadge}</td>
                </tr>
            `;
        });

        tbody.innerHTML = html;
    },

    // Horaires réels issus du snapshot (data/timetables.json) pour GitHub Pages.
    // Aucune donnée n'est inventée : si la gare est absente, on renvoie null.
    async loadSnapshotTimetable(uic) {
        if (!this.snapshotTimetables) {
            try {
                const resp = await fetch(`data/timetables.json?t=${Math.floor(Date.now() / 120000)}`);
                if (resp.ok) this.snapshotTimetables = await resp.json();
            } catch (e) { /* indisponible */ }
            if (!this.snapshotTimetables) this.snapshotTimetables = { stations: {} };
            setTimeout(() => { this.snapshotTimetables = null; }, 120000);
        }
        const st = this.snapshotTimetables.stations || {};
        const key = String(uic).split(',').find(u => st[u.trim()]);
        return key ? st[key.trim()] : null;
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
