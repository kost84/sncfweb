package sncf

import "testing"

func newTestStationManager(stations []Station) *StationManager {
	sm := &StationManager{
		stations: make(map[string]Station, len(stations)),
	}
	for _, s := range stations {
		sm.addOrUpdate(s)
	}
	sm.rebuildList()
	return sm
}

func TestNormalizeStrAccentsAndPunctuation(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"Saint-Étienne Châteaucreux", "saint etienne chateaucreux"},
		{"Évreux", "evreux"},
		{"Chalon-sur-Saône", "chalon sur saone"},
		{"Besançon Franche-Comté TGV", "besancon franche comte tgv"},
		{"Paris - Gare de l'Est", "paris l est"},
		{"Paris - Gare du Nord", "paris nord"},
		{"Paris - Gare de Lyon", "paris lyon"},
		{"Nîmes", "nimes"},
		{"Mâcon", "macon"},
		{"Cœur de Ville", "coeur de ville"},
		{"E\u0301vreux", "evreux"}, // NFD combining acute accent
	}

	for _, tc := range cases {
		if got := normalizeStr(tc.input); got != tc.want {
			t.Errorf("normalizeStr(%q) = %q, attendu %q", tc.input, got, tc.want)
		}
	}
}

func TestSearchStationsVilleFallbackAndRanking(t *testing.T) {
	// Simulation des libellés Open Data SNCF (souvent sans le suffixe "Ville")
	sm := newTestStationManager([]Station{
		{UIC: "87756056", Name: "Nice", Segment: "A"},
		{UIC: "87756254", Name: "Nice Riquier", Segment: "B"},
		{UIC: "87756205", Name: "Nice Saint-Augustin", Segment: "B"},
		{UIC: "87761007", Name: "Valence", Segment: "A"},
		{UIC: "87763029", Name: "Valence TGV", Segment: "A"},
		{UIC: "87317008", Name: "Calais", Segment: "A"},
		{UIC: "87317362", Name: "Calais - Fréthun", Segment: "A"},
		{UIC: "87192039", Name: "Metz", Segment: "A"},
		{UIC: "87192120", Name: "Metz Nord", Segment: "C"},
		{UIC: "87713040", Name: "Dijon", Segment: "A"},
		{UIC: "87713107", Name: "Dijon Porte-Neuve", Segment: "B"},
		{UIC: "87212027", Name: "Strasbourg Ville", Segment: "A"},
		{UIC: "87726000", Name: "Saint-Étienne Châteaucreux", Segment: "A"},
		{UIC: "87386008", Name: "Évreux", Segment: "A"},
		{UIC: "87725002", Name: "Chalon-sur-Saône", Segment: "A"},
		{UIC: "87775007", Name: "Nîmes", Segment: "A"},
		{UIC: "87725606", Name: "Villefranche-sur-Saône", Segment: "B"},
	})

	villeTargets := []struct {
		query   string
		wantUIC string
		wantNom string
	}{
		{"Nice Ville", "87756056", "Nice"},
		{"Valence Ville", "87761007", "Valence"},
		{"Calais Ville", "87317008", "Calais"},
		{"Metz Ville", "87192039", "Metz"},
		{"Dijon Ville", "87713040", "Dijon"},
	}

	for _, tt := range villeTargets {
		results := sm.SearchStations(tt.query, 3)
		if len(results) == 0 {
			t.Fatalf("SearchStations(%q) n'a renvoyé aucune gare (GARE_INTROUVABLE)", tt.query)
		}
		got := results[0]
		if got.UIC != tt.wantUIC || got.Name != tt.wantNom {
			t.Errorf("SearchStations(%q)[0] = (%s, %s), attendu (%s, %s)", tt.query, got.Name, got.UIC, tt.wantNom, tt.wantUIC)
		}
	}

	// Cas inverse : libellé avec "Ville" recherché sans "Ville"
	stras := sm.SearchStations("Strasbourg", 3)
	if len(stras) == 0 || stras[0].UIC != "87212027" {
		t.Errorf("SearchStations(\"Strasbourg\") attendu UIC 87212027, obtenu %+v", stras)
	}

	// Tolérance aux accents
	accentCases := []struct {
		query   string
		wantUIC string
	}{
		{"Evreux", "87386008"},
		{"Saint Etienne Chateaucreux", "87726000"},
		{"Chalon sur Saone", "87725002"},
		{"Nimes", "87775007"},
		{"Villefranche", "87725606"},
		{"Ville", "87725606"}, // "Villefranche-sur-Saône" commence par "ville" (préfixe)
	}

	for _, tc := range accentCases {
		res := sm.SearchStations(tc.query, 3)
		if len(res) == 0 {
			t.Fatalf("SearchStations(%q) n'a renvoyé aucun résultat", tc.query)
		}
		if res[0].UIC != tc.wantUIC {
			t.Errorf("SearchStations(%q)[0].UIC = %s, attendu %s", tc.query, res[0].UIC, tc.wantUIC)
		}
	}
}

func TestDefaultStationManagerVilleQueries(t *testing.T) {
	sm := GetStationManager()
	for _, query := range []string{"Nice Ville", "Metz Ville", "Dijon Ville", "Strasbourg", "Saint Etienne"} {
		res := sm.SearchStations(query, 3)
		if len(res) == 0 || res[0].UIC == "" {
			t.Errorf("SearchStations(%q) sur StationManager par défaut a échoué: %+v", query, res)
		}
	}
}
