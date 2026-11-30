package server

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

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
	s.mux.HandleFunc("/api/trains/", s.handlers.HandleTrainDetails)
	s.mux.HandleFunc("/api/stats", s.handlers.HandleStats)
	s.mux.HandleFunc("/api/health", s.handlers.HandleHealth)

	// Fichiers statiques (Frontend)
	fileServer := http.FileServer(http.Dir(s.staticPath))
	s.mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// Si c'est une requête API non capturée, 404 JSON
		if strings.HasPrefix(r.URL.Path, "/api/") {
			http.NotFound(w, r)
			return
		}

		// Vérifier si le fichier demandé existe
		cleanPath := filepath.Clean(r.URL.Path)
		targetPath := filepath.Join(s.staticPath, cleanPath)
		info, err := os.Stat(targetPath)
		if err != nil || info.IsDir() {
			// Si c'est un répertoire ou inexistant, servir index.html (SPA fallback)
			http.ServeFile(w, r, filepath.Join(s.staticPath, "index.html"))
			return
		}

		fileServer.ServeHTTP(w, r)
	})
}

// Start lance le serveur sur le port spécifié
func (s *Server) Start(port string) error {
	server := &http.Server{
		Addr:         ":" + port,
		Handler:      loggingMiddleware(s.mux),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	log.Printf("[Agent 2 - Backend Golang] Serveur prêt et à l'écoute sur http://localhost:%s", port)
	return server.ListenAndServe()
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
