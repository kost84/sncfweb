package sncf

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

// StationManager gère l'annuaire de toutes les gares de France
type StationManager struct {
	mu       sync.RWMutex
	stations map[string]Station // clé: UIC
	byName   []Station
}

var (
	stationManagerInstance *StationManager
	onceStationManager     sync.Once
)

// GetStationManager retourne l'instance unique du gestionnaire de gares
func GetStationManager() *StationManager {
	onceStationManager.Do(func() {
		stationManagerInstance = &StationManager{
			stations: make(map[string]Station),
			byName:   make([]Station, 0),
		}
		// Charger les gares clés par défaut immédiatement
		stationManagerInstance.loadDefaultStations()
		// Lancer le chargement asynchrone des 2700+ gares depuis OpenData SNCF
		go stationManagerInstance.fetchSNCFStationsAsync()
	})
	return stationManagerInstance
}

// GetStationByUIC trouve une gare par son code UIC (avec ou sans zéros initiaux)
func (sm *StationManager) GetStationByUIC(uic string) (Station, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	cleanUIC := strings.TrimSpace(uic)
	st, exists := sm.stations[cleanUIC]
	if exists {
		return st, true
	}
	// Essayer sans le préfixe 87 ou avec
	if strings.HasPrefix(cleanUIC, "87") {
		st, exists = sm.stations[strings.TrimPrefix(cleanUIC, "87")]
		if exists {
			return st, true
		}
	} else {
		st, exists = sm.stations["87"+cleanUIC]
		if exists {
			return st, true
		}
	}
	return Station{}, false
}

// SearchStations recherche des gares par mot-clé (nom, ville, uic)
func (sm *StationManager) SearchStations(query string, limit int) []Station {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	if limit <= 0 {
		limit = 20
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		// Renvoyer les gares principales en premier
		var top []Station
		for _, s := range sm.byName {
			if s.Segment == "A" {
				top = append(top, s)
				if len(top) >= limit {
					break
				}
			}
		}
		return top
	}

	seenNames := make(map[string]bool)
	var results []Station

	// Priorité 1: commence par la requête
	for _, s := range sm.byName {
		lowerName := strings.ToLower(s.Name)
		if strings.HasPrefix(lowerName, q) || s.UIC == q {
			normName := strings.TrimSpace(lowerName)
			if !seenNames[normName] {
				seenNames[normName] = true
				results = append(results, s)
				if len(results) >= limit {
					return results
				}
			}
		}
	}

	// Priorité 2: contient la requête
	for _, s := range sm.byName {
		lowerName := strings.ToLower(s.Name)
		if !strings.HasPrefix(lowerName, q) && strings.Contains(lowerName, q) {
			normName := strings.TrimSpace(lowerName)
			if !seenNames[normName] {
				seenNames[normName] = true
				results = append(results, s)
				if len(results) >= limit {
					return results
				}
			}
		}
	}

	return results
}

// GetAllStations retourne la liste des gares connues
func (sm *StationManager) GetAllStations() []Station {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	list := make([]Station, len(sm.byName))
	copy(list, sm.byName)
	return list
}

func (sm *StationManager) addOrUpdate(s Station) {
	if s.UIC == "" || s.Name == "" {
		return
	}
	sm.stations[s.UIC] = s
}

