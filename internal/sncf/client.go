package sncf

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

// APIClient gère les appels vers les API temps réel SNCF / GTFS-RT
type APIClient struct {
	httpClient *http.Client
	sm         *StationManager
}

// NewAPIClient instancie le client de données SNCF
func NewAPIClient() *APIClient {
	return &APIClient{
		httpClient: &http.Client{Timeout: 12 * time.Second},
		sm:         GetStationManager(),
	}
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

	url := fmt.Sprintf("https://api.trainnomade.fr/gare/%s.json", queryCode)
	resp, err := c.httpClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("erreur lors de la requête api.trainnomade.fr: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("l'API SNCF a répondu avec le statut HTTP %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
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
	url := "https://api.trainnomade.fr/sncf.json"
	resp, err := c.httpClient.Get(url)
	if err != nil {
		return nil, fmt.Errorf("erreur requête sncf.json: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sncf.json code retour: %d", resp.StatusCode)
	}

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("erreur lecture sncf.json: %w", err)
	}

	var feed RawSNCFGlobalFeed
	if err := json.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("erreur unmarshal sncf.json: %w", err)
	}

	return &feed, nil
}
