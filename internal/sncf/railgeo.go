package sncf

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"sync"
	"sync/atomic"
)

//go:embed data/rfn.bin.gz
var rfnData []byte

const (
	maxWaypoints   = 300
	maxSnapMeters  = 2500.0
	gridCellDeg    = 0.02
	maxDetourRatio = 2.5
)

type rgNode struct {
	lat, lon float64
	cosLat   float64
}

type rgEdge struct {
	to int32
	w  float64
}

type rgSeg struct {
	a, b int32
	len  float64
}

// RailNetwork est un graphe routier construit sur les polylignes réelles du RFN.
type RailNetwork struct {
	nodes    []rgNode
	adj      [][]rgEdge
	segs     []rgSeg
	grid     map[[2]int32][]int32
	comp     []int32
	mainComp int32
}

type railSnap struct {
	seg  int32
	t    float64
	lat  float64
	lon  float64
	dist float64
}

// ---------- Construction ----------

// NewRailNetwork construit le graphe depuis des polylignes [lat,lon].
func NewRailNetwork(lines [][][2]float64) *RailNetwork {
	n := &RailNetwork{grid: map[[2]int32][]int32{}}
	ids := map[[2]int64]int32{}
	node := func(p [2]float64) int32 {
		k := [2]int64{int64(math.Round(p[0] * 1e5)), int64(math.Round(p[1] * 1e5))}
		if id, ok := ids[k]; ok {
			return id
		}
		id := int32(len(n.nodes))
		ids[k] = id
		lat := float64(k[0]) / 1e5
		n.nodes = append(n.nodes, rgNode{lat, float64(k[1]) / 1e5, math.Cos(lat * math.Pi / 180)})
		n.adj = append(n.adj, nil)
		return id
	}
	for _, l := range lines {
		for i := 0; i+1 < len(l); i++ {
			a, b := node(l[i]), node(l[i+1])
			if a == b {
				continue
			}
			d := haversineDistance(n.nodes[a].lat, n.nodes[a].lon, n.nodes[b].lat, n.nodes[b].lon) * 1000
			si := int32(len(n.segs))
			n.segs = append(n.segs, rgSeg{a, b, d})
			n.adj[a] = append(n.adj[a], rgEdge{b, d})
			n.adj[b] = append(n.adj[b], rgEdge{a, d})
			n.indexSeg(si)
		}
	}
	n.computeComponents()
	return n
}

func (n *RailNetwork) computeComponents() {
	N := len(n.nodes)
	n.comp = make([]int32, N)
	for i := range n.comp {
		n.comp[i] = -1
	}
	bestSize := -1
	var cid int32
	queue := make([]int32, 0, 1024)
	for i := 0; i < N; i++ {
		if n.comp[i] >= 0 {
			continue
		}
		n.comp[i] = cid
		queue = append(queue[:0], int32(i))
		head := 0
		for head < len(queue) {
			u := queue[head]
			head++
			for _, e := range n.adj[u] {
				if n.comp[e.to] < 0 {
					n.comp[e.to] = cid
					queue = append(queue, e.to)
				}
			}
		}
		if len(queue) > bestSize {
			bestSize = len(queue)
			n.mainComp = cid
		}
		cid++
	}
}

func cellOf(lat, lon float64) [2]int32 {
	return [2]int32{int32(math.Floor(lat / gridCellDeg)), int32(math.Floor(lon / gridCellDeg))}
}

func (n *RailNetwork) indexSeg(si int32) {
	s := n.segs[si]
	a, b := n.nodes[s.a], n.nodes[s.b]
	c1, c2 := cellOf(math.Min(a.lat, b.lat), math.Min(a.lon, b.lon)), cellOf(math.Max(a.lat, b.lat), math.Max(a.lon, b.lon))
	for i := c1[0]; i <= c2[0]; i++ {
		for j := c1[1]; j <= c2[1]; j++ {
			k := [2]int32{i, j}
			n.grid[k] = append(n.grid[k], si)
		}
	}
}

// NumNodes / NumSegments pour diagnostics.
func (n *RailNetwork) NumNodes() int    { return len(n.nodes) }
func (n *RailNetwork) NumSegments() int { return len(n.segs) }

// ---------- Géométrie ----------

