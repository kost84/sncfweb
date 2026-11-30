package server

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"sncfweb/internal/sncf"
)

const maxSSEClients = 200

var validTrainNumRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,24}$`)

type APIHandlers struct {
	client     *sncf.APIClient
	sm         *sncf.StationManager
	tracker    *sncf.TrainTracker
	sseClients atomic.Int32
}

func NewAPIHandlers() *APIHandlers {
	return &APIHandlers{
		client:  sncf.NewAPIClient(),
		sm:      sncf.GetStationManager(),
		tracker: sncf.GetTrainTracker(),
	}
}

// jsonResponse encode et renvoie une réponse JSON avec code HTTP
func jsonResponse(w http.ResponseWriter, status int, data interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// HandleStations gère la recherche et la liste des gares
func (h *APIHandlers) HandleStations(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	query := r.URL.Query().Get("q")
	limitStr := r.URL.Query().Get("limit")
	limit := 25
	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 500 {
		limit = 500
	}

	stations := h.sm.SearchStations(query, limit)
	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"query":    query,
		"total":    len(stations),
		"stations": stations,
	})
}

// HandleStationTimetable renvoie les départs et arrivées en direct d'une gare
func (h *APIHandlers) HandleStationTimetable(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Extraire le code UIC du chemin: /api/stations/{uic}/timetable
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 3 {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "Code UIC manquant"})
		return
	}
	uic := pathParts[2]
	if !sncf.IsValidUIC(uic) {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "Code UIC invalide"})
		return
	}

	timetable, err := h.client.FetchStationTimetable(uic)
	if err != nil {
		log.Printf("[Agent 2 - Backend] Erreur horaires gare %s: %v", uic, err)
		jsonResponse(w, http.StatusInternalServerError, map[string]string{
			"error": "Impossible de récupérer les horaires en direct",
		})
		return
	}

	jsonResponse(w, http.StatusOK, timetable)
}

// HandleLiveTrains renvoie les trains en direct avec leur position interpolée
func (h *APIHandlers) HandleLiveTrains(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	productFilter := r.URL.Query().Get("product")
	limitStr := r.URL.Query().Get("limit")
	limit := 0 // Par défaut 0 = retourner tous les trains en circulation (évite toute disparition par troncature)
	if limitStr != "" {
		if parsed, err := strconv.Atoi(limitStr); err == nil && parsed > 0 {
			limit = parsed
		}
	}
	if limit > 5000 {
		limit = 5000
	}

	trains := h.tracker.GetLiveTrains(productFilter, limit)
	stats := h.tracker.GetNetworkStats()

	jsonResponse(w, http.StatusOK, map[string]interface{}{
		"total":  len(trains),
		"stats":  stats,
		"trains": trains,
	})
}

// HandleTrainsStream implémente le flux temps réel Server-Sent Events (SSE)
func (h *APIHandlers) HandleTrainsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming SSE non supporté", http.StatusInternalServerError)
		return
	}

	if h.sseClients.Add(1) > maxSSEClients {
		h.sseClients.Add(-1)
		http.Error(w, "Trop de connexions temps réel actives", http.StatusServiceUnavailable)
		return
	}
	defer h.sseClients.Add(-1)

	// Désactiver le WriteTimeout serveur (15s) pour cette connexion SSE persistante
	rc := http.NewResponseController(w)
	_ = rc.SetWriteDeadline(time.Time{})

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("X-Accel-Buffering", "no")

	ch, initialTrains, initialStats := h.tracker.SubscribeStream()
	defer h.tracker.UnsubscribeStream(ch)

	// Envoyer immédiatement l'état initial des trains
	initialPayload := sncf.SSEEventPayload{
		Type:   "init",
		Stats:  initialStats,
		Total:  len(initialTrains),
		Trains: initialTrains,
	}
	initialBytes, _ := json.Marshal(initialPayload)
	if _, err := fmt.Fprintf(w, "event: trains\ndata: %s\n\n", initialBytes); err != nil {
		return
	}
	flusher.Flush()

	// Keep-alive ticker pour maintenir la connexion active
	keepAliveTicker := time.NewTicker(15 * time.Second)
	defer keepAliveTicker.Stop()

	notify := r.Context().Done()

	for {
		select {
		case <-notify:
			return
		case <-keepAliveTicker.C:
			if _, err := fmt.Fprintf(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case update, ok := <-ch:
			if !ok {
				return
			}
			dataBytes, err := json.Marshal(update)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: trains\ndata: %s\n\n", dataBytes); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// HandleTrainDetails renvoie les informations d'un train par son numéro
func (h *APIHandlers) HandleTrainDetails(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	// /api/trains/{number}
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 3 {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "Numéro de train manquant"})
		return
	}
	trainNum := pathParts[2]
	if !validTrainNumRe.MatchString(trainNum) {
		jsonResponse(w, http.StatusBadRequest, map[string]string{"error": "Numéro de train invalide"})
		return
	}

	train, found := h.tracker.GetTrainByNumber(trainNum)
	if !found {
		jsonResponse(w, http.StatusNotFound, map[string]string{"error": "Train non trouvé ou hors circulation"})
		return
	}

	jsonResponse(w, http.StatusOK, train)
}

// HandleStats renvoie les métriques de trafic national
func (h *APIHandlers) HandleStats(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusOK)
		return
	}

	stats := h.tracker.GetNetworkStats()
	jsonResponse(w, http.StatusOK, stats)
}

// HandleHealth vérifie la bonne santé du serveur
func (h *APIHandlers) HandleHealth(w http.ResponseWriter, r *http.Request) {
	jsonResponse(w, http.StatusOK, map[string]string{
		"status":  "healthy",
		"service": "sncfweb-backend",
		"version": Version,
	})
}
