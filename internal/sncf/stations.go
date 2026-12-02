package sncf

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// StationManager gère l'annuaire de toutes les gares de France
type StationManager struct {
	mu              sync.RWMutex
	stations        map[string]Station // clé: UIC
	byName          []Station
	initialLoadDone chan struct{}
	initialLoadOnce sync.Once
}

var (
	stationManagerInstance *StationManager
	onceStationManager     sync.Once
)

// GetStationManager retourne l'instance unique du gestionnaire de gares
func GetStationManager() *StationManager {
	onceStationManager.Do(func() {
		stationManagerInstance = &StationManager{
			stations:        make(map[string]Station),
			byName:          make([]Station, 0),
			initialLoadDone: make(chan struct{}),
		}
		// Charger les gares clés par défaut immédiatement
		stationManagerInstance.loadDefaultStations()
		// Lancer le chargement asynchrone des 2700+ gares depuis OpenData SNCF
		go stationManagerInstance.fetchSNCFStationsAsync()
	})
	return stationManagerInstance
}

// WaitInitialLoad attend que le premier chargement complet OpenData SNCF soit terminé (ou timeout).
func (sm *StationManager) WaitInitialLoad(timeout time.Duration) bool {
	if sm.initialLoadDone == nil {
		return true
	}
	select {
	case <-sm.initialLoadDone:
		return true
	case <-time.After(timeout):
		return false
	}
}

// GetStationByUIC trouve une gare par son code UIC (avec ou sans zéros initiaux)
func (sm *StationManager) GetStationByUIC(uic string) (Station, bool) {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	cleanUIC := strings.TrimSpace(uic)
	st, exists := sm.stations[cleanUIC]
	if exists {
		return st, true
	}
	// Essayer sans le préfixe 87 ou avec
	if strings.HasPrefix(cleanUIC, "87") {
		st, exists = sm.stations[strings.TrimPrefix(cleanUIC, "87")]
		if exists {
			return st, true
		}
	} else {
		st, exists = sm.stations["87"+cleanUIC]
		if exists {
			return st, true
		}
	}
	return Station{}, false
}

// stripAccents supprime les accents et diacritiques pour une recherche tolérante
func stripAccents(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if unicode.Is(unicode.Mn, r) {
			continue
		}
		switch r {
		case 'à', 'á', 'â', 'ã', 'ä', 'å', 'À', 'Á', 'Â', 'Ã', 'Ä', 'Å':
			b.WriteByte('a')
		case 'æ', 'Æ':
			b.WriteString("ae")
		case 'ç', 'Ç':
			b.WriteByte('c')
		case 'è', 'é', 'ê', 'ë', 'È', 'É', 'Ê', 'Ë':
			b.WriteByte('e')
		case 'ì', 'í', 'î', 'ï', 'Ì', 'Í', 'Î', 'Ï':
			b.WriteByte('i')
		case 'ñ', 'Ñ':
			b.WriteByte('n')
		case 'ò', 'ó', 'ô', 'õ', 'ö', 'ø', 'Ò', 'Ó', 'Ô', 'Õ', 'Ö', 'Ø':
			b.WriteByte('o')
		case 'œ', 'Œ':
			b.WriteString("oe")
		case 'ù', 'ú', 'û', 'ü', 'Ù', 'Ú', 'Û', 'Ü':
			b.WriteByte('u')
		case 'ý', 'ÿ', 'Ý', 'Ÿ':
			b.WriteByte('y')
		case 'ß':
			b.WriteString("ss")
		default:
			b.WriteRune(unicode.ToLower(r))
		}
	}
	return b.String()
}

// normalizeStr nettoie une chaîne pour une recherche insensible aux accents, tirets, apostrophes et variantes
func normalizeStr(s string) string {
	s = stripAccents(s)
	s = strings.ReplaceAll(s, "-", " ")
	s = strings.ReplaceAll(s, "'", " ")
	s = strings.ReplaceAll(s, "’", " ")
	s = strings.ReplaceAll(s, "gare de ", " ")
	s = strings.ReplaceAll(s, "gare du ", " ")
	s = strings.ReplaceAll(s, "gare d ", " ")
	return strings.Join(strings.Fields(s), " ")
}

// secondaryStationWords regroupe les mots génériques secondaires souvent ajoutés ou omis dans les libellés de gares
var secondaryStationWords = map[string]bool{
	"ville":     true,
	"centre":    true,
	"gare":      true,
	"sncf":      true,
	"voyageurs": true,
}

type scoredStation struct {
	station     Station
	norm        string
	tier        int // 0: exact/UIC, 1: préfixe, 2: mots complets, 3: sous-chaîne
	segmentRank int
}

