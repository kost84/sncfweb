package main

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Passage struct {
	TrainNumber     string `json:"train_number"`
	Type            string `json:"type"`
	TypeLabel       string `json:"type_label"`
	Direction       string `json:"direction"`
	OriginUIC       string `json:"origin_uic"`
	OriginName      string `json:"origin_name"`
	DestinationUIC  string `json:"dest_uic"`
	DestinationName string `json:"dest_name"`
	ScheduledTime   string `json:"scheduled_time"`
	EstimatedTime   string `json:"estimated_time"`
	DelayMinutes    int    `json:"delay_minutes"`
	Track           string `json:"track"`
	Status          string `json:"status"`
	StatusText      string `json:"status_text"`
	RawTimestamp    int64  `json:"raw_timestamp"`
}

type TimetableResponse struct {
	Station struct {
		UIC  string `json:"uic"`
		Name string `json:"name"`
	} `json:"station"`
	Departures []Passage `json:"departures"`
	Arrivals   []Passage `json:"arrivals"`
	UpdatedAt  string    `json:"updated_at"`
	Source     string    `json:"source"`
	Error      string    `json:"error"`
}

type StationAuditTarget struct {
	City    string
	Region  string
	Query   string
}

type AuditIssue struct {
	City        string
	StationName string
	UIC         string
	TrainNumber string
	IssueType   string
	Details     string
}

