/**
 * VOIE WEB - sw.js
 * Service Worker PWA.
 *  - HTML/JS/CSS/JSON : réseau d'abord, repli sur le cache
 *  - Tuiles / images / polices locales : cache d'abord, avec plafond FIFO
 *  - /api/ et flux SSE : jamais interceptés ni mis en cache
 * Tous les chemins sont relatifs (site servi sous /sncfweb/ sur GitHub Pages).
 */

const CACHE_VERSION = 'v2.1.0-beta';
const CACHE_NAME = 'voieweb-shell-' + CACHE_VERSION;
const TILE_CACHE_NAME = 'voieweb-tiles-' + CACHE_VERSION;
const MAX_TILE_ENTRIES = 300;

// Uniquement des fichiers existants
const PRECACHE_ASSETS = [
    './',
    './index.html',
    './css/fonts.css',
    './css/variables.css',
    './css/header.css',
    './css/filters.css',
    './css/map.css',
    './css/board.css',
    './css/disruptions.css',
    './css/responsive.css',
    './css/banner.css',
    './vendor/leaflet/leaflet.css',
    './vendor/leaflet/leaflet.js',
    './js/france_mask.js',
    './js/rail_corridors.js',
    './js/live_sncf.js',
    './js/boards.js',
    './js/disruptions.js',
    './js/map.js',
    './js/app.js',
    './data/stations.json',
    './manifest.json',
    './img/logo.jpg',
    './icons/icon-192.png',
    './icons/icon-512.png',
    './icons/favicon-32.png',
    './icons/apple-touch-icon.png'
];

self.addEventListener('install', (event) => {
    event.waitUntil(
        caches.open(CACHE_NAME)
            .then((cache) => Promise.all(
                PRECACHE_ASSETS.map((url) => cache.add(url).catch(() => null))
            ))
            .then(() => self.skipWaiting())
    );
});

self.addEventListener('activate', (event) => {
    event.waitUntil(
        caches.keys()
            .then((keys) => Promise.all(
                keys
                    .filter((key) => key !== CACHE_NAME && key !== TILE_CACHE_NAME)
                    .map((key) => caches.delete(key))
            ))
            .then(() => self.clients.claim())
    );
});

// Éviction FIFO : les clés d'un cache sont listées par ordre d'insertion
async function trimCache(cacheName, maxEntries) {
    const cache = await caches.open(cacheName);
    const keys = await cache.keys();
    for (let i = 0; i < keys.length - maxEntries; i++) {
        await cache.delete(keys[i]);
    }
}

function isCacheFirstRequest(request, url) {
    if (request.destination === 'image' || request.destination === 'font') return true;
    if (/\.(png|jpe?g|gif|webp|svg|ico|woff2?|ttf|otf)$/i.test(url.pathname)) return true;
    return url.hostname.endsWith('tiles.openrailwaymap.org') ||
           url.hostname.endsWith('arcgisonline.com');
}

async function cacheFirst(request) {
    const cache = await caches.open(TILE_CACHE_NAME);
    const cached = await cache.match(request);
    if (cached) return cached;
    const response = await fetch(request);
    if (response && (response.status === 200 || response.type === 'opaque')) {
        await cache.put(request, response.clone());
        trimCache(TILE_CACHE_NAME, MAX_TILE_ENTRIES);
    }
    return response;
}

async function networkFirst(request, url) {
    const cache = await caches.open(CACHE_NAME);
    // Normaliser la clé des JSON de données (/data/*.json?t=...) sans query pour le mode hors ligne
    const isDataJSON = url.origin === self.location.origin && /(^|\/)data\/[^/]+\.json$/.test(url.pathname);
    const cacheKey = isDataJSON ? (url.origin + url.pathname) : request;

    try {
        const response = await fetch(request);
        if (response && response.status === 200) {
            cache.put(cacheKey, response.clone());
        }
        return response;
    } catch (err) {
        const cached = await cache.match(cacheKey);
        if (cached) return cached;
        if (request.mode === 'navigate') {
            const shell = await cache.match('./index.html');
            if (shell) return shell;
        }
        throw err;
    }
}

self.addEventListener('fetch', (event) => {
    const request = event.request;
    if (request.method !== 'GET') return;

    const url = new URL(request.url);

    // API temps réel locale ou distante et SSE : jamais de cache
    if (url.hostname === 'api.trainnomade.fr') return;
    if (url.origin === self.location.origin && /(^|\/)api\//.test(url.pathname)) return;
    if (request.headers.get('accept') === 'text/event-stream') return;

    if (isCacheFirstRequest(request, url)) {
        event.respondWith(cacheFirst(request));
        return;
    }

    if (url.origin === self.location.origin) {
        event.respondWith(networkFirst(request, url));
    }
});
