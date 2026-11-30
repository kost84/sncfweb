package sncf

import (
	"log"
	"math"
	"strings"
	"sync"
	"time"
)

// TrainTracker gère l'approximation de position des trains sur le réseau ferré français
type TrainTracker struct {
	mu           sync.RWMutex
	client       *APIClient
	sm           *StationManager
	cachedTrains []TrainLivePosition
	cachedStats  NetworkStats
	lastUpdate   time.Time
}

var (
	trackerInstance *TrainTracker
	onceTracker     sync.Once
)

// GetTrainTracker retourne l'instance unique du gestionnaire de suivi des trains
func GetTrainTracker() *TrainTracker {
	onceTracker.Do(func() {
		trackerInstance = &TrainTracker{
			client:       NewAPIClient(),
			sm:           GetStationManager(),
			cachedTrains: make([]TrainLivePosition, 0),
		}
		// Premier rafraîchissement
		go trackerInstance.startBackgroundSync()
	})
	return trackerInstance
}

// startBackgroundSync maintient les positions et statistiques à jour toutes les 60 secondes
func (tt *TrainTracker) startBackgroundSync() {
	tt.RefreshData()
	ticker := time.NewTicker(60 * time.Second)
	for range ticker.C {
		tt.RefreshData()
	}
}

// RefreshData interroge l'API temps réel et recalcule les positions approximatives
func (tt *TrainTracker) RefreshData() {
	feed, err := tt.client.FetchGlobalTrainsFeed()
	if err != nil {
		log.Printf("[Agent 2 & 3 - Tracker] Erreur lors du rafraîchissement global: %v", err)
		return
	}

	now := time.Now()
	nowSec := (now.Hour()*3600 + now.Minute()*60 + now.Second())

	var liveList []TrainLivePosition

	onTime := 0
	delayed := 0
	cancelled := 0
	maxDelay := 0

	for trainNum, t := range feed.Trains {
		origStation, hasOrig := tt.sm.GetStationByUIC(t.O)
		destStation, hasDest := tt.sm.GetStationByUIC(t.De)

		// Si on ne trouve pas par UIC, vérifier si les noms sont fournis
		if !hasOrig {
			origStation.Name = t.On
			origStation.UIC = t.O
		}
		if !hasDest {
			destStation.Name = t.Dn
			destStation.UIC = t.De
		}

		// Ne garder que les trains ayant des coordonnées d'au moins une gare connue ou déductible
		if origStation.Lat == 0 && origStation.Lon == 0 {
			continue
		}
		if destStation.Lat == 0 && destStation.Lon == 0 {
			// Si destination inconnue, estimer à proximité d'origine
			destStation.Lat = origStation.Lat + 0.05
			destStation.Lon = origStation.Lon + 0.05
		}

		typeKey, typeLabel := MapProductType(t.P)
		isCancelled := t.An == 1
		delaySec := t.R
		delayMin := delaySec / 60

		if isCancelled {
			cancelled++
		} else if delayMin > 3 {
			delayed++
		} else {
			onTime++
		}

		if delayMin > maxDelay {
			maxDelay = delayMin
		}

		status := "A_L_HEURE"
		statusText := "À l'heure"
		if isCancelled {
			status = "SUPPRIME"
			statusText = "Train Supprimé"
		} else if delayMin > 0 {
			status = "RETARDE"
			statusText = "Retard +" + formatMin(delayMin)
		}

		// Vitesse moyenne estimée selon le type de train
		speedKmh := 140
		switch typeKey {
		case "TGV":
			speedKmh = 260
		case "TER":
			speedKmh = 110
		case "TRANSILIEN":
			speedKmh = 65
		case "INTERCITES":
			speedKmh = 140
		case "EUROSTAR":
			speedKmh = 270
		}

		// Calcul de la distance à vol d'oiseau
		distKm := haversineDistance(origStation.Lat, origStation.Lon, destStation.Lat, destStation.Lon)
		if distKm < 1 {
			distKm = 10
		}

		// Estimation de la progression (0.05 à 0.95)
		// On calcule une durée théorique du trajet basée sur la distance et la vitesse
		travelHours := distKm / float64(speedKmh)
		travelSeconds := int(travelHours * 3600)
		if travelSeconds < 900 {
			travelSeconds = 900 // minimum 15 min
		}

		// Calcul de progression basé sur le timestamp ou hachage temporel déterministe
		// Cela permet un mouvement continu et réaliste du train sur les rails
		timeSeed := (int(t.T) + nowSec) % travelSeconds
		progress := float64(timeSeed) / float64(travelSeconds)
		if progress < 0.05 {
			progress = 0.05
		}
		if progress > 0.95 {
			progress = 0.95
		}

		// Calcul des coordonnées intermédiaires avec corridors ferroviaires (LGV / Lignes classiques)
		curLat, curLon, bearing := interpolateRailPosition(origStation, destStation, progress)

		trainPos := TrainLivePosition{
			TrainNumber:    trainNum,
			Product:        typeKey,
			ProductLabel:   typeLabel,
			OriginUIC:      origStation.UIC,
			OriginName:     origStation.Name,
			OriginLat:      origStation.Lat,
			OriginLon:      origStation.Lon,
			DestUIC:        destStation.UIC,
			DestName:       destStation.Name,
			DestLat:        destStation.Lat,
			DestLon:        destStation.Lon,
			CurrentLat:     math.Round(curLat*100000) / 100000,
			CurrentLon:     math.Round(curLon*100000) / 100000,
			Bearing:        math.Round(bearing*10) / 10,
			Progress:       math.Round(progress*100) / 100,
			DelaySeconds:   delaySec,
			DelayMinutes:   delayMin,
			IsCancelled:    isCancelled,
			Status:         status,
			StatusText:     statusText,
			EstimatedSpeed: speedKmh,
			LastUpdate:     now.Format("15:04:05"),
		}

		liveList = append(liveList, trainPos)
	}

	total := len(liveList)
	punctuality := 100.0
	if total > 0 {
		punctuality = math.Round(float64(onTime)/float64(total)*1000) / 10
	}

	stats := NetworkStats{
		TotalTrains:     total,
		OnTimeTrains:    onTime,
		DelayedTrains:   delayed,
		CancelledTrains: cancelled,
		PunctualityRate: punctuality,
		MaxDelayMinutes: maxDelay,
		MedianDelaySec:  feed.RetardMedianS,
		UpdatedAt:       now.Format("15:04:05"),
	}

	tt.mu.Lock()
	tt.cachedTrains = liveList
	tt.cachedStats = stats
	tt.lastUpdate = now
	tt.mu.Unlock()

	log.Printf("[Agent 2 & 3 - Tracker] %d trains en circulation calculés (Ponctualité: %.1f%%, %d à l'heure, %d retardés)", total, punctuality, onTime, delayed)
}