// normalizeSegment normalise un champ segment_drg (ex: "B;A", "A;A", "A;B;A" -> "A")
// en conservant le rang le plus prioritaire (A > B > C).
func normalizeSegment(segment string) string {
	best := ""
	bestRank := 99
	for _, part := range strings.Split(segment, ";") {
		p := strings.ToUpper(strings.TrimSpace(part))
		if p == "" {
			continue
		}
		rank := 3
		switch p {
		case "A":
			rank = 0
		case "B":
			rank = 1
		case "C":
			rank = 2
		}
		if rank < bestRank {
			bestRank = rank
			best = p
		} else if best == "" {
			best = p
		}
	}
	return best
}

// mergeQueryUICs fusionne et déduplique des listes de codes UIC séparés par virgule ou point-virgule.
func mergeQueryUICs(parts ...string) string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		for _, tok := range strings.FieldsFunc(p, func(r rune) bool { return r == ',' || r == ';' }) {
			clean := strings.TrimSpace(tok)
			if clean == "" || seen[clean] {
				continue
			}
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return strings.Join(out, ",")
}

func stationSegmentRank(segment string) int {
	switch normalizeSegment(segment) {
	case "A":
		return 0
	case "B":
		return 1
	case "C":
		return 2
	default:
		return 3
	}
}

func matchStationTier(norm, uic, qRaw, cleanQ string, tokens []string) (int, bool) {
	if norm == cleanQ || uic == qRaw {
		return 0, true
	}
	if strings.HasPrefix(norm, cleanQ) {
		return 1, true
	}

	words := strings.Fields(norm)
	wordSet := make(map[string]bool, len(words))
	for _, w := range words {
		wordSet[w] = true
	}

	allExactWords := true
	allSubstrings := true
	for _, tok := range tokens {
		if !wordSet[tok] {
			allExactWords = false
		}
		if !strings.Contains(norm, tok) {
			allSubstrings = false
			break
		}
	}

	if allExactWords {
		return 2, true
	}
	if allSubstrings {
		return 3, true
	}
	return 0, false
}

func (sm *StationManager) searchNormalized(qRaw, cleanQ string, limit int) []Station {
	tokens := strings.Fields(cleanQ)
	if len(tokens) == 0 {
		return nil
	}

	byNorm := make(map[string]scoredStation)
	for _, s := range sm.byName {
		norm := normalizeStr(s.Name)
		if norm == "" {
			continue
		}
		tier, ok := matchStationTier(norm, s.UIC, qRaw, cleanQ, tokens)
		if !ok {
			continue
		}
		candidate := scoredStation{
			station:     s,
			norm:        norm,
			tier:        tier,
			segmentRank: stationSegmentRank(s.Segment),
		}
		if prev, exists := byNorm[norm]; !exists || candidate.tier < prev.tier || (candidate.tier == prev.tier && candidate.segmentRank < prev.segmentRank) {
			byNorm[norm] = candidate
		}
	}

	if len(byNorm) == 0 {
		return nil
	}

	candidates := make([]scoredStation, 0, len(byNorm))
	for _, c := range byNorm {
		candidates = append(candidates, c)
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].tier != candidates[j].tier {
			return candidates[i].tier < candidates[j].tier
		}
		if candidates[i].segmentRank != candidates[j].segmentRank {
			return candidates[i].segmentRank < candidates[j].segmentRank
		}
		if len(candidates[i].norm) != len(candidates[j].norm) {
			return len(candidates[i].norm) < len(candidates[j].norm)
		}
		return candidates[i].norm < candidates[j].norm
	})

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}

	results := make([]Station, len(candidates))
	for i, c := range candidates {
		results[i] = c.station
	}
	return results
}

// SearchStations recherche des gares par mot-clé (nom, ville, uic) avec recherche par mots-clés tolérante
func (sm *StationManager) SearchStations(query string, limit int) []Station {
	sm.mu.RLock()
	defer sm.mu.RUnlock()

	if limit <= 0 {
		limit = 20
	}

	qRaw := strings.TrimSpace(query)
	if qRaw == "" {
		// Renvoyer les gares principales en premier
		var top []Station
		for _, s := range sm.byName {
			if s.Segment == "A" {
				top = append(top, s)
				if len(top) >= limit {
					break
				}
			}
		}
		return top
	}

	cleanQ := normalizeStr(qRaw)
	if cleanQ == "" {
		return nil
	}

	results := sm.searchNormalized(qRaw, cleanQ, limit)
	if len(results) > 0 {
		return results
	}

	// Repli : ignorer les mots génériques secondaires (ex: "ville", "centre") si aucun résultat direct n'existe
	tokens := strings.Fields(cleanQ)
	filtered := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if !secondaryStationWords[tok] {
			filtered = append(filtered, tok)
		}
	}
	if len(filtered) > 0 && len(filtered) < len(tokens) {
		return sm.searchNormalized(qRaw, strings.Join(filtered, " "), limit)
	}

	return nil
}

// GetAllStations retourne la liste des gares françaises connues (hors hubs étrangers)
func (sm *StationManager) GetAllStations() []Station {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	list := make([]Station, len(sm.byName))
	copy(list, sm.byName)
	return list
}

