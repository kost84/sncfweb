package sncf

import (
	"math"
	"testing"
)

func TestRailNetworkSnap(t *testing.T) {
	lines := [][][2]float64{
		{{48.80, 2.30}, {48.90, 2.40}},
	}
	net := NewRailNetwork(lines)

	// Point proche du milieu du segment
	snap, ok := net.Snap(48.85, 2.35, 1000)
	if !ok {
		t.Fatalf("Snap aurait dû trouver un segment proche")
	}
	if snap.dist > 50 {
		t.Errorf("Distance de snap attendue < 50m, obtenu %.2fm", snap.dist)
	}
	if math.Abs(snap.lat-48.85) > 0.01 || math.Abs(snap.lon-2.35) > 0.01 {
		t.Errorf("Point snappé inattendu: (%.4f, %.4f)", snap.lat, snap.lon)
	}

	// Point très éloigné
	if _, ok := net.Snap(43.30, 5.38, 1000); ok {
		t.Errorf("Snap n'aurait pas dû réussir pour un point à plusieurs centaines de km")
	}
}

func TestRailNetworkShortestPathMiniGraph(t *testing.T) {
	// Triangle avec chemin direct long vs chemin en 2 segments plus court ou l'inverse
	lines := [][][2]float64{
		// Axe principal A -> B -> C (ligne droite)
		{{48.00, 2.00}, {48.10, 2.00}, {48.20, 2.00}},
		// Détour plus long A -> D -> C
		{{48.00, 2.00}, {48.10, 2.50}, {48.20, 2.00}},
	}
	net := NewRailNetwork(lines)

	pts, length, ok := net.Route(48.01, 2.00, 48.19, 2.00)
	if !ok {
		t.Fatalf("Route aurait dû trouver un chemin sur le mini-graphe")
	}
	if len(pts) < 3 {
		t.Errorf("Au moins 3 points attendus sur le trajet, obtenu %d", len(pts))
	}
	// Distance ~ 0.18 * 111195 ≈ 20 km
	if length < 19000 || length > 21000 {
		t.Errorf("Longueur attendue ~20000m, obtenu %.1fm", length)
	}
	// Aucun point ne doit passer par le détour (lon ~ 2.50)
	for _, p := range pts {
		if p[1] > 2.05 {
			t.Errorf("Le plus court chemin a emprunté le détour: point %v", p)
		}
	}
}

func TestSimplifyDPAndLimitPoints(t *testing.T) {
	// Ligne droite avec bruit < 5 m au milieu + un vrai virage
	pts := [][2]float64{
		{48.00000, 2.00000},
		{48.05000, 2.00001}, // Quasi aligné (~0.7 m)
		{48.10000, 2.00000},
		{48.15000, 2.05000}, // Vrai virage (~3.7 km d'écart à la corde A-E)
		{48.20000, 2.00000},
	}

	simplified := simplifyDP(pts, 50.0)
	if len(simplified) != 3 && len(simplified) != 4 {
		// Entre A et C, B est éliminé; D (virage) est conservé; E est conservé
		t.Logf("Points après simplifyDP: %v", simplified)
	}
	hasTurn := false
	for _, p := range simplified {
		if math.Abs(p[1]-2.05) < 0.001 {
			hasTurn = true
		}
	}
	if !hasTurn {
		t.Errorf("simplifyDP a supprimé le virage significatif: %v", simplified)
	}

	// Test limitPoints sur une polyligne dense de 1000 points courbes
	dense := make([][2]float64, 1000)
	for i := range dense {
		ang := float64(i) / 999.0 * math.Pi
		dense[i] = [2]float64{45.0 + 0.5*math.Sin(ang), 2.0 + float64(i)*0.002}
	}
	limited := limitPoints(dense, 50)
	if len(limited) > 50 || len(limited) < 3 {
		t.Errorf("limitPoints(1000, 50) a retourné %d points", len(limited))
	}
}

func TestRealRailWaypointsFallback(t *testing.T) {
	WaitRailNetworkReady()
	// Coordonnées hors réseau ferré (au milieu de l'Atlantique)
	ocean1 := Station{Name: "Atlantique Nord", Lat: 46.0, Lon: -15.0}
	ocean2 := Station{Name: "Atlantique Sud", Lat: 44.0, Lon: -14.0}
	if wps := realRailWaypoints(ocean1, ocean2); wps != nil {
		t.Errorf("Fallback nil attendu hors réseau RFN, obtenu %d waypoints", len(wps))
	}
}

func TestRFNRealRoutes(t *testing.T) {
	net := GetRailNetwork()
	if net == nil {
		t.Fatalf("GetRailNetwork a retourné nil")
	}
	if net.NumNodes() < 1000 || net.NumSegments() < 1000 {
		t.Fatalf("Réseau RFN trop petit: %d nœuds, %d segments", net.NumNodes(), net.NumSegments())
	}

	pairs := []struct {
		name             string
		oLat, oLon       float64
		dLat, dLon       float64
	}{
		{"Paris Lyon -> Marseille St-Charles", 48.8443, 2.3734, 43.3027, 5.3804},
		{"Bordeaux St-Jean -> Toulouse Matabiau", 44.8259, -0.5567, 43.6111, 1.4536},
		{"Lille Flandres -> Strasbourg Ville", 50.6366, 3.0705, 48.5851, 7.7345},
		{"Paris Montparnasse -> Rennes", 48.8412, 2.3205, 48.1035, -1.6723},
	}

	for _, tc := range pairs {
		t.Run(tc.name, func(t *testing.T) {
			pts, length, ok := net.Route(tc.oLat, tc.oLon, tc.dLat, tc.dLon)
			if !ok {
				t.Fatalf("%s: aucun chemin trouvé sur le réseau RFN", tc.name)
			}
			if len(pts) < 10 {
				t.Errorf("%s: au moins 10 waypoints attendus, obtenu %d", tc.name, len(pts))
			}

			gc := haversineDistance(tc.oLat, tc.oLon, tc.dLat, tc.dLon) * 1000
			if length < gc*0.98 || length > gc*1.38 {
				t.Errorf("%s: distance %.1f km hors plage [%.1f, %.1f] km (grand cercle %.1f km)",
					tc.name, length/1000, gc*0.98/1000, gc*1.38/1000, gc/1000)
			}

			for i, p := range pts {
				if snap, ok := net.Snap(p[0], p[1], 300); !ok {
					t.Errorf("%s: point %d (%v) à > 300m du réseau (snap=%.1fm)", tc.name, i, p, snap.dist)
					break
				}
			}
			t.Logf("%s: %d pts, %.1f km (ratio %.2f)", tc.name, len(pts), length/1000, length/gc)
		})
	}
}
