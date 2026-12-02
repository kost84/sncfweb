package sncf

import (
	"fmt"
	"log"
	"math"
	"sort"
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

	subsMu sync.RWMutex
	subs   map[chan SSEEventPayload]struct{}
}

// SSEEventPayload représente les données envoyées au client SSE
type SSEEventPayload struct {
	Type   string              `json:"type"`
	Stats  NetworkStats        `json:"stats"`
	Total  int                 `json:"total"`
	Trains []TrainLivePosition `json:"trains"`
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
			subs:         make(map[chan SSEEventPayload]struct{}),
		}
		// Préchargement non bloquant du graphe réel SNCF Réseau (RFN)
		startRailNetworkLoad()
		// Premier rafraîchissement
		go trackerInstance.startBackgroundSync()
	})
	return trackerInstance
}

// startBackgroundSync maintient les positions et statistiques à jour toutes les 30 secondes
func (tt *TrainTracker) startBackgroundSync() {
	tt.RefreshData()
	go func() {
		if tt.sm.WaitInitialLoad(30 * time.Second) {
			tt.RefreshData()
		}
	}()
	ticker := time.NewTicker(30 * time.Second)
	for range ticker.C {
		tt.RefreshData()
	}
}

// RefreshData interroge l'API temps réel et recalcule les positions en heure de Paris
func (tt *TrainTracker) RefreshData() {
	feed, err := tt.client.FetchGlobalTrainsFeed()
	if err != nil {
		log.Printf("[Agent 2 & 3 - Tracker] Erreur lors du rafraîchissement global: %v", err)
		return
	}

	now := NowParis()
	liveList, stats := buildLiveTrainsFromFeed(feed, tt.sm, now)

	tt.mu.Lock()
	tt.cachedTrains = liveList
	tt.cachedStats = stats
	tt.lastUpdate = now
	tt.mu.Unlock()

	// Diffusion instantanée vers tous les clients SSE connectés
	tt.broadcastSSE(liveList, stats)

	log.Printf("[Agent 2 & 3 - Tracker] %d trains temps réel (Paris %s, Ponctualité: %.1f%%, %d à l'heure, %d retardés)",
		stats.TotalTrains, now.Format("15:04:05"), stats.PunctualityRate, stats.OnTimeTrains, stats.DelayedTrains)
}

type resolvedStop struct {
	station     Station
	raw         RawTrainStop
	arrEffSec   int
	depEffSec   int
	schedSec    int
	hasArr      bool
	hasDep      bool
	delayMin    int
	isPassed    bool
	isCancelled bool
}

func resolveStopStation(sm *StationManager, uic, fallbackName string) (Station, bool) {
	if uic != "" {
		if st, ok := sm.GetStationByUIC(uic); ok && (st.Lat != 0 || st.Lon != 0) {
			if fallbackName != "" && strings.HasPrefix(st.Name, "Gare SNCF") {
				st.Name = fallbackName
			}
			return st, true
		}
	}
	return Station{UIC: uic, Name: fallbackName}, false
}

func buildMultiStopPolyline(stops []Station) ([][2]float64, []int) {
	if len(stops) == 0 {
		return nil, nil
	}
	if len(stops) == 1 {
		return [][2]float64{{stops[0].Lat, stops[0].Lon}}, []int{0}
	}

	fullPath := make([][2]float64, 0, len(stops)*6)
	stopIdx := make([]int, len(stops))

	appendPt := func(pt [2]float64) {
		if len(fullPath) > 0 {
			last := fullPath[len(fullPath)-1]
			if math.Abs(last[0]-pt[0]) < 1e-6 && math.Abs(last[1]-pt[1]) < 1e-6 {
				return
			}
		}
		fullPath = append(fullPath, pt)
	}

	appendPt([2]float64{stops[0].Lat, stops[0].Lon})
	stopIdx[0] = 0

	for i := 0; i < len(stops)-1; i++ {
		a, b := stops[i], stops[i+1]
		distKm := haversineDistance(a.Lat, a.Lon, b.Lat, b.Lon)
		if distKm > 20.0 {
			wps := findRailCorridorWaypoints(a, b)
			if len(wps) > 2 {
				wps = SimplifyPath(wps, 150.0, 28)
			}
			for _, wp := range wps {
				appendPt(wp)
			}
		}
		appendPt([2]float64{b.Lat, b.Lon})
		stopIdx[i+1] = len(fullPath) - 1
	}

	return fullPath, stopIdx
}

func positionOnPolyline(path [][2]float64, targetDistKm float64) (lat, lon, bearing float64) {
	if len(path) == 0 {
		return 0, 0, 0
	}
	if len(path) == 1 {
		return path[0][0], path[0][1], 0
	}

	accum := 0.0
	for i := 0; i < len(path)-1; i++ {
		d := haversineDistance(path[i][0], path[i][1], path[i+1][0], path[i+1][1])
		if accum+d >= targetDistKm || i == len(path)-2 {
			ratio := 0.0
			if d > 1e-6 {
				ratio = (targetDistKm - accum) / d
			}
			if ratio < 0 {
				ratio = 0
			} else if ratio > 1 {
				ratio = 1
			}
			lat = path[i][0] + (path[i+1][0]-path[i][0])*ratio
			lon = path[i][1] + (path[i+1][1]-path[i][1])*ratio
			bearing = calculateBearing(path[i][0], path[i][1], path[i+1][0], path[i+1][1])
			return
		}
		accum += d
	}

	last := path[len(path)-1]
	prev := path[len(path)-2]
	return last[0], last[1], calculateBearing(prev[0], prev[1], last[0], last[1])
}