// GetForeignHubs retourne les hubs ferroviaires frontaliers et européens indexés par UIC.
func (sm *StationManager) GetForeignHubs() map[string]Station {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	out := make(map[string]Station)
	for uic, st := range sm.stations {
		if st.Foreign {
			out[uic] = st
		}
	}
	return out
}

var idfDepartments = map[string]bool{
	"75": true, "77": true, "78": true, "91": true,
	"92": true, "93": true, "94": true, "95": true,
}

var majorTGVStationUICs = map[string]bool{
	"87686006": true, "87391003": true, "87271007": true, "87113001": true,
	"87723197": true, "87722025": true, "87751008": true, "87286005": true,
	"87286013": true, "87581009": true, "87212027": true, "87481002": true,
	"87471003": true, "87611004": true, "87756056": true, "87773002": true,
	"87688887": true, "87747006": true, "87755009": true, "87713040": true,
	"87192039": true, "87141002": true, "87182063": true, "87726000": true,
	"87746008": true, "87718007": true, "87784009": true, "87571000": true,
	"87571240": true, "87396002": true, "87484006": true, "87318964": true,
	"87765008": true, "87754994": true, "87001479": true, "87474007": true,
	"87673400": true, "87763029": true, "87191007": true, "87319012": true,
}

// classifyStationCategory détermine la catégorie ferroviaire de base d'une gare (TGV, INTERCITES, TER, TRANSILIEN).
func classifyStationCategory(name, uic, segment, dept string) string {
	lower := strings.ToLower(name)
	cleanUIC := strings.TrimSpace(uic)
	if strings.HasPrefix(cleanUIC, "87758") {
		return "TRANSILIEN"
	}
	if strings.Contains(lower, "tgv") || majorTGVStationUICs[cleanUIC] {
		return "TGV"
	}
	if cleanUIC == "87547000" || cleanUIC == "87547026" || cleanUIC == "87384008" || cleanUIC == "87384003" {
		return "INTERCITES"
	}
	if idfDepartments[strings.TrimSpace(dept)] {
		return "TRANSILIEN"
	}
	if strings.Contains(lower, "rer") {
		return "TRANSILIEN"
	}
	if normalizeSegment(segment) == "A" && !idfDepartments[strings.TrimSpace(dept)] {
		return "INTERCITES"
	}
	return "TER"
}

func (sm *StationManager) addOrUpdate(s Station) {
	if s.UIC == "" || s.Name == "" {
		return
	}
	if s.Segment != "" {
		s.Segment = normalizeSegment(s.Segment)
	}
	if s.QueryUIC != "" {
		s.QueryUIC = mergeQueryUICs(s.QueryUIC)
	}
	if !s.Foreign && s.Category == "" {
		s.Category = classifyStationCategory(s.Name, s.UIC, s.Segment, s.Departement)
	}
	sm.stations[s.UIC] = s
}

