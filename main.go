package main

import (
	"fmt"
	"log"
	"os"

	"sncfweb/internal/server"
	"sncfweb/internal/sncf"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	fmt.Println("=============================================================")
	fmt.Println("             PROJET SNCFWEB - TRAFIC EN DIRECT               ")
	fmt.Println("=============================================================")
	fmt.Println("  [Agent 1] Frontend Interactif (HTML5, CSS3, JS, Leaflet)   ")
	fmt.Println("  [Agent 2] Backend Golang (REST API, Concurrency, Server)   ")
	fmt.Println("  [Agent 3] Récupération API SNCF (OpenData & SIRI GTFS-RT)  ")
	fmt.Println("=============================================================")

	// Pré-chauffer le gestionnaire de gares et le tracker
	_ = sncf.GetStationManager()
	_ = sncf.GetTrainTracker()

	staticDir := "web"
	srv := server.NewServer(staticDir)

	fmt.Printf("\n>>> Application disponible sur : http://localhost:%s <<<\n\n", port)
	if err := srv.Start(port); err != nil {
		log.Fatalf("Erreur critique serveur : %v", err)
	}
}
