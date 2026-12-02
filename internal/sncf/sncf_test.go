package sncf

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestStationSearchAndDeduplication(t *testing.T) {
	sm := GetStationManager()

	// Recherche d'Avignon
	results := sm.SearchStations("Avignon", 10)
	if len(results) == 0 {
		t.Fatalf("Aucune gare trouvée pour 'Avignon'")
	}

	foundTGV := false
	foundCentre := false
	names := make(map[string]bool)

	for _, s := range results {
		if strings.Contains(s.Name, "Avignon TGV") {
			foundTGV = true
			if s.UIC == "" {
				t.Errorf("Avignon TGV a un code UIC vide")
			}
		}
		if strings.Contains(s.Name, "Avignon Centre") {
			foundCentre = true
		}
		if names[s.Name] {
			t.Errorf("Doublon détecté pour la gare %s", s.Name)
		}
		names[s.Name] = true
	}

	if !foundTGV {
		t.Errorf("Avignon TGV non trouvée dans les résultats")
	}
	if !foundCentre {
		t.Errorf("Avignon Centre non trouvée dans les résultats")
	}
}

func TestHaversineAndBearing(t *testing.T) {
	parisLat, parisLon := 48.8443, 2.3734
	lyonLat, lyonLon := 45.7606, 4.8594

	dist := haversineDistance(parisLat, parisLon, lyonLat, lyonLon)
	// La distance à vol d'oiseau Paris-Lyon est d'environ 390-400 km
	if dist < 380 || dist > 420 {
		t.Errorf("Distance Paris-Lyon inattendue: %.2f km (attendu ~390-400km)", dist)
	}

	bearing := calculateBearing(parisLat, parisLon, lyonLat, lyonLon)
	// Direction Sud-Sud-Est: entre 130 et 170 degrés
	if bearing < 130 || bearing > 170 {
		t.Errorf("Cap Paris-Lyon inattendu: %.2f°", bearing)
	}
}

func TestInterpolateRailPosition(t *testing.T) {
	orig := Station{Name: "Paris - Gare de Lyon", Lat: 48.8443, Lon: 2.3734}
	dest := Station{Name: "Marseille Saint-Charles", Lat: 43.3027, Lon: 5.3804}

	// À 50% de progression, le train doit se situer entre Paris et Marseille (proche de Lyon/Avignon)
	lat, lon, bearing, wps := interpolateRailPosition(orig, dest, 0.5)
	if len(wps) == 0 {
		t.Errorf("Waypoints ferroviaires attendus, obtenu 0")
	}

	if lat >= orig.Lat || lat <= dest.Lat {
		t.Errorf("Latitude interpolée invalide: %.4f (doit être entre %.4f et %.4f)", lat, dest.Lat, orig.Lat)
	}
	if lon <= orig.Lon || lon >= dest.Lon {
		t.Errorf("Longitude interpolée invalide: %.4f", lon)
	}
	if bearing < 120 || bearing > 200 {
		t.Errorf("Cap interpolé inattendu: %.2f°", bearing)
	}
}

func TestMapProductType(t *testing.T) {
	tests := []struct {
		input     string
		wantType  string
		wantLabel string
	}{
		{"highSpeedRail", "TGV", "TGV INOUI / OUIGO"},
		{"tgv", "TGV", "TGV INOUI / OUIGO"},
		{"inOui", "TGV", "TGV INOUI / OUIGO"},
		{"regionalRail", "TER", "TER Régional"},
		{"interregionalRail", "TER", "TER Interrégional"},
		{"railShuttle", "TER", "TER Régional"},
		{"suburbanRailway", "TRANSILIEN", "RER / Transilien"},
		{"tramTrain", "TRANSILIEN", "Tram-Train / Périurbain"},
		{"longDistance", "INTERCITES", "Intercités"},
		{"autre", "TRAIN", "Train Voyageurs"},
	}

	for _, tt := range tests {
		typeKey, typeLabel := MapProductType(tt.input)
		if typeKey != tt.wantType {
			t.Errorf("MapProductType(%q) typeKey = %v, attendu %v", tt.input, typeKey, tt.wantType)
		}
		if typeLabel != tt.wantLabel {
			t.Errorf("MapProductType(%q) typeLabel = %v, attendu %v", tt.input, typeLabel, tt.wantLabel)
		}
	}
}

