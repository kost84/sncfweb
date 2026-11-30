package sncf

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	defaultBaseURL         = "https://api.trainnomade.fr"
	stationCacheTTL        = 45 * time.Second
	maxFetchAttempts       = 4
	retryBaseBackoffMs     = 600
	retryJitterMaxMs       = 300
	maxStationCacheEntries = 500
	maxResponseBodyBytes   = 5 << 20
	maxGlobalFeedBytes     = 16 << 20
)

var validUICRe = regexp.MustCompile(`^[0-9]{5,12}(,[0-9]{5,12})*$`)

// IsValidUIC valide le format d'un ou plusieurs codes UIC séparés par des virgules.
func IsValidUIC(uic string) bool {
	return len(uic) <= 64 && validUICRe.MatchString(uic)
}

type cachedTimetable struct {
	data      *StationTimetable
	timestamp time.Time
}

// APIClient gère les appels vers les API temps réel SNCF / GTFS-RT
type APIClient struct {
	httpClient *http.Client
	sm         *StationManager
	cacheMu    sync.RWMutex
	cache      map[string]cachedTimetable
	baseURL    string
	sleepFunc  func(time.Duration)
}

// NewAPIClient instancie le client de données SNCF
func NewAPIClient() *APIClient {
	return &APIClient{
		httpClient: &http.Client{Timeout: 12 * time.Second},
		sm:         GetStationManager(),
		cache:      make(map[string]cachedTimetable),
		baseURL:    defaultBaseURL,
	}
}

func (c *APIClient) getBaseURL() string {
	if c.baseURL != "" {
		return strings.TrimRight(c.baseURL, "/")
	}
	return defaultBaseURL
}

func (c *APIClient) sleep(d time.Duration) {
	if c.sleepFunc != nil {
		c.sleepFunc(d)
		return
	}
	time.Sleep(d)
}

// doGetWithRetry exécute une requête GET avec relance sur HTTP 429 (jusqu'à 4 tentatives, backoff progressif + jitter)
func (c *APIClient) doGetWithRetry(url string) (*http.Response, error) {
	var resp *http.Response
	var err error

	for attempt := 0; attempt < maxFetchAttempts; attempt++ {
		resp, err = c.httpClient.Get(url)
		if err == nil {
			if resp.StatusCode == http.StatusTooManyRequests && attempt < maxFetchAttempts-1 {
				resp.Body.Close()
				backoff := time.Duration(retryBaseBackoffMs*(attempt+1)) * time.Millisecond
				jitter := time.Duration(rand.IntN(retryJitterMaxMs)) * time.Millisecond
				c.sleep(backoff + jitter)
				continue
			}
			return resp, nil
		}

		if attempt < maxFetchAttempts-1 {
			jitter := time.Duration(rand.IntN(150)) * time.Millisecond
			c.sleep(250*time.Millisecond + jitter)
		}
	}

	return nil, err
}

// FormatSecondsToHHMM convertit un nombre de secondes depuis minuit en chaîne HH:MM
func FormatSecondsToHHMM(sec int) string {
	if sec < 0 {
		sec = 0
	}
	sec = sec % 86400 // cycle de 24h
	hours := sec / 3600
	minutes := (sec % 3600) / 60
	return fmt.Sprintf("%02d:%02d", hours, minutes)
}

// MapProductType convertit le type d'équipement ferroviaire en label lisible
func MapProductType(p string) (typeKey, typeLabel string) {
	switch strings.ToLower(p) {
	case "highspeedrail", "tgv", "inOui", "ouigo":
		return "TGV", "TGV INOUI / OUIGO"
	case "regionalrail", "ter":
		return "TER", "TER Régional"
	case "longdistance", "intercites":
		return "INTERCITES", "Intercités"
	case "suburbanrailway", "rer", "transilien":
		return "TRANSILIEN", "RER / Transilien"
	case "international":
		return "EUROSTAR", "Eurostar / Lyria"
	default:
		return "TRAIN", "Train Voyageurs"
	}
}

