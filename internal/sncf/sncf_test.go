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
	lat, lon, bearing := interpolateRailPosition(orig, dest, 0.5)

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