func TestFetchStationTimetable_Retry429ProgressiveBackoff(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		if n <= 3 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"source":"test-429-ok","noms":{"87673004":"Bayonne"},"passages":[]}`))
	}))
	defer srv.Close()

	var sleeps []time.Duration
	client := NewAPIClient()
	client.baseURL = srv.URL
	client.sleepFunc = func(d time.Duration) {
		sleeps = append(sleeps, d)
	}

	tt, err := client.FetchStationTimetable("87673004")
	if err != nil {
		t.Fatalf("FetchStationTimetable a échoué après retries: %v", err)
	}
	if tt.Source != "test-429-ok" {
		t.Errorf("Source inattendue: got %q, want %q", tt.Source, "test-429-ok")
	}
	if got := attempts.Load(); got != 4 {
		t.Errorf("Nombre de tentatives = %d, attendu 4", got)
	}
	if len(sleeps) != 3 {
		t.Fatalf("Nombre d'attentes = %d, attendu 3", len(sleeps))
	}

	expectedMins := []time.Duration{
		600 * time.Millisecond,
		1200 * time.Millisecond,
		1800 * time.Millisecond,
	}
	for i, d := range sleeps {
		minD := expectedMins[i]
		maxD := minD + time.Duration(retryJitterMaxMs)*time.Millisecond
		if d < minD || d >= maxD {
			t.Errorf("Backoff #%d = %v, attendu dans [%v, %v)", i+1, d, minD, maxD)
		}
	}
}

func TestFetchStationTimetable_429ExhaustedWithoutCache(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	var sleeps []time.Duration
	client := NewAPIClient()
	client.baseURL = srv.URL
	client.sleepFunc = func(d time.Duration) {
		sleeps = append(sleeps, d)
	}

	_, err := client.FetchStationTimetable("87673004")
	if err == nil {
		t.Fatalf("Une erreur était attendue après 4 échecs HTTP 429 sans cache")
	}
	if !strings.Contains(err.Error(), "429") {
		t.Errorf("Message d'erreur inattendu: %v", err)
	}
	if got := attempts.Load(); got != 4 {
		t.Errorf("Nombre de tentatives = %d, attendu 4", got)
	}
	if len(sleeps) != 3 {
		t.Errorf("Nombre d'attentes = %d, attendu 3 (pas d'attente après la 4e tentative)", len(sleeps))
	}
}

func TestFetchStationTimetable_ExpiredCacheFallbackAndTTL45s(t *testing.T) {
	var hits atomic.Int32
	var statusCode atomic.Int32
	statusCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		code := int(statusCode.Load())
		if code != http.StatusOK {
			w.WriteHeader(code)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"source":"fresh-feed","noms":{},"passages":[]}`))
	}))
	defer srv.Close()

	client := NewAPIClient()
	client.baseURL = srv.URL
	client.sleepFunc = func(d time.Duration) {}

	const testUIC = "87673004"
	// Résoudre le queryCode exact utilisé par le client
	queryCode := testUIC
	if st, ok := client.sm.GetStationByUIC(testUIC); ok && st.QueryUIC != "" {
		queryCode = st.QueryUIC
	}

	staleTT := &StationTimetable{
		Station: Station{UIC: testUIC, Name: "Bayonne"},
		Source:  "stale-cache",
	}

	// 1. Cache âgé de (TTL - 5s) -> doit être servi depuis le cache sans appel HTTP
	client.cacheMu.Lock()
	client.cache[queryCode] = cachedTimetable{
		data:      staleTT,
		timestamp: time.Now().Add(-(stationCacheTTL - 5*time.Second)),
	}
	client.cacheMu.Unlock()

	got, err := client.FetchStationTimetable(testUIC)
	if err != nil {
		t.Fatalf("Erreur inattendue avec cache valide (< TTL): %v", err)
	}
	if got.Source != "stale-cache" {
		t.Errorf("Attendu données en cache (< TTL), got %q", got.Source)
	}
	if hits.Load() != 0 {
		t.Errorf("Aucun appel HTTP attendu quand le cache < TTL, hits=%d", hits.Load())
	}

	// 2. Cache expiré (TTL + 1s) + upstream en HTTP 429 -> fallback sur le cache expiré
	client.cacheMu.Lock()
	client.cache[queryCode] = cachedTimetable{
		data:      staleTT,
		timestamp: time.Now().Add(-(stationCacheTTL + time.Second)),
	}
	client.cacheMu.Unlock()
	statusCode.Store(http.StatusTooManyRequests)

	got, err = client.FetchStationTimetable(testUIC)
	if err != nil {
		t.Fatalf("Fallback cache expiré attendu sur 429, erreur reçue: %v", err)
	}
	if got.Source != "stale-cache" {
		t.Errorf("Attendu fallback cache expiré sur 429, got %q", got.Source)
	}
	if hits.Load() != 4 {
		t.Errorf("Attendu 4 tentatives sur 429 avant fallback, hits=%d", hits.Load())
	}

	// 3. Cache expiré (46s) + upstream en HTTP 500 -> fallback sur le cache expiré
	hits.Store(0)
	statusCode.Store(http.StatusInternalServerError)

	got, err = client.FetchStationTimetable(testUIC)
	if err != nil {
		t.Fatalf("Fallback cache expiré attendu sur 500, erreur reçue: %v", err)
	}
	if got.Source != "stale-cache" {
		t.Errorf("Attendu fallback cache expiré sur 500, got %q", got.Source)
	}

	// 4. Cache expiré (46s) + upstream OK -> rafraîchit le cache
	hits.Store(0)
	statusCode.Store(http.StatusOK)

	got, err = client.FetchStationTimetable(testUIC)
	if err != nil {
		t.Fatalf("Rafraîchissement attendu sur 200 OK, erreur reçue: %v", err)
	}
	if got.Source != "fresh-feed" {
		t.Errorf("Attendu données rafraîchies, got %q", got.Source)
	}
}