// FetchStationTimetable récupère les départs et arrivées en direct pour une gare donnée
func (c *APIClient) FetchStationTimetable(uic string) (*StationTimetable, error) {
	station, found := c.sm.GetStationByUIC(uic)
	if !found && strings.Contains(uic, ",") {
		// Essayer avec le premier code UIC si c'est une liste combinée
		firstUIC := strings.TrimSpace(strings.Split(uic, ",")[0])
		station, found = c.sm.GetStationByUIC(firstUIC)
	}

	if !found {
		station = Station{
			UIC:  uic,
			Name: "Gare SNCF (" + uic + ")",
		}
	}

	queryCode := uic
	if station.QueryUIC != "" {
		queryCode = station.QueryUIC
	}
	if !IsValidUIC(queryCode) {
		return nil, fmt.Errorf("code UIC invalide")
	}

	// 1. Vérification du cache mémoire (TTL 45s)
	c.cacheMu.RLock()
	entry, exists := c.cache[queryCode]
	c.cacheMu.RUnlock()
	if exists && time.Since(entry.timestamp) < stationCacheTTL {
		return entry.data, nil
	}

	// 2. Requête avec retry progressif sur HTTP 429
	url := fmt.Sprintf("%s/gare/%s.json", c.getBaseURL(), queryCode)
	resp, err := c.doGetWithRetry(url)
	if err != nil {
		if exists {
			return entry.data, nil
		}
		return nil, fmt.Errorf("erreur lors de la requête api.trainnomade.fr: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		if exists {
			return entry.data, nil
		}
		return nil, fmt.Errorf("l'API SNCF a répondu avec le statut HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		if exists {
			return entry.data, nil
		}
		return nil, fmt.Errorf("erreur de lecture du flux: %w", err)
	}

	var rawData struct {
		Source   string            `json:"source"`
		Noms     map[string]string `json:"noms"`
		Passages []struct {
			N   string `json:"n"`   // Numéro du train
			D   *int   `json:"d"`   // Départ prévu (s depuis minuit)
			A   *int   `json:"a"`   // Arrivée prévue (s depuis minuit)
			Rd  *int   `json:"rd"`  // Retard départ (secondes)
			Ra  *int   `json:"ra"`  // Retard arrivée (secondes)
			V   string `json:"v"`   // Voie / Quai
			P   int    `json:"p"`   // Quai confirmé
			Pr  string `json:"pr"`  // Produit ferroviaire
			O   string `json:"o"`   // UIC Origine
			De  string `json:"de"`  // UIC Destination
			S   string `json:"s"`   // UIC Gare actuelle
			An  int    `json:"an"`  // 1 si annulé
		} `json:"passages"`
	}

	if err := json.Unmarshal(body, &rawData); err != nil {
		if exists {
			return entry.data, nil
		}
		return nil, fmt.Errorf("erreur de décodage des passages: %w", err)
	}

	// Résolveur de nom de gare
	getStationName := func(code string) string {
		if name, ok := rawData.Noms[code]; ok && name != "" {
			return name
		}
		if st, ok := c.sm.GetStationByUIC(code); ok && st.Name != "" {
			return st.Name
		}
		return "Gare " + code
	}

	timetable := &StationTimetable{
		Station:    station,
		Departures: make([]TrainPassage, 0),
		Arrivals:   make([]TrainPassage, 0),
		UpdatedAt:  time.Now(),
		Source:     rawData.Source,
	}

	for _, p := range rawData.Passages {
		typeKey, typeLabel := MapProductType(p.Pr)
		isCancelled := p.An == 1

		// Est-ce un départ depuis cette gare ?
		if p.D != nil {
			scheduledSec := *p.D
			delaySec := 0
			if p.Rd != nil {
				delaySec = *p.Rd
			}
			delayMin := delaySec / 60

			estimatedSec := scheduledSec + delaySec
			status := "ON_TIME"
			statusText := "À l'heure"

			if isCancelled {
				status = "CANCELLED"
				statusText = "Supprimé"
			} else if delayMin > 0 {
				status = "DELAYED"
				statusText = fmt.Sprintf("Retard %d min", delayMin)
			} else if delayMin < -1 {
				statusText = fmt.Sprintf("Avance %d min", -delayMin)
			}

			passage := TrainPassage{
				TrainNumber:     p.N,
				Type:            typeKey,
				TypeLabel:       typeLabel,
				Direction:       "departure",
				OriginUIC:       p.O,
				OriginName:      getStationName(p.O),
				DestinationUIC:  p.De,
				DestinationName: getStationName(p.De),
				ScheduledTime:   FormatSecondsToHHMM(scheduledSec),
				EstimatedTime:   FormatSecondsToHHMM(estimatedSec),
				DelayMinutes:    delayMin,
				Track:           p.V,
				Status:          status,
				StatusText:      statusText,
				RawTimestamp:    int64(scheduledSec),
			}
			timetable.Departures = append(timetable.Departures, passage)
		}

		// Est-ce une arrivée dans cette gare ?
		if p.A != nil {
			scheduledSec := *p.A
			delaySec := 0
			if p.Ra != nil {
				delaySec = *p.Ra
			}
			delayMin := delaySec / 60

			estimatedSec := scheduledSec + delaySec
			status := "ON_TIME"
			statusText := "À l'heure"

			if isCancelled {
				status = "CANCELLED"
				statusText = "Supprimé"
			} else if delayMin > 0 {
				status = "DELAYED"
				statusText = fmt.Sprintf("Retard %d min", delayMin)
			} else if delayMin < -1 {
				statusText = fmt.Sprintf("Avance %d min", -delayMin)
			}

			passage := TrainPassage{
				TrainNumber:     p.N,
				Type:            typeKey,
				TypeLabel:       typeLabel,
				Direction:       "arrival",
				OriginUIC:       p.O,
				OriginName:      getStationName(p.O),
				DestinationUIC:  p.De,
				DestinationName: getStationName(p.De),
				ScheduledTime:   FormatSecondsToHHMM(scheduledSec),
				EstimatedTime:   FormatSecondsToHHMM(estimatedSec),
				DelayMinutes:    delayMin,
				Track:           p.V,
				Status:          status,
				StatusText:      statusText,
				RawTimestamp:    int64(scheduledSec),
			}
			timetable.Arrivals = append(timetable.Arrivals, passage)
		}
	}

	// Trier par heure chronologique
	sort.Slice(timetable.Departures, func(i, j int) bool {
		return timetable.Departures[i].RawTimestamp < timetable.Departures[j].RawTimestamp
	})
	sort.Slice(timetable.Arrivals, func(i, j int) bool {
		return timetable.Arrivals[i].RawTimestamp < timetable.Arrivals[j].RawTimestamp
	})

	// Sauvegarde en cache (avec purge si capacité atteinte)
	c.cacheMu.Lock()
	if len(c.cache) >= maxStationCacheEntries {
		now := time.Now()
		var oldestKey string
		var oldestTime time.Time
		for k, v := range c.cache {
			if now.Sub(v.timestamp) >= stationCacheTTL {
				delete(c.cache, k)
			} else if oldestKey == "" || v.timestamp.Before(oldestTime) {
				oldestKey = k
				oldestTime = v.timestamp
			}
		}
		if len(c.cache) >= maxStationCacheEntries && oldestKey != "" {
			delete(c.cache, oldestKey)
		}
	}
	c.cache[queryCode] = cachedTimetable{
		data:      timetable,
		timestamp: time.Now(),
	}
	c.cacheMu.Unlock()

	return timetable, nil
}