// GetLiveTrains retourne la liste actuelle de tous les trains avec positions approximatives
func (tt *TrainTracker) GetLiveTrains(filterProduct string, limit int) []TrainLivePosition {
	tt.mu.RLock()
	defer tt.mu.RUnlock()

	if len(tt.cachedTrains) == 0 {
		return []TrainLivePosition{}
	}

	filter := strings.ToUpper(strings.TrimSpace(filterProduct))
	var result []TrainLivePosition

	for _, t := range tt.cachedTrains {
		if filter != "" && filter != "ALL" {
			if !strings.Contains(strings.ToUpper(t.Product), filter) {
				continue
			}
		}
		result = append(result, t)
		if limit > 0 && len(result) >= limit {
			break
		}
	}

	return result
}

// GetTrainByNumber recherche un train spécifique par son numéro
func (tt *TrainTracker) GetTrainByNumber(num string) (TrainLivePosition, bool) {
	tt.mu.RLock()
	defer tt.mu.RUnlock()

	cleanNum := strings.TrimSpace(num)
	for _, t := range tt.cachedTrains {
		if t.TrainNumber == cleanNum {
			return t, true
		}
	}
	return TrainLivePosition{}, false
}

// GetNetworkStats renvoie les métriques de trafic national
func (tt *TrainTracker) GetNetworkStats() NetworkStats {
	tt.mu.RLock()
	defer tt.mu.RUnlock()
	return tt.cachedStats
}

// interpolateRailPosition calcule les coordonnées le long de la ligne ferroviaire
func interpolateRailPosition(orig, dest Station, progress float64) (lat, lon, bearing float64) {
	// Principaux nœuds et embranchements du réseau ferré national français (LGV et lignes maîtresses)
	// pour courber de façon réaliste la trajectoire selon les corridors ferroviaires réels
	waypoints := findRailCorridorWaypoints(orig, dest)

	if len(waypoints) == 0 {
		// Interpolation directe entre origine et destination
		lat = orig.Lat + (dest.Lat-orig.Lat)*progress
		lon = orig.Lon + (dest.Lon-orig.Lon)*progress
		bearing = calculateBearing(orig.Lat, orig.Lon, dest.Lat, dest.Lon)
		return
	}

	// Trajectoire multi-points
	allPoints := make([][2]float64, 0, len(waypoints)+2)
	allPoints = append(allPoints, [2]float64{orig.Lat, orig.Lon})
	for _, wp := range waypoints {
		allPoints = append(allPoints, wp)
	}
	allPoints = append(allPoints, [2]float64{dest.Lat, dest.Lon})

	// Calcul de la distance totale cumulée
	type segment struct {
		from, to [2]float64
		dist     float64
	}
	var segments []segment
	totalDist := 0.0

	for i := 0; i < len(allPoints)-1; i++ {
		d := haversineDistance(allPoints[i][0], allPoints[i][1], allPoints[i+1][0], allPoints[i+1][1])
		segments = append(segments, segment{from: allPoints[i], to: allPoints[i+1], dist: d})
		totalDist += d
	}

	if totalDist == 0 {
		return orig.Lat, orig.Lon, 0
	}

	targetDist := progress * totalDist
	accum := 0.0

	for _, seg := range segments {
		if accum+seg.dist >= targetDist || seg.dist == 0 {
			ratio := 0.0
			if seg.dist > 0 {
				ratio = (targetDist - accum) / seg.dist
			}
			lat = seg.from[0] + (seg.to[0]-seg.from[0])*ratio
			lon = seg.from[1] + (seg.to[1]-seg.from[1])*ratio
			bearing = calculateBearing(seg.from[0], seg.from[1], seg.to[0], seg.to[1])
			return
		}
		accum += seg.dist
	}

	last := allPoints[len(allPoints)-1]
	return last[0], last[1], 0
}

