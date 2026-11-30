# Projet SNCFWeb 🚄🇫🇷

Application web complète de suivi en direct des horaires de trains dans toutes les gares de France avec approximation de position des trains en circulation sur les rails.

---

## 🏛️ Architecture Multi-Agents

Le projet est structuré selon les 3 agents demandés :

| Agent | Rôle & Responsabilité | Technologies & Fichiers |
|---|---|---|
| **Agent 1** | **Interface Frontend Utilisateur** | `web/index.html`, `web/css/style.css`, `web/js/app.js`, `web/js/map.js`, `web/js/boards.js` |
| **Agent 2** | **Serveur & Logique Backend** | `main.go`, `internal/server/server.go`, `internal/server/handlers.go` (Golang) |
| **Agent 3** | **Ingestion des Données & API SNCF** | `internal/sncf/client.go`, `internal/sncf/stations.go`, `internal/sncf/tracker.go`, `internal/sncf/types.go` |

---

## ⚡ Fonctionnalités principales

1. **Carte Interactive des Rails (OpenRailwayMap & Leaflet)** :
   - Superposition des voies ferrées françaises réelles (lignes classiques et LGV).
   - Plus de **600 à 2 100 trains** visualisés en temps réel en France.
   - Icônes orientées en continu selon le cap (azimut/bearing).
   - Code couleur ponctualité :
     - 🟢 **Vert** : À l'heure (< 3 min)
     - 🟠 **Orange** : Retard modéré (3 - 15 min)
     - 🔴 **Rouge** : Retard important (> 15 min) ou train supprimé
   - Clic sur un train : calcul et tracé de l'itinéraire ferroviaire, jauge de progression en % et vitesse estimée.

2. **Panneau d'Affichage de Gare (Style SNCF)** :
   - Recherche instantanée avec autocomplétion parmi les **2 790+ gares françaises** (Paris, Lyon, Marseille, Bordeaux, Lille, Strasbourg, Nantes, ainsi que les gares régionales TER).
   - Bascule fluide **DÉPARTS** / **ARRIVÉES**.
   - Affichage des voies/quais (Hall 1, Hall 2, Voie A, Quai 2, etc.).
   - Heure théorique et heure estimée actualisées avec retards calculés en direct.

3. **Indicateurs & KPIs Réseau** :
   - Nombre de trains actifs en circulation nationale.
   - Taux de ponctualité global en direct.
   - Nombre de trains en retard et retard maximal constaté.

---

## 🚀 Lancement Rapide

Le binaire exécutable a été compilé pour Windows.

### Démarrage direct :
```powershell
.\sncfweb.exe
```

Puis ouvrez votre navigateur sur :
👉 **http://localhost:8080**

### Recompilation depuis les sources :
```powershell
go build -o sncfweb.exe main.go
```

---

## 📡 Endpoints de l'API REST Backend

- `GET /api/health` : État de santé du service.
- `GET /api/stats` : Statistiques nationales de trafic et ponctualité.
- `GET /api/stations?q={recherche}&limit={n}` : Recherche de gares avec géolocalisation.
- `GET /api/stations/{uic}/timetable` : Horaires en direct des départs et arrivées pour une gare.
- `GET /api/trains/live?product={TGV|TER|INTERCITES|ALL}&limit={n}` : Positions et approximations de trajectoire des trains sur le réseau.
- `GET /api/trains/{numero}` : Détails avancés d'un train particulier.
