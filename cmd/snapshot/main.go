// Programme d'export : génère les fichiers statiques de web/data/ (trains.json,
// timetables.json, stations.json) à partir des données temps réel SNCF, pour GitHub Pages.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"sncfweb/internal/sncf"
)

func r5(v float64) float64 { return math.Round(v*1e5) / 1e5 }
func r1(v float64) float64 { return math.Round(v*10) / 10 }
func r2(v float64) float64 { return math.Round(v*100) / 100 }

type outTrain struct {
	TrainNumber  string       `json:"train_number"`
	Product      string       `json:"product"`
	ProductLabel string       `json:"product_label"`
	OriginName   string       `json:"origin_name"`
	OriginLat    float64      `json:"origin_lat"`
	OriginLon    float64      `json:"origin_lon"`
	DestName     string       `json:"dest_name"`
	DestLat      float64      `json:"dest_lat"`
	DestLon      float64      `json:"dest_lon"`
	CurrentLat   float64      `json:"current_lat"`
	CurrentLon   float64      `json:"current_lon"`
	Bearing      float64      `json:"bearing"`
	Progress     float64      `json:"progress"`
	DelayMinutes int          `json:"delay_minutes"`
	IsCancelled  bool         `json:"is_cancelled"`
	Status       string       `json:"status"`
	StatusText   string       `json:"status_text"`
	Speed        int          `json:"estimated_speed_kmh"`
	Waypoints    [][2]float64 `json:"waypoints,omitempty"`
}

type outPassage struct {
	TrainNumber string `json:"train_number"`
	Type        string `json:"type"`
	OriginName  string `json:"origin_name,omitempty"`
	DestName    string `json:"dest_name,omitempty"`
	Scheduled   string `json:"scheduled_time"`
	Estimated   string `json:"estimated_time"`
	Delay       int    `json:"delay_minutes"`
	Track       string `json:"track,omitempty"`
	Status      string `json:"status"`
}

type outStationTT struct {
	UIC        string       `json:"uic"`
	Name       string       `json:"name"`
	Departures []outPassage `json:"departures"`
	Arrivals   []outPassage `json:"arrivals"`
}

