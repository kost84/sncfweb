/**
 * VOIE WEB - disruptions.js
 * Vue Info-trafic & Perturbations en direct (retards, suppressions, axes et ponctualité par type)
 */
(function (global) {
    'use strict';

    const CATEGORY_META = [
        { key: 'TGV', label: 'TGV INOUI / OUIGO', color: '#e11d64' },
        { key: 'TER', label: 'TER Régional', color: '#0ea5e9' },
        { key: 'INTERCITES', label: 'Intercités', color: '#a855f7' },
        { key: 'TRANSILIEN', label: 'RER / Transilien', color: '#14b8a6' },
        { key: 'EUROSTAR', label: 'Eurostar / Lyria', color: '#eab308' }
    ];

    const Disruptions = {
        allTrains: [],
        severityFilter: 'all', // 'all' | 'cancelled' | 'delay15' | 'delay3'
        typeFilter: 'ALL',

        init() {
            this.bindEvents();
        },

        bindEvents() {
            document.querySelectorAll('.disr-severity-chip').forEach(btn => {
                btn.addEventListener('click', () => {
                    document.querySelectorAll('.disr-severity-chip').forEach(b => {
                        b.classList.remove('active');
                        b.setAttribute('aria-pressed', 'false');
                    });
                    btn.classList.add('active');
                    btn.setAttribute('aria-pressed', 'true');
                    this.severityFilter = btn.dataset.severity || 'all';
                    this.renderTable();
                });
            });

            const typeSel = document.getElementById('disrTypeSelect');
            if (typeSel) {
                typeSel.addEventListener('change', () => {
                    this.typeFilter = typeSel.value || 'ALL';
                    this.renderTable();
                });
            }

            const tbody = document.getElementById('disruptionsTableBody');
            if (tbody) {
                tbody.addEventListener('click', (e) => {
                    const btn = e.target.closest('.disr-train-btn');
                    if (btn && btn.dataset.train && global.TrainMap) {
                        TrainMap.focusTrainByNumber(btn.dataset.train);
                    }
                });
            }

            const shareBtn = document.getElementById('btnShareDisruptions');
            if (shareBtn) {
                shareBtn.addEventListener('click', () => {
                    if (global.App && App.copyShareLink) {
                        App.copyShareLink({ vue: 'perturbations' }, shareBtn);
                    }
                });
            }
        },

        updateFromTrains(trains) {
            this.allTrains = Array.isArray(trains) ? trains : [];
            const total = this.allTrains.length;

            let cancelled = 0;
            let majorDelay = 0;
            let minorDelay = 0;
            let onTime = 0;

            for (const t of this.allTrains) {
                if (t.is_cancelled) cancelled++;
                else if (t.delay_minutes > 15) majorDelay++;
                else if (t.delay_minutes > 3) minorDelay++;
                else onTime++;
            }

            const incidentTotal = cancelled + majorDelay + minorDelay;
            const badge = document.getElementById('disruptionsBadge');
            if (badge) {
                badge.textContent = String(incidentTotal);
                badge.hidden = incidentTotal === 0;
            }

            const elCanc = document.getElementById('disrCancelledCount');
            const elMaj = document.getElementById('disrMajorDelayCount');
            const elMin = document.getElementById('disrMinorDelayCount');
            const elPunc = document.getElementById('disrPunctuality');
            const elUpd = document.getElementById('disruptionsUpdated');

            if (elCanc) elCanc.textContent = String(cancelled);
            if (elMaj) elMaj.textContent = String(majorDelay);
            if (elMin) elMin.textContent = String(minorDelay);
            if (elPunc) {
                const rate = total > 0 ? Math.round((onTime / total) * 1000) / 10 : 100;
                elPunc.textContent = `${rate}%`;
            }
            if (elUpd) {
                const tStr = (global.LiveSNCF && LiveSNCF.formatParisTime)
                    ? LiveSNCF.formatParisTime(new Date())
                    : new Date().toLocaleTimeString('fr-FR', { timeZone: 'Europe/Paris', hour12: false });
                elUpd.textContent = `Analyse temps réel sur ${total} trains en circulation (${tStr} Paris)`;
            }

            this.renderCategoryBars();
            this.renderImpactedAxes();
            this.renderTable();
        },

        renderCategoryBars() {
            const container = document.getElementById('disrCategoryBars');
            if (!container) return;

            const buckets = {};
            CATEGORY_META.forEach(c => { buckets[c.key] = { total: 0, onTime: 0, delayed: 0 }; });

            for (const t of this.allTrains) {
                const b = buckets[t.product];
                if (!b) continue;
                b.total++;
                if (!t.is_cancelled && t.delay_minutes <= 3) b.onTime++;
                else b.delayed++;
            }

            let html = '';
            CATEGORY_META.forEach(c => {
                const b = buckets[c.key];
                if (b.total === 0) return;
                const pct = Math.round((b.onTime / b.total) * 1000) / 10;
                html += `
                    <div class="category-bar-row">
                        <div class="category-bar-head">
                            <span>${this.escapeHtml(c.label)}</span>
                            <span class="category-bar-meta">${pct}% à l'heure (${b.delayed} perturbés / ${b.total})</span>
                        </div>
                        <div class="category-bar-track">
                            <div class="category-bar-fill" style="width: ${pct}%; background: ${c.color};"></div>
                        </div>
                    </div>
                `;
            });
            container.innerHTML = html || '<div class="disr-empty">Aucune donnée de catégorie disponible.</div>';
        },

        renderImpactedAxes() {
            const container = document.getElementById('disrImpactedAxes');
            if (!container) return;

            const axes = new Map();
            for (const t of this.allTrains) {
                if (!t.is_cancelled && t.delay_minutes <= 3) continue;
                const a = String(t.origin_name || 'Inconnu').trim();
                const b = String(t.dest_name || 'Inconnu').trim();
                const key = a < b ? `${a} ↔ ${b}` : `${b} ↔ ${a}`;
                let entry = axes.get(key);
                if (!entry) {
                    entry = { route: key, count: 0, cancelled: 0, maxDelay: 0 };
                    axes.set(key, entry);
                }
                entry.count++;
                if (t.is_cancelled) entry.cancelled++;
                if (t.delay_minutes > entry.maxDelay) entry.maxDelay = t.delay_minutes;
            }

            const top = Array.from(axes.values())
                .sort((x, y) => (y.count - x.count) || (y.maxDelay - x.maxDelay))
                .slice(0, 6);

            if (top.length === 0) {
                container.innerHTML = '<div class="disr-empty">Trafic fluide sur l\'ensemble des axes.</div>';
                return;
            }

            container.innerHTML = top.map(ax => {
                const detail = ax.cancelled > 0
                    ? `${ax.count} trains (${ax.cancelled} suppr.)`
                    : `${ax.count} trains (max +${ax.maxDelay}m)`;
                return `
                    <div class="impacted-axis-row">
                        <span class="impacted-axis-route" title="${this.escapeHtml(ax.route)}">${this.escapeHtml(ax.route)}</span>
                        <span class="impacted-axis-badge">${this.escapeHtml(detail)}</span>
                    </div>
                `;
            }).join('');
        },

        renderTable() {
            const tbody = document.getElementById('disruptionsTableBody');
            if (!tbody) return;

            const filtered = this.allTrains.filter(t => {
                if (this.typeFilter !== 'ALL' && t.product !== this.typeFilter) return false;
                if (this.severityFilter === 'cancelled') return !!t.is_cancelled;
                if (this.severityFilter === 'delay15') return !t.is_cancelled && t.delay_minutes > 15;
                if (this.severityFilter === 'delay3') return !t.is_cancelled && t.delay_minutes > 3 && t.delay_minutes <= 15;
                return !!t.is_cancelled || t.delay_minutes > 3;
            });

            filtered.sort((a, b) => {
                if (a.is_cancelled !== b.is_cancelled) return a.is_cancelled ? -1 : 1;
                return (b.delay_minutes - a.delay_minutes) || String(a.train_number).localeCompare(String(b.train_number));
            });

            const rows = filtered.slice(0, 120);
            if (rows.length === 0) {
                tbody.innerHTML = '<tr><td colspan="5" class="disr-empty">Aucun train perturbé ne correspond à ces critères.</td></tr>';
                return;
            }

            tbody.innerHTML = rows.map(t => {
                const num = this.escapeHtml(t.train_number);
                const typeClass = String(t.product || '').replace(/[^A-Za-z0-9_-]/g, '');
                const typeLabel = this.escapeHtml(t.product || 'TRAIN');
                const route = `${this.escapeHtml(t.origin_name)} → ${this.escapeHtml(t.dest_name)}`;
                const nextStop = t.next_stop_name
                    ? `${this.escapeHtml(t.next_stop_name)}${t.next_stop_time ? ` (${this.escapeHtml(t.next_stop_time)})` : ''}${t.next_stop_track ? ` • V.${this.escapeHtml(t.next_stop_track)}` : ''}`
                    : '--';
                const badgeCls = t.is_cancelled ? 'cancelled' : 'delayed';
                const impact = this.escapeHtml(t.status_text || '');
                return `
                    <tr>
                        <td><button type="button" class="disr-train-btn" data-train="${num}" title="Localiser le train ${num} sur la carte">N° ${num}</button></td>
                        <td><span class="type-pill ${typeClass}">${typeLabel}</span></td>
                        <td>${route}</td>
                        <td>${nextStop}</td>
                        <td><span class="status-badge ${badgeCls}">${impact}</span></td>
                    </tr>
                `;
            }).join('');
        },

        escapeHtml(text) {
            if (text === null || text === undefined) return '';
            const div = document.createElement('div');
            div.textContent = String(text);
            return div.innerHTML.replace(/"/g, '&quot;').replace(/'/g, '&#39;');
        }
    };

    global.Disruptions = Disruptions;
})(window);