func main() {
	baseURL := "http://localhost:8080"
	if env := os.Getenv("BASE_URL"); env != "" {
		baseURL = env
	}

	client := &http.Client{Timeout: 10 * time.Second}

	// Liste représentative des villes et métropoles dans TOUTES les régions de France
	targets := []StationAuditTarget{
		// Île-de-France
		{"Paris", "Île-de-France", "Paris Lyon"},
		{"Paris", "Île-de-France", "Paris Montparnasse"},
		{"Paris", "Île-de-France", "Paris Nord"},
		{"Paris", "Île-de-France", "Paris Est"},
		{"Paris", "Île-de-France", "Paris Saint-Lazare"},
		{"Paris", "Île-de-France", "Paris Austerlitz"},
		{"Versailles", "Île-de-France", "Versailles Chantiers"},
		{"Roissy", "Île-de-France", "Charles-de-Gaulle 2"},
		{"Chessy", "Île-de-France", "Marne-la-Vallée"},
		{"Melun", "Île-de-France", "Melun"},

		// Auvergne-Rhône-Alpes
		{"Lyon", "Auvergne-Rhône-Alpes", "Lyon Part-Dieu"},
		{"Lyon", "Auvergne-Rhône-Alpes", "Lyon Perrache"},
		{"Grenoble", "Auvergne-Rhône-Alpes", "Grenoble"},
		{"Saint-Étienne", "Auvergne-Rhône-Alpes", "Saint-Étienne Châteaucreux"},
		{"Annecy", "Auvergne-Rhône-Alpes", "Annecy"},
		{"Chambéry", "Auvergne-Rhône-Alpes", "Chambéry"},
		{"Valence", "Auvergne-Rhône-Alpes", "Valence Ville"},
		{"Clermont-Ferrand", "Auvergne-Rhône-Alpes", "Clermont-Ferrand"},
		{"Bourg-en-Bresse", "Auvergne-Rhône-Alpes", "Bourg-en-Bresse"},

		// Provence-Alpes-Côte d'Azur
		{"Marseille", "PACA", "Marseille Saint-Charles"},
		{"Nice", "PACA", "Nice Ville"},
		{"Avignon", "PACA", "Avignon TGV"},
		{"Avignon", "PACA", "Avignon Centre"},
		{"Toulon", "PACA", "Toulon"},
		{"Cannes", "PACA", "Cannes"},
		{"Antibes", "PACA", "Antibes"},
		{"Arles", "PACA", "Arles"},
		{"Aix-en-Provence", "PACA", "Aix-en-Provence"},

		// Nouvelle-Aquitaine
		{"Bordeaux", "Nouvelle-Aquitaine", "Bordeaux Saint-Jean"},
		{"Limoges", "Nouvelle-Aquitaine", "Limoges Bénédictins"},
		{"Poitiers", "Nouvelle-Aquitaine", "Poitiers"},
		{"La Rochelle", "Nouvelle-Aquitaine", "La Rochelle"},
		{"Pau", "Nouvelle-Aquitaine", "Pau"},
		{"Bayonne", "Nouvelle-Aquitaine", "Bayonne"},
		{"Biarritz", "Nouvelle-Aquitaine", "Biarritz"},
		{"Angoulême", "Nouvelle-Aquitaine", "Angoulême"},
		{"Agen", "Nouvelle-Aquitaine", "Agen"},

		// Occitanie
		{"Toulouse", "Occitanie", "Toulouse Matabiau"},
		{"Montpellier", "Occitanie", "Montpellier Saint-Roch"},
		{"Montpellier", "Occitanie", "Montpellier Sud de France"},
		{"Nîmes", "Occitanie", "Nîmes"},
		{"Perpignan", "Occitanie", "Perpignan"},
		{"Béziers", "Occitanie", "Béziers"},
		{"Carcassonne", "Occitanie", "Carcassonne"},
		{"Montauban", "Occitanie", "Montauban"},
		{"Tarbes", "Occitanie", "Tarbes"},

		// Hauts-de-France
		{"Lille", "Hauts-de-France", "Lille Flandres"},
		{"Lille", "Hauts-de-France", "Lille Europe"},
		{"Amiens", "Hauts-de-France", "Amiens"},
		{"Arras", "Hauts-de-France", "Arras"},
		{"Dunkerque", "Hauts-de-France", "Dunkerque"},
		{"Calais", "Hauts-de-France", "Calais Ville"},
		{"Valenciennes", "Hauts-de-France", "Valenciennes"},
		{"Douai", "Hauts-de-France", "Douai"},

		// Grand Est
		{"Strasbourg", "Grand Est", "Strasbourg"},
		{"Metz", "Grand Est", "Metz Ville"},
		{"Nancy", "Grand Est", "Nancy Ville"},
		{"Mulhouse", "Grand Est", "Mulhouse"},
		{"Reims", "Grand Est", "Reims"},
		{"Colmar", "Grand Est", "Colmar"},
		{"Troyes", "Grand Est", "Troyes"},
		{"Thionville", "Grand Est", "Thionville"},

		// Bretagne
		{"Rennes", "Bretagne", "Rennes"},
		{"Brest", "Bretagne", "Brest"},
		{"Quimper", "Bretagne", "Quimper"},
		{"Saint-Malo", "Bretagne", "Saint-Malo"},
		{"Lorient", "Bretagne", "Lorient"},
		{"Vannes", "Bretagne", "Vannes"},
		{"Saint-Brieuc", "Bretagne", "Saint-Brieuc"},

		// Pays de la Loire
		{"Nantes", "Pays de la Loire", "Nantes"},
		{"Angers", "Pays de la Loire", "Angers Saint-Laud"},
		{"Le Mans", "Pays de la Loire", "Le Mans"},
		{"Saint-Nazaire", "Pays de la Loire", "Saint-Nazaire"},
		{"Laval", "Pays de la Loire", "Laval"},

		// Normandie
		{"Rouen", "Normandie", "Rouen Rive Droite"},
		{"Caen", "Normandie", "Caen"},
		{"Le Havre", "Normandie", "Le Havre"},
		{"Cherbourg", "Normandie", "Cherbourg"},
		{"Évreux", "Normandie", "Évreux"},

		// Bourgogne-Franche-Comté
		{"Dijon", "Bourgogne-Franche-Comté", "Dijon Ville"},
		{"Besançon", "Bourgogne-Franche-Comté", "Besançon Viotte"},
		{"Besançon", "Bourgogne-Franche-Comté", "Besançon Franche-Comté TGV"},
		{"Mâcon", "Bourgogne-Franche-Comté", "Mâcon"},
		{"Chalon-sur-Saône", "Bourgogne-Franche-Comté", "Chalon-sur-Saône"},
		{"Belfort", "Bourgogne-Franche-Comté", "Belfort"},
		{"Nevers", "Bourgogne-Franche-Comté", "Nevers"},

		// Centre-Val de Loire
		{"Tours", "Centre-Val de Loire", "Tours"},
		{"Saint-Pierre-des-Corps", "Centre-Val de Loire", "Saint-Pierre-des-Corps"},
		{"Orléans", "Centre-Val de Loire", "Orléans"},
		{"Bourges", "Centre-Val de Loire", "Bourges"},
		{"Chartres", "Centre-Val de Loire", "Chartres"},
		{"Blois", "Centre-Val de Loire", "Blois"},
		{"Châteauroux", "Centre-Val de Loire", "Châteauroux"},
	}

	fmt.Printf("====================================================================\n")
	fmt.Printf("        AUDIT NATIONAL DES HORAIRES DE TOUTES LES VILLES DE FRANCE    \n")
	fmt.Printf("====================================================================\n")
	fmt.Printf("Villes / Gares ciblées : %d réparties dans toutes les régions\n\n", len(targets))

	timeRegex := regexp.MustCompile(`^([01]\d|2[0-3]):([0-5]\d)$`)

	totalStationsAudited := 0
	stationsWithTraffic := 0
	totalPassagesChecked := 0
	totalDeparturesChecked := 0
	totalArrivalsChecked := 0

	var issues []AuditIssue

	for i, target := range targets {
		// 1. Trouver le code UIC via l'endpoint de recherche
		searchURL := fmt.Sprintf("%s/api/stations?q=%s&limit=3", baseURL, strings.ReplaceAll(target.Query, " ", "+"))
		resp, err := client.Get(searchURL)
		if err != nil {
			log.Printf("[%d/%d] ❌ Erreur recherche pour %s: %v", i+1, len(targets), target.City, err)
			continue
		}

		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var searchRes struct {
			Stations []struct {
				UIC      string `json:"uic"`
				QueryUIC string `json:"query_uic"`
				Name     string `json:"name"`
			} `json:"stations"`
		}
		json.Unmarshal(body, &searchRes)

		if len(searchRes.Stations) == 0 {
			issues = append(issues, AuditIssue{
				City:      target.City,
				IssueType: "GARE_INTROUVABLE",
				Details:   fmt.Sprintf("Aucune gare trouvée pour la requête '%s'", target.Query),
			})
			continue
		}

		chosen := searchRes.Stations[0]
		uicToQuery := chosen.UIC
		if chosen.QueryUIC != "" {
			uicToQuery = chosen.QueryUIC
		}

		// 2. Récupérer le tableau des horaires en direct
		timetableURL := fmt.Sprintf("%s/api/stations/%s/timetable", baseURL, uicToQuery)
		ttResp, err := client.Get(timetableURL)
		if err != nil {
			issues = append(issues, AuditIssue{
				City:        target.City,
				StationName: chosen.Name,
				UIC:         uicToQuery,
				IssueType:   "ERREUR_RESEAU",
				Details:     err.Error(),
			})
			continue
		}

		ttBody, _ := io.ReadAll(ttResp.Body)
		ttResp.Body.Close()

		if ttResp.StatusCode != http.StatusOK {
			issues = append(issues, AuditIssue{
				City:        target.City,
				StationName: chosen.Name,
				UIC:         uicToQuery,
				IssueType:   "HTTP_ERREUR",
				Details:     fmt.Sprintf("Code HTTP %d: %s", ttResp.StatusCode, string(ttBody)),
			})
			continue
		}

		var tt TimetableResponse
		if err := json.Unmarshal(ttBody, &tt); err != nil {
			issues = append(issues, AuditIssue{
				City:        target.City,
				StationName: chosen.Name,
				UIC:         uicToQuery,
				IssueType:   "JSON_INVALIDE",
				Details:     err.Error(),
			})
			continue
		}

		totalStationsAudited++
		depCount := len(tt.Departures)
		arrCount := len(tt.Arrivals)
		totalPassages := depCount + arrCount

		if totalPassages > 0 {
			stationsWithTraffic++
		} else {
			issues = append(issues, AuditIssue{
				City:        target.City,
				StationName: chosen.Name,
				UIC:         uicToQuery,
				IssueType:   "AUCUN_TRAIN_PLANIFIE",
				Details:     "Aucun passage dans la fenêtre horaire actuelle",
			})
		}

		// 3. Vérification rigoureuse de chaque passage
		checkPassage := func(p Passage, direction string) {
			totalPassagesChecked++
			if direction == "departure" {
				totalDeparturesChecked++
			} else {
				totalArrivalsChecked++
			}

			// A. Format heure planifiée
			if !timeRegex.MatchString(p.ScheduledTime) {
				issues = append(issues, AuditIssue{
					City:        target.City,
					StationName: chosen.Name,
					UIC:         uicToQuery,
					TrainNumber: p.TrainNumber,
					IssueType:   "FORMAT_HEURE_INVALIDE",
					Details:     fmt.Sprintf("Heure théorique invalide: %s", p.ScheduledTime),
				})
			}

			// B. Format heure estimée
			if !timeRegex.MatchString(p.EstimatedTime) {
				issues = append(issues, AuditIssue{
					City:        target.City,
					StationName: chosen.Name,
					UIC:         uicToQuery,
					TrainNumber: p.TrainNumber,
					IssueType:   "FORMAT_HEURE_ESTIMEE_INVALIDE",
					Details:     fmt.Sprintf("Heure estimée invalide: %s", p.EstimatedTime),
				})
			}

			// C. Cohérence mathématique de l'horaire estimé en fonction du retard
			schedH, _ := strconv.Atoi(p.ScheduledTime[:2])
			schedM, _ := strconv.Atoi(p.ScheduledTime[3:])
			schedSec := (schedH*3600 + schedM*60) % 86400

			estH, _ := strconv.Atoi(p.EstimatedTime[:2])
			estM, _ := strconv.Atoi(p.EstimatedTime[3:])
			estSec := (estH*3600 + estM*60) % 86400

			// Écart calculé en minutes (en tenant compte d'un éventuel passage minuit)
			diffSec := estSec - schedSec
			if diffSec < -43200 {
				diffSec += 86400
			} else if diffSec > 43200 {
				diffSec -= 86400
			}
			diffMin := diffSec / 60

			if diffMin != p.DelayMinutes {
				// Marge de tolérance de 1 minute due aux arrondis des secondes SIRI Lite
				if diffMin-p.DelayMinutes > 1 || p.DelayMinutes-diffMin > 1 {
					issues = append(issues, AuditIssue{
						City:        target.City,
						StationName: chosen.Name,
						UIC:         uicToQuery,
						TrainNumber: p.TrainNumber,
						IssueType:   "INCOHERENCE_CALCUL_RETARD",
						Details:     fmt.Sprintf("Prévu: %s, Estimé: %s, Retard déclaré: %d min, Écart calculé: %d min", p.ScheduledTime, p.EstimatedTime, p.DelayMinutes, diffMin),
					})
				}
			}

			// D. Vérification des noms d'origine et de destination
			targetStationName := p.DestinationName
			if direction == "arrival" {
				targetStationName = p.OriginName
			}
			if targetStationName == "" || strings.TrimSpace(targetStationName) == "" {
				issues = append(issues, AuditIssue{
					City:        target.City,
					StationName: chosen.Name,
					UIC:         uicToQuery,
					TrainNumber: p.TrainNumber,
					IssueType:   "DESTINATION_VIDE",
					Details:     fmt.Sprintf("Origine/Destination vide (UIC: %s)", p.DestinationUIC),
				})
			}
		}

		for _, p := range tt.Departures {
			checkPassage(p, "departure")
		}
		for _, p := range tt.Arrivals {
			checkPassage(p, "arrival")
		}

		fmt.Printf("[%2d/%2d] %-20s (%-22s) -> %2d départs, %2d arrivées (Total: %2d trains)\n",
			i+1, len(targets), target.City, chosen.Name, depCount, arrCount, totalPassages)

		time.Sleep(200 * time.Millisecond)
	}

	fmt.Printf("\n====================================================================\n")
	fmt.Printf("                    RÉSULTATS DE L'AUDIT NATIONAL                   \n")
	fmt.Printf("====================================================================\n")
	fmt.Printf("Gares auditées              : %d / %d\n", totalStationsAudited, len(targets))
	fmt.Printf("Gares avec trafic en direct : %d (%.1f%%)\n", stationsWithTraffic, float64(stationsWithTraffic)/float64(totalStationsAudited)*100)
	fmt.Printf("Passages de trains vérifiés : %d (Départs: %d, Arrivées: %d)\n", totalPassagesChecked, totalDeparturesChecked, totalArrivalsChecked)
	fmt.Printf("Total anomalies détectées   : %d\n", len(issues))

	// Classifier les anomalies
	formatErrors := 0
	calcErrors := 0
	emptyStations := 0
	otherErrors := 0

	for _, issue := range issues {
		switch issue.IssueType {
		case "FORMAT_HEURE_INVALIDE", "FORMAT_HEURE_ESTIMEE_INVALIDE":
			formatErrors++
		case "INCOHERENCE_CALCUL_RETARD":
			calcErrors++
		case "AUCUN_TRAIN_PLANIFIE":
			emptyStations++
		default:
			otherErrors++
		}
	}

	fmt.Printf("\nDétail des vérifications :\n")
	fmt.Printf("  - Erreurs de format d'heure (HH:MM)          : %d\n", formatErrors)
	fmt.Printf("  - Incohérences de calcul horaire/retard      : %d\n", calcErrors)
	fmt.Printf("  - Gares temporairement sans passage direct   : %d\n", emptyStations)
	fmt.Printf("  - Autres erreurs                             : %d\n", otherErrors)

	if len(issues) > 0 {
		fmt.Printf("\n--- Liste des observations détaillées ---\n")
		for _, issue := range issues {
			if issue.IssueType == "AUCUN_TRAIN_PLANIFIE" {
				fmt.Printf("ℹ️  [%s] %s (%s): %s\n", issue.IssueType, issue.StationName, issue.City, issue.Details)
			} else {
				fmt.Printf("⚠️  [%s] Train %s à %s (%s): %s\n", issue.IssueType, issue.TrainNumber, issue.StationName, issue.City, issue.Details)
			}
		}
	} else {
		fmt.Printf("\n✅ 100%% des horaires vérifiés sont rigoureusement exacts et cohérents !\n")
	}
}