func TestFindRailCorridorWaypoints_AllMajorAxes(t *testing.T) {
	// Vérifier que "Paris - Gare de Lyon" n'est pas confondu avec "Lyon"
	if got := identifyRailNode(Station{Name: "Paris - Gare de Lyon"}); got != "paris_lyon" {
		t.Errorf("identifyRailNode('Paris - Gare de Lyon') = %q, attendu 'paris_lyon'", got)
	}
	if got := identifyRailNode(Station{Name: "Lyon Part-Dieu"}); got != "lyon" {
		t.Errorf("identifyRailNode('Lyon Part-Dieu') = %q, attendu 'lyon'", got)
	}
	if got := identifyRailNode(Station{Name: "Montauban-de-Bretagne"}); got != "" {
		t.Errorf("identifyRailNode('Montauban-de-Bretagne') = %q, attendu vide", got)
	}

	cases := []struct {
		name     string
		orig     Station
		dest     Station
		mustPass []string // Nœuds intermédiaires attendus dans l'ordre
	}{
		{
			name:     "Paris - Lyon - Nice (PLM)",
			orig:     Station{Name: "Paris - Gare de Lyon", Lat: 48.8443, Lon: 2.3734},
			dest:     Station{Name: "Nice Ville", Lat: 43.7045, Lon: 7.2618},
			mustPass: []string{"valence_tgv", "avignon", "marseille", "toulon", "cannes"},
		},
		{
			name:     "Nice - Paris (sens inverse ordonné)",
			orig:     Station{Name: "Nice Ville", Lat: 43.7045, Lon: 7.2618},
			dest:     Station{Name: "Paris - Gare de Lyon", Lat: 48.8443, Lon: 2.3734},
			mustPass: []string{"cannes", "toulon", "marseille", "avignon", "valence_tgv"},
		},
		{
			name:     "Paris - Perpignan",
			orig:     Station{Name: "Paris - Gare de Lyon", Lat: 48.8443, Lon: 2.3734},
			dest:     Station{Name: "Perpignan", Lat: 42.6963, Lon: 2.8797},
			mustPass: []string{"avignon", "nimes", "montpellier", "narbonne"},
		},
		{
			name:     "Paris Montparnasse - Hendaye (Sud-Ouest SEA)",
			orig:     Station{Name: "Paris - Montparnasse", Lat: 48.8412, Lon: 2.3205},
			dest:     Station{Name: "Hendaye", Lat: 43.35313, Lon: -1.78172},
			mustPass: []string{"tours", "poitiers", "angouleme", "bordeaux", "dax", "bayonne"},
		},
		{
			name:     "Paris Austerlitz - Toulouse (POLT Intercités)",
			orig:     Station{Name: "Paris - Austerlitz", Lat: 48.8419, Lon: 2.3662},
			dest:     Station{Name: "Toulouse Matabiau", Lat: 43.61121, Lon: 1.45362},
			mustPass: []string{"orleans", "vierzon", "limoges", "brive", "montauban"},
		},
		{
			name:     "Paris - Brest (Ouest)",
			orig:     Station{Name: "Paris - Montparnasse", Lat: 48.8412, Lon: 2.3205},
			dest:     Station{Name: "Brest", Lat: 48.38811, Lon: -4.47890},
			mustPass: []string{"le_mans", "laval", "rennes", "saint_brieuc", "morlaix"},
		},
		{
			name:     "Paris - Quimper (Bretagne Sud)",
			orig:     Station{Name: "Paris - Montparnasse", Lat: 48.8412, Lon: 2.3205},
			dest:     Station{Name: "Quimper", Lat: 47.99446, Lon: -4.09210},
			mustPass: []string{"le_mans", "rennes", "vannes", "lorient"},
		},
		{
			name:     "Paris - Saint-Nazaire",
			orig:     Station{Name: "Paris - Montparnasse", Lat: 48.8412, Lon: 2.3205},
			dest:     Station{Name: "Saint-Nazaire", Lat: 47.28641, Lon: -2.21110},
			mustPass: []string{"le_mans", "angers", "nantes", "savenay"},
		},
		{
			name:     "Paris - Strasbourg (LGV Est)",
			orig:     Station{Name: "Paris - Gare de l'Est", Lat: 48.8763, Lon: 2.3590},
			dest:     Station{Name: "Strasbourg Ville", Lat: 48.5851, Lon: 7.7345},
			mustPass: []string{"champagne_ardenne_tgv", "meuse_tgv", "lorraine_tgv", "sarrebourg"},
		},
		{
			name:     "Paris - Mulhouse (Ligne 4 Intercités)",
			orig:     Station{Name: "Paris - Gare de l'Est", Lat: 48.8763, Lon: 2.3590},
			dest:     Station{Name: "Mulhouse Ville", Lat: 47.7428, Lon: 7.3432},
			mustPass: []string{"troyes", "chaumont", "culmont", "belfort"},
		},
		{
			name:     "Paris - Dunkerque (Nord)",
			orig:     Station{Name: "Paris - Gare du Nord", Lat: 48.8809, Lon: 2.3553},
			dest:     Station{Name: "Dunkerque", Lat: 51.03047, Lon: 2.36896},
			mustPass: []string{"haute_picardie_tgv", "arras", "lens", "hazebrouck"},
		},
		{
			name:     "Paris - Boulogne - Calais (Côte Picarde)",
			orig:     Station{Name: "Paris - Gare du Nord", Lat: 48.8809, Lon: 2.3553},
			dest:     Station{Name: "Boulogne-sur-Mer", Lat: 50.71570, Lon: 1.60964},
			mustPass: []string{"creil", "amiens", "abbeville", "etaples"},
		},
		{
			name:     "Paris - Calais-Fréthun (LGV Nord via Lille)",
			orig:     Station{Name: "Paris - Gare du Nord", Lat: 48.8809, Lon: 2.3553},
			dest:     Station{Name: "Calais - Fréthun", Lat: 50.90122, Lon: 1.81089},
			mustPass: []string{"haute_picardie_tgv", "arras", "lille"},
		},
		{
			name:     "Paris - Le Havre (Normandie Seine)",
			orig:     Station{Name: "Paris - Saint-Lazare", Lat: 48.8767, Lon: 2.3252},
			dest:     Station{Name: "Le Havre", Lat: 49.49300, Lon: 0.12568},
			mustPass: []string{"mantes", "vernon", "rouen", "yvetot"},
		},
		{
			name:     "Paris - Cherbourg (Normandie Cotentin)",
			orig:     Station{Name: "Paris - Saint-Lazare", Lat: 48.8767, Lon: 2.3252},
			dest:     Station{Name: "Cherbourg", Lat: 49.63350, Lon: -1.62152},
			mustPass: []string{"mantes", "evreux", "lisieux", "caen", "bayeux", "carentan"},
		},
		{
			name:     "Transversal Sud Bordeaux - Marseille",
			orig:     Station{Name: "Bordeaux Saint-Jean", Lat: 44.8259, Lon: -0.5567},
			dest:     Station{Name: "Marseille Saint-Charles", Lat: 43.3027, Lon: 5.3804},
			mustPass: []string{"agen", "toulouse", "carcassonne", "narbonne", "montpellier", "nimes", "arles"},
		},
		{
			name:     "Sillon Rhodanien & Grand Est Lyon - Metz",
			orig:     Station{Name: "Lyon Part-Dieu", Lat: 45.7606, Lon: 4.8594},
			dest:     Station{Name: "Metz Ville", Lat: 49.1097, Lon: 6.1770},
			mustPass: []string{"macon", "chalon", "dijon", "culmont", "toul", "nancy"},
		},
		{
			name:     "Lyon - Annecy via Chambéry",
			orig:     Station{Name: "Lyon Part-Dieu", Lat: 45.7606, Lon: 4.8594},
			dest:     Station{Name: "Annecy", Lat: 45.9016, Lon: 6.1215},
			mustPass: []string{"saint_quentin_fallavier", "chambery", "aix_les_bains"},
		},
		{
			name:     "Paris - Clermont-Ferrand (Bourbonnais)",
			orig:     Station{Name: "Paris - Bercy", Lat: 48.83917, Lon: 2.38278},
			dest:     Station{Name: "Clermont-Ferrand", Lat: 45.77895, Lon: 3.10054},
			mustPass: []string{"montargis", "nevers", "moulins", "vichy"},
		},
		{
			name:     "Clermont-Ferrand - Nîmes (Cévennes)",
			orig:     Station{Name: "Clermont-Ferrand", Lat: 45.77895, Lon: 3.10054},
			dest:     Station{Name: "Nîmes", Lat: 43.83229, Lon: 4.36585},
			mustPass: []string{"brioude", "ales"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			origNode := identifyRailNode(tc.orig)
			destNode := identifyRailNode(tc.dest)
			mid := shortestRailPath(origNode, destNode)
			if len(mid) == 0 {
				t.Fatalf("Aucun chemin trouvé entre %q (%s) et %q (%s)", tc.orig.Name, origNode, tc.dest.Name, destNode)
			}

			// Vérifier l'ordre des nœuds clés
			idx := 0
			for _, node := range mid {
				if idx < len(tc.mustPass) && node == tc.mustPass[idx] {
					idx++
				}
			}
			if idx != len(tc.mustPass) {
				t.Errorf("Nœuds attendus %v dans l'ordre, obtenu %v", tc.mustPass, mid)
			}

			// Vérifier que findRailCorridorWaypoints et interpolateRailPosition produisent des points valides en France
			wps := findRailCorridorWaypoints(tc.orig, tc.dest)
			if len(wps) == 0 {
				t.Fatalf("findRailCorridorWaypoints a renvoyé vide")
			}
			lat, lon, _, _ := interpolateRailPosition(tc.orig, tc.dest, 0.5)
			if lat < 42.0 || lat > 51.5 || lon < -5.0 || lon > 8.5 {
				t.Errorf("Position interpolée hors France métropolitaine: %.4f, %.4f", lat, lon)
			}
		})
	}
}