// projectOnSeg projette (lat,lon) sur [a,b] ; retourne t∈[0,1], point et distance (m).
func projectOnSeg(lat, lon float64, a, b rgNode) (t, plat, plon, dist float64) {
	kx := 111195 * math.Cos(lat*math.Pi/180)
	const ky = 111195.0
	ax, ay := (a.lon-lon)*kx, (a.lat-lat)*ky
	bx, by := (b.lon-lon)*kx, (b.lat-lat)*ky
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	if l2 > 0 {
		t = -(ax*dx + ay*dy) / l2
		t = math.Max(0, math.Min(1, t))
	}
	plat = a.lat + t*(b.lat-a.lat)
	plon = a.lon + t*(b.lon-a.lon)
	dist = math.Hypot(ax+t*dx, ay+t*dy)
	return
}

// Snap trouve le point du réseau le plus proche (≤ maxMeters).
func (n *RailNetwork) Snap(lat, lon, maxMeters float64) (railSnap, bool) {
	return n.SnapInComponent(lat, lon, maxMeters, -1)
}

// SnapInComponent trouve le point le plus proche (≤ maxMeters) appartenant à targetComp (ou toute composante si < 0).
func (n *RailNetwork) SnapInComponent(lat, lon, maxMeters float64, targetComp int32) (railSnap, bool) {
	best := railSnap{dist: math.MaxFloat64, seg: -1}
	c := cellOf(lat, lon)
	rings := int32(math.Ceil(maxMeters/(gridCellDeg*111195*0.65))) + 0
	if rings < 1 {
		rings = 1
	}
	for i := c[0] - rings; i <= c[0]+rings; i++ {
		for j := c[1] - rings; j <= c[1]+rings; j++ {
			for _, si := range n.grid[[2]int32{i, j}] {
				s := n.segs[si]
				if targetComp >= 0 && n.comp[s.a] != targetComp {
					continue
				}
				t, pl, po, d := projectOnSeg(lat, lon, n.nodes[s.a], n.nodes[s.b])
				if d < best.dist {
					best = railSnap{si, t, pl, po, d}
				}
			}
		}
	}
	if best.seg < 0 || best.dist > maxMeters {
		return best, false
	}
	return best, true
}

// ---------- Plus court chemin (A*) ----------

type pqItem struct {
	node int32
	g    float64
	f    float64
}
type pq []pqItem

func (h *pq) push(it pqItem) {
	*h = append(*h, it)
	i := len(*h) - 1
	for i > 0 {
		p := (i - 1) / 2
		if (*h)[p].f <= (*h)[i].f {
			break
		}
		(*h)[p], (*h)[i] = (*h)[i], (*h)[p]
		i = p
	}
}
func (h *pq) pop() pqItem {
	old := *h
	top := old[0]
	last := len(old) - 1
	old[0] = old[last]
	*h = old[:last]
	i := 0
	for {
		l, r, m := 2*i+1, 2*i+2, i
		if l < last && (*h)[l].f < (*h)[m].f {
			m = l
		}
		if r < last && (*h)[r].f < (*h)[m].f {
			m = r
		}
		if m == i {
			break
		}
		(*h)[m], (*h)[i] = (*h)[i], (*h)[m]
		i = m
	}
	return top
}

// ShortestPath retourne la polyligne [lat,lon] le long des voies entre deux points snappés, et sa longueur (m).
func (n *RailNetwork) ShortestPath(o, d railSnap) ([][2]float64, float64, bool) {
	so, sd := n.segs[o.seg], n.segs[d.seg]
	// Même segment : trajet direct
	if o.seg == d.seg {
		return [][2]float64{{o.lat, o.lon}, {d.lat, d.lon}}, math.Abs(o.t-d.t) * so.len, true
	}
	N := len(n.nodes)
	if N == 0 {
		return nil, 0, false
	}
	dist := make([]float64, N)
	prev := make([]int32, N)
	done := make([]bool, N)
	const none = int32(-1)
	for i := range dist {
		dist[i] = math.Inf(1)
		prev[i] = none
	}

	cosDestLat := math.Cos(d.lat * math.Pi / 180)
	heuristic := func(id int32) float64 {
		nd := n.nodes[id]
		minCos := cosDestLat
		if nd.cosLat < minCos {
			minCos = nd.cosLat
		}
		return math.Hypot((nd.lat-d.lat)*110500.0, (nd.lon-d.lon)*110500.0*minCos)
	}

	h := &pq{}
	for _, s := range []struct {
		id int32
		c  float64
	}{{so.a, o.t * so.len}, {so.b, (1 - o.t) * so.len}} {
		if s.c < dist[s.id] {
			dist[s.id] = s.c
			prev[s.id] = none
			h.push(pqItem{node: s.id, g: s.c, f: s.c + heuristic(s.id)})
		}
	}

	best, bestNode := math.MaxFloat64, none
	daCost := d.t * sd.len
	dbCost := (1 - d.t) * sd.len

	for len(*h) > 0 {
		it := h.pop()
		if done[it.node] {
			continue
		}
		done[it.node] = true
		if it.f >= best {
			break
		}
		if it.node == sd.a && it.g+daCost < best {
			best, bestNode = it.g+daCost, it.node
		}
		if it.node == sd.b && it.g+dbCost < best {
			best, bestNode = it.g+dbCost, it.node
		}
		for _, e := range n.adj[it.node] {
			if done[e.to] {
				continue
			}
			nc := it.g + e.w
			if nc < dist[e.to] {
				f := nc + heuristic(e.to)
				if f < best {
					dist[e.to] = nc
					prev[e.to] = it.node
					h.push(pqItem{node: e.to, g: nc, f: f})
				}
			}
		}
	}
	if bestNode == none {
		return nil, 0, false
	}
	var rev []int32
	for c := bestNode; c != none; c = prev[c] {
		rev = append(rev, c)
	}
	pts := make([][2]float64, 0, len(rev)+2)
	pts = append(pts, [2]float64{o.lat, o.lon})
	for i := len(rev) - 1; i >= 0; i-- {
		nd := n.nodes[rev[i]]
		pts = append(pts, [2]float64{nd.lat, nd.lon})
	}
	pts = append(pts, [2]float64{d.lat, d.lon})
	return dedupePts(pts), best, true
}

