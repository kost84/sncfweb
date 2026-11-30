package sncf

import (
	"strings"
	"testing"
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
