package gpx

import "math"

const earthRadiusMeters = 6371000.0

func degToRad(d float64) float64 {
	return d * math.Pi / 180.0
}

// Haversine returns the great-circle distance in meters between two WGS84 points.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	dLat := degToRad(lat2 - lat1)
	dLon := degToRad(lon2 - lon1)
	rLat1 := degToRad(lat1)
	rLat2 := degToRad(lat2)

	sinDLat := math.Sin(dLat / 2)
	sinDLon := math.Sin(dLon / 2)
	a := sinDLat*sinDLat + math.Cos(rLat1)*math.Cos(rLat2)*sinDLon*sinDLon
	if a > 1 {
		a = 1
	}
	return 2 * earthRadiusMeters * math.Asin(math.Sqrt(a))
}

// Dist returns the distance in meters between two Points.
func Dist(a, b Point) float64 {
	return Haversine(a.Lat, a.Lon, b.Lat, b.Lon)
}

// CumulativeDistances returns the cumulative distance in meters at each point.
func CumulativeDistances(pts []Point) []float64 {
	n := len(pts)
	cum := make([]float64, n)
	for i := 1; i < n; i++ {
		cum[i] = cum[i-1] + Dist(pts[i-1], pts[i])
	}
	return cum
}

// XY represents a local tangent-plane coordinate in meters.
type XY struct {
	X, Y float64
}

// Project converts a Point into local meters relative to (refLat, refLon).
func Project(p Point, refLat, refLon float64) XY {
	cosLat := math.Cos(degToRad(refLat))
	x := degToRad(p.Lon-refLon) * earthRadiusMeters * cosLat
	y := degToRad(p.Lat-refLat) * earthRadiusMeters
	return XY{X: x, Y: y}
}

// PointToSegmentDistMeters returns the perpendicular distance in meters from p to segment (a, b).
func PointToSegmentDistMeters(p, a, b Point) float64 {
	refLat := (a.Lat + b.Lat) / 2
	refLon := (a.Lon + b.Lon) / 2
	pp := Project(p, refLat, refLon)
	pa := Project(a, refLat, refLon)
	pb := Project(b, refLat, refLon)
	return pointToSegmentDistXY(pp, pa, pb)
}

func pointToSegmentDistXY(p, a, b XY) float64 {
	d, _ := pointToSegmentDistAndT(p, a, b)
	return d
}

func pointToSegmentDistAndT(p, a, b XY) (dist, t float64) {
	dx := b.X - a.X
	dy := b.Y - a.Y
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return math.Hypot(p.X-a.X, p.Y-a.Y), 0
	}
	t = ((p.X-a.X)*dx + (p.Y-a.Y)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	projX := a.X + t*dx
	projY := a.Y + t*dy
	return math.Hypot(p.X-projX, p.Y-projY), t
}

// SegmentsIntersect checks whether segments (a1, a2) and (b1, b2) strictly cross.
func SegmentsIntersect(a1, a2, b1, b2 Point) bool {
	// Fast lat/lon bounding box rejection
	if math.Max(a1.Lat, a2.Lat) < math.Min(b1.Lat, b2.Lat) ||
		math.Max(b1.Lat, b2.Lat) < math.Min(a1.Lat, a2.Lat) ||
		math.Max(a1.Lon, a2.Lon) < math.Min(b1.Lon, b2.Lon) ||
		math.Max(b1.Lon, b2.Lon) < math.Min(a1.Lon, a2.Lon) {
		return false
	}

	refLat := (a1.Lat + a2.Lat + b1.Lat + b2.Lat) / 4
	refLon := (a1.Lon + a2.Lon + b1.Lon + b2.Lon) / 4
	p1 := Project(a1, refLat, refLon)
	p2 := Project(a2, refLat, refLon)
	q1 := Project(b1, refLat, refLon)
	q2 := Project(b2, refLat, refLon)

	d1 := cross(q1, q2, p1)
	d2 := cross(q1, q2, p2)
	d3 := cross(p1, p2, q1)
	d4 := cross(p1, p2, q2)

	const eps = 1e-6
	return ((d1 > eps && d2 < -eps) || (d1 < -eps && d2 > eps)) &&
		((d3 > eps && d4 < -eps) || (d3 < -eps && d4 > eps))
}

func cross(a, b, c XY) float64 {
	return (b.X-a.X)*(c.Y-a.Y) - (b.Y-a.Y)*(c.X-a.X)
}

// SimplifyRDP simplifies a slice of Points using elevation-aware 3D Ramer-Douglas-Peucker.
// epsilonMeters controls horizontal tolerance; vertical deviations are weighted by eleWeight
// so hill crests and valleys on straight roads are preserved.
func SimplifyRDP(pts []Point, epsilonMeters float64) []Point {
	n := len(pts)
	if n <= 2 || epsilonMeters <= 0 {
		out := make([]Point, n)
		for i, p := range pts {
			out[i] = p.Clone()
		}
		return out
	}

	// Project once for speed
	refLat := pts[n/2].Lat
	refLon := pts[n/2].Lon
	xy := make([]XY, n)
	for i, p := range pts {
		xy[i] = Project(p, refLat, refLon)
	}

	// Weight vertical error so e.g. a 2.5m elevation crest is preserved at epsilon=5m
	const eleWeight = 2.0

	keep := make([]bool, n)
	keep[0] = true
	keep[n-1] = true

	var rdp func(start, end int)
	rdp = func(start, end int) {
		if end <= start+1 {
			return
		}
		hasEndEle := pts[start].Ele != nil && pts[end].Ele != nil
		var startEle, endEle float64
		if hasEndEle {
			startEle = *pts[start].Ele
			endEle = *pts[end].Ele
		}

		maxDist := -1.0
		maxIdx := start
		for i := start + 1; i < end; i++ {
			d, t := pointToSegmentDistAndT(xy[i], xy[start], xy[end])
			if hasEndEle && pts[i].Ele != nil {
				interpEle := startEle + t*(endEle-startEle)
				vErr := math.Abs(*pts[i].Ele-interpEle) * eleWeight
				if vErr > d {
					d = vErr
				}
			}
			if d > maxDist {
				maxDist = d
				maxIdx = i
			}
		}
		if maxDist > epsilonMeters {
			keep[maxIdx] = true
			rdp(start, maxIdx)
			rdp(maxIdx, end)
		}
	}
	rdp(0, n-1)

	out := make([]Point, 0, n)
	for i, k := range keep {
		if k {
			out = append(out, pts[i].Clone())
		}
	}
	return out
}

