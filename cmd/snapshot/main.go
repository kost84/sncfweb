// Programme d'export de l'annuaire statique des gares françaises (web/data/stations.json)
// incluant les gares RATP RER A/B et les hubs ferroviaires frontaliers pour le mode temps réel direct.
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
	"time"

	"sncfweb/internal/sncf"
)

func r5(v float64) float64 { return math.Round(v*1e5) / 1e5 }

type outStation struct {
	UIC      string  `json:"uic"`
	QueryUIC string  `json:"query_uic,omitempty"`
	Name     string  `json:"name"`
	Segment  string  `json:"segment,omitempty"`
	Lat      float64 `json:"lat"`
	Lon      float64 `json:"lon"`
}

func exportStationsJSON(outDir string, all []sncf.Station, hubs map[string]sncf.Station) error {
	seenNames := make(map[string]bool, len(all))
	out := make([]outStation, 0, len(all))
	for _, s := range all {
		if s.Foreign || s.Name == "" || s.Lat < 41.0 || s.Lat > 51.5 || s.Lon < -5.8 || s.Lon > 10.2 {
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

	foreignOut := make([]outStation, 0, len(hubs))
	for _, h := range hubs {
		foreignOut = append(foreignOut, outStation{
			UIC:     h.UIC,
			Name:    h.Name,
			Segment: h.Segment,
			Lat:     r5(h.Lat),
			Lon:     r5(h.Lon),
		})
	}
	sort.Slice(foreignOut, func(i, j int) bool {
		return foreignOut[i].UIC < foreignOut[j].UIC
	})

	b, err := json.Marshal(map[string]interface{}{
		"query":        "",
		"total":        len(out),
		"stations":     out,
		"foreign_hubs": foreignOut,
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	path := filepath.Join(outDir, "stations.json")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %d octets (%d gares FR, %d hubs frontaliers)\n", path, len(b), len(out), len(foreignOut))
	return os.Rename(tmp, path)
}

func main() {
	outDir := flag.String("out", "web/data", "dossier de sortie")
	flag.Parse()

	sm := sncf.GetStationManager()
	if !sm.WaitInitialLoad(90 * time.Second) {
		log.Print("avertissement: délai dépassé pour le chargement complet des gares, export partiel")
	}
	allStations := sm.GetAllStations()
	foreignHubs := sm.GetForeignHubs()
	if err := exportStationsJSON(*outDir, allStations, foreignHubs); err != nil {
		log.Fatal(err)
	}
}
