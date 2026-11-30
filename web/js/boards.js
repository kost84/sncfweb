/**
 * SNCFWeb - boards.js
 * Agent 1 : Gestion du panneau d'affichage des départs et arrivées en gare
 */

const Boards = {
    currentUIC: '87686006', // Gare de Lyon par défaut
    currentStationName: 'Paris - Gare de Lyon',
    currentTab: 'departures', // 'departures' ou 'arrivals'
    timetableData: null,
    refreshInterval: null,

    init() {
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
                tabDep.classList.add('active');
                tabArr.classList.remove('active');
                document.getElementById('thDestination').textContent = 'Destination';
                this.renderTable();
            });

            tabArr.addEventListener('click', () => {
                this.currentTab = 'arrivals';
                tabArr.classList.add('active');
                tabDep.classList.remove('active');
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

        const tbody = document.getElementById('boardTableBody');
        if (!silent && tbody) {
            tbody.innerHTML = `<tr><td colspan="6" class="loading-cell">Chargement des données en temps réel...</td></tr>`;
        }

        try {
            let data = null;
            if (!window.App || !window.App.isStaticHost) {
                try {
                    const resp = await fetch(`/api/stations/${uic}/timetable`);
                    if (resp.ok) data = await resp.json();
                } catch (e) {
                    // Repli autonome
                }
            }

            // Génération dynamique des départs/arrivées si environnement statique (GitHub Pages)
            if (!data) {
                data = this.synthesizeTimetable(uic);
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
            document.getElementById('boardSyncTime').textContent = `Mis à jour à ${new Date().toLocaleTimeString('fr-FR')}`;

            this.renderTable();
        } catch (err) {
            console.error('Erreur chargement horaires:', err);
            if (tbody) {
                tbody.innerHTML = `<tr><td colspan="6" class="loading-cell" style="color:#f87171;">Impossible de charger les horaires en direct pour cette gare (${err.message})</td></tr>`;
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
            const isDelayed = p.delay_minutes > 0;
            
            let statusBadge = '';
            if (isCancelled) {
                statusBadge = `<span class="status-badge cancelled">Supprimé</span>`;
            } else if (isDelayed) {
                statusBadge = `<span class="status-badge delayed">Retard +${p.delay_minutes} min</span>`;
            } else if (p.delay_minutes < 0) {
                statusBadge = `<span class="status-badge on-time">Avance ${-p.delay_minutes} min</span>`;
            } else {
                statusBadge = `<span class="status-badge on-time">À l'heure</span>`;
            }

            // Affichage de la voie / quai
            const trackHtml = p.track 
                ? `<span class="track-box">${p.track}</span>`
                : `<span class="track-empty">--</span>`;

            // Destination ou Origine
            const stationTarget = this.currentTab === 'departures' 
                ? (p.dest_name || `Gare ${p.dest_uic}`)
                : (p.origin_name || `Gare ${p.origin_uic}`);

            // Heure estimée si retard
            let timeHtml = `<span class="time-scheduled">${p.scheduled_time}</span>`;
            if (isDelayed) {
                timeHtml += ` <span class="time-estimated">${p.estimated_time}</span>`;
            }

            html += `
                <tr class="board-row ${isCancelled ? 'row-cancelled' : ''}">
                    <td class="col-time"><div class="time-box">${timeHtml}</div></td>
                    <td class="col-train">N° ${p.train_number}</td>
                    <td class="col-type"><span class="type-pill ${p.type}">${p.type}</span></td>
                    <td class="col-dest">${this.escapeHtml(stationTarget)}</td>
                    <td class="col-track">${trackHtml}</td>
                    <td class="col-status">${statusBadge}</td>
                </tr>
            `;
        });

        tbody.innerHTML = html;
    },

    // Synthèse autonome pour GitHub Pages (sans backend serveur)
    synthesizeTimetable(uic) {
        const now = new Date();
        const baseMin = now.getMinutes();
        const baseHour = now.getHours();
        const trains = (window.App && window.App.liveTrains) ? window.App.liveTrains : [];

        const departures = [];
        const arrivals = [];
        const sampleTracks = ['1', '2', '3', '7', '12', 'A', 'C', 'G'];

        for (let i = 0; i < 14; i++) {
            const minOffset = i * 6 - 8;
            const d = new Date(now.getTime() + minOffset * 60000);
            const hh = String(d.getHours()).padStart(2, '0');
            const mm = String(d.getMinutes()).padStart(2, '0');
            const timeStr = `${hh}:${mm}`;

            const refTrain = trains[i % (trains.length || 1)] || {
                train_number: 6200 + i * 15,
                product: 'TGV',
                origin_name: 'Paris-Gare-de-Lyon',
                dest_name: 'Marseille-Saint-Charles',
                delay_minutes: (i % 5 === 0) ? 12 : 0
            };

            const delay = (i % 4 === 1) ? 5 : ((i % 7 === 0) ? 20 : 0);
            const estDate = new Date(d.getTime() + delay * 60000);
            const estTime = `${String(estDate.getHours()).padStart(2, '0')}:${String(estDate.getMinutes()).padStart(2, '0')}`;

            departures.push({
                train_number: refTrain.train_number,
                type: refTrain.product || 'TER',
                dest_name: refTrain.dest_name || 'Destination Régionale',
                dest_uic: '87000000',
                scheduled_time: timeStr,
                estimated_time: estTime,
                delay_minutes: delay,
                is_cancelled: (i === 11),
                track: sampleTracks[i % sampleTracks.length]
            });

            arrivals.push({
                train_number: refTrain.train_number + 1,
                type: refTrain.product || 'TGV',
                origin_name: refTrain.origin_name || 'Gare Provenance',
                origin_uic: '87000000',
                scheduled_time: timeStr,
                estimated_time: estTime,
                delay_minutes: delay,
                is_cancelled: false,
                track: sampleTracks[(i + 2) % sampleTracks.length]
            });
        }

        return {
            station: { uic: uic, name: this.currentStationName || 'Gare Principale' },
            departures,
            arrivals
        };
    },

    escapeHtml(text) {
        if (!text) return '';
        const div = document.createElement('div');
        div.textContent = text;
        return div.innerHTML;
    }
};