func TestParisTimeAndFormatDelayMinutes(t *testing.T) {
	if got := ParisLocation().String(); got != "Europe/Paris" {
		t.Errorf("Fuseau horaire attendu Europe/Paris, obtenu %q", got)
	}

	// 2026-12-02T19:30:00Z = 20:30:00 CET (Europe/Paris)
	utcT := time.Date(2026, 12, 2, 19, 30, 15, 0, time.UTC)
	if sec := ParisSecondsSinceMidnight(utcT); sec != 20*3600+30*60+15 {
		t.Errorf("ParisSecondsSinceMidnight(19:30:15Z) = %d, attendu %d", sec, 20*3600+30*60+15)
	}

	delayCases := []struct {
		min  int
		want string
	}{
		{0, "0 min"},
		{10, "10 min"},
		{60, "1h00"},
		{65, "1h05"},
	}
	for _, dc := range delayCases {
		if got := FormatDelayMinutes(dc.min); got != dc.want {
			t.Errorf("FormatDelayMinutes(%d) = %q, attendu %q", dc.min, got, dc.want)
		}
	}
}

func TestFetchStationTimetable_FilteringTracksAndFRSort(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// maintenant_s = 50000 (13:53:20)
		_, _ = w.Write([]byte(`{
			"source": "test-live",
			"donnee_du": "2026-12-02T12:53:20Z",
			"maintenant_s": 50000,
			"noms": {
				"87686006": "Paris - Gare de Lyon - Hall 1 & 2",
				"87686030": "Paris - Gare de Lyon - Banlieue",
				"87751008": "Marseille Saint-Charles",
				"87723197": "Lyon Part-Dieu",
				"87681007": "Corbeil-Essonnes"
			},
			"passages": [
				{"n": "6101", "d": 49500, "v": "11", "p": 1, "pr": "highSpeedRail", "o": "87686006", "de": "87751008", "s": "87686006"},
				{"n": "6103", "d": 49400, "rd": 0, "v": "9", "p": 0, "pr": "highSpeedRail", "o": "87686006", "de": "87751008", "s": "87686006"},
				{"n": "6105", "d": 49400, "rd": 1200, "v": "15", "p": 0, "pr": "highSpeedRail", "o": "87686006", "de": "87751008", "s": "87686006"},
				{"n": "155011", "d": 50400, "v": "2", "p": 0, "pr": "suburbanRailway", "o": "87686030", "de": "87681007", "s": "87686030"},
				{"n": "6621", "d": 50200, "v": "", "p": 0, "x": 1, "pr": "highSpeedRail", "o": "87686006", "de": "87723197", "s": "87686006"}
			]
		}`))
	}))
	defer srv.Close()

	client := NewAPIClient()
	client.baseURL = srv.URL

	tt, err := client.FetchStationTimetable("87686006")
	if err != nil {
		t.Fatalf("FetchStationTimetable erreur: %v", err)
	}

	// 6101 (p=1) et 6103 (passé sans retard) doivent être filtrés -> 3 départs restants : 6621 (50200), 155011 (50400), 6105 (49400+1200=50600)
	if len(tt.Departures) != 3 {
		t.Fatalf("Attendu 3 départs à venir, obtenu %d: %+v", len(tt.Departures), tt.Departures)
	}
	if tt.Departures[0].TrainNumber != "6621" || tt.Departures[0].Status != "CANCELLED" || tt.Departures[0].StatusText != "Arrêt supprimé" {
		t.Errorf("Premier départ attendu 6621 (Arrêt supprimé), obtenu %+v", tt.Departures[0])
	}
	if tt.Departures[1].TrainNumber != "155011" || tt.Departures[1].Track != "2" || tt.Departures[1].SubStation != "Banlieue" {
		t.Errorf("Deuxième départ attendu 155011 voie 2 Banlieue, obtenu %+v", tt.Departures[1])
	}
	if tt.Departures[2].TrainNumber != "6105" || tt.Departures[2].Track != "15" || tt.Departures[2].DelayMinutes != 20 || tt.Departures[2].StatusText != "Retard +20 min" {
		t.Errorf("Troisième départ attendu 6105 voie 15 Retard +20 min, obtenu %+v", tt.Departures[2])
	}
}

