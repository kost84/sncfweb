/**
 * VOIE WEB - rail_corridors.js
 * Routage léger sur les principaux corridors ferroviaires français (LGV et grandes lignes)
 * pour courber les segments inter-gares > 25 km en mode navigateur direct.
 */
(function (global) {
    'use strict';

    const NODES = {
        paris_lyon: [48.8443, 2.3734],
        paris_bercy: [48.83917, 2.38278],
        paris_austerlitz: [48.8419, 2.3662],
        paris_montparnasse: [48.8412, 2.3205],
        paris_est: [48.8763, 2.359],
        paris_nord: [48.8809, 2.3553],
        paris_saint_lazare: [48.8767, 2.3252],
        massy_tgv: [48.72576, 2.26125],
        marne_la_vallee: [48.87, 2.7828],
        cdg_tgv: [49.0042, 2.5714],
        montereau: [48.37993, 2.94297],
        sens: [48.19786, 3.26783],
        laroche_migennes: [47.961, 3.51319],
        le_creusot_tgv: [46.76534, 4.49951],
        macon_loche_tgv: [46.28288, 4.77888],
        lyon: [45.7606, 4.8594],
        lyon_st_exupery: [45.72111, 5.07497],
        saint_etienne: [45.4433, 4.4001],
        valence_tgv: [44.99155, 4.9787],
        valence: [44.92805, 4.89327],
        avignon: [43.92159, 4.78608],
        aix_tgv: [43.45524, 5.31753],
        marseille: [43.3027, 5.3804],
        toulon: [43.12837, 5.92929],
        saint_raphael: [43.42356, 6.76908],
        cannes: [43.55384, 7.01968],
        nice: [43.7045, 7.2618],
        nimes: [43.83229, 4.36585],
        tarascon: [43.80133, 4.65721],
        arles: [43.68485, 4.63203],
        montpellier: [43.6047, 3.8805],
        sete: [43.41248, 3.69656],
        beziers: [43.33633, 3.21887],
        narbonne: [43.19039, 3.00591],
        perpignan: [42.6963, 2.8797],
        vendome_tgv: [47.82194, 1.02114],
        orleans: [47.9268, 1.90663],
        blois: [47.58544, 1.32382],
        tours: [47.3855, 0.7238],
        poitiers: [46.58228, 0.33324],
        niort: [46.31949, -0.45464],
        la_rochelle: [46.15269, -1.14531],
        angouleme: [45.65357, 0.16461],
        bordeaux: [44.8259, -0.5567],
        marmande: [44.50302, 0.16804],
        agen: [44.20831, 0.62093],
        montauban: [44.01439, 1.3415],
        toulouse: [43.61121, 1.45362],
        dax: [43.72047, -1.0503],
        bayonne: [43.4968, -1.47031],
        hendaye: [43.35313, -1.78172],
        tarbes: [43.23996, 0.06942],
        pau: [43.29176, -0.36963],
        vierzon: [47.2265, 2.05982],
        bourges: [47.09414, 2.39425],
        chateauroux: [46.80974, 1.69954],
        limoges: [45.83609, 1.26736],
        brive: [45.15262, 1.52866],
        carcassonne: [43.21803, 2.35182],
        chartres: [48.4482, 1.48131],
        le_mans: [47.9953, 0.1925],
        laval: [48.07621, -0.76091],
        rennes: [48.1035, -1.6723],
        saint_brieuc: [48.50758, -2.765],
        morlaix: [48.57797, -3.83251],
        brest: [48.38811, -4.4789],
        redon: [47.652, -2.08777],
        vannes: [47.66517, -2.75245],
        lorient: [47.7556, -3.36622],
        quimper: [47.99446, -4.0921],
        angers: [47.4647, -0.5567],
        nantes: [47.2173, -1.542],
        saint_nazaire: [47.28641, -2.2111],
        champagne_ardenne_tgv: [49.21481, 3.99463],
        reims: [49.25898, 4.02444],
        meuse_tgv: [48.97855, 5.27095],
        lorraine_tgv: [48.94777, 6.16984],
        metz: [49.1097, 6.177],
        thionville: [49.35393, 6.16954],
        toul: [48.67902, 5.88061],
        nancy: [48.6899, 6.1742],
        sarrebourg: [48.73808, 7.05285],
        saverne: [48.74446, 7.36208],
        strasbourg: [48.5851, 7.7345],
        colmar: [48.0732, 7.34697],
        mulhouse: [47.7428, 7.3432],
        belfort_tgv: [47.58594, 6.89769],
        troyes: [48.29607, 4.06528],
        chaumont: [48.10976, 5.1346],
        culmont: [47.81009, 5.44322],
        besancon: [47.24702, 6.022],
        besancon_tgv: [47.30736, 5.9532],
        dijon: [47.3236, 5.0272],
        chalon: [46.78161, 4.84345],
        macon: [46.30257, 4.82489],
        bourg_en_bresse: [46.20035, 5.21506],
        grenoble: [45.1913, 5.7145],
        chambery: [45.5713, 5.91955],
        annecy: [45.9016, 6.1215],
        creil: [49.26376, 2.46924],
        amiens: [49.89075, 2.31259],
        boulogne: [50.7157, 1.60964],
        calais: [50.95348, 1.85082],
        calais_frethun: [50.90122, 1.81089],
        haute_picardie_tgv: [49.85918, 2.8319],
        arras: [50.28667, 2.78194],
        lille: [50.6366, 3.0705],
        dunkerque: [51.03047, 2.36896],
        saint_quentin: [49.84005, 3.29701],
        mantes: [48.98984, 1.70337],
        rouen: [49.4491, 1.0939],
        le_havre: [49.493, 0.12568],
        evreux: [49.01875, 1.14963],
        lisieux: [49.1383, 0.23114],
        caen: [49.1764, -0.3475],
        cherbourg: [49.6335, -1.62152],
        montargis: [47.9961, 2.7423],
        nevers: [46.98728, 3.15074],
        moulins: [46.56135, 3.33884],
        clermont_ferrand: [45.77895, 3.10054],
        ales: [44.12783, 4.08495]
    };

    const CURVES = {
        paris_lyon_le_creusot_tgv: [[48.6508, 2.5372], [48.423, 2.985], [48.167, 3.321], [47.782, 4.053], [47.214, 4.298]],
        le_creusot_tgv_macon_loche_tgv: [[46.612, 4.634], [46.431, 4.712]],
        macon_loche_tgv_lyon: [[46.035, 4.887], [45.864, 4.896]],
        lyon_valence_tgv: [[45.621, 4.954], [45.342, 4.982]],
        valence_tgv_avignon: [[44.685, 4.862], [44.385, 4.764], [44.148, 4.812]],
        avignon_aix_tgv: [[43.782, 5.034], [43.582, 5.241]],
        aix_tgv_marseille: [[43.398, 5.342], [43.332, 5.371]],
        marseille_toulon: [[43.292, 5.568], [43.195, 5.714], [43.134, 5.823]],
        cannes_nice: [[43.568, 7.085], [43.582, 7.124], [43.654, 7.195]],
        massy_tgv_vendome_tgv: [[48.562, 2.012], [48.092, 1.254]],
        vendome_tgv_tours: [[47.512, 0.812], [47.412, 0.741]],
        tours_poitiers: [[47.214, 0.654], [46.812, 0.542]],
        poitiers_angouleme: [[46.352, 0.285], [46.035, 0.214]],
        angouleme_bordeaux: [[45.482, -0.054], [45.124, -0.285], [44.895, -0.534]],
        paris_nord_haute_picardie_tgv: [[49.025, 2.454], [49.452, 2.712]],
        haute_picardie_tgv_lille: [[50.154, 2.985], [50.452, 3.085]],
        paris_est_champagne_ardenne_tgv: [[48.912, 2.654], [49.012, 2.954], [49.054, 3.212], [49.124, 3.654]],
        champagne_ardenne_tgv_meuse_tgv: [[49.154, 4.312], [49.072, 4.654], [49.025, 4.954]],
        meuse_tgv_lorraine_tgv: [[48.962, 5.512], [48.954, 5.854]],
        lorraine_tgv_sarrebourg: [[48.885, 6.754], [48.812, 6.954]],
        sarrebourg_saverne: [[48.785, 7.214]],
        saverne_strasbourg: [[48.712, 7.454], [48.654, 7.612]],
        massy_tgv_le_mans: [[48.562, 2.012], [48.241, 1.054], [48.064, 0.552]],
        le_mans_laval: [[48.032, -0.215]],
        laval_rennes: [[48.112, -1.214]]
    };

    function haversineKm(lat1, lon1, lat2, lon2) {
        const R = 6371.0;
        const dLat = (lat2 - lat1) * Math.PI / 180;
        const dLon = (lon2 - lon1) * Math.PI / 180;
        const a = Math.sin(dLat / 2) ** 2 +
            Math.cos(lat1 * Math.PI / 180) * Math.cos(lat2 * Math.PI / 180) * Math.sin(dLon / 2) ** 2;
        return R * 2 * Math.atan2(Math.sqrt(a), Math.sqrt(1 - a));
    }

    const GRAPH = {};
    Object.keys(NODES).forEach(k => { GRAPH[k] = []; });

    function addLink(a, b, factor = 1.0) {
        if (!NODES[a] || !NODES[b]) return;
        const d = haversineKm(NODES[a][0], NODES[a][1], NODES[b][0], NODES[b][1]) * factor;
        GRAPH[a].push({ to: b, dist: d });
        GRAPH[b].push({ to: a, dist: d });
    }
    function addChain(list, factor = 1.0) {
        for (let i = 0; i < list.length - 1; i++) addLink(list[i], list[i + 1], factor);
    }

    addChain(['massy_tgv', 'marne_la_vallee', 'cdg_tgv', 'haute_picardie_tgv'], 0.85);
    addLink('marne_la_vallee', 'champagne_ardenne_tgv', 0.85);
    addLink('marne_la_vallee', 'le_creusot_tgv', 0.85);
    addChain(['paris_lyon', 'le_creusot_tgv', 'macon_loche_tgv', 'lyon_st_exupery', 'valence_tgv', 'avignon', 'aix_tgv', 'marseille'], 0.85);
    addChain(['macon_loche_tgv', 'lyon', 'valence_tgv'], 0.85);
    addLink('lyon', 'lyon_st_exupery');
    addLink('lyon', 'saint_etienne');
    addLink('valence_tgv', 'valence');
    addLink('valence', 'avignon');
    addChain(['marseille', 'toulon', 'saint_raphael', 'cannes', 'nice']);
    addLink('avignon', 'nimes', 1.25);
    addLink('nimes', 'montpellier', 0.85);
    addChain(['montpellier', 'sete', 'beziers', 'narbonne', 'perpignan']);
    addChain(['paris_lyon', 'montereau', 'sens', 'laroche_migennes', 'dijon']);
    addChain(['bordeaux', 'marmande', 'agen', 'montauban', 'toulouse', 'carcassonne', 'narbonne']);
    addChain(['nimes', 'tarascon', 'arles', 'marseille']);
    addLink('avignon', 'tarascon');
    addChain(['paris_montparnasse', 'massy_tgv', 'vendome_tgv', 'tours', 'poitiers', 'angouleme', 'bordeaux'], 0.85);
    addChain(['paris_austerlitz', 'orleans', 'blois', 'tours']);
    addChain(['orleans', 'vierzon', 'chateauroux', 'limoges', 'brive', 'montauban']);
    addLink('vierzon', 'bourges');
    addChain(['poitiers', 'niort', 'la_rochelle', 'nantes']);
    addChain(['bordeaux', 'dax', 'bayonne', 'hendaye']);
    addChain(['toulouse', 'tarbes', 'pau', 'bayonne']);
    addChain(['massy_tgv', 'le_mans', 'laval', 'rennes'], 0.85);
    addChain(['paris_montparnasse', 'chartres', 'le_mans']);
    addChain(['rennes', 'saint_brieuc', 'morlaix', 'brest']);
    addChain(['rennes', 'redon', 'vannes', 'lorient', 'quimper']);
    addChain(['le_mans', 'angers', 'nantes', 'saint_nazaire']);
    addLink('tours', 'angers');
    addChain(['paris_est', 'champagne_ardenne_tgv', 'meuse_tgv', 'lorraine_tgv', 'sarrebourg', 'saverne', 'strasbourg'], 0.85);
    addLink('champagne_ardenne_tgv', 'reims', 0.85);
    addChain(['champagne_ardenne_tgv', 'toul', 'nancy']);
    addLink('meuse_tgv', 'metz', 0.85);
    addLink('lorraine_tgv', 'metz', 0.85);
    addLink('lorraine_tgv', 'nancy', 0.85);
    addChain(['nancy', 'metz', 'thionville']);
    addChain(['paris_est', 'troyes', 'chaumont', 'culmont', 'mulhouse']);
    addChain(['strasbourg', 'colmar', 'mulhouse']);
    addChain(['lyon', 'macon', 'chalon', 'dijon', 'culmont', 'toul']);
    addChain(['dijon', 'besancon_tgv', 'belfort_tgv', 'mulhouse'], 0.85);
    addLink('dijon', 'besancon');
    addLink('besancon', 'besancon_tgv');
    addChain(['lyon', 'bourg_en_bresse', 'besancon']);
    addChain(['lyon', 'grenoble', 'chambery', 'annecy']);
    addChain(['paris_nord', 'creil', 'amiens', 'boulogne', 'calais']);
    addChain(['paris_nord', 'haute_picardie_tgv', 'arras', 'lille'], 0.85);
    addLink('creil', 'saint_quentin');
    addChain(['arras', 'dunkerque']);
    addLink('lille', 'calais_frethun', 0.85);
    addLink('calais_frethun', 'calais');
    addChain(['paris_saint_lazare', 'mantes', 'rouen', 'le_havre']);
    addChain(['mantes', 'evreux', 'lisieux', 'caen', 'cherbourg']);
    addLink('lisieux', 'rouen');
    addChain(['paris_bercy', 'montargis', 'nevers', 'moulins', 'clermont_ferrand']);
    addLink('paris_lyon', 'montargis');
    addLink('bourges', 'nevers');
    addChain(['clermont_ferrand', 'ales', 'nimes']);

    function nearestNode(lat, lon) {
        let best = '';
        let bestDist = 85.0;
        for (const [k, coords] of Object.entries(NODES)) {
            const d = haversineKm(lat, lon, coords[0], coords[1]);
            if (d < bestDist) {
                bestDist = d;
                best = k;
            }
        }
        return best;
    }

    function shortestPath(start, goal) {
        if (!start || !goal || start === goal) return null;
        const dist = {};
        const prev = {};
        const visited = new Set();
        for (const k of Object.keys(NODES)) dist[k] = Infinity;
        dist[start] = 0;

        while (true) {
            let u = '';
            let best = Infinity;
            for (const k of Object.keys(NODES)) {
                if (!visited.has(k) && dist[k] < best) {
                    best = dist[k];
                    u = k;
                }
            }
            if (!u || u === goal) break;
            visited.add(u);
            for (const e of GRAPH[u]) {
                if (visited.has(e.to)) continue;
                const alt = best + e.dist;
                if (alt < dist[e.to]) {
                    dist[e.to] = alt;
                    prev[e.to] = u;
                }
            }
        }
        if (!Number.isFinite(dist[goal])) return null;
        const path = [];
        for (let cur = goal; cur; cur = prev[cur]) {
            path.push(cur);
            if (cur === start) break;
        }
        path.reverse();
        return path.length >= 2 && path[0] === start ? path : null;
    }

    const pairCache = new Map();

    function findWaypoints(lat1, lon1, _name1, lat2, lon2, _name2) {
        const key = `${lat1.toFixed(4)},${lon1.toFixed(4)}>${lat2.toFixed(4)},${lon2.toFixed(4)}`;
        if (pairCache.has(key)) return pairCache.get(key);

        const n1 = nearestNode(lat1, lon1);
        const n2 = nearestNode(lat2, lon2);
        let pts = [];
        if (n1 && n2) {
            const path = n1 === n2 ? [n1] : (shortestPath(n1, n2) || [n1, n2]);
            for (let i = 0; i < path.length; i++) {
                const k = path[i];
                const coords = NODES[k];
                if (coords && haversineKm(lat1, lon1, coords[0], coords[1]) >= 2.5 &&
                    haversineKm(lat2, lon2, coords[0], coords[1]) >= 2.5) {
                    const last = pts[pts.length - 1];
                    if (!last || haversineKm(last[0], last[1], coords[0], coords[1]) >= 1.5) {
                        pts.push(coords);
                    }
                }
                if (i < path.length - 1) {
                    const nk = path[i + 1];
                    let curve = CURVES[`${k}_${nk}`];
                    if (!curve && CURVES[`${nk}_${k}`]) {
                        curve = CURVES[`${nk}_${k}`].slice().reverse();
                    }
                    if (curve) {
                        for (const pt of curve) {
                            if (haversineKm(lat1, lon1, pt[0], pt[1]) >= 1.5 &&
                                haversineKm(lat2, lon2, pt[0], pt[1]) >= 1.5) {
                                const last = pts[pts.length - 1];
                                if (!last || haversineKm(last[0], last[1], pt[0], pt[1]) >= 1.5) {
                                    pts.push(pt);
                                }
                            }
                        }
                    }
                }
            }
        }
        pairCache.set(key, pts);
        return pts;
    }

    global.RailCorridors = {
        haversineKm,
        findWaypoints
    };
})(window);
