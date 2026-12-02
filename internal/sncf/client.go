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
	stationCacheTTL        = 25 * time.Second
	maxFetchAttempts       = 4
	retryBaseBackoffMs     = 600
	retryJitterMaxMs       = 300
	maxStationCacheEntries = 500
	maxResponseBodyBytes   = 5 << 20
	maxGlobalFeedBytes     = 16 << 20
	pastPassageGraceSec    = 180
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
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "highspeedrail", "tgv", "inoui", "ouigo":
		return "TGV", "TGV INOUI / OUIGO"
	case "regionalrail", "ter", "crosscountryrail", "railshuttle", "local":
		return "TER", "TER Régional"
	case "interregionalrail":
		return "TER", "TER Interrégional"
	case "longdistance", "intercites":
		return "INTERCITES", "Intercités"
	case "suburbanrailway", "rer", "transilien":
		return "TRANSILIEN", "RER / Transilien"
	case "tramtrain":
		return "TRANSILIEN", "Tram-Train / Périurbain"
	case "international":
		return "EUROSTAR", "Eurostar / Lyria"
	default:
		return "TRAIN", "Train Voyageurs"
	}
}

func computePassageStatus(delaySec int, isFullCancelled, isStopCancelled bool) (delayMin int, status, statusText string) {
	delayMin = delaySec / 60
	status = "ON_TIME"
	statusText = "À l'heure"

	switch {
	case isFullCancelled:
		status = "CANCELLED"
		statusText = "Supprimé"
	case isStopCancelled:
		status = "CANCELLED"
		statusText = "Arrêt supprimé"
	case delayMin > 0:
		status = "DELAYED"
		statusText = fmt.Sprintf("Retard +%s", FormatDelayMinutes(delayMin))
	case delayMin < -1:
		statusText = fmt.Sprintf("Avance %d min", -delayMin)
	}
	return delayMin, status, statusText
}

func extractSubStationLabel(subName, stationName string) string {
	sub := strings.TrimSpace(subName)
	if sub == "" || strings.EqualFold(sub, strings.TrimSpace(stationName)) {
		return ""
	}
	lower := strings.ToLower(sub)
	switch {
	case strings.Contains(lower, "banlieue"):
		return "Banlieue"
	case strings.Contains(lower, "surface"):
		return "Surface"
	case strings.Contains(lower, "hall 1 & 2"):
		return "Hall 1 & 2"
	case strings.Contains(lower, "hall 3") || strings.Contains(lower, "vaugirard"):
		return "Hall 3 Vaugirard"
	}
	if idx := strings.LastIndex(sub, " - "); idx > 0 && idx+3 < len(sub) {
		suffix := strings.TrimSpace(sub[idx+3:])
		if suffix != "" && !strings.EqualFold(suffix, stationName) {
			return suffix
		}
	}
	return ""
}

