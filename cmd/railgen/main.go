// railgen convertit l'export GeoJSON "formes-des-lignes-du-rfn" (SNCF Réseau, open data)
// en un fichier compact (gzip) embarqué par internal/sncf.
//
// Usage: go run ./cmd/railgen -in scratch/rfn.geojson -out internal/sncf/data/rfn.bin.gz
//
// Format (avant gzip): uvarint nbLignes; par ligne: uvarint nbPoints, puis premier point
// (lat,lon en 1e-5° zigzag varint) puis deltas zigzag varint.
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
)

type feature struct {
	Geometry struct {
		Type        string        `json:"type"`
		Coordinates [][2]float64 `json:"coordinates"`
	} `json:"geometry"`
	Properties struct {
		Mnemo string `json:"mnemo"`
	} `json:"properties"`
}

type pt struct{ lat, lon int32 }

const (
	scale      = 1e5
	tolMeters  = 40.0
	joinMeters = 200.0
)

func main() {
	in := flag.String("in", "scratch/rfn.geojson", "geojson")
	out := flag.String("out", "internal/sncf/data/rfn.bin.gz", "sortie")
	flag.Parse()
	f, err := os.Open(*in)
	check(err)
	var fc struct {
		Features []feature `json:"features"`
	}
	check(json.NewDecoder(bufio.NewReaderSize(f, 1<<20)).Decode(&fc))
	var lines [][]pt
	for _, ft := range fc.Features {
		if ft.Properties.Mnemo != "EXPLOITE" || len(ft.Geometry.Coordinates) < 2 {
			continue
		}
		var l []pt
		for _, c := range ft.Geometry.Coordinates {
			p := pt{int32(math.Round(c[1] * scale)), int32(math.Round(c[0] * scale))}
			if len(l) == 0 || l[len(l)-1] != p {
				l = append(l, p)
			}
		}
		if len(l) >= 2 {
			lines = append(lines, l)
		}
	}
	// keep[i][j]: point imposé (jonctions)
	keep := make([][]bool, len(lines))
	for i, l := range lines {
		keep[i] = make([]bool, len(l))
		keep[i][0], keep[i][len(l)-1] = true, true
	}
	// Jonctions: chaque extrémité est accrochée à la voie la plus proche (autre ligne) si < joinMeters.
	type ins struct {
		seg int
		p   pt
	}
	inserts := make([][]ins, len(lines))
	locked := make([][2]bool, len(lines))
	joined := 0
	for i, l := range lines {
		for _, endIdx := range []int{0, 1} {
			if locked[i][endIdx] {
				continue
			}
			e := 0
			if endIdx == 1 {
				e = len(l) - 1
			}
			ep := l[e]
			best := joinMeters
			var bp pt
			bl, bs := -1, -1
			for k, m := range lines {
				if k == i {
					continue
				}
				for s := 0; s+1 < len(m); s++ {
					a, b := m[s], m[s+1]
					if outsideBox(ep, a, b, joinMeters) {
						continue
					}
					q, d := project(ep, a, b)
					if d < best {
						best, bp, bl, bs = d, q, k, s
					}
				}
			}
			if bl >= 0 {
				l[e] = bp // l'extrémité est collée au point de la voie voisine
				locked[i][endIdx] = true
				if bp == lines[bl][0] {
					locked[bl][0] = true
				}
				if bp == lines[bl][len(lines[bl])-1] {
					locked[bl][1] = true
				}
				if bp != lines[bl][bs] && bp != lines[bl][bs+1] {
					inserts[bl] = append(inserts[bl], ins{bs, bp})
				}
				joined++
			}
		}
	}
	// appliquer insertions
	for k, list := range inserts {
		if len(list) == 0 {
			continue
		}
		m := lines[k]
		var nm []pt
		var nk []bool
		for s := 0; s < len(m); s++ {
			nm = append(nm, m[s])
			nk = append(nk, keep[k][s])
			if s+1 < len(m) {
				var here []ins
				for _, x := range list {
					if x.seg == s {
						here = append(here, x)
					}
				}
				// tri par distance au début du segment
				for a := 0; a < len(here); a++ {
					for b := a + 1; b < len(here); b++ {
						if dist2(m[s], here[b].p) < dist2(m[s], here[a].p) {
							here[a], here[b] = here[b], here[a]
						}
					}
				}
				for _, x := range here {
					if nm[len(nm)-1] != x.p {
						nm = append(nm, x.p)
						nk = append(nk, true)
					}
				}
			}
		}
		lines[k], keep[k] = nm, nk
	}
	// simplification Douglas-Peucker
	for i, l := range lines {
		flags := make([]bool, len(l))
		copy(flags, keep[i])
		dp(l, flags, 0, len(l)-1, tolMeters)
		var o []pt
		for j, p := range l {
			if flags[j] && (len(o) == 0 || o[len(o)-1] != p) {
				o = append(o, p)
			}
		}
		lines[i] = o
	}
	var bridges, proxLinks, finalComps int
	lines, bridges, finalComps = bridgeComponents(lines, 450.0)
	lines, proxLinks = connectProximityJunctions(lines, 80.0)
	_, _, _, finalComps = computeLineComponents(lines)
	total := 0
	for _, l := range lines {
		total += len(l)
	}
	check(os.MkdirAll(filepath.Dir(*out), 0o755))
	of, err := os.Create(*out)
	check(err)
	gz, _ := gzip.NewWriterLevel(of, gzip.BestCompression)
	w := bufio.NewWriter(gz)
	buf := make([]byte, binary.MaxVarintLen64)
	putU := func(v uint64) { w.Write(buf[:binary.PutUvarint(buf, v)]) }
	putS := func(v int64) { w.Write(buf[:binary.PutVarint(buf, v)]) }
	putU(uint64(len(lines)))
	for _, l := range lines {
		putU(uint64(len(l)))
		var pl, po int32
		for _, p := range l {
			putS(int64(p.lat - pl))
			putS(int64(p.lon - po))
			pl, po = p.lat, p.lon
		}
	}
	check(w.Flush())
	check(gz.Close())
	check(of.Close())
	st, _ := os.Stat(*out)
	fmt.Printf("lignes=%d points=%d jonctions=%d ponts=%d prox=%d composantes=%d taille=%d octets\n", len(lines), total, joined, bridges, proxLinks, finalComps, st.Size())
}

