# VOIE WEB 🚄🇫🇷

Suivi des trains en France sur une carte ferroviaire interactive (Leaflet + OpenRailwayMap + tracés réels SNCF Réseau) et tableaux d'affichage de gares (départs / arrivées).

🌐 **Démo en ligne (GitHub Pages) : https://kost84.github.io/sncfweb/**

---

## Deux modes de fonctionnement

| | Mode serveur Go (temps réel) | Mode GitHub Pages (démo statique) |
|---|---|---|
| Hébergement | Binaire Go local / serveur | Site statique (`web/`, branche `gh-pages`) |
| Trafic en direct | Flux **SSE** (`/api/trains/stream`) | Instantané `web/data/trains.json` rafraîchi toutes les **10 min** par GitHub Actions |
| Animation carte | Dead-reckoning sur rails entre paquets | Extrapolation sur rails depuis l'horodatage du snapshot (arrêt avant destination) |
| Horaires de gare | **Temps réel** (API SNCF / SIRI Lite) | Horaires réels du dernier instantané (`timetables.json`) pour ~60 gares majeures, sans données inventées |
| Signalétique | Aucun bandeau | Bandeau transparent « Mode démo (GitHub Pages) » avec date du snapshot |

---

## Nouveautés & architecture technique

- **Tracés réels SNCF Réseau (RFN)** : `cmd/railgen` transforme les géométries officielles *Formes des lignes du RFN* (lignes exploitées, jonctions et raccordements) en graphe binaire compressé embarqué (`internal/sncf/data/rfn.bin.gz`, ~112 Ko). `internal/sncf/railgeo.go` calcule le plus court chemin par **A\*** sur les vraies voies ferrées avec repli automatique sur le graphe topologique si une gare est hors réseau.
- **Dépendances 100 % auto-hébergées** : Leaflet 1.9.4 et les polices `Inter` & `Fira Code` (WOFF2) sont servis depuis `web/vendor/`. Aucune requête vers `unpkg.com`, `fonts.googleapis.com` ou des tuiles Google non officielles.
- **Imagerie satellite conforme** : Vue satellite basée sur **Esri World Imagery** (`arcgisonline.com`) + couche ferroviaire **OpenRailwayMap** configurée avec limitation de requêtes (`updateWhenIdle`, `updateWhenZooming: false`, `keepBuffer: 2`).
- **Fonctionnalités** :
  - Recherche d'un train par numéro directement sur la carte (`TrainMap.focusTrainByNumber`),
  - Gares favorites persistées en `localStorage` (`★` sur le panneau de gare),
  - Légende des voies ferrées repliable (clavier & souris, repliée par défaut sur mobile),
  - Détection automatique du mode **hors ligne** (`#offlineBanner` + badge `HORS LIGNE`),
  - Mise à jour automatique en arrière-plan de l'annuaire des gares françaises (toutes les 24 h).

---

## Lancement local

```powershell
go build -o sncfweb.exe .
.\sncfweb.exe
```

Ouvrir ensuite **http://localhost:8080** (`PORT=9090` permet de changer de port).

### Générer le réseau RFN et les instantanés statiques

```powershell
# Reconstruire le graphe ferroviaire embarqué depuis un GeoJSON RFN
go run ./cmd/railgen -in scratch/rfn.geojson -out internal/sncf/data/rfn.bin.gz

# Exporter trains.json, stations.json et timetables.json pour GitHub Pages
go run ./cmd/snapshot -out web/data -stations 60
```

---

## Tests & Qualité

- **Tests Go (unitaires & intégration RFN / serveur)** :
  ```powershell
  go test -v ./...
  ```
- **Vérification navigateur locale (zéro dépendance npm, via Chrome/Edge headless)** :
  ```powershell
  python tests/e2e/verify_headless.py
  ```
- **Suite Playwright (CI / Node.js)** :
  ```powershell
  cd tests/e2e
  npm install
  npx playwright test
  ```

---

## Structure du projet

```text
main.go                         Point d'entrée serveur HTTP (port via PORT, défaut 8080)
cmd/railgen/                    Outil de compilation du réseau ferré RFN → rfn.bin.gz
cmd/snapshot/                   Export léger des trains, gares et horaires réels (web/data/*.json)
internal/server/                Serveur HTTP, API REST, flux SSE, Gzip, rendu dynamique & versioning
internal/sncf/                  Client SNCF, annuaire auto-actualisé, graphe A* RFN & suivi temps réel
web/index.html                  HTML5 statique pur (compatible GitHub Pages et injection Go)
web/vendor/                     Leaflet 1.9.4 & polices Inter / Fira Code auto-hébergés
web/css/                        variables, fonts, header, filters, map, board, responsive, banner
web/js/                         app.js, map.js, boards.js, france_mask.js
web/data/                       stations.json, trains.json, timetables.json, masque France
web/sw.js, manifest.json        Service Worker PWA (réseau d'abord shell/JSON, cache tuiles FIFO)
tests/e2e/                      Tests Playwright + script autonome verify_headless.py
.github/workflows/              ci.yml (tests Go + Playwright) & deploy-pages.yml (Pages + cron 10 min)
```

---

## Versioning & Déploiement

- `web/index.html` ne contient ni `{{ ... }}` ni `?v=` codés en dur. Le serveur Go injecte la constante unique `Version` (`internal/server/server.go`) sur tous les assets `css/*.css` et `js/*.js`.
- Sur GitHub Pages, `sw.js` applique une stratégie **réseau d'abord** sur HTML/JS/CSS/JSON (repli cache normalisé hors ligne) et **cache d'abord FIFO** sur les tuiles et polices locales.
- Le workflow `.github/workflows/deploy-pages.yml` rafraîchit l'instantané SNCF et déploie `web/` automatiquement à chaque push et toutes les 10 minutes (`cron`).