// SimplifyToMaxPoints binary-searches the smallest RDP epsilon that brings len(pts) <= maxPoints.
func SimplifyToMaxPoints(pts []Point, maxPoints int, minEpsilon float64) ([]Point, float64) {
	if maxPoints < 2 || len(pts) <= maxPoints {
		if minEpsilon > 0 {
			res := SimplifyRDP(pts, minEpsilon)
			return res, minEpsilon
		}
		out := make([]Point, len(pts))
		for i, p := range pts {
			out[i] = p.Clone()
		}
		return out, 0
	}

	lo := minEpsilon
	if lo <= 0 {
		lo = 0.5
	}
	hi := lo
	for hi < 2000 {
		if len(SimplifyRDP(pts, hi)) <= maxPoints {
			break
		}
		hi *= 2
	}

	best := SimplifyRDP(pts, hi)
	bestEps := hi
	for iter := 0; iter < 18; iter++ {
		mid := (lo + hi) / 2
		cand := SimplifyRDP(pts, mid)
		if len(cand) <= maxPoints {
			best = cand
			bestEps = mid
			hi = mid
		} else {
			lo = mid
		}
	}
	return best, bestEps
}

// RouteStats summarizes a GPX document's distance, elevation, and point count.
type RouteStats struct {
	DistanceMeters float64  `json:"distance_meters"`
	DistanceKm     float64  `json:"distance_km"`
	ElevGainMeters float64  `json:"elevation_gain_meters"`
	ElevLossMeters float64  `json:"elevation_loss_meters"`
	MinElevMeters  *float64 `json:"min_elevation_meters,omitempty"`
	MaxElevMeters  *float64 `json:"max_elevation_meters,omitempty"`
	Points         int      `json:"points"`
	Tracks         int      `json:"tracks"`
	Segments       int      `json:"segments"`
	Routes         int      `json:"routes"`
	Waypoints      int      `json:"waypoints"`
	HasElevation   bool     `json:"has_elevation"`
}

// ComputeStats computes aggregate route statistics with smoothed elevation hysteresis.
func ComputeStats(doc *Document) RouteStats {
	stats := RouteStats{
		Tracks:    len(doc.Tracks),
		Routes:    len(doc.Routes),
		Waypoints: len(doc.Waypoints),
	}

	var minE, maxE float64
	hasMinMax := false

	process := func(pts []Point) {
		if len(pts) == 0 {
			return
		}
		stats.Points += len(pts)
		cum := CumulativeDistances(pts)
		stats.DistanceMeters += cum[len(cum)-1]

		gain, loss, mn, mx, hasEle := ElevationStats(pts, 3.0)
		if hasEle {
			stats.HasElevation = true
			stats.ElevGainMeters += gain
			stats.ElevLossMeters += loss
			if !hasMinMax || mn < minE {
				minE = mn
			}
			if !hasMinMax || mx > maxE {
				maxE = mx
			}
			hasMinMax = true
		}
	}

	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			stats.Segments++
			process(seg.Points)
		}
	}
	for _, rte := range doc.Routes {
		process(rte.Points)
	}

	stats.DistanceKm = stats.DistanceMeters / 1000.0
	if hasMinMax {
		stats.MinElevMeters = &minE
		stats.MaxElevMeters = &maxE
	}
	return stats
}

// ElevationStats computes smoothed elevation gain/loss using a hysteresis threshold (e.g. 3.0m).
func ElevationStats(pts []Point, thresholdMeters float64) (gain, loss, minEle, maxEle float64, hasEle bool) {
	raw := make([]float64, 0, len(pts))
	for _, p := range pts {
		if p.Ele != nil {
			raw = append(raw, *p.Ele)
		}
	}
	if len(raw) == 0 {
		return 0, 0, 0, 0, false
	}

	minEle, maxEle = raw[0], raw[0]
	for _, e := range raw[1:] {
		if e < minEle {
			minEle = e
		}
		if e > maxEle {
			maxEle = e
		}
	}

	// Light 3-point weighted smoothing (0.25, 0.5, 0.25) to dampen single-meter GPS jitter
	smoothed := make([]float64, len(raw))
	copy(smoothed, raw)
	if len(raw) >= 3 {
		for i := 1; i < len(raw)-1; i++ {
			smoothed[i] = 0.25*raw[i-1] + 0.5*raw[i] + 0.25*raw[i+1]
		}
	}

	ref := smoothed[0]
	for _, e := range smoothed[1:] {
		diff := e - ref
		if diff >= thresholdMeters {
			gain += diff
			ref = e
		} else if diff <= -thresholdMeters {
			loss += -diff
			ref = e
		}
	}
	return gain, loss, minEle, maxEle, true
}
