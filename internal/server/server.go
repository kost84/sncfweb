package server

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"sncfweb/internal/sncf"
)

// DynamicPageData encapsule les variables injectées dynamiquement dans index.html
type DynamicPageData struct {
	Title           string
	StationName     string
	StationUIC      string
	Stats           sncf.NetworkStats
	ServerTime      string
	ServerDate      string
	AppVersion      string
	InitialDataJSON template.JS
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
	// API Endpoints
	s.mux.HandleFunc("/api/stations", s.handlers.HandleStations)
	s.mux.HandleFunc("/api/stations/", s.handlers.HandleStationTimetable)
	s.mux.HandleFunc("/api/trains/live", s.handlers.HandleLiveTrains)
	s.mux.HandleFunc("/api/trains/stream", s.handlers.HandleTrainsStream)
	s.mux.HandleFunc("/api/trains/", s.handlers.HandleTrainDetails)
	s.mux.HandleFunc("/api/stats", s.handlers.HandleStats)
	s.mux.HandleFunc("/api/health", s.handlers.HandleHealth)

	// Fichiers statiques (Frontend)
	fileServer := http.FileServer(http.Dir(s.staticPath))

	// Routes dynamiques HTML (SSR & Dynamic Template)
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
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

// renderDynamicHTML pré-calcule et injecte les données temps réel dans index.html
func (s *Server) renderDynamicHTML(w http.ResponseWriter, r *http.Request) {
	tmplPath := filepath.Join(s.staticPath, "index.html")

	tmpl, err := template.ParseFiles(tmplPath)
	if err != nil {
		log.Printf("[Agent 2 - Server] Erreur parsing template dynamique %s: %v", tmplPath, err)
		http.Error(w, "Erreur interne du serveur lors du rendu dynamique", http.StatusInternalServerError)
		return
	}

	stats := s.handlers.tracker.GetNetworkStats()
	now := time.Now()
	serverTime := now.Format("15:04:05")
	serverDate := now.Format("02/01/2006")

	title := "VOIE WEB - Suivi des trains en direct & Horaires de gares"
	stationName := ""
	stationUIC := ""

	// Support des routes dynamiques comme /gare/{uic}
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) >= 2 && pathParts[0] == "gare" {
		uic := pathParts[1]
		if st, found := s.handlers.sm.GetStationByUIC(uic); found {
			stationName = st.Name
			stationUIC = st.UIC
			title = fmt.Sprintf("%s - Horaires de gare en direct | VOIE WEB", st.Name)
		}
	}

	payload := map[string]interface{}{
		"stats":        stats,
		"server_time":  serverTime,
		"server_date":  serverDate,
		"station_name": stationName,
		"station_uic":  stationUIC,
		"app_version":  "2.5.0-dynamic",
	}

	rawJSON, _ := json.Marshal(payload)

	pageData := DynamicPageData{
		Title:           title,
		StationName:     stationName,
		StationUIC:      stationUIC,
		Stats:           stats,
		ServerTime:      serverTime,
		ServerDate:      serverDate,
		AppVersion:      "2.5.0-dynamic",
		InitialDataJSON: template.JS(rawJSON),
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Powered-By", "Golang Dynamic Server (html/template)")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

	if err := tmpl.Execute(w, pageData); err != nil {
		log.Printf("[Agent 2 - Server] Erreur exécution template: %v", err)
	}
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