func TestBuildLiveTrainsFromFeed_RealMatriculesAndStops(t *testing.T) {
	sm := GetStationManager()
	// 15:00:00 heure de Paris (54000 s)
	now := time.Date(2026, 12, 2, 15, 0, 0, 0, ParisLocation())

	intPtr := func(v int) *int { return &v }

	feed := &RawSNCFGlobalFeed{
		DonneeDu: "2026-12-02T14:00:00Z",
		Trains: map[string]struct {
			P  string         `json:"p"`
			O  string         `json:"o"`
			On string         `json:"on"`
			De string         `json:"de"`
			Dn string         `json:"dn"`
			T  int64          `json:"t"`
			R  int            `json:"r"`
			An int            `json:"an"`
			J  string         `json:"j"`
			Ar []RawTrainStop `json:"ar"`
		}{
			// TGV 9830 Bruxelles-Midi -> Marseille Saint-Charles (en circulation entre Lille et Lyon)
			"9830": {
				P: "highSpeedRail", O: "88140010", On: "Bruxelles-Midi / Brussel-Zuid",
				De: "87751008", Dn: "Marseille Saint-Charles", R: 600,
				Ar: []RawTrainStop{
					{S: "88140010", D: intPtr(47820), P: 1},
					{S: "87286013", A: intPtr(49860), D: intPtr(50460), V: "45", P: 1},
					{S: "87723197", A: intPtr(57600), D: intPtr(57900), Rd: intPtr(600), Ra: intPtr(600), V: "C"},
					{S: "87751008", A: intPtr(64200), Ra: intPtr(600), V: "A"},
				},
			},
			// Train RER RATP EMUE43
			"EMUE43": {
				P: "suburbanRailway", O: "87758607", On: "Châtelet - Les Halles",
				De: "87758029", Dn: "Nanterre - Préfecture", R: 0,
				Ar: []RawTrainStop{
					{S: "87758607", D: intPtr(53820), V: "3", P: 1},
					{S: "87758011", A: intPtr(54120), D: intPtr(54180), V: "2"},
					{S: "87758029", A: intPtr(54360), V: "1"},
				},
			},
			// Train couplé
			"126676-126677": {
				P: "suburbanRailway", O: "87686030", On: "Paris Gare de Lyon Banlieue",
				De: "87682005", Dn: "Melun", R: 0,
				Ar: []RawTrainStop{
					{S: "87686030", D: intPtr(54300), V: "4"},
					{S: "87682005", A: intPtr(56400), V: "2"},
				},
			},
			// Train purement étranger (doit être filtré)
			"9999": {
				P: "local", O: "85030007", On: "Zürich HB",
				De: "85010082", Dn: "Genève Cornavin",
				Ar: []RawTrainStop{
					{S: "85030007", D: intPtr(53000), P: 1},
					{S: "85010082", A: intPtr(56000)},
				},
			},
			// Train déjà arrivé (tous p=1 -> doit être filtré)
			"6201": {
				P: "highSpeedRail", O: "87686006", On: "Paris Gare de Lyon",
				De: "87723197", Dn: "Lyon Part-Dieu",
				Ar: []RawTrainStop{
					{S: "87686006", D: intPtr(40000), P: 1},
					{S: "87723197", A: intPtr(47200), P: 1},
				},
			},
		},
	}

	trains, stats := buildLiveTrainsFromFeed(feed, sm, now)
	if len(trains) != 3 {
		t.Fatalf("Attendu 3 trains actifs touchant la France, obtenu %d: %+v", len(trains), trains)
	}
	if stats.TotalTrains != 3 || stats.DelayedTrains != 1 || stats.OnTimeTrains != 2 {
		t.Errorf("Stats inattendues: %+v", stats)
	}

	var t9830 *TrainLivePosition
	var tCoupled *TrainLivePosition
	for i := range trains {
		if trains[i].TrainNumber == "9830" {
			t9830 = &trains[i]
		}
		if trains[i].TrainNumber == "126676-126677" {
			tCoupled = &trains[i]
		}
	}
	if t9830 == nil {
		t.Fatalf("TGV 9830 Bruxelles -> Marseille manquant !")
	}
	if t9830.NextStopName != "Lyon Part-Dieu" || t9830.NextStopTrack != "C" {
		t.Errorf("Prochain arrêt 9830 attendu Lyon Part-Dieu Voie C, obtenu %q Voie %q", t9830.NextStopName, t9830.NextStopTrack)
	}
	if len(t9830.Stops) != 4 || t9830.DelayMinutes != 10 {
		t.Errorf("Stops/retard 9830 inattendus: stops=%d delay=%d", len(t9830.Stops), t9830.DelayMinutes)
	}
	if tCoupled == nil || !tCoupled.IsStationary {
		t.Errorf("Train couplé 126676-126677 attendu à quai avant départ (IsStationary=true), obtenu %+v", tCoupled)
	}

	// Vérifier la recherche insensible à la casse et par segment couplé via TrainTracker
	tt := &TrainTracker{sm: sm, cachedTrains: trains}
	if got, ok := tt.GetTrainByNumber("9830"); !ok || got.TrainNumber != "9830" {
		t.Errorf("GetTrainByNumber(9830) échoué: ok=%v", ok)
	}
	if got, ok := tt.GetTrainByNumber("126676"); !ok || got.TrainNumber != "126676-126677" {
		t.Errorf("GetTrainByNumber(126676) couplé échoué: ok=%v, got=%q", ok, got.TrainNumber)
	}
	if got, ok := tt.GetTrainByNumber("emue43"); !ok || got.TrainNumber != "EMUE43" {
		t.Errorf("GetTrainByNumber(emue43) insensible à la casse échoué: ok=%v", ok)
	}
}