func buildLiveTrainsFromFeed(feed *RawSNCFGlobalFeed, sm *StationManager, now time.Time) ([]TrainLivePosition, NetworkStats) {
	nowFR := now.In(ParisLocation())
	todayFR := nowFR.Format("2006-01-02")
	nowSec := ParisSecondsSinceMidnight(nowFR)
	nowLabel := nowFR.Format("15:04:05")

	if feed == nil {
		return []TrainLivePosition{}, NetworkStats{PunctualityRate: 100.0, UpdatedAt: nowLabel}
	}

	liveList := make([]TrainLivePosition, 0, len(feed.Trains))
	onTime := 0
	delayed := 0
	cancelled := 0
	maxDelay := 0

	for trainNum, t := range feed.Trains {
		cleanNum := strings.TrimSpace(trainNum)
		if cleanNum == "" {
			continue
		}

		// Vérifier si le train dessert ou traverse la France (au moins un arrêt français)
		hasFrench := strings.HasPrefix(t.O, "87") || strings.HasPrefix(t.De, "87")
		for _, ar := range t.Ar {
			if strings.HasPrefix(ar.S, "87") {
				hasFrench = true
				break
			}
			if st, ok := sm.GetStationByUIC(ar.S); ok && !st.Foreign {
				hasFrench = true
				break
			}
		}
		if !hasFrench {
			continue
		}

		effNowSec := nowSec
		if t.J != "" && t.J != todayFR && nowSec < 6*3600 {
			effNowSec += 86400
		}

		isCancelled := t.An == 1

		// Analyser la suite ordonnée des arrêts réels ("ar")
		resolved := make([]resolvedStop, 0, len(t.Ar))
		allStops := make([]TrainStop, 0, len(t.Ar))
		firstDepSec := 0
		lastArrSec := 0
		anyPassed := false
		allPassed := len(t.Ar) > 0

		for idx, rawStop := range t.Ar {
			ra, rd := 0, 0
			if rawStop.Ra != nil {
				ra = *rawStop.Ra
			}
			if rawStop.Rd != nil {
				rd = *rawStop.Rd
			}
			hasArr := rawStop.A != nil
			hasDep := rawStop.D != nil
			arrEff := 0
			depEff := 0
			schedSec := 0
			stopDelaySec := rd

			if hasArr {
				arrEff = *rawStop.A + ra
				schedSec = *rawStop.A
			}
			if hasDep {
				depEff = *rawStop.D + rd
				schedSec = *rawStop.D
			} else if hasArr {
				stopDelaySec = ra
			}

			if idx == 0 {
				if hasDep {
					firstDepSec = depEff
				} else if hasArr {
					firstDepSec = arrEff
				}
			}
			if hasArr {
				lastArrSec = arrEff
			} else if hasDep {
				lastArrSec = depEff
			}

			if rawStop.P == 1 {
				anyPassed = true
			} else {
				allPassed = false
			}

			fallbackName := ""
			if rawStop.S == t.O && t.On != "" {
				fallbackName = t.On
			} else if rawStop.S == t.De && t.Dn != "" {
				fallbackName = t.Dn
			}
			st, hasCoords := resolveStopStation(sm, rawStop.S, fallbackName)
			stopName := st.Name
			if stopName == "" {
				if fallbackName != "" {
					stopName = fallbackName
				} else {
					stopName = "Gare " + rawStop.S
				}
			}

			stopDelayMin := stopDelaySec / 60
			allStops = append(allStops, TrainStop{
				UIC:           rawStop.S,
				Name:          stopName,
				ScheduledTime: FormatSecondsToHHMM(schedSec),
				EstimatedTime: FormatSecondsToHHMM(schedSec + stopDelaySec),
				DelayMinutes:  stopDelayMin,
				Track:         strings.TrimSpace(rawStop.V),
				Passed:        rawStop.P == 1,
				Cancelled:     isCancelled || rawStop.X == 1,
			})

			if hasCoords {
				resolved = append(resolved, resolvedStop{
					station:     st,
					raw:         rawStop,
					arrEffSec:   arrEff,
					depEffSec:   depEff,
					schedSec:    schedSec,
					hasArr:      hasArr,
					hasDep:      hasDep,
					delayMin:    stopDelayMin,
					isPassed:    rawStop.P == 1,
					isCancelled: isCancelled || rawStop.X == 1,
				})
			}
		}

		// Filtrer les trains déjà terminés ou trop lointains (> 30 min avant départ)
		if len(t.Ar) > 0 {
			if allPassed {
				continue
			}
			if !isCancelled && lastArrSec > 0 && effNowSec > lastArrSec+pastPassageGraceSec {
				continue
			}
			if !anyPassed && firstDepSec > 0 && effNowSec < firstDepSec-1800 {
				continue
			}
		}

		origStation, hasOrig := resolveStopStation(sm, t.O, t.On)
		destStation, hasDest := resolveStopStation(sm, t.De, t.Dn)
		if !hasOrig && len(resolved) > 0 {
			origStation = resolved[0].station
			hasOrig = true
		}
		if !hasDest && len(resolved) > 0 {
			destStation = resolved[len(resolved)-1].station
			hasDest = true
		}
		if !hasOrig || !hasDest || (origStation.Lat == 0 && origStation.Lon == 0) || (destStation.Lat == 0 && destStation.Lon == 0) {
			continue
		}

		origName := origStation.Name
		if t.On != "" {
			origName = t.On
		}
		destName := destStation.Name
		if t.Dn != "" {
			destName = t.Dn
		}

		// Construire la liste des gares jalons entre origine et destination exactes
		polyStations := make([]Station, 0, len(resolved)+2)
		if len(resolved) == 0 {
			polyStations = append(polyStations, origStation, destStation)
		} else {
			if haversineDistance(origStation.Lat, origStation.Lon, resolved[0].station.Lat, resolved[0].station.Lon) > 0.1 {
				polyStations = append(polyStations, origStation)
			}
			for _, rs := range resolved {
				polyStations = append(polyStations, rs.station)
			}
			lastResolved := resolved[len(resolved)-1].station
			if haversineDistance(destStation.Lat, destStation.Lon, lastResolved.Lat, lastResolved.Lon) > 0.1 {
				polyStations = append(polyStations, destStation)
			}
		}

		fullPath, stopPointIdx := buildMultiStopPolyline(polyStations)
		if len(fullPath) < 2 {
			continue
		}

		cumDist := make([]float64, len(fullPath))
		for i := 1; i < len(fullPath); i++ {
			cumDist[i] = cumDist[i-1] + haversineDistance(fullPath[i-1][0], fullPath[i-1][1], fullPath[i][0], fullPath[i][1])
		}
		totalDistKm := cumDist[len(cumDist)-1]

		typeKey, typeLabel := MapProductType(t.P)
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

		speedKmh := 130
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

		var curLat, curLon, bearing, progress float64
		var isStationary bool
		var nextStopName, nextStopTime, nextStopTrack string

		// Trouver le prochain arrêt non passé et non supprimé pour le tiroir
		for _, s := range allStops {
			if !s.Passed && !s.Cancelled {
				nextStopName = s.Name
				nextStopTime = s.EstimatedTime
				nextStopTrack = s.Track
				break
			}
		}

		if len(resolved) >= 2 && totalDistKm > 0 {
			// Décalage des indices si origStation a été préfixée
			offset := 0
			if len(polyStations) > len(resolved) && haversineDistance(polyStations[0].Lat, polyStations[0].Lon, resolved[0].station.Lat, resolved[0].station.Lon) > 0.05 {
				offset = 1
			}

			if !anyPassed && firstDepSec > 0 && effNowSec < firstDepSec {
				isStationary = true
				progress = 0.0
				curLat, curLon, bearing = positionOnPolyline(fullPath, 0)
			} else {
				prevIdx := 0
				for i, rs := range resolved {
					refT := rs.depEffSec
					if !rs.hasDep {
						refT = rs.arrEffSec
					}
					if rs.isPassed || (refT > 0 && refT <= effNowSec) {
						prevIdx = i
					}
				}
				if prevIdx >= len(resolved)-1 {
					prevIdx = len(resolved) - 2
				}
				nextIdx := prevIdx + 1

				prevStop := resolved[prevIdx]
				nextStop := resolved[nextIdx]

				segStart := prevStop.depEffSec
				if !prevStop.hasDep {
					segStart = prevStop.arrEffSec
				}
				if segStart == 0 {
					segStart = firstDepSec
				}
				segEnd := nextStop.arrEffSec
				if !nextStop.hasArr {
					segEnd = nextStop.depEffSec
				}

				segRatio := 0.5
				if segEnd > segStart {
					segRatio = float64(effNowSec-segStart) / float64(segEnd-segStart)
					if segRatio < 0 {
						segRatio = 0
					} else if segRatio > 1 {
						segRatio = 1
					}
				}

				dStart := cumDist[stopPointIdx[prevIdx+offset]]
				dEnd := cumDist[stopPointIdx[nextIdx+offset]]
				targetDist := dStart + segRatio*(dEnd-dStart)
				progress = targetDist / totalDistKm
				if progress < 0 {
					progress = 0
				} else if progress > 0.99 {
					progress = 0.99
				}
				curLat, curLon, bearing = positionOnPolyline(fullPath, targetDist)
			}
		} else {
			// Fallback uniquement si le flux ne contient pas d'arrêts détaillés
			distKm := math.Max(10.0, totalDistKm)
			travelSec := int((distKm / float64(speedKmh)) * 3600)
			if travelSec < 900 {
				travelSec = 900
			}
			progress = float64((int(t.T)+effNowSec)%travelSec) / float64(travelSec)
			if progress < 0.05 {
				progress = 0.05
			} else if progress > 0.95 {
				progress = 0.95
			}
			curLat, curLon, bearing = positionOnPolyline(fullPath, progress*totalDistKm)
		}

		depTimeStr := ""
		arrTimeStr := ""
		if len(allStops) > 0 {
			depTimeStr = allStops[0].ScheduledTime
			arrTimeStr = allStops[len(allStops)-1].ScheduledTime
		}

		status := "A_L_HEURE"
		statusText := "À l'heure"
		if isCancelled {
			status = "SUPPRIME"
			statusText = "Train supprimé"
		} else if isStationary {
			if delayMin > 0 {
				status = "RETARDE"
				statusText = fmt.Sprintf("Départ %s (+%s)", depTimeStr, FormatDelayMinutes(delayMin))
			} else if depTimeStr != "" {
				statusText = "Départ prévu " + depTimeStr
			}
		} else if delayMin > 0 {
			status = "RETARDE"
			statusText = "Retard +" + FormatDelayMinutes(delayMin)
		}

		var waypoints [][2]float64
		if len(fullPath) > 2 {
			waypoints = SimplifyPath(fullPath[1:len(fullPath)-1], 120.0, 65)
		}

		liveList = append(liveList, TrainLivePosition{
			TrainNumber:    cleanNum,
			Product:        typeKey,
			ProductLabel:   typeLabel,
			OriginUIC:      origStation.UIC,
			OriginName:     origName,
			OriginLat:      math.Round(origStation.Lat*100000) / 100000,
			OriginLon:      math.Round(origStation.Lon*100000) / 100000,
			DestUIC:        destStation.UIC,
			DestName:       destName,
			DestLat:        math.Round(destStation.Lat*100000) / 100000,
			DestLon:        math.Round(destStation.Lon*100000) / 100000,
			CurrentLat:     math.Round(curLat*100000) / 100000,
			CurrentLon:     math.Round(curLon*100000) / 100000,
			Bearing:        math.Round(bearing*10) / 10,
			Progress:       math.Round(progress*1000) / 1000,
			DelaySeconds:   delaySec,
			DelayMinutes:   delayMin,
			IsCancelled:    isCancelled,
			IsStationary:   isStationary,
			Status:         status,
			StatusText:     statusText,
			EstimatedSpeed: speedKmh,
			DepartureTime:  depTimeStr,
			ArrivalTime:    arrTimeStr,
			NextStopName:   nextStopName,
			NextStopTime:   nextStopTime,
			NextStopTrack:  nextStopTrack,
			LastUpdate:     nowLabel,
			Waypoints:      waypoints,
			Stops:          allStops,
		})
	}

	sort.Slice(liveList, func(i, j int) bool {
		return liveList[i].TrainNumber < liveList[j].TrainNumber
	})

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
		UpdatedAt:       nowLabel,
	}

	return liveList, stats
}