// loadDefaultStations amorce les principales gares françaises pour un démarrage instantané
func (sm *StationManager) loadDefaultStations() {
	defaults := []Station{
		{UIC: "87686006", Name: "Paris - Gare de Lyon", City: "Paris", Segment: "A", Lat: 48.8443, Lon: 2.3734},
		{UIC: "87271007", Name: "Paris - Gare du Nord", City: "Paris", Segment: "A", Lat: 48.8809, Lon: 2.3553},
		{UIC: "87391003", Name: "Paris - Montparnasse", City: "Paris", Segment: "A", Lat: 48.8412, Lon: 2.3205},
		{UIC: "87113001", Name: "Paris - Gare de l'Est", City: "Paris", Segment: "A", Lat: 48.8763, Lon: 2.3590},
		{UIC: "87384003", Name: "Paris - Saint-Lazare", City: "Paris", Segment: "A", Lat: 48.8767, Lon: 2.3252},
		{UIC: "87547000", Name: "Paris - Austerlitz", City: "Paris", Segment: "A", Lat: 48.8419, Lon: 2.3662},
		{UIC: "87723197", Name: "Lyon Part-Dieu", City: "Lyon", Segment: "A", Lat: 45.7606, Lon: 4.8594},
		{UIC: "87722025", Name: "Lyon Perrache", City: "Lyon", Segment: "A", Lat: 45.7485, Lon: 4.8258},
		{UIC: "87751008", Name: "Marseille Saint-Charles", City: "Marseille", Segment: "A", Lat: 43.3027, Lon: 5.3804},
		{UIC: "87286005", Name: "Lille Flandres", City: "Lille", Segment: "A", Lat: 50.6366, Lon: 3.0705},
		{UIC: "87286013", Name: "Lille Europe", City: "Lille", Segment: "A", Lat: 50.6393, Lon: 3.0759},
		{UIC: "87581009", Name: "Bordeaux Saint-Jean", City: "Bordeaux", Segment: "A", Lat: 44.8259, Lon: -0.5567},
		{UIC: "87212027", Name: "Strasbourg Ville", City: "Strasbourg", Segment: "A", Lat: 48.5851, Lon: 7.7345},
		{UIC: "87481002", Name: "Nantes", City: "Nantes", Segment: "A", Lat: 47.2173, Lon: -1.5420},
		{UIC: "87471003", Name: "Rennes", City: "Rennes", Segment: "A", Lat: 48.1035, Lon: -1.6723},
		{UIC: "87611004", Name: "Toulouse Matabiau", City: "Toulouse", Segment: "A", Lat: 43.6111, Lon: 1.4536},
		{UIC: "87756056", Name: "Nice Ville", City: "Nice", Segment: "A", Lat: 43.7045, Lon: 7.2618},
		{UIC: "87773002", Name: "Montpellier Saint-Roch", City: "Montpellier", Segment: "A", Lat: 43.6047, Lon: 3.8805},
		{UIC: "87688887", Name: "Montpellier Sud de France", City: "Montpellier", Segment: "A", Lat: 43.5936, Lon: 3.9318},
		{UIC: "87747006", Name: "Grenoble", City: "Grenoble", Segment: "A", Lat: 45.1913, Lon: 5.7145},
		{UIC: "87755009", Name: "Toulon", City: "Toulon", Segment: "A", Lat: 43.1283, Lon: 5.9298},
		{UIC: "87713040", Name: "Dijon Ville", City: "Dijon", Segment: "A", Lat: 47.3236, Lon: 5.0272},
		{UIC: "87192039", Name: "Metz Ville", City: "Metz", Segment: "A", Lat: 49.1097, Lon: 6.1770},
		{UIC: "87141002", Name: "Nancy Ville", City: "Nancy", Segment: "A", Lat: 48.6899, Lon: 6.1742},
		{UIC: "87182063", Name: "Mulhouse Ville", City: "Mulhouse", Segment: "A", Lat: 47.7428, Lon: 7.3432},
		{UIC: "87726000", Name: "Saint-Étienne Châteaucreux", City: "Saint-Étienne", Segment: "A", Lat: 45.4433, Lon: 4.4001},
		{UIC: "87746008", Name: "Annecy", City: "Annecy", Segment: "A", Lat: 45.9016, Lon: 6.1215},
		{UIC: "87718007", Name: "Besançon Viotte", City: "Besançon", Segment: "A", Lat: 47.2472, Lon: 6.0219},
		{UIC: "87784009", Name: "Perpignan", City: "Perpignan", Segment: "A", Lat: 42.6963, Lon: 2.8797},
		{UIC: "87571000", Name: "Tours", City: "Tours", Segment: "A", Lat: 47.3898, Lon: 0.6936},
		{UIC: "87571026", Name: "Saint-Pierre-des-Corps", City: "Tours", Segment: "A", Lat: 47.3855, Lon: 0.7238},
		{UIC: "87411017", Name: "Le Mans", City: "Le Mans", Segment: "A", Lat: 47.9953, Lon: 0.1925},
		{UIC: "87381504", Name: "Rouen Rive Droite", City: "Rouen", Segment: "A", Lat: 49.4491, Lon: 1.0939},
		{UIC: "87444000", Name: "Caen", City: "Caen", Segment: "A", Lat: 49.1764, Lon: -0.3475},
		{UIC: "87484006", Name: "Angers Saint-Laud", City: "Angers", Segment: "A", Lat: 47.4647, Lon: -0.5567},
		{UIC: "87682005", Name: "Melun", City: "Melun", Segment: "B", Lat: 48.5273, Lon: 2.6558},
		{UIC: "87682302", Name: "Montereau", City: "Montereau", Segment: "B", Lat: 48.3842, Lon: 2.9567},
		{UIC: "87684001", Name: "Montargis", City: "Montargis", Segment: "B", Lat: 47.9961, Lon: 2.7423},
		{UIC: "87765008", Name: "Avignon Centre", City: "Avignon", Segment: "A", Lat: 43.9419, Lon: 4.805281},
		{UIC: "87318964", Name: "Avignon TGV", City: "Avignon", Segment: "A", Lat: 43.921586, Lon: 4.786079, QueryUIC: "87318964,87981902"},
		{UIC: "87981902", Name: "Avignon TGV", City: "Avignon", Segment: "A", Lat: 43.921586, Lon: 4.786079, QueryUIC: "87318964,87981902"},
		{UIC: "87754994", Name: "Marne-la-Vallée - Chessy", City: "Chessy", Segment: "A", Lat: 48.8700, Lon: 2.7828},
		{UIC: "87001479", Name: "Aéroport Charles-de-Gaulle 2 TGV", City: "Tremblay-en-France", Segment: "A", Lat: 49.0042, Lon: 2.5714},
	}

	for _, s := range defaults {
		sm.addOrUpdate(s)
	}
	sm.rebuildList()
}

