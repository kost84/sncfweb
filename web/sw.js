/**
 * SNCFWeb - sw.js
 * Service Worker PWA : Cache hors-ligne des assets, tuiles cartographiques et fiches horaires
 */

const CACHE_NAME = 'sncfweb-cache-v1.1.7';
const STATIC_ASSETS = [
    './',
    './index.html',
    './css/variables.css',
    './css/header.css',
    './css/filters.css',
    './css/map.css',
    './css/board.css',
    './css/responsive.css',
    './js/france_mask.js',
    './js/boards.js',
    './js/map.js',
    './js/app.js',
    './manifest.json',
    './img/logo.jpg',
    './data/stations.json',
    './data/trains.json'
];

// Installation : mise en cache du shell applicatif
self.addEventListener('install', (event) => {
    event.waitUntil(
        caches.open(CACHE_NAME).then((cache) => {
            console.log('[Service Worker] Pré-mise en cache du shell applicatif...');
            return cache.addAll(STATIC_ASSETS);
        }).then(() => self.skipWaiting())
    );
});

// Activation : nettoyage des anciens caches obsolètes
self.addEventListener('activate', (event) => {
    event.waitUntil(
        caches.keys().then((keys) => {
            return Promise.all(
                keys.filter((key) => key !== CACHE_NAME).map((key) => caches.delete(key))
            );
        }).then(() => self.clients.claim())
    );
});

// Interception des requêtes réseau
self.addEventListener('fetch', (event) => {
    const url = new URL(event.request.url);

    // 1. Ne JAMAIS intercepter ni cacher le flux temps réel SSE (Server-Sent Events)
    if (url.pathname === '/api/trains/stream') {
        return;
    }

    // 2. Tuiles cartographiques (OpenRailwayMap, Esri, Google Satellite) : Cache-First
    const isMapTile = url.hostname.includes('tiles.openrailwaymap.org') ||
                      url.hostname.includes('arcgisonline.com') ||
                      url.hostname.includes('google.com');

    if (isMapTile) {
        event.respondWith(
            caches.open(CACHE_NAME).then((cache) => {
                return cache.match(event.request).then((cachedResponse) => {
                    if (cachedResponse) return cachedResponse;

                    return fetch(event.request).then((networkResponse) => {
                        if (networkResponse && networkResponse.status === 200) {
                            cache.put(event.request, networkResponse.clone());
                        }
                        return networkResponse;
                    }).catch(() => cachedResponse);
                });
            })
        );
        return;
    }

    // 3. API SNCF (Gares, Horaires) : Network-First avec repli sur cache si hors-ligne
    if (url.pathname.startsWith('/api/')) {
        event.respondWith(
            fetch(event.request).then((networkResponse) => {
                if (networkResponse && networkResponse.status === 200) {
                    const responseClone = networkResponse.clone();
                    caches.open(CACHE_NAME).then((cache) => cache.put(event.request, responseClone));
                }
                return networkResponse;
            }).catch(() => {
                return caches.match(event.request);
            })
        );
        return;
    }

    // 4. Shell Applicatif (HTML, CSS, JS) : Stale-While-Revalidate
    event.respondWith(
        caches.match(event.request).then((cachedResponse) => {
            const fetchPromise = fetch(event.request).then((networkResponse) => {
                if (networkResponse && networkResponse.status === 200) {
                    caches.open(CACHE_NAME).then((cache) => cache.put(event.request, networkResponse.clone()));
                }
                return networkResponse;
            }).catch(() => cachedResponse);

            return cachedResponse || fetchPromise;
        })
    );
});
