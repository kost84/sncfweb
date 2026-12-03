package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestDynamicHTMLRendering(t *testing.T) {
	srv := NewServer("../../web")

	req, err := http.NewRequest("GET", "/", nil)
	if err != nil {
		t.Fatalf("Erreur création requête: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Code HTTP attendu 200, obtenu %d", rr.Code)
	}

	contentType := rr.Header().Get("Content-Type")
	if !strings.Contains(contentType, "text/html") {
		t.Errorf("Content-Type text/html attendu, obtenu %s", contentType)
	}

	if rr.Header().Get("X-Powered-By") != "" {
		t.Errorf("X-Powered-By ne doit pas être exposé, obtenu %q", rr.Header().Get("X-Powered-By"))
	}
	if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("X-Content-Type-Options: nosniff attendu, obtenu %q", rr.Header().Get("X-Content-Type-Options"))
	}
	if rr.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("X-Frame-Options: DENY attendu, obtenu %q", rr.Header().Get("X-Frame-Options"))
	}
	if rr.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy attendu, obtenu %q", rr.Header().Get("Referrer-Policy"))
	}
	if !strings.Contains(rr.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Errorf("Content-Security-Policy attendu, obtenu %q", rr.Header().Get("Content-Security-Policy"))
	}
	if !strings.Contains(rr.Header().Get("Content-Security-Policy"), "https://api.trainnomade.fr") {
		t.Errorf("CSP connect-src doit autoriser https://api.trainnomade.fr, obtenu %q", rr.Header().Get("Content-Security-Policy"))
	}
	if Version != "2.1.1-beta" {
		t.Errorf("Version attendue 2.1.1-beta, obtenu %q", Version)
	}

	body := rr.Body.String()

	// Vérifier la présence du meta serveur et de l'initial data
	if !strings.Contains(body, `name="server-rendered" content="true"`) {
		t.Errorf("Le tag meta 'server-rendered' est absent du rendu HTML dynamique")
	}

	if !strings.Contains(body, `id="server-initial-data"`) {
		t.Errorf("Le script 'server-initial-data' est absent du rendu HTML dynamique")
	}

	// Vérifier que le template HTML s'est bien exécuté sans tag {{ erroné non parsé
	if strings.Contains(body, "{{ .Stats") || strings.Contains(body, "{{ .Title") {
		t.Errorf("Des tags de template Go non exécutés subsistent dans le HTML: %s", body[:300])
	}
}

func TestDynamicStationRoute(t *testing.T) {
	srv := NewServer("../../web")

	req, err := http.NewRequest("GET", "/gare/87686006", nil)
	if err != nil {
		t.Fatalf("Erreur création requête: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Code HTTP attendu 200, obtenu %d", rr.Code)
	}

	body := rr.Body.String()
	// La gare 87686006 correspond à Paris Gare de Lyon
	if !strings.Contains(body, "Paris") && !strings.Contains(body, "Horaires") {
		t.Errorf("Le titre dynamique de gare est absent dans le rendu: %s", body[:400])
	}
	if !strings.Contains(body, `<base href="/">`) {
		t.Errorf("<base href=\"/\"> attendu dans le rendu SSR de /gare/{uic}")
	}
}

func TestDynamicTrainRoute(t *testing.T) {
	srv := NewServer("../../web")

	req, err := http.NewRequest("GET", "/train/9830", nil)
	if err != nil {
		t.Fatalf("Erreur création requête: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Code HTTP attendu 200, obtenu %d", rr.Code)
	}

	body := rr.Body.String()
	if !strings.Contains(body, "Train N° 9830") {
		t.Errorf("Le titre dynamique de train est absent: %s", body[:400])
	}
	if !strings.Contains(body, `"train_number":"9830"`) {
		t.Errorf("Payload train_number=9830 manquant dans server-initial-data")
	}
	if !strings.Contains(body, `<base href="/">`) {
		t.Errorf("<base href=\"/\"> attendu dans le rendu SSR de /train/{num}")
	}
}

func TestStaticAssetsServing(t *testing.T) {
	srv := NewServer("../../web")

	req, err := http.NewRequest("GET", "/css/variables.css", nil)
	if err != nil {
		t.Fatalf("Erreur requête CSS: %v", err)
	}

	rr := httptest.NewRecorder()
	srv.mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Code HTTP attendu 200 pour le CSS statique, obtenu %d", rr.Code)
	}

	if !strings.Contains(rr.Header().Get("Content-Type"), "text/css") {
		t.Errorf("Content-Type CSS attendu, obtenu %s", rr.Header().Get("Content-Type"))
	}
}