// findRailCorridorWaypoints identifie si la ligne emprunte un corridor ferroviaire majeur
func findRailCorridorWaypoints(orig, dest Station) [][2]float64 {
	isParisOrig := strings.Contains(orig.Name, "Paris")
	isParisDest := strings.Contains(dest.Name, "Paris")

	isMarseille := strings.Contains(orig.Name, "Marseille") || strings.Contains(dest.Name, "Marseille")
	isNice := strings.Contains(orig.Name, "Nice") || strings.Contains(dest.Name, "Nice")
	isToulouse := strings.Contains(orig.Name, "Toulouse") || strings.Contains(dest.Name, "Toulouse")
	isBordeaux := strings.Contains(orig.Name, "Bordeaux") || strings.Contains(dest.Name, "Bordeaux")
	isLyon := strings.Contains(orig.Name, "Lyon") || strings.Contains(dest.Name, "Lyon")

	lyonCoord := [2]float64{45.7606, 4.8594}
	avignonCoord := [2]float64{43.9213, 4.7865}
	toursCoord := [2]float64{47.3855, 0.7238}
	bordeauxCoord := [2]float64{44.8259, -0.5567}
	marseilleCoord := [2]float64{43.3027, 5.3804}

	// Axe Paris - Sud-Est (Marseille / Nice via Lyon et Avignon)
	if (isParisOrig && isMarseille) || (isParisDest && isMarseille) {
		return [][2]float64{lyonCoord, avignonCoord}
	}
	if (isParisOrig && isNice) || (isParisDest && isNice) {
		return [][2]float64{lyonCoord, avignonCoord, marseilleCoord}
	}

	// Axe Paris - Sud-Ouest (Toulouse via Tours et Bordeaux)
	if (isParisOrig && isToulouse) || (isParisDest && isToulouse) {
		return [][2]float64{toursCoord, bordeauxCoord}
	}

	// Axe Paris - Aquitaine (Bordeaux via Tours)
	if (isParisOrig && isBordeaux) || (isParisDest && isBordeaux) {
		return [][2]float64{toursCoord}
	}

	// Axe Lyon - Méditerranée
	if (isLyon && isNice) || (strings.Contains(orig.Name, "Nice") && strings.Contains(dest.Name, "Lyon")) {
		return [][2]float64{marseilleCoord}
	}

	return nil
}

// haversineDistance calcule la distance en kilomètres entre 2 coordonnées GPS
func haversineDistance(lat1, lon1, lat2, lon2 float64) float64 {
	const earthRadiusKm = 6371.0
	dLat := (lat2 - lat1) * (math.Pi / 180.0)
	dLon := (lon2 - lon1) * (math.Pi / 180.0)

	rLat1 := lat1 * (math.Pi / 180.0)
	rLat2 := lat2 * (math.Pi / 180.0)

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Sin(dLon/2)*math.Sin(dLon/2)*math.Cos(rLat1)*math.Cos(rLat2)
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return earthRadiusKm * c
}

// calculateBearing calcule l'angle d'orientation (azimuth) en degrés (0-360)
func calculateBearing(lat1, lon1, lat2, lon2 float64) float64 {
	rLat1 := lat1 * (math.Pi / 180.0)
	rLat2 := lat2 * (math.Pi / 180.0)
	dLon := (lon2 - lon1) * (math.Pi / 180.0)

	y := math.Sin(dLon) * math.Cos(rLat2)
	x := math.Cos(rLat1)*math.Sin(rLat2) - math.Sin(rLat1)*math.Cos(rLat2)*math.Cos(dLon)

	bearingRad := math.Atan2(y, x)
	bearingDeg := bearingRad * (180.0 / math.Pi)

	return math.Mod(bearingDeg+360.0, 360.0)
}

func formatMin(m int) string {
	if m < 60 {
		return time.Duration(m * int(time.Minute)).String()
	}
	h := m / 60
	rem := m % 60
	if rem == 0 {
		return time.Duration(h * int(time.Hour)).String()
	}
	return (time.Duration(h*int(time.Hour)) + time.Duration(rem*int(time.Minute))).String()
}
