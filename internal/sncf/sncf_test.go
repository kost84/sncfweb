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
		{"regionalRail", "TER", "TER Régional"},
		{"suburbanRailway", "TRANSILIEN", "RER / Transilien"},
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

	// 1. Cache âgé de 40s (< 45s) -> doit être servi depuis le cache sans appel HTTP
	client.cacheMu.Lock()
	client.cache[queryCode] = cachedTimetable{
		data:      staleTT,
		timestamp: time.Now().Add(-40 * time.Second),
	}
	client.cacheMu.Unlock()

	got, err := client.FetchStationTimetable(testUIC)
	if err != nil {
		t.Fatalf("Erreur inattendue avec cache valide (40s): %v", err)
	}
	if got.Source != "stale-cache" {
		t.Errorf("Attendu données en cache (<45s), got %q", got.Source)
	}
	if hits.Load() != 0 {
		t.Errorf("Aucun appel HTTP attendu quand le cache < 45s, hits=%d", hits.Load())
	}

	// 2. Cache expiré (46s >= 45s) + upstream en HTTP 429 -> fallback sur le cache expiré
	client.cacheMu.Lock()
	client.cache[queryCode] = cachedTimetable{
		data:      staleTT,
		timestamp: time.Now().Add(-46 * time.Second),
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