// foreignRailHubs référence les gares frontalières et hubs internationaux reliés au réseau français
// pour localiser les trains internationaux (Eurostar, TGV Bruxelles/Suisse/Allemagne/Italie/Espagne).
var foreignRailHubs = []Station{
	{UIC: "88140010", Name: "Bruxelles-Midi / Brussel-Zuid", City: "Bruxelles", Segment: "A", Lat: 50.83516, Lon: 4.33540, Foreign: true},
	{UIC: "70154000", Name: "London St Pancras International", City: "London", Segment: "A", Lat: 51.52999, Lon: -0.12500, Foreign: true},
	{UIC: "82001000", Name: "Luxembourg", City: "Luxembourg", Segment: "A", Lat: 49.59983, Lon: 6.13444, Foreign: true},
	{UIC: "85010082", Name: "Genève Cornavin", City: "Genève", Segment: "A", Lat: 46.21022, Lon: 6.14245, Foreign: true},
	{UIC: "85000109", Name: "Basel SBB", City: "Basel", Segment: "A", Lat: 47.54751, Lon: 7.58964, Foreign: true},
	{UIC: "85030007", Name: "Zürich HB", City: "Zürich", Segment: "A", Lat: 47.37778, Lon: 8.54028, Foreign: true},
	{UIC: "85011205", Name: "Lausanne", City: "Lausanne", Segment: "A", Lat: 46.51700, Lon: 6.62917, Foreign: true},
	{UIC: "80110684", Name: "Frankfurt am Main Hbf", City: "Frankfurt am Main", Segment: "A", Lat: 50.10657, Lon: 8.66228, Foreign: true},
	{UIC: "80290346", Name: "Stuttgart Hbf", City: "Stuttgart", Segment: "A", Lat: 48.78389, Lon: 9.18167, Foreign: true},
	{UIC: "80203471", Name: "München Hbf", City: "München", Segment: "A", Lat: 48.14083, Lon: 11.55500, Foreign: true},
	{UIC: "80253914", Name: "Saarbrücken Hbf", City: "Saarbrücken", Segment: "A", Lat: 49.24139, Lon: 6.99056, Foreign: true},
	{UIC: "80143099", Name: "Offenburg", City: "Offenburg", Segment: "B", Lat: 48.47588, Lon: 7.94546, Foreign: true},
	{UIC: "80142281", Name: "Karlsruhe Hbf", City: "Karlsruhe", Segment: "A", Lat: 48.99394, Lon: 8.40058, Foreign: true},
	{UIC: "80140087", Name: "Mannheim Hbf", City: "Mannheim", Segment: "A", Lat: 49.47972, Lon: 8.46972, Foreign: true},
	{UIC: "80191031", Name: "Wörth (Rhein)", City: "Wörth am Rhein", Segment: "B", Lat: 49.05167, Lon: 8.26028, Foreign: true},
	{UIC: "83016451", Name: "Milano Porta Garibaldi", City: "Milano", Segment: "A", Lat: 45.48456, Lon: 9.18734, Foreign: true},
	{UIC: "83000356", Name: "Torino Porta Susa", City: "Torino", Segment: "A", Lat: 45.07250, Lon: 7.66583, Foreign: true},
	{UIC: "83045013", Name: "Ventimiglia", City: "Ventimiglia", Segment: "A", Lat: 43.79250, Lon: 7.61000, Foreign: true},
	{UIC: "71718010", Name: "Barcelona-Sants", City: "Barcelona", Segment: "A", Lat: 41.37889, Lon: 2.14000, Foreign: true},
	{UIC: "71793005", Name: "Girona", City: "Girona", Segment: "A", Lat: 41.97917, Lon: 2.81629, Foreign: true},
	{UIC: "71793161", Name: "Figueres Vilafant", City: "Figueres", Segment: "A", Lat: 42.26470, Lon: 2.94268, Foreign: true},
	{UIC: "71116001", Name: "Irun", City: "Irun", Segment: "A", Lat: 43.33921, Lon: -1.80058, Foreign: true},
	{UIC: "88720090", Name: "Charleroi-Central", City: "Charleroi", Segment: "B", Lat: 50.40439, Lon: 4.43866, Foreign: true},
	{UIC: "88850010", Name: "Tournai", City: "Tournai", Segment: "B", Lat: 50.61300, Lon: 3.39660, Foreign: true},
	{UIC: "88960080", Name: "Kortrijk", City: "Kortrijk", Segment: "B", Lat: 50.82417, Lon: 3.26389, Foreign: true},
	{UIC: "88810000", Name: "Mons", City: "Mons", Segment: "B", Lat: 50.45412, Lon: 3.94174, Foreign: true},
	{UIC: "85015008", Name: "Martigny", City: "Martigny", Segment: "B", Lat: 46.10549, Lon: 7.07984, Foreign: true},
	{UIC: "85001263", Name: "Porrentruy", City: "Porrentruy", Segment: "B", Lat: 47.41954, Lon: 7.07943, Foreign: true},
	{UIC: "85001099", Name: "Delémont", City: "Delémont", Segment: "B", Lat: 47.36219, Lon: 7.34909, Foreign: true},
	{UIC: "85042218", Name: "Neuchâtel", City: "Neuchâtel", Segment: "B", Lat: 46.99646, Lon: 6.93571, Foreign: true},
	{UIC: "85043141", Name: "La Chaux-de-Fonds", City: "La Chaux-de-Fonds", Segment: "B", Lat: 47.09790, Lon: 6.82575, Foreign: true},
	{UIC: "85010231", Name: "Coppet", City: "Coppet", Segment: "C", Lat: 46.31752, Lon: 6.18796, Foreign: true},
}