func dedupePts(p [][2]float64) [][2]float64 {
	out := p[:0:0]
	for _, q := range p {
		if len(out) == 0 || out[len(out)-1] != q {
			out = append(out, q)
		}
	}
	return out
}

// Route : plus court chemin entre deux coordonnées quelconques (snap ≤ maxSnapMeters).
func (n *RailNetwork) Route(lat1, lon1, lat2, lon2 float64) ([][2]float64, float64, bool) {
	o, okO := n.Snap(lat1, lon1, maxSnapMeters)
	d, okD := n.Snap(lat2, lon2, maxSnapMeters)
	if okO && okD && n.comp[n.segs[o.seg].a] == n.comp[n.segs[d.seg].a] {
		return n.ShortestPath(o, d)
	}
	// Si l'une des gares a snappé sur une antenne isolée, se rabattre sur la composante principale du RFN
	o2, okO2 := n.SnapInComponent(lat1, lon1, maxSnapMeters, n.mainComp)
	if !okO2 {
		return nil, 0, false
	}
	d2, okD2 := n.SnapInComponent(lat2, lon2, maxSnapMeters, n.mainComp)
	if !okD2 {
		return nil, 0, false
	}
	return n.ShortestPath(o2, d2)
}

// ---------- Simplification ----------

// simplifyDP : Douglas-Peucker (tolérance en mètres).
func simplifyDP(pts [][2]float64, tolMeters float64) [][2]float64 {
	if len(pts) <= 2 {
		return pts
	}
	keep := make([]bool, len(pts))
	keep[0], keep[len(pts)-1] = true, true
	type r struct{ i, j int }
	st := []r{{0, len(pts) - 1}}
	for len(st) > 0 {
		c := st[len(st)-1]
		st = st[:len(st)-1]
		best, bi := -1.0, -1
		for k := c.i + 1; k < c.j; k++ {
			_, _, _, d := projectOnSeg(pts[k][0], pts[k][1], rgNode{lat: pts[c.i][0], lon: pts[c.i][1]}, rgNode{lat: pts[c.j][0], lon: pts[c.j][1]})
			if d > best {
				best, bi = d, k
			}
		}
		if bi >= 0 && best > tolMeters {
			keep[bi] = true
			st = append(st, r{c.i, bi}, r{bi, c.j})
		}
	}
	out := make([][2]float64, 0, len(pts))
	for i, p := range pts {
		if keep[i] {
			out = append(out, p)
		}
	}
	return out
}

// SimplifyPath réduit une polyligne par Douglas-Peucker (tolérance min tolMeters) puis limite à maxPts points.
func SimplifyPath(pts [][2]float64, tolMeters float64, maxPts int) [][2]float64 {
	if len(pts) <= 2 {
		return pts
	}
	if tolMeters > 0 {
		pts = simplifyDP(pts, tolMeters)
	}
	if maxPts > 2 && len(pts) > maxPts {
		tol := tolMeters
		if tol < 10 {
			tol = 10
		}
		for len(pts) > maxPts && tol < 20000 {
			tol *= 1.5
			pts = simplifyDP(pts, tol)
		}
		if len(pts) > maxPts {
			out := make([][2]float64, 0, maxPts)
			for i := 0; i < maxPts; i++ {
				out = append(out, pts[i*(len(pts)-1)/(maxPts-1)])
			}
			return out
		}
	}
	return pts
}