// RawSNCFGlobalFeed représente le flux brut national de sncf.json
type RawSNCFGlobalFeed struct {
	Source           string `json:"source"`
	DonneeDu         string `json:"donnee_du"`
	NbTrains         int    `json:"nb_trains"`
	NbAnnules        int    `json:"nb_annules"`
	NbEnRetard5min   int    `json:"nb_en_retard_5min"`
	NbALHeure        int    `json:"nb_a_l_heure"`
	RetardMedianS    int    `json:"retard_median_s"`
	RetardMaxS       int    `json:"retard_max_s"`
	Trains           map[string]struct {
		P  string `json:"p"`  // Produit
		O  string `json:"o"`  // Origine UIC
		On string `json:"on"` // Origine Nom
		De string `json:"de"` // Dest UIC
		Dn string `json:"dn"` // Dest Nom
		T  int64  `json:"t"`  // Timestamp de mise à jour
		R  int    `json:"r"`  // Retard (secondes)
		An int    `json:"an"` // Annulé
	} `json:"trains"`
}

// FetchGlobalTrainsFeed télécharge le flux complet des trains en direct en France
func (c *APIClient) FetchGlobalTrainsFeed() (*RawSNCFGlobalFeed, error) {
	url := fmt.Sprintf("%s/sncf.json", c.getBaseURL())
	resp, err := c.doGetWithRetry(url)
	if err != nil {
		return nil, fmt.Errorf("erreur requête sncf.json: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sncf.json code retour: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGlobalFeedBytes))
	if err != nil {
		return nil, fmt.Errorf("erreur lecture sncf.json: %w", err)
	}

	var feed RawSNCFGlobalFeed
	if err := json.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("erreur unmarshal sncf.json: %w", err)
	}

	return &feed, nil
}