func (sm *StationManager) rebuildList() {
	list := make([]Station, 0, len(sm.stations))
	for _, s := range sm.stations {
		list = append(list, s)
	}
	sm.byName = list
}

// fetchSNCFStationsAsync télécharge l'annuaire complet de l'OpenData SNCF (dataset gares-de-voyageurs)
func (sm *StationManager) fetchSNCFStationsAsync() {
	client := &http.Client{Timeout: 20 * time.Second}
	offset := 0
	limit := 100
	totalLoaded := 0

	log.Printf("[Agent 3 - SNCF API] Démarrage du chargement complet de l'annuaire des gares françaises (Open Data SNCF)...")

	for {
		url := fmt.Sprintf("https://ressources.data.sncf.com/api/explore/v2.1/catalog/datasets/gares-de-voyageurs/records?limit=%d&offset=%d", limit, offset)
		resp, err := client.Get(url)
		if err != nil {
			log.Printf("[Agent 3 - SNCF API] Erreur récupération gares (offset %d): %v", offset, err)
			break
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			break
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			break
		}

		var apiResponse struct {
			TotalCount int `json:"total_count"`
			Results    []struct {
				Nom                  string `json:"nom"`
				SegmentDRG           string `json:"segment_drg"`
				CodeINSEE            string `json:"codeinsee"`
				CodesUIC             string `json:"codes_uic"`
				PositionGeographique struct {
					Lon float64 `json:"lon"`
					Lat float64 `json:"lat"`
				} `json:"position_geographique"`
			} `json:"results"`
		}

		if err := json.Unmarshal(body, &apiResponse); err != nil {
			log.Printf("[Agent 3 - SNCF API] Erreur décodage JSON gares: %v", err)
			break
		}

		if len(apiResponse.Results) == 0 {
			break
		}

		sm.mu.Lock()
		for _, item := range apiResponse.Results {
			uic := strings.TrimSpace(item.CodesUIC)
			if uic == "" {
				continue
			}
			// Plusieurs codes UIC peuvent être séparés par des points-virgules
			subUICs := strings.Split(uic, ";")
			var validSubs []string
			for _, sub := range subUICs {
				cleanSub := strings.TrimSpace(sub)
				if cleanSub != "" {
					validSubs = append(validSubs, cleanSub)
				}
			}
			if len(validSubs) == 0 {
				continue
			}

			combinedUIC := strings.Join(validSubs, ",")
			for _, cleanSub := range validSubs {
				station := Station{
					UIC:      cleanSub,
					Name:     item.Nom,
					Segment:  item.SegmentDRG,
					Lat:      item.PositionGeographique.Lat,
					Lon:      item.PositionGeographique.Lon,
					QueryUIC: combinedUIC,
					AllUICs:  validSubs,
				}
				sm.stations[cleanSub] = station
				totalLoaded++
			}
		}
		sm.rebuildList()
		sm.mu.Unlock()

		offset += limit
		if offset >= apiResponse.TotalCount {
			break
		}

		// Petite pause pour ne pas surcharger l'API SNCF
		time.Sleep(150 * time.Millisecond)
	}

	sm.mu.RLock()
	count := len(sm.stations)
	sm.mu.RUnlock()
	log.Printf("[Agent 3 - SNCF API] Annuaire des gares initialisé avec succès : %d gares référencées en France.", count)
}