// limitPoints réduit à max points en augmentant la tolérance (la forme est préservée).
func limitPoints(pts [][2]float64, max int) [][2]float64 {
	tol := 10.0
	for len(pts) > max && tol < 20000 {
		pts = simplifyDP(pts, tol)
		tol *= 1.6
	}
	if len(pts) > max { // sécurité : échantillonnage régulier
		out := make([][2]float64, 0, max)
		for i := 0; i < max; i++ {
			out = append(out, pts[i*(len(pts)-1)/(max-1)])
		}
		return out
	}
	return pts
}

// ---------- Chargement ----------

// DecodeRailLines décode le format produit par cmd/railgen.
func DecodeRailLines(data []byte) ([][][2]float64, error) {
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(gz)
	if err != nil {
		return nil, err
	}
	r := bufio.NewReader(bytes.NewReader(raw))
	nl, err := binary.ReadUvarint(r)
	if err != nil {
		return nil, err
	}
	lines := make([][][2]float64, 0, nl)
	for i := uint64(0); i < nl; i++ {
		np, err := binary.ReadUvarint(r)
		if err != nil {
			return nil, err
		}
		l := make([][2]float64, 0, np)
		var la, lo int64
		for j := uint64(0); j < np; j++ {
			dla, err := binary.ReadVarint(r)
			if err != nil {
				return nil, err
			}
			dlo, err := binary.ReadVarint(r)
			if err != nil {
				return nil, err
			}
			la += dla
			lo += dlo
			l = append(l, [2]float64{float64(la) / 1e5, float64(lo) / 1e5})
		}
		lines = append(lines, l)
	}
	return lines, nil
}

var (
	railOnce      sync.Once
	railReady     = make(chan struct{})
	railReadyOnce sync.Once
	railNet       atomic.Pointer[RailNetwork]
	railCache     sync.Map // clé coords → *railRouteResult
	railStats     struct{ real, fallback atomic.Int64 }
)

type railRouteResult struct {
	pts [][2]float64 // nil = pas de chemin réel
}

// startRailNetworkLoad lance (une seule fois) la construction du graphe en arrière-plan.
func startRailNetworkLoad() {
	railOnce.Do(func() {
		go func() {
			defer railReadyOnce.Do(func() { close(railReady) })
			lines, err := DecodeRailLines(rfnData)
			if err != nil {
				fmt.Println("[railgeo] décodage impossible:", err)
				return
			}
			railNet.Store(NewRailNetwork(lines))
		}()
	})
}

// WaitRailNetworkReady lance le chargement du RFN si nécessaire et attend qu'il soit prêt.
func WaitRailNetworkReady() {
	startRailNetworkLoad()
	<-railReady
}

// GetRailNetwork garantit que le réseau RFN est chargé et le retourne.
func GetRailNetwork() *RailNetwork {
	WaitRailNetworkReady()
	return railNet.Load()
}

// RailStats retourne le nombre de calculs réels vs fallback (par couple distinct).
func RailStats() (real, fallback int64) { return railStats.real.Load(), railStats.fallback.Load() }

// realRailWaypoints retourne un tracé dense sur les vraies voies, ou nil (→ fallback ancien routage).
func realRailWaypoints(orig, dest Station) [][2]float64 {
	startRailNetworkLoad()
	net := railNet.Load()
	if net == nil {
		return nil // pas encore prêt : non bloquant, pas de mise en cache
	}
	key := fmt.Sprintf("%.4f,%.4f>%.4f,%.4f", orig.Lat, orig.Lon, dest.Lat, dest.Lon)
	if v, ok := railCache.Load(key); ok {
		return v.(*railRouteResult).pts
	}
	res := &railRouteResult{}
	if pts, length, ok := net.Route(orig.Lat, orig.Lon, dest.Lat, dest.Lon); ok && len(pts) >= 2 {
		gc := haversineDistance(orig.Lat, orig.Lon, dest.Lat, dest.Lon) * 1000
		if length <= maxDetourRatio*gc+5000 {
			res.pts = limitPoints(pts, maxWaypoints)
		}
	}
	if res.pts != nil {
		railStats.real.Add(1)
	} else {
		railStats.fallback.Add(1)
	}
	railCache.Store(key, res)
	return res.pts
}