// FetchStationTimetable récupère les départs et arrivées en direct pour une gare donnée
func (c *APIClient) FetchStationTimetable(uic string) (*StationTimetable, error) {
	station, found := c.sm.GetStationByUIC(uic)
	if !found && strings.Contains(uic, ",") {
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

	// 1. Vérification du cache mémoire (TTL 25s)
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
		Source      string            `json:"source"`
		DonneeDu    string            `json:"donnee_du"`
		MaintenantS int               `json:"maintenant_s"`
		Noms        map[string]string `json:"noms"`
		Passages    []struct {
			N  string `json:"n"`  // Numéro du train
			D  *int   `json:"d"`  // Départ prévu (s depuis minuit heure Paris)
			A  *int   `json:"a"`  // Arrivée prévue (s depuis minuit heure Paris)
			Rd *int   `json:"rd"` // Retard départ (secondes)
			Ra *int   `json:"ra"` // Retard arrivée (secondes)
			V  string `json:"v"`  // Voie / Quai
			P  int    `json:"p"`  // 1 si déjà passé/parti
			X  int    `json:"x"`  // 1 si arrêt supprimé
			Pr string `json:"pr"` // Produit ferroviaire
			O  string `json:"o"`  // UIC Origine
			De string `json:"de"` // UIC Destination
			S  string `json:"s"`  // UIC Gare actuelle
			An int    `json:"an"` // 1 si train entièrement supprimé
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

	nowFR := NowParis()
	refSec := rawData.MaintenantS
	isMultiUIC := strings.Contains(queryCode, ",")

	timetable := &StationTimetable{
		Station:       station,
		Departures:    make([]TrainPassage, 0),
		Arrivals:      make([]TrainPassage, 0),
		UpdatedAt:     nowFR,
		Source:        rawData.Source,
		ReferenceTime: nowFR.Format("15:04:05"),
		FeedTimestamp: rawData.DonneeDu,
	}

	buildPassage := func(direction string, scheduledSec, delaySec int, pN, pPr, pO, pDe, pS, pV string, isFullCancelled, isStopCancelled bool) (TrainPassage, bool) {
		estimatedSec := scheduledSec + delaySec
		if refSec > 0 {
			checkSec := estimatedSec
			if isFullCancelled || isStopCancelled {
				checkSec = scheduledSec
			}
			if checkSec < refSec-pastPassageGraceSec {
				return TrainPassage{}, false
			}
		}

		typeKey, typeLabel := MapProductType(pPr)
		delayMin, status, statusText := computePassageStatus(delaySec, isFullCancelled, isStopCancelled)
		subStation := ""
		if isMultiUIC {
			subStation = extractSubStationLabel(rawData.Noms[pS], station.Name)
		}

		return TrainPassage{
			TrainNumber:        strings.TrimSpace(pN),
			Type:               typeKey,
			TypeLabel:          typeLabel,
			Direction:          direction,
			OriginUIC:          pO,
			OriginName:         getStationName(pO),
			DestinationUIC:     pDe,
			DestinationName:    getStationName(pDe),
			ScheduledTime:      FormatSecondsToHHMM(scheduledSec),
			EstimatedTime:      FormatSecondsToHHMM(estimatedSec),
			DelayMinutes:       delayMin,
			Track:              strings.TrimSpace(pV),
			SubStation:         subStation,
			Status:             status,
			StatusText:         statusText,
			RawTimestamp:       int64(scheduledSec),
			EffectiveTimestamp: int64(estimatedSec),
		}, true
	}

	for _, p := range rawData.Passages {
		// Exclure les trains ayant déjà quitté ou desservi la gare (p == 1)
		if p.P == 1 {
			continue
		}
		isFullCancelled := p.An == 1
		isStopCancelled := p.X == 1 && !isFullCancelled

		// Départ depuis cette gare
		if p.D != nil {
			delaySec := 0
			if p.Rd != nil {
				delaySec = *p.Rd
			}
			if passage, ok := buildPassage("departure", *p.D, delaySec, p.N, p.Pr, p.O, p.De, p.S, p.V, isFullCancelled, isStopCancelled); ok {
				timetable.Departures = append(timetable.Departures, passage)
			}
		}

		// Arrivée dans cette gare
		if p.A != nil {
			delaySec := 0
			if p.Ra != nil {
				delaySec = *p.Ra
			}
			if passage, ok := buildPassage("arrival", *p.A, delaySec, p.N, p.Pr, p.O, p.De, p.S, p.V, isFullCancelled, isStopCancelled); ok {
				timetable.Arrivals = append(timetable.Arrivals, passage)
			}
		}
	}

	sortPassages := func(list []TrainPassage) {
		sort.Slice(list, func(i, j int) bool {
			if list[i].EffectiveTimestamp != list[j].EffectiveTimestamp {
				return list[i].EffectiveTimestamp < list[j].EffectiveTimestamp
			}
			if list[i].RawTimestamp != list[j].RawTimestamp {
				return list[i].RawTimestamp < list[j].RawTimestamp
			}
			return list[i].TrainNumber < list[j].TrainNumber
		})
	}
	sortPassages(timetable.Departures)
	sortPassages(timetable.Arrivals)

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

// RawTrainStop représente un arrêt brut issu du tableau "ar" de sncf.json
type RawTrainStop struct {
	S  string `json:"s"`  // Code UIC de la gare
	A  *int   `json:"a"`  // Arrivée prévue (s depuis minuit Paris)
	D  *int   `json:"d"`  // Départ prévu (s depuis minuit Paris)
	Ra *int   `json:"ra"` // Retard arrivée (s)
	Rd *int   `json:"rd"` // Retard départ (s)
	V  string `json:"v"`  // Voie / Quai
	P  int    `json:"p"`  // 1 si déjà passé
	X  int    `json:"x"`  // 1 si arrêt supprimé
}

// RawSNCFGlobalFeed représente le flux brut national de sncf.json
type RawSNCFGlobalFeed struct {
	Source         string `json:"source"`
	DonneeDu       string `json:"donnee_du"`
	NbTrains       int    `json:"nb_trains"`
	NbAnnules      int    `json:"nb_annules"`
	NbEnRetard5min int    `json:"nb_en_retard_5min"`
	NbALHeure      int    `json:"nb_a_l_heure"`
	RetardMedianS  int    `json:"retard_median_s"`
	RetardMaxS     int    `json:"retard_max_s"`
	Trains         map[string]struct {
		P  string         `json:"p"`  // Produit
		O  string         `json:"o"`  // Origine UIC
		On string         `json:"on"` // Origine Nom
		De string         `json:"de"` // Dest UIC
		Dn string         `json:"dn"` // Dest Nom
		T  int64          `json:"t"`  // Timestamp de mise à jour
		R  int            `json:"r"`  // Retard (secondes)
		An int            `json:"an"` // Annulé
		J  string         `json:"j"`  // Jour de circulation (YYYY-MM-DD)
		Ar []RawTrainStop `json:"ar"` // Liste ordonnée des arrêts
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