func computeLineComponents(lines [][]pt) (lineComp []int, compNodes [][]pt, mainComp int, numComps int) {
	adj := make(map[pt][]int)
	for li, l := range lines {
		for _, p := range l {
			adj[p] = append(adj[p], li)
		}
	}
	lineComp = make([]int, len(lines))
	for i := range lineComp {
		lineComp[i] = -1
	}
	bestSize := -1
	for i := range lines {
		if lineComp[i] >= 0 {
			continue
		}
		cid := len(compNodes)
		q := []int{i}
		lineComp[i] = cid
		seenPt := make(map[pt]bool)
		var pts []pt
		for len(q) > 0 {
			cur := q[0]
			q = q[1:]
			for _, p := range lines[cur] {
				if !seenPt[p] {
					seenPt[p] = true
					pts = append(pts, p)
				}
				for _, nb := range adj[p] {
					if lineComp[nb] < 0 {
						lineComp[nb] = cid
						q = append(q, nb)
					}
				}
			}
		}
		compNodes = append(compNodes, pts)
		if len(pts) > bestSize {
			bestSize = len(pts)
			mainComp = cid
		}
	}
	return lineComp, compNodes, mainComp, len(compNodes)
}

func bridgeComponents(lines [][]pt, maxMeters float64) ([][]pt, int, int) {
	const cellSize = int32(2000) // 0.02°
	type segRef struct{ li, si int }
	type ins struct {
		seg int
		p   pt
	}

	totalBridges := 0
	for iter := 0; iter < 10; iter++ {
		lineComp, compNodes, mainComp, numComps := computeLineComponents(lines)
		if numComps <= 1 {
			return lines, totalBridges, numComps
		}

		// Index spatial des segments
		grid := make(map[[2]int32][]segRef)
		for li, l := range lines {
			for si := 0; si+1 < len(l); si++ {
				a, b := l[si], l[si+1]
				minLat, maxLat := a.lat, b.lat
				if minLat > maxLat {
					minLat, maxLat = maxLat, minLat
				}
				minLon, maxLon := a.lon, b.lon
				if minLon > maxLon {
					minLon, maxLon = maxLon, minLon
				}
				c1Lat := int32(math.Floor(float64(minLat) / float64(cellSize)))
				c2Lat := int32(math.Floor(float64(maxLat) / float64(cellSize)))
				c1Lon := int32(math.Floor(float64(minLon) / float64(cellSize)))
				c2Lon := int32(math.Floor(float64(maxLon) / float64(cellSize)))
				for cx := c1Lat; cx <= c2Lat; cx++ {
					for cy := c1Lon; cy <= c2Lon; cy++ {
						grid[[2]int32{cx, cy}] = append(grid[[2]int32{cx, cy}], segRef{li, si})
					}
				}
			}
		}

		uf := make([]int, numComps)
		for i := range uf {
			uf[i] = i
		}
		var find func(int) int
		find = func(x int) int {
			if uf[x] != x {
				uf[x] = find(uf[x])
			}
			return uf[x]
		}

		inserts := make([][]ins, len(lines))
		var newBridges [][]pt

		for cid := 0; cid < numComps; cid++ {
			if cid == mainComp {
				continue
			}
			bestD := maxMeters
			var bestP, bestQ pt
			bestL, bestS := -1, -1

			for _, p := range compNodes[cid] {
				cx := int32(math.Floor(float64(p.lat) / float64(cellSize)))
				cy := int32(math.Floor(float64(p.lon) / float64(cellSize)))
				for dx := int32(-1); dx <= 1; dx++ {
					for dy := int32(-1); dy <= 1; dy++ {
						for _, ref := range grid[[2]int32{cx + dx, cy + dy}] {
							oc := lineComp[ref.li]
							if find(oc) == find(cid) {
								continue
							}
							a, b := lines[ref.li][ref.si], lines[ref.li][ref.si+1]
							if outsideBox(p, a, b, bestD) {
								continue
							}
							q, d := project(p, a, b)
							if d <= bestD {
								bestD, bestP, bestQ, bestL, bestS = d, p, q, ref.li, ref.si
							}
						}
					}
				}
			}

			if bestL >= 0 {
				oc := lineComp[bestL]
				if find(oc) != find(cid) {
					uf[find(cid)] = find(oc)
					if bestQ != lines[bestL][bestS] && bestQ != lines[bestL][bestS+1] {
						inserts[bestL] = append(inserts[bestL], ins{bestS, bestQ})
					}
					if bestP != bestQ {
						newBridges = append(newBridges, []pt{bestP, bestQ})
					}
				}
			}
		}

		if len(newBridges) == 0 && iter > 0 {
			return lines, totalBridges, numComps
		}
		applied := 0
		for k, list := range inserts {
			if len(list) == 0 {
				continue
			}
			m := lines[k]
			var nm []pt
			for s := 0; s < len(m); s++ {
				nm = append(nm, m[s])
				if s+1 < len(m) {
					var here []ins
					for _, x := range list {
						if x.seg == s {
							here = append(here, x)
						}
					}
					for a := 0; a < len(here); a++ {
						for b := a + 1; b < len(here); b++ {
							if dist2(m[s], here[b].p) < dist2(m[s], here[a].p) {
								here[a], here[b] = here[b], here[a]
							}
						}
					}
					for _, x := range here {
						if nm[len(nm)-1] != x.p {
							nm = append(nm, x.p)
						}
					}
				}
			}
			lines[k] = nm
			applied++
		}
		if len(newBridges) == 0 && applied == 0 {
			return lines, totalBridges, numComps
		}
		lines = append(lines, newBridges...)
		totalBridges += len(newBridges)
	}
	_, _, _, finalComps := computeLineComponents(lines)
	return lines, totalBridges, finalComps
}

