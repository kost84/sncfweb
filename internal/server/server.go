package server

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"sncfweb/internal/sncf"
)

// Version est l'unique source de vérité du versioning des assets (?v=...) et de app_version.
// Elle est injectée par le serveur dans index.html au rendu (voir addAssetVersion).
const Version = "2.1.0-beta"

const cspHeader = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data: https://server.arcgisonline.com https://*.tiles.openrailwaymap.org; connect-src 'self' https://api.trainnomade.fr https://server.arcgisonline.com https://*.tiles.openrailwaymap.org; font-src 'self'; worker-src 'self'; manifest-src 'self'; object-src 'none'; base-uri 'self'; form-action 'self'; frame-ancestors 'none'"

// setSecurityHeaders ajoute les en-têtes de sécurité HTTP sur les réponses API, statiques et HTML.
func setSecurityHeaders(w http.ResponseWriter, isHTML bool) {
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
	if isHTML {
		h.Set("Content-Security-Policy", cspHeader)
	}
}

var assetRe = regexp.MustCompile(`((?:css|js)/[A-Za-z0-9_.\-]+\.(?:css|js))(")`)

// addAssetVersion ajoute ?v=Version aux assets locaux css/js d'une page HTML.
func addAssetVersion(html []byte) []byte {
	return assetRe.ReplaceAll(html, []byte("${1}?v="+Version+"${2}"))
}

// DynamicPageData encapsule les variables injectées dynamiquement dans index.html
type DynamicPageData struct {
	Title           string
	StationName     string
	StationUIC      string
	Stats           sncf.NetworkStats
	ServerTime      string
	ServerDate      string
	AppVersion      string
	InitialDataJSON string
}

// Server encapsule le serveur HTTP
type Server struct {
	handlers   *APIHandlers
	mux        *http.ServeMux
	staticPath string
}

// NewServer crée une instance configurée du serveur
func NewServer(staticPath string) *Server {
	s := &Server{
		handlers:   NewAPIHandlers(),
		mux:        http.NewServeMux(),
		staticPath: staticPath,
	}
	s.setupRoutes()
	return s
}