type outStation struct {
	UIC      string  `json:"uic"`
	QueryUIC string  `json:"query_uic,omitempty"`
	Name     string  `json:"name"`
	Segment  string  `json:"segment,omitempty"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

var quickStationUICs = []string{
	"87686006", // Paris - Gare de Lyon
	"87391003", // Paris - Montparnasse
	"87271007", // Paris - Gare du Nord
	"87723197", // Lyon Part-Dieu
	"87751008", // Marseille Saint-Charles
	"87581009", // Bordeaux Saint-Jean
	"87286005", // Lille Flandres
	"87212027", // Strasbourg Ville
}

func conv(ps []sncf.TrainPassage) []outPassage {
	o := make([]outPassage, 0, len(ps))
	for _, p := range ps {
		o = append(o, outPassage{p.TrainNumber, p.Type, p.OriginName, p.DestinationName,
			p.ScheduledTime, p.EstimatedTime, p.DelayMinutes, p.Track, p.Status})
	}
	return o
}

// simplify applique Douglas-Peucker (~200 m), plafonne à 45 points et arrondit à 5 décimales.
func simplify(w [][2]float64) [][2]float64 {
	if len(w) == 0 {
		return nil
	}
	pts := sncf.SimplifyPath(w, 200.0, 45)
	out := make([][2]float64, 0, len(pts))
	for _, pt := range pts {
		p := [2]float64{r5(pt[0]), r5(pt[1])}
		if len(out) == 0 || out[len(out)-1] != p {
			out = append(out, p)
		}
	}
	return out
}

func writeJSON(path string, v interface{}) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %d octets\n", path, len(b))
	return os.Rename(tmp, path)
}

func exportStationsJSON(outDir string, all []sncf.Station) error {
	seenNames := make(map[string]bool, len(all))
	out := make([]outStation, 0, len(all))
	for _, s := range all {
		if s.Name == "" || s.Lat < 41.0 || s.Lat > 51.5 || s.Lon < -5.8 || s.Lon > 10.2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(s.Name))
		if seenNames[key] {
			continue
		}
		seenNames[key] = true
		qUIC := s.QueryUIC
		if qUIC == "" {
			qUIC = s.UIC
		}
		out = append(out, outStation{
			UIC:      s.UIC,
			QueryUIC: qUIC,
			Name:     s.Name,
			Segment:  s.Segment,
			Lat:      r5(s.Lat),
			Lon:      r5(s.Lon),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].UIC < out[j].UIC
	})
	return writeJSON(filepath.Join(outDir, "stations.json"), map[string]interface{}{
		"query":    "",
		"total":    len(out),
		"stations": out,
	})
}

func main() {
	outDir := flag.String("out", "web/data", "dossier de sortie")
	maxStations := flag.Int("stations", 60, "nombre de gares pour les horaires")
	flag.Parse()
	now := time.Now().UTC()

	// Préparer le graphe ferré réel SNCF Réseau avant le calcul des positions/trajectoires
	sncf.WaitRailNetworkReady()

	// 1. Trains vivants
	tr := sncf.GetTrainTracker()
	var trains []sncf.TrainLivePosition
	for i := 0; i < 90; i++ {
		trains = tr.GetLiveTrains("", 0)
		if len(trains) > 0 {
			break
		}
		time.Sleep(time.Second)
	}
	if len(trains) == 0 {
		log.Fatal("aucun train récupéré : snapshot non écrit (fichiers existants conservés)")
	}
	stats := tr.GetNetworkStats()
	out := make([]outTrain, 0, len(trains))
	for _, t := range trains {
		out = append(out, outTrain{t.TrainNumber, t.Product, t.ProductLabel, t.OriginName,
			r5(t.OriginLat), r5(t.OriginLon), t.DestName, r5(t.DestLat), r5(t.DestLon),
			r5(t.CurrentLat), r5(t.CurrentLon), r1(t.Bearing), r2(t.Progress), t.DelayMinutes,
			t.IsCancelled, t.Status, t.StatusText, t.EstimatedSpeed, simplify(t.Waypoints)})
	}
	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		log.Fatal(err)
	}
	if err := writeJSON(filepath.Join(*outDir, "trains.json"), map[string]interface{}{
		"generated_at": now.Format(time.RFC3339), "stats": stats, "total": len(out), "trains": out,
	}); err != nil {
		log.Fatal(err)
	}

	// 2. Annuaire complet des gares françaises (stations.json)
	sm := sncf.GetStationManager()
	if !sm.WaitInitialLoad(90 * time.Second) {
		log.Print("avertissement: délai dépassé pour le chargement complet des gares, export partiel")
	}
	allStations := sm.GetAllStations()
	if err := exportStationsJSON(*outDir, allStations); err != nil {
		log.Fatal(err)
	}

	// 3. Horaires des principales gares : 8 gares rapides en priorité, puis segment A
	selected := make([]sncf.Station, 0, *maxStations)
	seen := make(map[string]bool, *maxStations)
	for _, uic := range quickStationUICs {
		if st, ok := sm.GetStationByUIC(uic); ok && !seen[st.Name] {
			selected = append(selected, st)
			seen[st.Name] = true
		}
	}
	var segA []sncf.Station
	for _, s := range allStations {
		if s.Segment == "A" && s.Lat != 0 && !seen[s.Name] {
			segA = append(segA, s)
		}
	}
	sort.Slice(segA, func(i, j int) bool { return segA[i].Name < segA[j].Name })
	for _, s := range segA {
		if len(selected) >= *maxStations {
			break
		}
		if !seen[s.Name] {
			selected = append(selected, s)
			seen[s.Name] = true
		}
	}

	client := sncf.NewAPIClient()
	res := make([]*outStationTT, len(selected))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 2)
	for i, s := range selected {
		wg.Add(1)
		go func(i int, s sncf.Station) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			code := s.UIC
			if s.QueryUIC != "" {
				code = s.QueryUIC
			}
			var tt *sncf.StationTimetable
			var err error
			for try := 0; try < 3; try++ {
				time.Sleep(300 * time.Millisecond)
				tt, err = client.FetchStationTimetable(code)
				if err == nil {
					break
				}
				time.Sleep(time.Duration(try+1) * 2 * time.Second)
			}
			if err != nil || tt == nil || (len(tt.Departures) == 0 && len(tt.Arrivals) == 0) {
				log.Printf("horaires indisponibles pour %s: %v", s.Name, err)
				return
			}
			res[i] = &outStationTT{code, s.Name, conv(tt.Departures), conv(tt.Arrivals)}
		}(i, s)
	}
	wg.Wait()
	stationsMap := map[string]*outStationTT{}
	for i, r := range res {
		if r == nil {
			continue
		}
		stationsMap[r.UIC] = r
		if selected[i].UIC != r.UIC {
			stationsMap[selected[i].UIC] = r
		}
		for _, u := range selected[i].AllUICs {
			stationsMap[u] = r
		}
	}
	if len(stationsMap) == 0 {
		log.Print("aucun horaire de gare récupéré : timetables.json non écrit")
		return
	}
	if err := writeJSON(filepath.Join(*outDir, "timetables.json"), map[string]interface{}{
		"generated_at": now.Format(time.RFC3339), "stations": stationsMap,
	}); err != nil {
		log.Fatal(err)
	}
}
