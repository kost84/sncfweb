package sncf

import "time"

// Station représente une gare ferroviaire française (ou un hub frontalier européen)
type Station struct {
	UIC         string   `json:"uic"`
	Name        string   `json:"name"`
	City        string   `json:"city"`
	Segment     string   `json:"segment"` // A: Grande gare, B: Moyenne, C: Locale
	Lat         float64  `json:"lat"`
	Lon         float64  `json:"lon"`
	Departement string   `json:"departement,omitempty"`
	QueryUIC    string   `json:"query_uic,omitempty"` // Pour les gares multi-UICs (ex: 87318964,87981902)
	AllUICs     []string `json:"all_uics,omitempty"`
	Foreign     bool     `json:"foreign,omitempty"`
	Category    string   `json:"category,omitempty"` // TGV, INTERCITES, TER, TRANSILIEN
}

// TrainPassage représente un passage de train dans une gare (départ ou arrivée)
type TrainPassage struct {
	TrainNumber        string `json:"train_number"`
	Type               string `json:"type"`       // TGV, TER, INTERCITES, TRANSILIEN, etc.
	TypeLabel          string `json:"type_label"` // Label convivial
	Direction          string `json:"direction"`  // "departure" ou "arrival"
	OriginUIC          string `json:"origin_uic"`
	OriginName         string `json:"origin_name"`
	DestinationUIC     string `json:"dest_uic"`
	DestinationName    string `json:"dest_name"`
	ScheduledTime      string `json:"scheduled_time"`  // Format HH:MM
	EstimatedTime      string `json:"estimated_time"`  // Format HH:MM avec retard
	DelayMinutes       int    `json:"delay_minutes"`   // Retard en minutes (positif = retard, négatif = avance)
	Track              string `json:"track"`           // Quai / Voie (ex: 2, 11, Hall 1, Voie A)
	SubStation         string `json:"sub_station,omitempty"`
	Status             string `json:"status"`          // ON_TIME, DELAYED, CANCELLED, AT_PLATFORM
	StatusText         string `json:"status_text"`     // "À l'heure", "Retard 10 min", "Supprimé"
	RawTimestamp       int64  `json:"raw_timestamp"`
	EffectiveTimestamp int64  `json:"effective_timestamp,omitempty"`
}

// TrainStop représente un arrêt réel de la desserte d'un train (horaires et voie en heure FR)
type TrainStop struct {
	UIC           string `json:"uic"`
	Name          string `json:"name"`
	ScheduledTime string `json:"scheduled_time"`
	EstimatedTime string `json:"estimated_time"`
	DelayMinutes  int    `json:"delay_minutes"`
	Track         string `json:"track,omitempty"`
	Passed        bool   `json:"passed,omitempty"`
	Cancelled     bool   `json:"cancelled,omitempty"`
}

// TrainLivePosition représente un train en circulation avec son approximation géographique sur les rails
type TrainLivePosition struct {
	TrainNumber    string       `json:"train_number"`
	Product        string       `json:"product"`       // highSpeedRail, regionalRail, etc.
	ProductLabel   string       `json:"product_label"` // TGV INOUI, OUIGO, TER, RER, etc.
	OriginUIC      string       `json:"origin_uic"`
	OriginName     string       `json:"origin_name"`
	OriginLat      float64      `json:"origin_lat"`
	OriginLon      float64      `json:"origin_lon"`
	DestUIC        string       `json:"dest_uic"`
	DestName       string       `json:"dest_name"`
	DestLat        float64      `json:"dest_lat"`
	DestLon        float64      `json:"dest_lon"`
	CurrentLat     float64      `json:"current_lat"`
	CurrentLon     float64      `json:"current_lon"`
	Bearing        float64      `json:"bearing"` // Orientation en degrés (0-360)
	Progress       float64      `json:"progress"` // 0.0 (départ) à 1.0 (terminus)
	DelaySeconds   int          `json:"delay_seconds"`
	DelayMinutes   int          `json:"delay_minutes"`
	IsCancelled    bool         `json:"is_cancelled"`
	IsStationary   bool         `json:"is_stationary,omitempty"`
	Status         string       `json:"status"` // "A_L_HEURE", "RETARDE", "SUPPRIME"
	StatusText     string       `json:"status_text"`
	EstimatedSpeed int          `json:"estimated_speed_kmh"` // Estimation de vitesse moyenne (ex: 280 pour TGV, 120 pour TER)
	DepartureTime  string       `json:"departure_time,omitempty"`
	ArrivalTime    string       `json:"arrival_time,omitempty"`
	NextStopName   string       `json:"next_stop_name,omitempty"`
	NextStopTime   string       `json:"next_stop_time,omitempty"`
	NextStopTrack  string       `json:"next_stop_track,omitempty"`
	LastUpdate     string       `json:"last_update"`
	Waypoints      [][2]float64 `json:"waypoints,omitempty"` // Tracé ferroviaire dense sur les rails réels
	Stops          []TrainStop  `json:"stops,omitempty"`
}

// StationTimetable contient les départs et arrivées en direct d'une gare
type StationTimetable struct {
	Station       Station        `json:"station"`
	Departures    []TrainPassage `json:"departures"`
	Arrivals      []TrainPassage `json:"arrivals"`
	UpdatedAt     time.Time      `json:"updated_at"`
	Source        string         `json:"source"`
	ReferenceTime string         `json:"reference_time,omitempty"`
	FeedTimestamp string         `json:"feed_timestamp,omitempty"`
}

// NetworkStats fournit les indicateurs de ponctualité et trafic national
type NetworkStats struct {
	TotalTrains     int     `json:"total_trains"`
	OnTimeTrains    int     `json:"on_time_trains"`
	DelayedTrains   int     `json:"delayed_trains"`
	CancelledTrains int     `json:"cancelled_trains"`
	PunctualityRate float64 `json:"punctuality_rate"` // % à l'heure
	MaxDelayMinutes int     `json:"max_delay_minutes"`
	MedianDelaySec  int     `json:"median_delay_sec"`
	UpdatedAt       string  `json:"updated_at"`
}