func connectProximityJunctions(lines [][]pt, maxMeters float64) ([][]pt, int) {
	const cellSize = int32(1000) // 0.01°
	type vRef struct {
		p  pt
		li int
	}
	grid := make(map[[2]int32][]vRef)
	for li, l := range lines {
		for _, p := range l {
			cx := int32(math.Floor(float64(p.lat) / float64(cellSize)))
			cy := int32(math.Floor(float64(p.lon) / float64(cellSize)))
			k := [2]int32{cx, cy}
			grid[k] = append(grid[k], vRef{p, li})
		}
	}

	type cellPairKey struct {
		li, lk int
		cx, cy int32
	}
	type bestLink struct {
		d    float64
		p, q pt
	}
	bestByCellPair := make(map[cellPairKey]bestLink)
	var keys []cellPairKey

	for ck, pts := range grid {
		var nbrs []vRef
		for dx := int32(-1); dx <= 1; dx++ {
			for dy := int32(-1); dy <= 1; dy++ {
				nbrs = append(nbrs, grid[[2]int32{ck[0] + dx, ck[1] + dy}]...)
			}
		}
		for _, vp := range pts {
			for _, vq := range nbrs {
				if vp.li >= vq.li || vp.p == vq.p {
					continue
				}
				dLat := vp.p.lat - vq.p.lat
				if dLat < 0 {
					dLat = -dLat
				}
				if dLat > 100 {
					continue
				}
				dLon := vp.p.lon - vq.p.lon
				if dLon < 0 {
					dLon = -dLon
				}
				if dLon > 150 {
					continue
				}
				x, y := toXY(vp.p, vq.p)
				d := math.Hypot(x, y)
				if d <= maxMeters {
					k := cellPairKey{vp.li, vq.li, ck[0], ck[1]}
					cur, ok := bestByCellPair[k]
					if !ok {
						keys = append(keys, k)
						bestByCellPair[k] = bestLink{d, vp.p, vq.p}
					} else if d < cur.d {
						bestByCellPair[k] = bestLink{d, vp.p, vq.p}
					}
				}
			}
		}
	}

	type edgeKey struct{ a, b pt }
	seen := make(map[edgeKey]bool, len(keys))
	var links [][]pt
	for _, k := range keys {
		bl := bestByCellPair[k]
		a, b := bl.p, bl.q
		if a.lat > b.lat || (a.lat == b.lat && a.lon > b.lon) {
			a, b = b, a
		}
		ek := edgeKey{a, b}
		if seen[ek] {
			continue
		}
		seen[ek] = true
		links = append(links, []pt{bl.p, bl.q})
	}
	return append(lines, links...), len(links)
}

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func dist2(a, b pt) float64 {
	dx, dy := float64(a.lat-b.lat), float64(a.lon-b.lon)
	return dx*dx + dy*dy
}