// SubscribeStream s'abonne aux diffusions temps réel de trains
func (tt *TrainTracker) SubscribeStream() (chan SSEEventPayload, []TrainLivePosition, NetworkStats) {
	ch := make(chan SSEEventPayload, 10)

	tt.mu.RLock()
	currentTrains := make([]TrainLivePosition, len(tt.cachedTrains))
	copy(currentTrains, tt.cachedTrains)
	currentStats := tt.cachedStats
	tt.mu.RUnlock()

	tt.subsMu.Lock()
	if tt.subs == nil {
		tt.subs = make(map[chan SSEEventPayload]struct{})
	}
	tt.subs[ch] = struct{}{}
	tt.subsMu.Unlock()

	return ch, currentTrains, currentStats
}

// UnsubscribeStream résilie l'abonnement SSE
func (tt *TrainTracker) UnsubscribeStream(ch chan SSEEventPayload) {
	tt.subsMu.Lock()
	defer tt.subsMu.Unlock()
	delete(tt.subs, ch)
	close(ch)
}

// broadcastSSE diffuse les données à tous les clients connectés
func (tt *TrainTracker) broadcastSSE(trains []TrainLivePosition, stats NetworkStats) {
	tt.subsMu.RLock()
	defer tt.subsMu.RUnlock()

	if len(tt.subs) == 0 {
		return
	}

	payload := SSEEventPayload{
		Type:   "update",
		Stats:  stats,
		Total:  len(trains),
		Trains: trains,
	}

	for ch := range tt.subs {
		select {
		case ch <- payload:
		default:
			// Évite de bloquer un client lent
		}
	}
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

// GetTrainByNumber recherche un train spécifique par son matricule exact ou couplé (insensible à la casse)
func (tt *TrainTracker) GetTrainByNumber(num string) (TrainLivePosition, bool) {
	tt.mu.RLock()
	defer tt.mu.RUnlock()

	cleanNum := strings.ToUpper(strings.TrimSpace(num))
	if cleanNum == "" {
		return TrainLivePosition{}, false
	}
	for _, t := range tt.cachedTrains {
		if strings.ToUpper(t.TrainNumber) == cleanNum {
			return t, true
		}
	}
	for _, t := range tt.cachedTrains {
		for _, part := range strings.Split(t.TrainNumber, "-") {
			if strings.ToUpper(strings.TrimSpace(part)) == cleanNum {
				return t, true
			}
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
func interpolateRailPosition(orig, dest Station, progress float64) (lat, lon, bearing float64, waypoints [][2]float64) {
	// Principaux nœuds et embranchements du réseau ferré national français (LGV et lignes maîtresses)
	// pour courber de façon réaliste la trajectoire selon les corridors ferroviaires réels
	waypoints = findRailCorridorWaypoints(orig, dest)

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
		return orig.Lat, orig.Lon, 0, waypoints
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
	return last[0], last[1], 0, waypoints
}

// railNode représente un nœud ferroviaire vérifié du réseau ferré français (coordonnées gares SNCF)
type railNode struct {
	lat float64
	lon float64
}

type railEdge struct {
	to   string
	dist float64
}

var (
	railNodes = map[string]railNode{
		// Hub Île-de-France
		"paris_lyon":          {48.84430, 2.37340},
		"paris_bercy":         {48.83917, 2.38278},
		"paris_austerlitz":    {48.84190, 2.36620},
		"paris_montparnasse":  {48.84120, 2.32050},
		"paris_est":           {48.87630, 2.35900},
		"paris_nord":          {48.88090, 2.35530},
		"paris_saint_lazare":  {48.87670, 2.32520},
		"massy_tgv":           {48.72576, 2.26125},
		"marne_la_vallee":     {48.87000, 2.78280},
		"cdg_tgv":             {49.00420, 2.57140},

		// Axe Paris - Lyon - Méditerranée
		"montereau":        {48.37993, 2.94297},
		"sens":             {48.19786, 3.26783},
		"laroche_migennes": {47.96100, 3.51319},
		"le_creusot_tgv":   {46.76534, 4.49951},
		"macon_loche_tgv":  {46.28288, 4.77888},
		"lyon":             {45.76060, 4.85940},
		"lyon_st_exupery":  {45.72111, 5.07497},
		"saint_etienne":    {45.44330, 4.40010},
		"valence_tgv":      {44.99155, 4.97870},
		"valence":          {44.92805, 4.89327},
		"avignon":          {43.92159, 4.78608},
		"aix_tgv":          {43.45524, 5.31753},
		"marseille":        {43.30270, 5.38040},
		"toulon":           {43.12837, 5.92929},
		"saint_raphael":    {43.42356, 6.76908},
		"cannes":           {43.55384, 7.01968},
		"nice":             {43.70450, 7.26180},
		"nimes":            {43.83229, 4.36585},
		"tarascon":         {43.80133, 4.65721},
		"arles":            {43.68485, 4.63203},
		"montpellier":      {43.60470, 3.88050},
		"sete":             {43.41248, 3.69656},
		"agde":             {43.31728, 3.46620},
		"beziers":          {43.33633, 3.21887},
		"narbonne":         {43.19039, 3.00591},
		"port_la_nouvelle": {43.01993, 3.03882},
		"perpignan":        {42.69630, 2.87970},

		// Axe Paris - Sud-Ouest & Transpyrénéen & POLT
		"vendome_tgv":  {47.82194, 1.02114},
		"orleans":      {47.92680, 1.90663},
		"blois":        {47.58544, 1.32382},
		"tours":        {47.38550, 0.72380},
		"poitiers":     {46.58228, 0.33324},
		"niort":        {46.31949, -0.45464},
		"la_rochelle":  {46.15269, -1.14531},
		"angouleme":    {45.65357, 0.16461},
		"bordeaux":     {44.82590, -0.55670},
		"saintes":      {45.74874, -0.61790},
		"marmande":     {44.50302, 0.16804},
		"agen":         {44.20831, 0.62093},
		"montauban":    {44.01439, 1.34150},
		"toulouse":     {43.61121, 1.45362},
		"biganos":      {44.63738, -0.96621},
		"morcenx":      {44.03357, -0.90864},
		"dax":          {43.72047, -1.05030},
		"bayonne":      {43.49680, -1.47031},
		"hendaye":      {43.35313, -1.78172},
		"tarbes":       {43.23996, 0.06942},
		"lourdes":      {43.10037, -0.04217},
		"pau":          {43.29176, -0.36963},
		"orthez":       {43.48424, -0.76776},
		"vierzon":      {47.22650, 2.05982},
		"bourges":      {47.09414, 2.39425},
		"chateauroux":  {46.80974, 1.69954},
		"limoges":      {45.83609, 1.26736},
		"brive":        {45.15262, 1.52866},
		"castelnaudary": {43.31229, 1.95039},
		"carcassonne":  {43.21803, 2.35182},
		"lezignan":     {43.19996, 2.76996},

		// Axe Paris - Ouest (Bretagne & Pays de la Loire)
		"chartres":         {48.44820, 1.48131},
		"le_mans":          {47.99530, 0.19250},
		"laval":            {48.07621, -0.76091},
		"rennes":           {48.10350, -1.67230},
		"saint_malo":       {48.64686, -2.00416},
		"saint_brieuc":     {48.50758, -2.76500},
		"guingamp":         {48.55566, -3.14334},
		"morlaix":          {48.57797, -3.83251},
		"landerneau":       {48.45357, -4.25653},
		"brest":            {48.38811, -4.47890},
		"redon":            {47.65200, -2.08777},
		"vannes":           {47.66517, -2.75245},
		"auray":            {47.68022, -3.00000},
		"lorient":          {47.75560, -3.36622},
		"quimperle":        {47.86937, -3.55269},
		"quimper":          {47.99446, -4.09210},
		"sable":            {47.84159, -0.34194},
		"angers":           {47.46470, -0.55670},
		"nantes":           {47.21730, -1.54200},
		"la_roche_sur_yon": {46.67212, -1.43562},
		"savenay":          {47.35859, -1.95096},
		"saint_nazaire":    {47.28641, -2.21110},

		// Axe Paris - Est & Sillon Rhodanien / Grand Est
		"champagne_ardenne_tgv": {49.21481, 3.99463},
		"reims":                 {49.25898, 4.02444},
		"chalons":               {48.95525, 4.34866},
		"meuse_tgv":             {48.97855, 5.27095},
		"lorraine_tgv":          {48.94777, 6.16984},
		"metz":                  {49.10970, 6.17700},
		"thionville":            {49.35393, 6.16954},
		"toul":                  {48.67902, 5.88061},
		"nancy":                 {48.68990, 6.17420},
		"sarrebourg":            {48.73808, 7.05285},
		"saverne":               {48.74446, 7.36208},
		"strasbourg":            {48.58510, 7.73450},
		"selestat":              {48.26012, 7.44328},
		"colmar":                {48.07320, 7.34697},
		"mulhouse":              {47.74280, 7.34320},
		"belfort_tgv":           {47.58594, 6.89769},
		"belfort":               {47.63328, 6.85396},
		"troyes":                {48.29607, 4.06528},
		"chaumont":              {48.10976, 5.13460},
		"culmont":               {47.81009, 5.44322},
		"besancon":              {47.24702, 6.02200},
		"besancon_tgv":          {47.30736, 5.95320},
		"dijon":                 {47.32360, 5.02720},
		"chalon":                {46.78161, 4.84345},
		"macon":                 {46.30257, 4.82489},
		"bourg_en_bresse":       {46.20035, 5.21506},
		"saint_quentin_fallavier": {45.63811, 5.09990},
		"grenoble":              {45.19130, 5.71450},
		"chambery":              {45.57130, 5.91955},
		"aix_les_bains":         {45.68816, 5.90937},
		"annecy":                {45.90160, 6.12150},

		// Axe Paris - Nord
		"creil":              {49.26376, 2.46924},
		"longueau":           {49.86344, 2.35215},
		"amiens":             {49.89075, 2.31259},
		"abbeville":          {50.10221, 1.82449},
		"etaples":            {50.51686, 1.64231},
		"boulogne":           {50.71570, 1.60964},
		"calais":             {50.95348, 1.85082},
		"calais_frethun":     {50.90122, 1.81089},
		"haute_picardie_tgv": {49.85918, 2.83190},
		"arras":              {50.28667, 2.78194},
		"douai":              {50.37168, 3.08999},
		"lille":              {50.63660, 3.07050},
		"lens":               {50.42682, 2.82825},
		"bethune":            {50.52144, 2.64055},
		"hazebrouck":         {50.72501, 2.54129},
		"saint_omer":         {50.75362, 2.26676},
		"dunkerque":          {51.03047, 2.36896},
		"saint_quentin":      {49.84005, 3.29701},
		"valenciennes":       {50.36326, 3.51711},

		// Axe Paris - Normandie
		"mantes":    {48.98984, 1.70337},
		"vernon":    {49.09134, 1.47857},
		"rouen":     {49.44910, 1.09390},
		"yvetot":    {49.62203, 0.75011},
		"le_havre":  {49.49300, 0.12568},
		"evreux":    {49.01875, 1.14963},
		"bernay":    {49.08710, 0.59563},
		"serquigny": {49.10950, 0.71200},
		"elbeuf":    {49.28850, 1.01100},
		"lisieux":   {49.13830, 0.23114},
		"caen":      {49.17640, -0.34750},
		"bayeux":    {49.26984, -0.69806},
		"carentan":  {49.30248, -1.24494},
		"cherbourg": {49.63350, -1.62152},

		// Axe Paris - Clermont-Ferrand / Nevers & Cévennes
		"montargis":            {47.99610, 2.74230},
		"gien":                 {47.69909, 2.63620},
		"nevers":               {46.98728, 3.15074},
		"moulins":              {46.56135, 3.33884},
		"saint_germain_fosses": {46.20918, 3.43061},
		"roanne":               {46.03938, 4.06321},
		"vichy":                {46.12698, 3.43045},
		"riom":                 {45.88996, 3.12050},
		"clermont_ferrand":     {45.77895, 3.10054},
		"brioude":              {45.30065, 3.37863},
		"ales":                 {44.12783, 4.08495},
	}

	railGraphOnce sync.Once
	railGraph     map[string][]railEdge
)

func initRailGraph() {
	railGraphOnce.Do(func() {
		railGraph = make(map[string][]railEdge, len(railNodes))
		const lgvFactor = 0.85

		addWeightedLink := func(a, b string, factor float64) {
			na, okA := railNodes[a]
			nb, okB := railNodes[b]
			if !okA || !okB {
				return
			}
			d := haversineDistance(na.lat, na.lon, nb.lat, nb.lon) * factor
			railGraph[a] = append(railGraph[a], railEdge{to: b, dist: d})
			railGraph[b] = append(railGraph[b], railEdge{to: a, dist: d})
		}
		addLink := func(a, b string) {
			addWeightedLink(a, b, 1.0)
		}
		addLGVLink := func(a, b string) {
			addWeightedLink(a, b, lgvFactor)
		}
		addChain := func(nodes ...string) {
			for i := 0; i < len(nodes)-1; i++ {
				addLink(nodes[i], nodes[i+1])
			}
		}
		addLGVChain := func(nodes ...string) {
			for i := 0; i < len(nodes)-1; i++ {
				addLGVLink(nodes[i], nodes[i+1])
			}
		}

		// 1. Interconnexion LGV Île-de-France
		addLGVChain("massy_tgv", "marne_la_vallee", "cdg_tgv", "haute_picardie_tgv")
		addLGVLink("marne_la_vallee", "champagne_ardenne_tgv")
		addLGVLink("marne_la_vallee", "le_creusot_tgv")

		// 2. Axe Paris - Lyon - Méditerranée (LGV Sud-Est, Rhône-Alpes, Méditerranée, Côte d'Azur, Languedoc)
		addLGVChain("paris_lyon", "le_creusot_tgv", "macon_loche_tgv", "lyon_st_exupery", "valence_tgv", "avignon", "aix_tgv", "marseille")
		addLGVChain("macon_loche_tgv", "lyon", "valence_tgv")
		addLink("lyon", "lyon_st_exupery")
		addLink("lyon", "saint_etienne")
		addLink("valence_tgv", "valence")
		addLink("valence", "avignon")
		addChain("marseille", "toulon", "saint_raphael", "cannes", "nice")
		addWeightedLink("avignon", "nimes", 1.25)
		addLGVLink("nimes", "montpellier")
		addChain("montpellier", "sete", "agde", "beziers", "narbonne", "port_la_nouvelle", "perpignan")
		addChain("paris_lyon", "montereau", "sens", "laroche_migennes", "dijon")

		// 3. Axe Transversal Sud (Bordeaux - Toulouse - Montpellier - Marseille)
		addChain("bordeaux", "marmande", "agen", "montauban", "toulouse", "castelnaudary", "carcassonne", "lezignan", "narbonne")
		addChain("nimes", "tarascon", "arles", "marseille")
		addLink("avignon", "tarascon")

		// 4. Axe Paris - Sud-Ouest (LGV SEA & POLT & Côte Basque & Transpyrénéen)
		addLGVChain("paris_montparnasse", "massy_tgv", "vendome_tgv", "tours", "poitiers", "angouleme", "bordeaux")
		addChain("paris_austerlitz", "orleans", "blois", "tours")
		addChain("orleans", "vierzon", "chateauroux", "limoges", "brive", "montauban")
		addLink("vierzon", "bourges")
		addLink("poitiers", "niort")
		addLink("niort", "la_rochelle")
		addChain("bordeaux", "saintes", "la_rochelle", "la_roche_sur_yon", "nantes")
		addChain("bordeaux", "biganos", "morcenx", "dax", "bayonne", "hendaye")
		addChain("toulouse", "tarbes", "lourdes", "pau", "orthez", "bayonne")
		addLink("pau", "dax")

		// 5. Axe Paris - Ouest (Bretagne & Pays de la Loire)
		addLGVChain("massy_tgv", "le_mans", "laval", "rennes")
		addChain("rennes", "saint_brieuc", "guingamp", "morlaix", "landerneau", "brest")
		addLink("paris_montparnasse", "chartres")
		addLink("chartres", "le_mans")
		addLink("rennes", "saint_malo")
		addChain("rennes", "redon", "vannes", "auray", "lorient", "quimperle", "quimper")
		addChain("le_mans", "sable", "angers", "nantes", "savenay", "saint_nazaire")
		addLink("tours", "angers")
		addLink("savenay", "redon")

		// 6. Axe Paris - Est & Sillon Rhodanien / Grand Est
		addLGVChain("paris_est", "champagne_ardenne_tgv", "meuse_tgv", "lorraine_tgv", "sarrebourg", "saverne", "strasbourg")
		addLGVLink("champagne_ardenne_tgv", "reims")
		addChain("champagne_ardenne_tgv", "chalons", "toul", "nancy")
		addLGVLink("meuse_tgv", "metz")
		addLGVLink("lorraine_tgv", "metz")
		addLGVLink("lorraine_tgv", "nancy")
		addChain("nancy", "metz", "thionville")
		addChain("paris_est", "troyes", "chaumont", "culmont", "belfort", "mulhouse")
		addChain("strasbourg", "selestat", "colmar", "mulhouse")
		addChain("lyon", "macon", "chalon", "dijon", "culmont", "toul")
		addLGVChain("dijon", "besancon_tgv", "belfort_tgv", "mulhouse")
		addLink("dijon", "besancon")
		addLink("besancon", "besancon_tgv")
		addChain("lyon", "bourg_en_bresse", "besancon")
		addLink("belfort", "belfort_tgv")
		addChain("lyon", "saint_quentin_fallavier", "grenoble")
		addChain("saint_quentin_fallavier", "chambery", "aix_les_bains", "annecy")
		addLink("grenoble", "chambery")

		// 7. Axe Paris - Nord
		addChain("paris_nord", "creil", "longueau", "amiens", "abbeville", "etaples", "boulogne", "calais")
		addLGVChain("paris_nord", "haute_picardie_tgv", "arras", "lille")
		addLink("arras", "douai")
		addLink("douai", "lille")
		addLink("douai", "valenciennes")
		addLink("creil", "saint_quentin")
		addChain("arras", "lens", "bethune", "hazebrouck", "dunkerque")
		addChain("lille", "hazebrouck", "saint_omer", "calais")
		addLGVLink("lille", "calais_frethun")
		addLink("calais_frethun", "calais")

		// 8. Axe Paris - Normandie & Transversale Normandie
		addChain("paris_saint_lazare", "mantes", "vernon", "rouen", "yvetot", "le_havre")
		addChain("mantes", "evreux", "bernay", "serquigny", "lisieux", "caen", "bayeux", "carentan", "cherbourg")
		addChain("lisieux", "serquigny", "elbeuf", "rouen")

		// 9. Axe Paris - Clermont-Ferrand / Nevers & Cévennes
		addChain("paris_bercy", "montargis", "gien", "nevers", "moulins", "saint_germain_fosses", "vichy", "riom", "clermont_ferrand")
		addLink("paris_lyon", "montargis")
		addLink("bourges", "nevers")
		addLink("lyon", "roanne")
		addLink("roanne", "saint_germain_fosses")
		addChain("clermont_ferrand", "brioude", "ales", "nimes")
	})
}

func hasWord(words []string, target string) bool {
	for _, w := range words {
		if w == target {
			return true
		}
	}
	return false
}

// identifyRailNode associe une gare SNCF à son nœud ferroviaire de corridor sans faux positifs
func identifyRailNode(s Station) string {
	norm := normalizeStr(s.Name)
	if norm == "" {
		return ""
	}
	words := strings.Fields(norm)

	// 1. Gares parisiennes et nœuds LGV d'Île-de-France (traités en premier pour éviter "Paris - Gare de Lyon" -> Lyon)
	if hasWord(words, "paris") {
		switch {
		case hasWord(words, "austerlitz"):
			return "paris_austerlitz"
		case hasWord(words, "montparnasse"):
			return "paris_montparnasse"
		case hasWord(words, "est"):
			return "paris_est"
		case hasWord(words, "nord"):
			return "paris_nord"
		case hasWord(words, "lazare"):
			return "paris_saint_lazare"
		case hasWord(words, "bercy"):
			return "paris_bercy"
		default:
			return "paris_lyon"
		}
	}
	if strings.Contains(norm, "marne la vallee") || hasWord(words, "chessy") {
		return "marne_la_vallee"
	}
	if strings.Contains(norm, "charles de gaulle") || hasWord(words, "roissy") {
		return "cdg_tgv"
	}
	if hasWord(words, "massy") && hasWord(words, "tgv") {
		return "massy_tgv"
	}

	// 2. Correspondances composées ou sensibles aux homonymies
	switch {
	case strings.Contains(norm, "saint pierre des corps") || hasWord(words, "tours"):
		return "tours"
	case strings.Contains(norm, "les aubrais") || hasWord(words, "orleans"):
		return "orleans"
	case strings.Contains(norm, "clermont ferrand"):
		return "clermont_ferrand"
	case strings.Contains(norm, "saint quentin fallavier"):
		return "saint_quentin_fallavier"
	case hasWord(words, "quentin") && hasWord(words, "saint") && !hasWord(words, "yvelines"):
		return "saint_quentin"
	case strings.Contains(norm, "saint nazaire") && !strings.Contains(norm, "saint hilaire"):
		return "saint_nazaire"
	case strings.Contains(norm, "saint etienne"):
		return "saint_etienne"
	case strings.Contains(norm, "saint brieuc"):
		return "saint_brieuc"
	case strings.Contains(norm, "saint malo"):
		return "saint_malo"
	case strings.Contains(norm, "saint raphael"):
		return "saint_raphael"
	case strings.Contains(norm, "saint omer"):
		return "saint_omer"
	case strings.Contains(norm, "saint germain des fosses"):
		return "saint_germain_fosses"
	case strings.Contains(norm, "aix en provence") && hasWord(words, "tgv"):
		return "aix_tgv"
	case strings.Contains(norm, "aix les bains"):
		return "aix_les_bains"
	case strings.Contains(norm, "belfort montbeliard"):
		return "belfort_tgv"
	case hasWord(words, "belfort"):
		return "belfort"
	case hasWord(words, "besancon") && hasWord(words, "tgv"):
		return "besancon_tgv"
	case hasWord(words, "besancon"):
		return "besancon"
	case strings.Contains(norm, "champagne ardenne"):
		return "champagne_ardenne_tgv"
	case strings.Contains(norm, "haute picardie"):
		return "haute_picardie_tgv"
	case strings.Contains(norm, "le creusot"):
		return "le_creusot_tgv"
	case strings.Contains(norm, "calais frethun") || hasWord(words, "frethun"):
		return "calais_frethun"
	case hasWord(words, "calais"):
		return "calais"
	case hasWord(words, "macon") && hasWord(words, "loche"):
		return "macon_loche_tgv"
	case hasWord(words, "macon"):
		return "macon"
	case hasWord(words, "lyon") && strings.Contains(norm, "exupery"):
		return "lyon_st_exupery"
	case hasWord(words, "lyon"):
		return "lyon"
	case hasWord(words, "valence") && hasWord(words, "tgv"):
		return "valence_tgv"
	case hasWord(words, "valence") && !hasWord(words, "agen"):
		return "valence"
	case hasWord(words, "montauban") && !hasWord(words, "bretagne"):
		return "montauban"
	case strings.Contains(norm, "le mans"):
		return "le_mans"
	case strings.Contains(norm, "le havre"):
		return "le_havre"
	case strings.Contains(norm, "la rochelle"):
		return "la_rochelle"
	case strings.Contains(norm, "la roche sur yon"):
		return "la_roche_sur_yon"
	case strings.Contains(norm, "port la nouvelle"):
		return "port_la_nouvelle"
	case strings.Contains(norm, "bourg en bresse"):
		return "bourg_en_bresse"
	case strings.Contains(norm, "culmont"):
		return "culmont"
	case strings.Contains(norm, "laroche migennes"):
		return "laroche_migennes"
	case hasWord(words, "meuse"):
		return "meuse_tgv"
	case hasWord(words, "lorraine"):
		return "lorraine_tgv"
	}

	// 3. Correspondances directes par nom de ville
	singleWordNodes := []string{
		"marseille", "nice", "toulon", "cannes", "avignon", "nimes", "tarascon", "arles",
		"montpellier", "sete", "agde", "beziers", "narbonne", "perpignan",
		"vendome", "blois", "poitiers", "niort", "angouleme", "bordeaux", "saintes",
		"marmande", "agen", "toulouse", "biganos", "morcenx", "dax", "bayonne", "hendaye",
		"tarbes", "lourdes", "pau", "orthez", "vierzon", "bourges", "chateauroux", "limoges", "brive",
		"castelnaudary", "carcassonne", "lezignan",
		"chartres", "laval", "rennes", "guingamp", "morlaix", "landerneau", "brest",
		"redon", "vannes", "auray", "lorient", "quimperle", "quimper", "sable", "angers", "nantes", "savenay",
		"reims", "chalons", "metz", "thionville", "toul", "nancy", "sarrebourg", "saverne", "strasbourg",
		"selestat", "colmar", "mulhouse", "troyes", "chaumont", "dijon", "chalon",
		"grenoble", "chambery", "annecy",
		"creil", "longueau", "amiens", "abbeville", "etaples", "boulogne",
		"arras", "douai", "lille", "lens", "bethune", "hazebrouck", "dunkerque", "valenciennes",
		"mantes", "vernon", "rouen", "yvetot", "evreux", "bernay", "serquigny", "elbeuf", "lisieux", "caen", "bayeux", "carentan", "cherbourg",
		"montereau", "sens", "montargis", "gien", "nevers", "moulins", "roanne", "vichy", "riom", "brioude", "ales",
	}
	for _, key := range singleWordNodes {
		if hasWord(words, key) {
			if key == "vendome" {
				return "vendome_tgv"
			}
			return key
		}
	}

	// 4. Si aucun mot-clé spécifique, accrochage géographique au nœud ferroviaire de ligne le plus proche
	return findNearestRailNode(s)
}

// findNearestRailNode projette géographiquement n'importe quelle gare vers le nœud ferroviaire le plus proche
func findNearestRailNode(s Station) string {
	if s.Lat == 0 && s.Lon == 0 {
		return ""
	}
	bestNode := ""
	minDist := 85.0 // Rayon de 85 km pour raccrocher les gares de ligne régionale (TER, etc.)
	for key, node := range railNodes {
		d := haversineDistance(s.Lat, s.Lon, node.lat, node.lon)
		if d < minDist {
			minDist = d
			bestNode = key
		}
	}
	return bestNode
}

// shortestRailPath calcule la suite complète ordonnée de nœuds ferroviaires (Dijkstra) entre deux gares
func shortestRailPath(start, goal string) []string {
	initRailGraph()
	if start == "" || goal == "" || start == goal {
		return nil
	}

	dist := make(map[string]float64, len(railNodes))
	prev := make(map[string]string, len(railNodes))
	visited := make(map[string]bool, len(railNodes))
	for k := range railNodes {
		dist[k] = math.Inf(1)
	}
	dist[start] = 0

	for {
		u := ""
		best := math.Inf(1)
		for k, d := range dist {
			if !visited[k] && d < best {
				best = d
				u = k
			}
		}
		if u == "" || u == goal {
			break
		}
		visited[u] = true

		for _, edge := range railGraph[u] {
			if visited[edge.to] {
				continue
			}
			alt := best + edge.dist
			if alt < dist[edge.to] {
				dist[edge.to] = alt
				prev[edge.to] = u
			}
		}
	}

	if math.IsInf(dist[goal], 1) {
		return nil
	}

	var path []string
	for cur := goal; cur != ""; cur = prev[cur] {
		path = append(path, cur)
		if cur == start {
			break
		}
	}
	for i, j := 0, len(path)-1; i < j; i, j = i+1, j-1 {
		path[i], path[j] = path[j], path[i]
	}
	if len(path) < 2 || path[0] != start || path[len(path)-1] != goal {
		return nil
	}
	return path
}

// findRailCorridorWaypoints identifie les points de passage ferroviaires réels le long des axes majeurs de France
func findRailCorridorWaypoints(orig, dest Station) [][2]float64 {
	if real := realRailWaypoints(orig, dest); len(real) >= 2 {
		return real
	}

	origNode := identifyRailNode(orig)
	destNode := identifyRailNode(dest)
	if origNode == "" || destNode == "" {
		return nil
	}

	var fullPath []string
	if origNode == destNode {
		fullPath = []string{origNode}
	} else {
		fullPath = shortestRailPath(origNode, destNode)
		if len(fullPath) == 0 {
			fullPath = []string{origNode, destNode}
		}
	}

	// Extension avec les géométries vectorielles réelles de SNCF Réseau le long de chaque segment
	waypoints := make([][2]float64, 0, len(fullPath)*8)

	for i := 0; i < len(fullPath); i++ {
		key := fullPath[i]
		node, ok := railNodes[key]
		if ok {
			// N'ajouter le nœud que s'il est distinct de l'origine et de la destination
			if haversineDistance(orig.Lat, orig.Lon, node.lat, node.lon) >= 2.5 &&
				haversineDistance(dest.Lat, dest.Lon, node.lat, node.lon) >= 2.5 {
				if len(waypoints) == 0 || haversineDistance(waypoints[len(waypoints)-1][0], waypoints[len(waypoints)-1][1], node.lat, node.lon) >= 1.5 {
					waypoints = append(waypoints, [2]float64{node.lat, node.lon})
				}
			}
		}

		// Injecter les courbes vectorielles SNCF Réseau entre ce nœud et le nœud suivant
		if i < len(fullPath)-1 {
			nextKey := fullPath[i+1]
			denseCurve := getDetailedRailGeometry(key, nextKey)
			for _, pt := range denseCurve {
				if haversineDistance(orig.Lat, orig.Lon, pt[0], pt[1]) >= 1.5 &&
					haversineDistance(dest.Lat, dest.Lon, pt[0], pt[1]) >= 1.5 {
					if len(waypoints) == 0 || haversineDistance(waypoints[len(waypoints)-1][0], waypoints[len(waypoints)-1][1], pt[0], pt[1]) >= 1.5 {
						waypoints = append(waypoints, pt)
					}
				}
			}
		}
	}
	return waypoints
}

// detailedRailCurves répertorie les coordonnées géographiques réelles (SNCF Réseau RFN) des courbes et tracés
var detailedRailCurves = map[string][][2]float64{
	// LGV Sud-Est : Paris -> Le Creusot TGV
	"paris_lyon_le_creusot_tgv": {
		{48.6508, 2.5372}, // Combs-la-Ville
		{48.4230, 2.9850}, // Évitement Melun / Montereau
		{48.1670, 3.3210}, // Yonne / Sens Ouest
		{47.7820, 4.0530}, // Raccordement Pasilly
		{47.2140, 4.2980}, // Traversée du Morvan
	},
	// LGV Sud-Est : Le Creusot TGV -> Mâcon-Loché TGV
	"le_creusot_tgv_macon_loche_tgv": {
		{46.6120, 4.6340}, // Montchanin / Cluny
		{46.4310, 4.7120}, // Berzé-la-Ville
	},
	// LGV Sud-Est : Mâcon-Loché TGV -> Lyon
	"macon_loche_tgv_lyon": {
		{46.0350, 4.8870}, // Belleville-sur-Saône
		{45.8640, 4.8960}, // Sathonay-Rillieux
	},
	// LGV Méditerranée : Lyon -> Valence TGV
	"lyon_valence_tgv": {
		{45.6210, 4.9540}, // Grenay bifurcation
		{45.3420, 4.9820}, // Plaine de Romans
	},
	// LGV Méditerranée : Valence TGV -> Avignon
	"valence_tgv_avignon": {
		{44.6850, 4.8620}, // Montélimar Est
		{44.3850, 4.7640}, // Donzère / Pierrelatte
		{44.1480, 4.8120}, // Orange Ouest
	},
	// LGV Méditerranée : Avignon -> Aix-en-Provence TGV
	"avignon_aix_tgv": {
		{43.7820, 5.0340}, // Cheval-Blanc / Cavaillon
		{43.5820, 5.2410}, // Viaduc de Ventabren
	},
	// LGV Méditerranée : Aix-en-Provence TGV -> Marseille
	"aix_tgv_marseille": {
		{43.3980, 5.3420}, // Tunnel des Pennes-Mirabeau
		{43.3320, 5.3710}, // Saint-Louis les Aygalades
	},
	// Ligne Côte d'Azur : Marseille -> Toulon
	"marseille_toulon": {
		{43.2920, 5.5680}, // Aubagne
		{43.1950, 5.7140}, // Saint-Cyr-sur-Mer
		{43.1340, 5.8230}, // Bandol
	},
	// Ligne Côte d'Azur : Toulon -> Saint-Raphaël
	"toulon_saint_raphael": {
		{43.1250, 6.0120}, // La Garde / Hyères
		{43.2780, 6.2450}, // Carnoules
		{43.4680, 6.5120}, // Les Arcs-Draguignan
	},
	// Ligne Côte d'Azur : Saint-Raphaël -> Cannes -> Nice
	"saint_raphael_cannes": {
		{43.4560, 6.8720}, // Corniche de l'Estérel / Agay
		{43.5120, 6.9420}, // Théoule-sur-Mer
	},
	"cannes_nice": {
		{43.5680, 7.0850}, // Golfe-Juan / Vallauris
		{43.5820, 7.1240}, // Antibes
		{43.6540, 7.1950}, // Cagnes-sur-Mer
	},
	// LGV Atlantique : Paris Montparnasse -> Massy TGV -> Vendôme TGV
	"paris_montparnasse_massy_tgv": {
		{48.8020, 2.2980}, // Châtillon / Malakoff
		{48.7620, 2.2810}, // Antony
	},
	"massy_tgv_vendome_tgv": {
		{48.5620, 2.0120}, // Dourdan
		{48.0920, 1.2540}, // Bifurcation de Courtalain
	},
	// LGV Atlantique : Vendôme TGV -> Tours / Saint-Pierre-des-Corps
	"vendome_tgv_tours": {
		{47.5120, 0.8120}, // Viaduc de Vouvray
		{47.4120, 0.7410}, // Traversée de la Loire / Saint-Pierre-des-Corps
	},
	"vendome_tgv_saint_pierre_des_corps": {
		{47.5120, 0.8120}, // Viaduc de Vouvray
		{47.4120, 0.7410}, // Traversée de la Loire
	},
	// LGV Sud-Europe Atlantique : Tours -> Poitiers
	"tours_poitiers": {
		{47.2140, 0.6540}, // Monts / Sainte-Maure
		{46.8120, 0.5420}, // Châtellerault
	},
	"saint_pierre_des_corps_poitiers": {
		{47.2140, 0.6540}, // Monts
		{46.8120, 0.5420}, // Châtellerault
	},
	// Axe Vallée de la Loire : Paris Austerlitz -> Orléans -> Blois -> Tours -> Angers -> Nantes
	"paris_austerlitz_orleans": {
		{48.7120, 2.3750}, // Juvisy
		{48.6250, 2.4410}, // Brétigny
		{48.3540, 2.2120}, // Étampes
	},
	"orleans_blois": {
		{47.8120, 1.6540}, // Meung-sur-Loire
		{47.7410, 1.5420}, // Beaugency
	},
	"blois_tours": {
		{47.5120, 1.1850}, // Onzain
		{47.4120, 0.9850}, // Amboise
	},
	"tours_angers": {
		{47.2850, 0.2850}, // Langeais
		{47.2610, -0.0750}, // Saumur
	},
	"angers_nantes": {
		{47.3850, -0.8540}, // Chalonnes
		{47.3620, -1.1850}, // Ancenis
	},
	// Axe Paris - Bretagne / Pays de la Loire
	"paris_montparnasse_le_mans": {
		{48.7520, 2.2150}, // Clamart / Versailles
		{48.4450, 1.4920}, // Chartres
		{48.2410, 1.0540}, // Nogent-le-Rotrou
		{48.0640, 0.5520}, // Connerré
	},
	"massy_tgv_le_mans": {
		{48.5620, 2.0120}, // Dourdan
		{48.2410, 1.0540}, // Nogent-le-Rotrou
		{48.0640, 0.5520}, // Connerré
	},
	"le_mans_rennes": {
		{48.0320, -0.2150}, // Sablé
		{48.0720, -0.7710}, // Laval
		{48.1120, -1.2140}, // Vitré
	},
	"le_mans_laval": {
		{48.0320, -0.2150},
		{48.0720, -0.7710},
	},
	"laval_rennes": {
		{48.1120, -1.2140},
	},
	// Axe Paris - Normandie
	"paris_saint_lazare_mantes": {
		{48.9120, 2.2150}, // Poissy
		{48.9850, 1.8850}, // Épône
	},
	"mantes_rouen": {
		{49.0920, 1.4850}, // Vernon
		{49.2150, 1.2850}, // Gaillon / Val-de-Reuil
	},
	"rouen_le_havre": {
		{49.6220, 0.7501}, // Yvetot
		{49.5210, 0.3850}, // Bréauté-Beuzeville
	},
	// Axe Bourgogne & Sillon Rhodanien
	"paris_lyon_montereau": {
		{48.6508, 2.5372}, // Combs-la-Ville
		{48.4230, 2.9850}, // Melun
	},
	"montereau_sens": {
		{48.3120, 3.1250}, // Pont-sur-Yonne
	},
	"sens_laroche_migennes": {
		{48.0920, 3.4120}, // Joigny
	},
	"laroche_migennes_dijon": {
		{47.7820, 4.0530}, // Tonnerre
		{47.6120, 4.3120}, // Montbard
		{47.3120, 4.7540}, // Blaisy-Bas
	},
	"dijon_chalon": {
		{47.1540, 4.9540}, // Beaune
		{46.9850, 4.8850}, // Chagny
	},
	"chalon_macon": {
		{46.6540, 4.8540}, // Tournus
	},
	"macon_lyon": {
		{46.0350, 4.8870}, // Villefranche-sur-Saône
		{45.8640, 4.8960}, // Neuville-sur-Saône
	},
	"lyon_grenoble": {
		{45.6210, 5.0850}, // Saint-Quentin-Fallavier
		{45.4120, 5.3850}, // Bourgoin-Jallieu
		{45.2850, 5.5850}, // Rives / Voiron
	},
	"lyon_chambery": {
		{45.6210, 5.0850}, // Saint-Quentin-Fallavier
		{45.5850, 5.4850}, // La Tour-du-Pin
		{45.5520, 5.8540}, // Pont-de-Beauvoisin
	},
	"chambery_annecy": {
		{45.6850, 5.9120}, // Aix-les-Bains
		{45.7850, 6.0120}, // Rumilly
	},
	// LGV Sud-Europe Atlantique : Poitiers -> Angoulême
	"poitiers_angouleme": {
		{46.3520, 0.2850}, // Chaunay
		{46.0350, 0.2140}, // Ruffec
	},
	// LGV Sud-Europe Atlantique : Angoulême -> Bordeaux
	"angouleme_bordeaux": {
		{45.4820, -0.0540}, // Chalais
		{45.1240, -0.2850}, // Saint-André-de-Cubzac (Dordogne)
		{44.8950, -0.5340}, // Ambarès-et-Lagrave
	},
	// Transversale Sud : Bordeaux -> Toulouse
	"bordeaux_marmande": {
		{44.6540, -0.3210}, // Langon / Garonne
		{44.5120, 0.0540},  // La Réole
	},
	"marmande_agen": {
		{44.3120, 0.3850}, // Tonneins / Aiguillon
		{44.2410, 0.5210}, // Port-Sainte-Marie
	},
	"agen_toulouse": {
		{44.1120, 0.8540}, // Valence d'Agen
		{44.0250, 1.0850}, // Castelsarrasin
		{44.0150, 1.3540}, // Montauban
		{43.7540, 1.4120}, // Saint-Jory
	},
	// Transversale Sud : Toulouse -> Carcassonne -> Narbonne
	"toulouse_carcassonne": {
		{43.4850, 1.6540}, // Villefranche-de-Lauragais
		{43.3120, 1.9540}, // Castelnaudary
	},
	"carcassonne_narbonne": {
		{43.1950, 2.6540}, // Lézignan-Corbières
	},
	// LGV Nord : Paris Nord -> Haute-Picardie TGV -> Lille
	"paris_nord_haute_picardie_tgv": {
		{49.0250, 2.4540}, // Gonesse bifurcation
		{49.4520, 2.7120}, // Ressons-sur-Matz
	},
	"haute_picardie_tgv_lille": {
		{50.1540, 2.9850}, // Bapaume
		{50.4520, 3.0850}, // Seclin
	},
	// LGV Est : Paris Est -> Champagne-Ardenne TGV -> Meuse TGV -> Lorraine TGV -> Sarrebourg -> Saverne -> Strasbourg
	"paris_est_champagne_ardenne_tgv": {
		{48.9120, 2.6540}, // Vaires-sur-Marne
		{49.0120, 2.9540}, // Meaux Ouest
		{49.0540, 3.2120}, // Château-Thierry Nord
		{49.1240, 3.6540}, // Dormans
	},
	"champagne_ardenne_tgv_meuse_tgv": {
		{49.1540, 4.3120}, // Somme-Vesle
		{49.0720, 4.6540}, // Sainte-Menehould
		{49.0250, 4.9540}, // Forêt d'Argonne
	},
	"meuse_tgv_lorraine_tgv": {
		{48.9620, 5.5120}, // Vigneulles-lès-Hattonchâtel
		{48.9540, 5.8540}, // Prény / Moselle Ouest
	},
	"lorraine_tgv_sarrebourg": {
		{48.8850, 6.7540}, // Morhange
		{48.8120, 6.9540}, // Mittersheim
	},
	"sarrebourg_saverne": {
		{48.7850, 7.2140}, // Tunnel de Saverne (Vosges)
	},
	"saverne_strasbourg": {
		{48.7120, 7.4540}, // Dettwiller
		{48.6540, 7.6120}, // Vendenheim
	},
	// Normandie : Caen -> Lisieux -> Serquigny -> Elbeuf -> Rouen (Ligne de la Vallée de la Seine & Risle)
	"caen_lisieux": {
		{49.1540, -0.1540}, // Moult-Argences
		{49.1350, 0.0540},  // Mézidon Vallée d'Auge
	},
	"lisieux_serquigny": {
		{49.0870, 0.4540}, // Bernay
		{49.1050, 0.6540}, // Beaumont-le-Roger
	},
	"serquigny_elbeuf": {
		{49.1850, 0.8120}, // Brionne / Vallée de la Risle
		{49.2540, 0.9540}, // Bourgtheroulde
	},
	"elbeuf_rouen": {
		{49.3120, 1.0540}, // Oissel (Boucle de la Seine)
		{49.3850, 1.0850}, // Sotteville-lès-Rouen
	},
}

// getDetailedRailGeometry renvoie les coordonnées vectorielles intermédiaires entre deux nœuds
func getDetailedRailGeometry(n1, n2 string) [][2]float64 {
	keyForward := n1 + "_" + n2
	if pts, ok := detailedRailCurves[keyForward]; ok {
		return pts
	}

	keyBackward := n2 + "_" + n1
	if pts, ok := detailedRailCurves[keyBackward]; ok {
		// Inverser la trajectoire pour le sens retour
		rev := make([][2]float64, len(pts))
		for i, p := range pts {
			rev[len(pts)-1-i] = p
		}
		return rev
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