func (s *Server) setupRoutes() {
	withHeaders := func(fn http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			setSecurityHeaders(w, false)
			fn(w, r)
		}
	}

	// API Endpoints
	s.mux.HandleFunc("/api/stations", withHeaders(s.handlers.HandleStations))
	s.mux.HandleFunc("/api/stations/", withHeaders(s.handlers.HandleStationTimetable))
	s.mux.HandleFunc("/api/trains/live", withHeaders(s.handlers.HandleLiveTrains))
	s.mux.HandleFunc("/api/trains/stream", withHeaders(s.handlers.HandleTrainsStream))
	s.mux.HandleFunc("/api/trains/", withHeaders(s.handlers.HandleTrainDetails))
	s.mux.HandleFunc("/api/stats", withHeaders(s.handlers.HandleStats))
	s.mux.HandleFunc("/api/health", withHeaders(s.handlers.HandleHealth))

	// Fichiers statiques (Frontend)
	fileServer := http.FileServer(http.Dir(s.staticPath))

	// Routes dynamiques HTML (SSR & Dynamic Template)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w, false)

		// Si c'est une requête API non capturée, 404 JSON
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}

		cleanPath := filepath.Clean(r.URL.Path)

		// Si l'utilisateur demande explicitement la racine ou un document HTML / route dynamique
		isHTMLRequest := cleanPath == "/" || cleanPath == "." || cleanPath == "index.html" || cleanPath == `\` ||
			strings.HasPrefix(cleanPath, "gare") || strings.HasPrefix(cleanPath, "train")

		if isHTMLRequest {
			s.renderDynamicHTML(w, r)
			return
		}

		// Vérifier si un asset statique physique existe (ex: /css/map.css, /js/app.js)
		targetPath := filepath.Join(s.staticPath, cleanPath)
		info, err := os.Stat(targetPath)
		if err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, r)
			return
		}

		// Pour toute autre route non-fichier (SPA Fallback), rendre le HTML dynamique
		s.renderDynamicHTML(w, r)
	})
}

// renderDynamicHTML pré-calcule et injecte les données temps réel dans index.html (sans tags {{ }} dans le HTML source)
func (s *Server) renderDynamicHTML(w http.ResponseWriter, r *http.Request) {
	indexPath := filepath.Join(s.staticPath, "index.html")

	rawHTML, err := os.ReadFile(indexPath)
	if err != nil {
		log.Printf("[Agent 2 - Server] Erreur lecture index.html %s: %v", indexPath, err)
		http.Error(w, "Erreur interne du serveur lors du rendu dynamique", http.StatusInternalServerError)
		return
	}

	stats := s.handlers.tracker.GetNetworkStats()
	now := sncf.NowParis()
	serverTime := now.Format("15:04:05")
	serverDate := now.Format("02/01/2006")

	title := "VOIE WEB - Suivi des trains en direct & Horaires de gares"
	stationName := ""
	stationUIC := ""
	trainNumber := ""

	// Support des routes dynamiques /gare/{uic} et /train/{num}
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) >= 2 && pathParts[0] == "gare" {
		uic := pathParts[1]
		if st, found := s.handlers.sm.GetStationByUIC(uic); found {
			stationName = st.Name
			stationUIC = st.UIC
			title = fmt.Sprintf("%s - Horaires de gare en direct | VOIE WEB", st.Name)
		}
	} else if len(pathParts) >= 2 && pathParts[0] == "train" {
		num := strings.TrimSpace(pathParts[1])
		if num != "" {
			trainNumber = num
			title = fmt.Sprintf("Train N° %s en direct | VOIE WEB", num)
		}
	}

	payload := map[string]interface{}{
		"stats":        stats,
		"server_time":  serverTime,
		"server_date":  serverDate,
		"station_name": stationName,
		"station_uic":  stationUIC,
		"train_number": trainNumber,
		"app_version":  Version,
	}

	rawJSON, _ := json.Marshal(payload)
	safeJSON := strings.ReplaceAll(string(rawJSON), "</", "<\\/")

	doc := string(rawHTML)
	if len(pathParts) >= 2 && (pathParts[0] == "gare" || pathParts[0] == "train") {
		doc = strings.Replace(doc, "<head>", "<head>\n    <base href=\"/\">", 1)
	}
	doc = strings.Replace(doc, `name="server-rendered" content="false"`, `name="server-rendered" content="true"`, 1)
	doc = strings.Replace(doc, `name="server-timestamp" content=""`, fmt.Sprintf(`name="server-timestamp" content="%s"`, html.EscapeString(serverTime)), 1)
	doc = strings.Replace(doc, `<title>VOIE WEB - Suivi des trains en direct &amp; Horaires de gares</title>`, fmt.Sprintf(`<title>%s</title>`, html.EscapeString(title)), 1)

	if stats.TotalTrains > 0 {
		doc = strings.Replace(doc, `id="kpiTotal">--</span>`, fmt.Sprintf(`id="kpiTotal">%d</span>`, stats.TotalTrains), 1)
		doc = strings.Replace(doc, `id="kpiPunctuality">--%</span>`, fmt.Sprintf(`id="kpiPunctuality">%.1f%%</span>`, stats.PunctualityRate), 1)
		doc = strings.Replace(doc, `id="kpiDelayed">--</span>`, fmt.Sprintf(`id="kpiDelayed">%d</span>`, stats.DelayedTrains), 1)
		doc = strings.Replace(doc, `id="kpiMaxDelay">0 min</span>`, fmt.Sprintf(`id="kpiMaxDelay">%d min</span>`, stats.MaxDelayMinutes), 1)
	}

	doc = strings.Replace(
		doc,
		`<script id="server-initial-data" type="application/json">{}</script>`,
		fmt.Sprintf(`<script id="server-initial-data" type="application/json">%s</script>`, safeJSON),
		1,
	)

	setSecurityHeaders(w, true)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	_, _ = w.Write(addAssetVersion([]byte(doc)))
}

// Start lance le serveur sur le port spécifié
func (s *Server) Start(port string) error {
	handler := loggingMiddleware(gzipMiddleware(s.mux))

	server := &http.Server{
		Addr:         ":" + port,
		Handler:      handler,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("[Agent 2 - Backend Golang] Serveur prêt et à l'écoute sur http://localhost:%s (Mode HTML Dynamique, Gzip & SSE activés)", port)
	return server.ListenAndServe()
}

type gzipResponseWriter struct {
	http.ResponseWriter
	writer *gzip.Writer
}

func (g *gzipResponseWriter) Write(b []byte) (int, error) {
	return g.writer.Write(b)
}

func (g *gzipResponseWriter) Flush() {
	if g.writer != nil {
		_ = g.writer.Flush()
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func gzipMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Ne jamais compresser les flux SSE afin de garantir la livraison en continu
		if strings.HasPrefix(r.URL.Path, "/api/trains/stream") {
			next.ServeHTTP(w, r)
			return
		}

		// Vérifier si le client supporte gzip
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next.ServeHTTP(w, r)
			return
		}

		w.Header().Set("Content-Encoding", "gzip")
		w.Header().Set("Vary", "Accept-Encoding")

		gz := gzip.NewWriter(w)
		defer gz.Close()

		gzw := &gzipResponseWriter{ResponseWriter: w, writer: gz}
		next.ServeHTTP(gzw, r)
	})
}

func loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		// Ne logger les requêtes que pour l'API pour garder une console claire
		if strings.HasPrefix(r.URL.Path, "/api/") {
			log.Printf("[Agent 2 - Backend] %s %s (%v)", r.Method, r.URL.Path, time.Since(start))
		}
	})
}