// loadDefaultStations amorce les principales gares françaises, les gares RATP RER A/B et les hubs frontaliers
func (sm *StationManager) loadDefaultStations() {
	defaults := []Station{
		{UIC: "87686006", Name: "Paris - Gare de Lyon", City: "Paris", Segment: "A", Lat: 48.84430, Lon: 2.37340, QueryUIC: "87686030,87686006"},
		{UIC: "87686030", Name: "Paris - Gare de Lyon", City: "Paris", Segment: "A", Lat: 48.84430, Lon: 2.37340, QueryUIC: "87686030,87686006"},
		{UIC: "87271007", Name: "Paris - Gare du Nord", City: "Paris", Segment: "A", Lat: 48.88090, Lon: 2.35530, QueryUIC: "87271031,87271023,87271007"},
		{UIC: "87271023", Name: "Paris - Gare du Nord", City: "Paris", Segment: "A", Lat: 48.88090, Lon: 2.35530, QueryUIC: "87271031,87271023,87271007"},
		{UIC: "87271031", Name: "Paris - Gare du Nord", City: "Paris", Segment: "A", Lat: 48.88090, Lon: 2.35530, QueryUIC: "87271031,87271023,87271007"},
		{UIC: "87391003", Name: "Paris - Montparnasse", City: "Paris", Segment: "A", Lat: 48.84120, Lon: 2.32050, QueryUIC: "87391003,87391011,87391102"},
		{UIC: "87391011", Name: "Paris - Montparnasse", City: "Paris", Segment: "A", Lat: 48.84120, Lon: 2.32050, QueryUIC: "87391003,87391011,87391102"},
		{UIC: "87391102", Name: "Paris - Montparnasse", City: "Paris", Segment: "A", Lat: 48.84120, Lon: 2.32050, QueryUIC: "87391003,87391011,87391102"},
		{UIC: "87113001", Name: "Paris - Gare de l'Est", City: "Paris", Segment: "A", Lat: 48.87630, Lon: 2.35900},
		{UIC: "87384008", Name: "Paris - Saint-Lazare", City: "Paris", Segment: "A", Lat: 48.87670, Lon: 2.32520, QueryUIC: "87384008,87384003"},
		{UIC: "87384003", Name: "Paris - Saint-Lazare", City: "Paris", Segment: "A", Lat: 48.87670, Lon: 2.32520, QueryUIC: "87384008,87384003"},
		{UIC: "87547000", Name: "Paris - Austerlitz", City: "Paris", Segment: "A", Lat: 48.84190, Lon: 2.36620, QueryUIC: "87547026,87547000"},
		{UIC: "87547026", Name: "Paris - Austerlitz", City: "Paris", Segment: "A", Lat: 48.84190, Lon: 2.36620, QueryUIC: "87547026,87547000"},
		{UIC: "87723197", Name: "Lyon Part-Dieu", City: "Lyon", Segment: "A", Lat: 45.76060, Lon: 4.85940},
		{UIC: "87722025", Name: "Lyon Perrache", City: "Lyon", Segment: "A", Lat: 45.74850, Lon: 4.82580},
		{UIC: "87751008", Name: "Marseille Saint-Charles", City: "Marseille", Segment: "A", Lat: 43.30270, Lon: 5.38040},
		{UIC: "87286005", Name: "Lille Flandres", City: "Lille", Segment: "A", Lat: 50.63660, Lon: 3.07050},
		{UIC: "87286013", Name: "Lille Europe", City: "Lille", Segment: "A", Lat: 50.63930, Lon: 3.07590},
		{UIC: "87581009", Name: "Bordeaux Saint-Jean", City: "Bordeaux", Segment: "A", Lat: 44.82590, Lon: -0.55670},
		{UIC: "87212027", Name: "Strasbourg Ville", City: "Strasbourg", Segment: "A", Lat: 48.58510, Lon: 7.73450},
		{UIC: "87481002", Name: "Nantes", City: "Nantes", Segment: "A", Lat: 47.21730, Lon: -1.54200},
		{UIC: "87471003", Name: "Rennes", City: "Rennes", Segment: "A", Lat: 48.10350, Lon: -1.67230},
		{UIC: "87611004", Name: "Toulouse Matabiau", City: "Toulouse", Segment: "A", Lat: 43.61110, Lon: 1.45360},
		{UIC: "87756056", Name: "Nice Ville", City: "Nice", Segment: "A", Lat: 43.70450, Lon: 7.26180},
		{UIC: "87773002", Name: "Montpellier Saint-Roch", City: "Montpellier", Segment: "A", Lat: 43.60470, Lon: 3.88050},
		{UIC: "87688887", Name: "Montpellier Sud de France", City: "Montpellier", Segment: "A", Lat: 43.59360, Lon: 3.93180},
		{UIC: "87747006", Name: "Grenoble", City: "Grenoble", Segment: "A", Lat: 45.19130, Lon: 5.71450},
		{UIC: "87755009", Name: "Toulon", City: "Toulon", Segment: "A", Lat: 43.12830, Lon: 5.92980},
		{UIC: "87713040", Name: "Dijon Ville", City: "Dijon", Segment: "A", Lat: 47.32360, Lon: 5.02720},
		{UIC: "87192039", Name: "Metz Ville", City: "Metz", Segment: "A", Lat: 49.10970, Lon: 6.17700},
		{UIC: "87141002", Name: "Nancy Ville", City: "Nancy", Segment: "A", Lat: 48.68990, Lon: 6.17420},
		{UIC: "87182063", Name: "Mulhouse Ville", City: "Mulhouse", Segment: "A", Lat: 47.74280, Lon: 7.34320},
		{UIC: "87726000", Name: "Saint-Étienne Châteaucreux", City: "Saint-Étienne", Segment: "A", Lat: 45.44330, Lon: 4.40010},
		{UIC: "87746008", Name: "Annecy", City: "Annecy", Segment: "A", Lat: 45.90160, Lon: 6.12150},
		{UIC: "87718007", Name: "Besançon Viotte", City: "Besançon", Segment: "A", Lat: 47.24720, Lon: 6.02190},
		{UIC: "87784009", Name: "Perpignan", City: "Perpignan", Segment: "A", Lat: 42.69630, Lon: 2.87970},
		{UIC: "87571000", Name: "Tours", City: "Tours", Segment: "A", Lat: 47.38980, Lon: 0.69360},
		{UIC: "87571240", Name: "Saint-Pierre-des-Corps", City: "Tours", Segment: "A", Lat: 47.38550, Lon: 0.72380, QueryUIC: "87571240,87571026"},
		{UIC: "87571026", Name: "Saint-Pierre-des-Corps", City: "Tours", Segment: "A", Lat: 47.38550, Lon: 0.72380, QueryUIC: "87571240,87571026"},
		{UIC: "87396002", Name: "Le Mans", City: "Le Mans", Segment: "A", Lat: 47.99530, Lon: 0.19250},
		{UIC: "87411017", Name: "Rouen Rive Droite", City: "Rouen", Segment: "A", Lat: 49.44910, Lon: 1.09390, QueryUIC: "87411017,87381504"},
		{UIC: "87381504", Name: "Rouen Rive Droite", City: "Rouen", Segment: "A", Lat: 49.44910, Lon: 1.09390, QueryUIC: "87411017,87381504"},
		{UIC: "87444000", Name: "Caen", City: "Caen", Segment: "A", Lat: 49.17640, Lon: -0.34750},
		{UIC: "87484006", Name: "Angers Saint-Laud", City: "Angers", Segment: "A", Lat: 47.46470, Lon: -0.55670},
		{UIC: "87682005", Name: "Melun", City: "Melun", Segment: "B", Lat: 48.52730, Lon: 2.65580},
		{UIC: "87682302", Name: "Montereau", City: "Montereau", Segment: "B", Lat: 48.38420, Lon: 2.95670},
		{UIC: "87684001", Name: "Montargis", City: "Montargis", Segment: "B", Lat: 47.99610, Lon: 2.74230},
		{UIC: "87765008", Name: "Avignon Centre", City: "Avignon", Segment: "A", Lat: 43.94190, Lon: 4.805281},
		{UIC: "87318964", Name: "Avignon TGV", City: "Avignon", Segment: "A", Lat: 43.921586, Lon: 4.786079, QueryUIC: "87318964,87981902"},
		{UIC: "87981902", Name: "Avignon TGV", City: "Avignon", Segment: "A", Lat: 43.921586, Lon: 4.786079, QueryUIC: "87318964,87981902"},
		{UIC: "87754994", Name: "Marne-la-Vallée - Chessy", City: "Chessy", Segment: "A", Lat: 48.87000, Lon: 2.78280},
		{UIC: "87001479", Name: "Aéroport Charles-de-Gaulle 2 TGV", City: "Tremblay-en-France", Segment: "A", Lat: 49.00420, Lon: 2.57140, QueryUIC: "87271494,87001479"},
		{UIC: "87271494", Name: "Aéroport Charles-de-Gaulle 2 TGV", City: "Tremblay-en-France", Segment: "A", Lat: 49.00420, Lon: 2.57140, QueryUIC: "87271494,87001479"},

		// Gares françaises & transfrontalières manquantes dans OpenData gares-de-voyageurs
		{UIC: "87756403", Name: "Monaco-Monte-Carlo", City: "Monaco", Segment: "B", Lat: 43.73826, Lon: 7.41963},
		{UIC: "87533620", Name: "Mulhouse Gare Centrale", City: "Mulhouse", Segment: "B", Lat: 47.74222, Lon: 7.34240},
		{UIC: "87534347", Name: "Lutterbach Tram-train", City: "Lutterbach", Segment: "C", Lat: 47.75814, Lon: 7.27664},
		{UIC: "87611236", Name: "Luchon", City: "Bagnères-de-Luchon", Segment: "C", Lat: 42.79727, Lon: 0.59674},
		{UIC: "87785956", Name: "Port-Bou", City: "Portbou", Segment: "B", Lat: 42.42480, Lon: 3.15801},

		// Principales gares RATP RER A & RER B (coordonnées vérifiées IDFM)
		{UIC: "87758003", Name: "Charles de Gaulle - Étoile", City: "Paris", Segment: "B", Lat: 48.87420, Lon: 2.29477},
		{UIC: "87758011", Name: "La Défense (Grande Arche)", City: "Puteaux", Segment: "B", Lat: 48.89286, Lon: 2.23957},
		{UIC: "87758029", Name: "Nanterre - Préfecture", City: "Nanterre", Segment: "B", Lat: 48.89575, Lon: 2.22321},
		{UIC: "87758052", Name: "Rueil-Malmaison", City: "Rueil-Malmaison", Segment: "B", Lat: 48.88757, Lon: 2.17258},
		{UIC: "87758086", Name: "Le Vésinet - Le Pecq", City: "Le Vésinet", Segment: "B", Lat: 48.89797, Lon: 2.12212},
		{UIC: "87758094", Name: "Saint-Germain-en-Laye", City: "Saint-Germain-en-Laye", Segment: "B", Lat: 48.89808, Lon: 2.09484},
		{UIC: "87758102", Name: "Nation", City: "Paris", Segment: "B", Lat: 48.84824, Lon: 2.39582},
		{UIC: "87758110", Name: "Vincennes", City: "Vincennes", Segment: "B", Lat: 48.84734, Lon: 2.43243},
		{UIC: "87758185", Name: "La Varenne - Chennevières", City: "Saint-Maur-des-Fossés", Segment: "B", Lat: 48.79538, Lon: 2.51342},
		{UIC: "87758201", Name: "Boissy-Saint-Léger", City: "Boissy-Saint-Léger", Segment: "B", Lat: 48.75219, Lon: 2.50456},
		{UIC: "87758300", Name: "Val de Fontenay RER", City: "Fontenay-sous-Bois", Segment: "B", Lat: 48.85427, Lon: 2.48917},
		{UIC: "87758318", Name: "Neuilly-Plaisance", City: "Neuilly-Plaisance", Segment: "C", Lat: 48.85291, Lon: 2.51431},
		{UIC: "87758334", Name: "Noisy-le-Grand - Mont d'Est", City: "Noisy-le-Grand", Segment: "B", Lat: 48.84084, Lon: 2.54990},
		{UIC: "87758342", Name: "Noisy - Champs", City: "Noisy-le-Grand", Segment: "B", Lat: 48.84288, Lon: 2.58009},
		{UIC: "87758375", Name: "Torcy", City: "Torcy", Segment: "B", Lat: 48.83965, Lon: 2.65513},
		{UIC: "87758581", Name: "Auber", City: "Paris", Segment: "B", Lat: 48.87216, Lon: 2.32993},
		{UIC: "87758599", Name: "Paris - Gare de Lyon RER A", City: "Paris", Segment: "B", Lat: 48.84377, Lon: 2.37392},
		{UIC: "87758607", Name: "Châtelet - Les Halles", City: "Paris", Segment: "A", Lat: 48.86182, Lon: 2.34701},
		{UIC: "87758615", Name: "Saint-Michel Notre-Dame", City: "Paris", Segment: "B", Lat: 48.85212, Lon: 2.34402},
		{UIC: "87758623", Name: "Luxembourg", City: "Paris", Segment: "B", Lat: 48.84543, Lon: 2.33976},
		{UIC: "87758631", Name: "Port-Royal", City: "Paris", Segment: "B", Lat: 48.84003, Lon: 2.33710},
		{UIC: "87758649", Name: "Denfert-Rochereau", City: "Paris", Segment: "B", Lat: 48.83307, Lon: 2.33320},
		{UIC: "87758656", Name: "Cité Universitaire", City: "Paris", Segment: "B", Lat: 48.82109, Lon: 2.33898},
		{UIC: "87758664", Name: "Gentilly", City: "Gentilly", Segment: "C", Lat: 48.81523, Lon: 2.34089},
		{UIC: "87758672", Name: "Laplace", City: "Arcueil", Segment: "C", Lat: 48.80830, Lon: 2.33435},
		{UIC: "87758680", Name: "Arcueil - Cachan", City: "Cachan", Segment: "C", Lat: 48.79889, Lon: 2.32814},
		{UIC: "87758698", Name: "Bagneux", City: "Cachan", Segment: "C", Lat: 48.79334, Lon: 2.32220},
		{UIC: "87758722", Name: "Robinson", City: "Sceaux", Segment: "B", Lat: 48.78024, Lon: 2.28143},
		{UIC: "87758748", Name: "Antony", City: "Antony", Segment: "B", Lat: 48.75495, Lon: 2.30099},
		{UIC: "87758755", Name: "Fontaine Michalon", City: "Antony", Segment: "C", Lat: 48.74302, Lon: 2.29592},
		{UIC: "87758797", Name: "Massy - Palaiseau RER", City: "Massy", Segment: "B", Lat: 48.72510, Lon: 2.25995},
		{UIC: "87758839", Name: "Le Guichet", City: "Orsay", Segment: "C", Lat: 48.70540, Lon: 2.19273},
		{UIC: "87758847", Name: "Orsay - Ville", City: "Orsay", Segment: "B", Lat: 48.69751, Lon: 2.18105},
		{UIC: "87758896", Name: "Saint-Rémy-lès-Chevreuse", City: "Saint-Rémy-lès-Chevreuse", Segment: "B", Lat: 48.70275, Lon: 2.07124},
	}

	for _, s := range defaults {
		sm.addOrUpdate(s)
	}
	for _, hub := range foreignRailHubs {
		sm.addOrUpdate(hub)
	}
	sm.rebuildList()
}