func TestAPIEndpoints(t *testing.T) {
	srv := NewServer("../../web")

	// 1. Stats endpoint
	reqStats, _ := http.NewRequest("GET", "/api/stats", nil)
	rrStats := httptest.NewRecorder()
	srv.mux.ServeHTTP(rrStats, reqStats)

	if rrStats.Code != http.StatusOK {
		t.Errorf("/api/stats code 200 attendu, obtenu %d", rrStats.Code)
	}

	// 2. Stations search endpoint
	reqStations, _ := http.NewRequest("GET", "/api/stations?q=Lyon&limit=5", nil)
	rrStations := httptest.NewRecorder()
	srv.mux.ServeHTTP(rrStations, reqStations)

	if rrStations.Code != http.StatusOK {
		t.Errorf("/api/stations code 200 attendu, obtenu %d", rrStations.Code)
	}

	// 3. Live trains endpoint
	reqTrains, _ := http.NewRequest("GET", "/api/trains/live?limit=10", nil)
	rrTrains := httptest.NewRecorder()
	srv.mux.ServeHTTP(rrTrains, reqTrains)

	if rrTrains.Code != http.StatusOK {
		t.Errorf("/api/trains/live code 200 attendu, obtenu %d", rrTrains.Code)
	}
}

func TestGzipCompression(t *testing.T) {
	srv := NewServer("../../web")
	handler := gzipMiddleware(srv.mux)

	req, _ := http.NewRequest("GET", "/api/stats", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Code 200 attendu avec Gzip, obtenu %d", rr.Code)
	}

	encoding := rr.Header().Get("Content-Encoding")
	if encoding != "gzip" {
		t.Errorf("Content-Encoding attendu 'gzip', obtenu '%s'", encoding)
	}
}

func TestSSEEndpointInitialEvent(t *testing.T) {
	srv := NewServer("../../web")

	// Tester que l'endpoint SSE refuse d'être compressé par gzip et initialise le flux
	handler := gzipMiddleware(srv.mux)

	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "GET", "/api/trains/stream", nil)
	req.Header.Set("Accept-Encoding", "gzip")

	// Annuler immédiatement le contexte pour sortir de la boucle infinie SSE
	cancel()

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	contentType := rr.Header().Get("Content-Type")
	if contentType != "text/event-stream" {
		t.Errorf("Content-Type attendu 'text/event-stream', obtenu '%s'", contentType)
	}

	encoding := rr.Header().Get("Content-Encoding")
	if encoding == "gzip" {
		t.Errorf("Le flux SSE ne doit pas être compressé en gzip")
	}

	body := rr.Body.String()
	if !strings.Contains(body, "event: trains") {
		t.Errorf("L'événement 'event: trains' est manquant dans le flux initial: %s", body)
	}
}

func TestStaticIndexHTMLCleanAndAssetVersioning(t *testing.T) {
	srv := NewServer("../../web")

	// 1. index.html brut (tel que servi sur GitHub Pages) ne doit contenir aucun tag Go {{ }}
	raw, err := os.ReadFile("../../web/index.html")
	if err != nil {
		t.Fatalf("Impossible de lire web/index.html: %v", err)
	}
	if strings.Contains(string(raw), "{{") || strings.Contains(string(raw), "}}") {
		t.Errorf("web/index.html brut ne doit contenir aucun tag de template Go {{ }}")
	}

	// 2. addAssetVersion doit injecter ?v=Version sur les CSS et JS locaux
	versioned := string(addAssetVersion(raw))
	wantCSS := `href="css/variables.css?v=` + Version + `"`
	wantJS := `src="js/app.js?v=` + Version + `"`
	if !strings.Contains(versioned, wantCSS) {
		t.Errorf("Versioning CSS attendu %q non trouvé", wantCSS)
	}
	if !strings.Contains(versioned, wantJS) {
		t.Errorf("Versioning JS attendu %q non trouvé", wantJS)
	}

	// 3. Le rendu HTTP dynamique doit injecter ?v=Version et server-rendered=true
	req, _ := http.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()
	srv.mux.ServeHTTP(rr, req)
	if !strings.Contains(rr.Body.String(), wantCSS) {
		t.Errorf("Rendu dynamique: asset versionné %q manquant", wantCSS)
	}
}

func TestSecurityUICValidation(t *testing.T) {
	srv := NewServer("../../web")

	badPaths := []string{
		"/api/stations/..%2Fadmin/timetable",
		"/api/stations/abc!def/timetable",
		"/api/stations/1234/timetable",
	}

	for _, p := range badPaths {
		req, err := http.NewRequest("GET", p, nil)
		if err != nil {
			t.Fatalf("Erreur création requête %s: %v", p, err)
		}
		rr := httptest.NewRecorder()
		srv.mux.ServeHTTP(rr, req)
		if rr.Code != http.StatusBadRequest {
			t.Errorf("GET %s: code HTTP 400 attendu, obtenu %d (%s)", p, rr.Code, rr.Body.String())
		}
		if rr.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: X-Content-Type-Options: nosniff manquant", p)
		}
	}
}