// repère local en mètres autour du point p0
func toXY(p, o pt) (x, y float64) {
	y = float64(p.lat-o.lat) / scale * 111195
	x = float64(p.lon-o.lon) / scale * 111195 * math.Cos(float64(o.lat)/scale*math.Pi/180)
	return
}

func outsideBox(p, a, b pt, m float64) bool {
	d := int32(m/111195*scale*1.6) + 1
	lo, hi := a.lat, b.lat
	if lo > hi {
		lo, hi = hi, lo
	}
	if p.lat < lo-d || p.lat > hi+d {
		return true
	}
	lo, hi = a.lon, b.lon
	if lo > hi {
		lo, hi = hi, lo
	}
	return p.lon < lo-d*2 || p.lon > hi+d*2
}

// project retourne le point de [a,b] le plus proche de p et la distance (m).
func project(p, a, b pt) (pt, float64) {
	ax, ay := toXY(a, p)
	bx, by := toXY(b, p)
	dx, dy := bx-ax, by-ay
	l2 := dx*dx + dy*dy
	t := 0.0
	if l2 > 0 {
		t = -(ax*dx + ay*dy) / l2
		t = math.Max(0, math.Min(1, t))
	}
	cx, cy := ax+t*dx, ay+t*dy
	q := pt{int32(math.Round(float64(a.lat) + t*float64(b.lat-a.lat))), int32(math.Round(float64(a.lon) + t*float64(b.lon-a.lon)))}
	return q, math.Hypot(cx, cy)
}

func dp(l []pt, keep []bool, i, j int, tol float64) {
	// itératif pour éviter la récursion profonde
	type r struct{ i, j int }
	st := []r{{i, j}}
	for len(st) > 0 {
		c := st[len(st)-1]
		st = st[:len(st)-1]
		keep[c.i], keep[c.j] = true, true
		best, bi := -1.0, -1
		for k := c.i + 1; k < c.j; k++ {
			_, d := project(l[k], l[c.i], l[c.j])
			if d > best {
				best, bi = d, k
			}
		}
		// on doit aussi couper aux points imposés
		for k := c.i + 1; k < c.j; k++ {
			if keep[k] {
				bi, best = k, tol+1
				break
			}
		}
		if bi >= 0 && best > tol {
			st = append(st, r{c.i, bi}, r{bi, c.j})
		}
	}
}