func (sm *StationManager) rebuildList() {
	list := make([]Station, 0, len(sm.stations))
	for _, s := range sm.stations {
		if s.Foreign {
			continue
		}
		list = append(list, s)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Name != list[j].Name {
			return list[i].Name < list[j].Name
		}
		return list[i].UIC < list[j].UIC
	})
	sm.byName = list
}

// fetchSNCFStationsAsync télécharge l'annuaire complet de l'OpenData SNCF puis le maintient à jour périodiquement.
func (sm *StationManager) fetchSNCFStationsAsync() {
	for {
		loaded := sm.refreshSNCFStationsOnce()
		sm.initialLoadOnce.Do(func() { close(sm.initialLoadDone) })
		wait := 24 * time.Hour
		if loaded < 500 {
			wait = 5 * time.Minute
		}
		time.Sleep(wait)
	}
}

// refreshSNCFStationsOnce interroge l'OpenData SNCF (gares-de-voyageurs) sans effacer les gares existantes en cas d'échec.
func (sm *StationManager) refreshSNCFStationsOnce() int {
	client := &http.Client{Timeout: 20 * time.Second}
	offset := 0
	limit := 100
	totalLoaded := 0

	log.Printf("[Agent 3 - SNCF API] Démarrage du chargement complet de l'annuaire des gares françaises (Open Data SNCF)...")

	for {
		url := fmt.Sprintf("https://ressources.data.sncf.com/api/explore/v2.1/catalog/datasets/gares-de-voyageurs/records?limit=%d&offset=%d", limit, offset)
		resp, err := client.Get(url)
		if err != nil {
			log.Printf("[Agent 3 - SNCF API] Erreur récupération gares (offset %d): %v", offset, err)
			break
		}

		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			break
		}

		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			break
		}

		var apiResponse struct {
			TotalCount int `json:"total_count"`
			Results    []struct {
				Nom                  string `json:"nom"`
				SegmentDRG           string `json:"segment_drg"`
				CodeINSEE            string `json:"codeinsee"`
				CodesUIC             string `json:"codes_uic"`
				PositionGeographique struct {
					Lon float64 `json:"lon"`
					Lat float64 `json:"lat"`
				} `json:"position_geographique"`
			} `json:"results"`
		}

		if err := json.Unmarshal(body, &apiResponse); err != nil {
			log.Printf("[Agent 3 - SNCF API] Erreur décodage JSON gares: %v", err)
			break
		}

		if len(apiResponse.Results) == 0 {
			break
		}

		sm.mu.Lock()
		for _, item := range apiResponse.Results {
			uic := strings.TrimSpace(item.CodesUIC)
			if uic == "" {
				continue
			}
			// Plusieurs codes UIC peuvent être séparés par des points-virgules
			subUICs := strings.Split(uic, ";")
			var validSubs []string
			for _, sub := range subUICs {
				cleanSub := strings.TrimSpace(sub)
				if cleanSub != "" {
					validSubs = append(validSubs, cleanSub)
				}
			}
			if len(validSubs) == 0 {
				continue
			}

			combinedUIC := mergeQueryUICs(validSubs...)
			seg := normalizeSegment(item.SegmentDRG)
			dept := ""
			if len(item.CodeINSEE) >= 2 {
				dept = item.CodeINSEE[:2]
			}
			for _, cleanSub := range validSubs {
				station := Station{
					UIC:         cleanSub,
					Name:        item.Nom,
					Segment:     seg,
					Lat:         item.PositionGeographique.Lat,
					Lon:         item.PositionGeographique.Lon,
					Departement: dept,
					QueryUIC:    combinedUIC,
					AllUICs:     validSubs,
					Category:    classifyStationCategory(item.Nom, cleanSub, seg, dept),
				}
				if existing, exists := sm.stations[cleanSub]; exists {
					if existing.Foreign {
						// Ne jamais écraser un hub étranger
						continue
					}
					if existing.QueryUIC != "" {
						station.QueryUIC = mergeQueryUICs(existing.QueryUIC, combinedUIC)
					}
					if station.Segment == "" && existing.Segment != "" {
						station.Segment = existing.Segment
					}
					if existing.Category == "TGV" {
						station.Category = "TGV"
					}
				}
				sm.stations[cleanSub] = station
				totalLoaded++
			}
		}
		sm.rebuildList()
		sm.mu.Unlock()

		offset += limit
		if offset >= apiResponse.TotalCount {
			break
		}

		// Petite pause pour ne pas surcharger l'API SNCF
		time.Sleep(150 * time.Millisecond)
	}

	sm.mu.RLock()
	count := len(sm.stations)
	sm.mu.RUnlock()
	log.Printf("[Agent 3 - SNCF API] Annuaire des gares initialisé avec succès : %d gares référencées en France.", count)
	return totalLoaded
}
