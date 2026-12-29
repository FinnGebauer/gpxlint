package osm

import (
	"fmt"
	"math"
	"strings"

	"github.com/finngebauer/gpxlint/internal/gpx"
)

const (
	gridCellSizeM       = 100.0
	sampleStepM         = 25.0
	maxSnapDistanceM    = 25.0
	barrierSnapRadiusM  = 15.0
	headingPenaltyMaxM  = 18.0
	sameWayBonusM       = 4.0
	gapBridgeMeters     = 35.0
	minAccessLenM       = 25.0
	minStepsLenM        = 5.0
	minRoughLenM        = 40.0
	minOffNetworkLenM   = 150.0
	unknownSurfaceWarnP = 25.0 // % of matched distance with unknown surface to emit W011
)

// SurfaceSummary breaks down total route distance across surface categories.
type SurfaceSummary struct {
	TotalMeters      float64 `json:"total_meters"`
	PavedMeters      float64 `json:"paved_meters"`
	FirmGravelMeters float64 `json:"firm_gravel_meters"`
	RoughMeters      float64 `json:"rough_meters"`
	FerryMeters      float64 `json:"ferry_meters,omitempty"`
	UnknownMeters    float64 `json:"unknown_meters"`
	OffNetworkMeters float64 `json:"off_network_meters"`

	PavedPct      float64 `json:"paved_pct"`
	FirmGravelPct float64 `json:"firm_gravel_pct"`
	RoughPct      float64 `json:"rough_pct"`
	FerryPct      float64 `json:"ferry_pct,omitempty"`
	UnknownPct    float64 `json:"unknown_pct"`
	OffNetworkPct float64 `json:"off_network_pct"`
}

// Finding represents a single OSM-backed lint finding (W008–W011).
type Finding struct {
	Code         string
	Severity     string // "warning" or "info"
	Message      string
	DistanceKm   *float64
	Lat          *float64
	Lon          *float64
	LengthMeters float64
	TrackIndex   int
	SegIndex     int
	PointIndex   int
	EndIndex     int
}

// SurfaceSegment is a contiguous polyline run of a single SurfaceClass for map visualization.
type SurfaceSegment struct {
	Surface SurfaceClass `json:"surface"`
	Points  [][2]float64 `json:"points"`
}

// AuditResult holds the surface summary and findings from an OSM audit.
type AuditResult struct {
	Profile         Profile          `json:"profile"`
	FromCache       bool             `json:"from_cache"`
	WaysFetched     int              `json:"ways_fetched"`
	Surface         SurfaceSummary   `json:"surface"`
	Findings        []Finding        `json:"-"`
	SurfaceSegments []SurfaceSegment `json:"-"`
}

type gridKey struct {
	gx, gy int
}

type waySegment struct {
	wayIdx int
	a, b   gpx.XY
	ux, uy float64 // unit direction vector
	length float64
}

type spatialIndex struct {
	refLat, refLon float64
	ways           []Way
	segments       []waySegment
	cells          map[gridKey][]int
}

func buildSpatialIndex(ways []Way, refLat, refLon float64) *spatialIndex {
	idx := &spatialIndex{
		refLat: refLat,
		refLon: refLon,
		ways:   ways,
		cells:  make(map[gridKey][]int),
	}

	for wi, w := range ways {
		if len(w.Geometry) < 2 {
			continue
		}
		prev := gpx.Project(gpx.Point{Lat: w.Geometry[0].Lat, Lon: w.Geometry[0].Lon}, refLat, refLon)
		for gi := 1; gi < len(w.Geometry); gi++ {
			cur := gpx.Project(gpx.Point{Lat: w.Geometry[gi].Lat, Lon: w.Geometry[gi].Lon}, refLat, refLon)
			dx, dy := cur.X-prev.X, cur.Y-prev.Y
			segLen := math.Hypot(dx, dy)
			if segLen < 0.01 {
				prev = cur
				continue
			}
			segIdx := len(idx.segments)
			idx.segments = append(idx.segments, waySegment{
				wayIdx: wi,
				a:      prev,
				b:      cur,
				ux:     dx / segLen,
				uy:     dy / segLen,
				length: segLen,
			})

			minX := math.Min(prev.X, cur.X)
			maxX := math.Max(prev.X, cur.X)
			minY := math.Min(prev.Y, cur.Y)
			maxY := math.Max(prev.Y, cur.Y)
			gx0 := int(math.Floor(minX / gridCellSizeM))
			gx1 := int(math.Floor(maxX / gridCellSizeM))
			gy0 := int(math.Floor(minY / gridCellSizeM))
			gy1 := int(math.Floor(maxY / gridCellSizeM))
			for gx := gx0; gx <= gx1; gx++ {
				for gy := gy0; gy <= gy1; gy++ {
					k := gridKey{gx: gx, gy: gy}
					idx.cells[k] = append(idx.cells[k], segIdx)
				}
			}
			prev = cur
		}
	}
	return idx
}

func (idx *spatialIndex) match(mid gpx.XY, dirX, dirY float64, prevWayID int64) (wayIdx int, ok bool) {
	gx := int(math.Floor(mid.X / gridCellSizeM))
	gy := int(math.Floor(mid.Y / gridCellSizeM))

	bestCost := math.MaxFloat64
	bestWay := -1
	seenSeg := make(map[int]bool)

	for dx := -1; dx <= 1; dx++ {
		for dy := -1; dy <= 1; dy++ {
			candidates := idx.cells[gridKey{gx: gx + dx, gy: gy + dy}]
			for _, si := range candidates {
				if seenSeg[si] {
					continue
				}
				seenSeg[si] = true
				seg := idx.segments[si]
				dist := pointToSegDist(mid, seg.a, seg.b)
				if dist > maxSnapDistanceM {
					continue
				}
				// Alignment score: 1.0 = parallel, 0.0 = perpendicular
				align := math.Abs(dirX*seg.ux + dirY*seg.uy)
				cost := dist + (1.0-align)*headingPenaltyMaxM
				if prevWayID != 0 && idx.ways[seg.wayIdx].ID == prevWayID {
					cost -= sameWayBonusM
				}
				if cost < bestCost {
					bestCost = cost
					bestWay = seg.wayIdx
				}
			}
		}
	}

	if bestWay < 0 {
		return -1, false
	}
	return bestWay, true
}

func pointToSegDist(p, a, b gpx.XY) float64 {
	dx, dy := b.X-a.X, b.Y-a.Y
	lenSq := dx*dx + dy*dy
	if lenSq == 0 {
		return math.Hypot(p.X-a.X, p.Y-a.Y)
	}
	t := ((p.X-a.X)*dx + (p.Y-a.Y)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	return math.Hypot(p.X-(a.X+t*dx), p.Y-(a.Y+t*dy))
}

type sample struct {
	cumStartM float64
	lengthM   float64
	ptIndex   int
	startLat  float64
	startLon  float64
	endLat    float64
	endLon    float64
	matched   bool
	wayIdx    int
	surface   SurfaceClass

	accessBlocked bool
	accessReason  string
	isSteps       bool

	roughSurface bool
	roughReason  string
	wayName      string
}

// Audit matches a GPX document against fetched OSM NetworkData for the given activity profile.
func Audit(doc *gpx.Document, net *NetworkData, profile Profile) *AuditResult {
	res := &AuditResult{
		Profile:     profile,
		FromCache:   net != nil && net.FromCache,
		WaysFetched: 0,
	}
	if net == nil {
		return res
	}
	res.WaysFetched = len(net.Ways)

	// Find route bounding-box centroid to minimize tangent-plane distortion
	refLat, refLon, hasRef := routeCentroid(doc)
	if !hasRef {
		return res
	}

	idx := buildSpatialIndex(net.Ways, refLat, refLon)

	// Pre-project barriers for fast proximity matching
	type projBarrier struct {
		node   BarrierNode
		xy     gpx.XY
		reason string
	}
	var barriers []projBarrier
	for _, b := range net.Barriers {
		if reason, blocked := CheckBarrier(b.Tags, profile); blocked {
			barriers = append(barriers, projBarrier{
				node:   b,
				xy:     gpx.Project(gpx.Point{Lat: b.Lat, Lon: b.Lon}, refLat, refLon),
				reason: reason,
			})
		}
	}
	reportedBarriers := make(map[int64]bool)

	auditSeq := func(pts []gpx.Point, trackIdx, segIdx int, distOffsetM float64) float64 {
		n := len(pts)
		if n < 2 {
			return 0
		}
		cum := gpx.CumulativeDistances(pts)
		xy := make([]gpx.XY, n)
		for i, p := range pts {
			xy[i] = gpx.Project(p, refLat, refLon)
		}

		var samples []sample
		var prevWayID int64

		for i := 0; i < n-1; i++ {
			segLen := cum[i+1] - cum[i]
			if segLen < 0.1 {
				continue
			}

			// Check barriers that actually sit on the matched OSM way (not a side driveway beside the road)
			// Deferred to per-sample matching below once we know the matched way.

			dx, dy := xy[i+1].X-xy[i].X, xy[i+1].Y-xy[i].Y
			xyLen := math.Hypot(dx, dy)
			if xyLen < 0.01 {
				continue
			}
			dirX, dirY := dx/xyLen, dy/xyLen

			steps := int(math.Ceil(segLen / sampleStepM))
			if steps < 1 {
				steps = 1
			}
			subLen := segLen / float64(steps)
			for s := 0; s < steps; s++ {
				t0 := float64(s) / float64(steps)
				t1 := float64(s+1) / float64(steps)
				tMid := (t0 + t1) / 2.0
				mid := gpx.XY{
					X: xy[i].X + tMid*dx,
					Y: xy[i].Y + tMid*dy,
				}
				smp := sample{
					cumStartM: distOffsetM + cum[i] + float64(s)*subLen,
					lengthM:   subLen,
					ptIndex:   i,
					startLat:  pts[i].Lat + t0*(pts[i+1].Lat-pts[i].Lat),
					startLon:  pts[i].Lon + t0*(pts[i+1].Lon-pts[i].Lon),
					endLat:    pts[i].Lat + t1*(pts[i+1].Lat-pts[i].Lat),
					endLon:    pts[i].Lon + t1*(pts[i+1].Lon-pts[i].Lon),
					surface:   SurfaceOffNetwork,
				}
				if wi, ok := idx.match(mid, dirX, dirY, prevWayID); ok {
					w := net.Ways[wi]
					prevWayID = w.ID
					smp.matched = true
					smp.wayIdx = wi
					smp.surface = ClassifySurface(w.Tags)
					smp.wayName = strings.TrimSpace(w.Tags["name"])
					smp.isSteps = tagLower(w.Tags, "highway") == "steps"
					if reason, blocked := CheckAccess(w.Tags, profile); blocked {
						smp.accessBlocked = true
						smp.accessReason = reason
					}
					if reason, rough := CheckSurface(w.Tags, profile); rough {
						smp.roughSurface = true
						smp.roughReason = reason
					}
					// Report restricted barrier nodes that lie on this matched way AND near the track segment
					for _, b := range barriers {
						if reportedBarriers[b.node.ID] {
							continue
						}
						if pointToSegDist(b.xy, xy[i], xy[i+1]) <= barrierSnapRadiusM && barrierOnWay(b.node, w) {
							reportedBarriers[b.node.ID] = true
							km := roundKm(distOffsetM + cum[i])
							lat, lon := roundCoord(b.node.Lat), roundCoord(b.node.Lon)
							res.Findings = append(res.Findings, Finding{
								Code:       "W008",
								Severity:   "warning",
								Message:    fmt.Sprintf("Restricted barrier along route: %s", b.reason),
								DistanceKm: &km,
								Lat:        &lat,
								Lon:        &lon,
								TrackIndex: trackIdx,
								SegIndex:   segIdx,
								PointIndex: i,
							})
						}
					}
				} else {
					prevWayID = 0
				}
				samples = append(samples, smp)

				// Accumulate surface breakdown
				res.Surface.TotalMeters += subLen
				switch smp.surface {
				case SurfacePaved:
					res.Surface.PavedMeters += subLen
				case SurfaceFirmGravel:
					res.Surface.FirmGravelMeters += subLen
				case SurfaceRough:
					res.Surface.RoughMeters += subLen
				case SurfaceFerry:
					res.Surface.FerryMeters += subLen
				case SurfaceUnknown:
					res.Surface.UnknownMeters += subLen
				default:
					res.Surface.OffNetworkMeters += subLen
				}
			}
		}

		// Merge consecutive findings into clean spans & build surface polylines
		res.SurfaceSegments = append(res.SurfaceSegments, buildSurfaceSegments(samples)...)
		res.Findings = append(res.Findings, collectAccessFindings(samples, trackIdx, segIdx)...)
		res.Findings = append(res.Findings, collectSurfaceFindings(samples, profile, trackIdx, segIdx)...)
		res.Findings = append(res.Findings, collectOffNetworkFindings(samples, trackIdx, segIdx)...)
		return cum[n-1]
	}

	distOffsetM := 0.0
	for ti, trk := range doc.Tracks {
		for si, seg := range trk.Segments {
			distOffsetM += auditSeq(seg.Points, ti, si, distOffsetM)
		}
	}
	for ri, rte := range doc.Routes {
		distOffsetM += auditSeq(rte.Points, ri, -1, distOffsetM)
	}

	// Finalize surface percentages
	if res.Surface.TotalMeters > 0 {
		t := res.Surface.TotalMeters
		res.Surface.PavedPct = roundPct(100 * res.Surface.PavedMeters / t)
		res.Surface.FirmGravelPct = roundPct(100 * res.Surface.FirmGravelMeters / t)
		res.Surface.RoughPct = roundPct(100 * res.Surface.RoughMeters / t)
		res.Surface.FerryPct = roundPct(100 * res.Surface.FerryMeters / t)
		res.Surface.UnknownPct = roundPct(100 * res.Surface.UnknownMeters / t)
		res.Surface.OffNetworkPct = roundPct(100 * res.Surface.OffNetworkMeters / t)
	}

	// File-level W011: High share of unknown surface on matched land ways
	matchedM := res.Surface.TotalMeters - res.Surface.OffNetworkMeters - res.Surface.FerryMeters
	if matchedM >= 500 {
		unkPct := 100 * res.Surface.UnknownMeters / matchedM
		if unkPct >= unknownSurfaceWarnP {
			res.Findings = append(res.Findings, Finding{
				Code:       "W011",
				Severity:   "info",
				Message:    fmt.Sprintf("%.0f%% of matched route (%.1f km) lacks OSM surface/tracktype tags — verify before riding", unkPct, res.Surface.UnknownMeters/1000.0),
				PointIndex: -1,
			})
		}
	}

	return res
}

type runSpan struct {
	startM      float64
	startLat    float64
	startLon    float64
	lengthM     float64
	startPt     int
	endPt       int
	reason      string
	wayName     string
	hasSteps    bool
	reasonCount map[string]float64
}

func buildSurfaceSegments(samples []sample) []SurfaceSegment {
	if len(samples) == 0 {
		return nil
	}
	var out []SurfaceSegment
	cur := SurfaceSegment{
		Surface: samples[0].surface,
		Points: [][2]float64{
			{roundCoord(samples[0].startLat), roundCoord(samples[0].startLon)},
			{roundCoord(samples[0].endLat), roundCoord(samples[0].endLon)},
		},
	}
	for i := 1; i < len(samples); i++ {
		s := samples[i]
		pStart := [2]float64{roundCoord(s.startLat), roundCoord(s.startLon)}
		pEnd := [2]float64{roundCoord(s.endLat), roundCoord(s.endLon)}
		if s.surface == cur.Surface {
			last := cur.Points[len(cur.Points)-1]
			if last != pStart {
				cur.Points = append(cur.Points, pStart)
			}
			if pEnd != pStart {
				cur.Points = append(cur.Points, pEnd)
			}
		} else {
			out = append(out, cur)
			cur = SurfaceSegment{
				Surface: s.surface,
				Points:  [][2]float64{pStart, pEnd},
			}
		}
	}
	out = append(out, cur)
	return out
}

func collectAccessFindings(samples []sample, trackIdx, segIdx int) []Finding {
	spans := mergeRuns(samples,
		func(s sample) bool { return s.accessBlocked },
		func(s sample) string { return s.accessReason },
	)
	var out []Finding
	for _, sp := range spans {
		minLen := minAccessLenM
		if sp.hasSteps {
			minLen = minStepsLenM
		}
		if sp.lengthM < minLen {
			continue
		}
		km := roundKm(sp.startM)
		lat, lon := roundCoord(sp.startLat), roundCoord(sp.startLon)
		nameSuffix := ""
		if sp.wayName != "" {
			nameSuffix = fmt.Sprintf(" on %q", sp.wayName)
		}
		out = append(out, Finding{
			Code:         "W008",
			Severity:     "warning",
			Message:      fmt.Sprintf("Access restricted: %s%s (%s)", sp.reason, nameSuffix, formatLength(sp.lengthM)),
			DistanceKm:   &km,
			Lat:          &lat,
			Lon:          &lon,
			LengthMeters: sp.lengthM,
			TrackIndex:   trackIdx,
			SegIndex:     segIdx,
			PointIndex:   sp.startPt,
			EndIndex:     sp.endPt,
		})
	}
	return out
}

func collectSurfaceFindings(samples []sample, profile Profile, trackIdx, segIdx int) []Finding {
	spans := mergeRuns(samples,
		func(s sample) bool { return s.roughSurface },
		func(s sample) string { return s.roughReason },
	)
	var out []Finding
	for _, sp := range spans {
		if sp.lengthM < minRoughLenM {
			continue
		}
		km := roundKm(sp.startM)
		lat, lon := roundCoord(sp.startLat), roundCoord(sp.startLon)
		nameSuffix := ""
		if sp.wayName != "" {
			nameSuffix = fmt.Sprintf(" on %q", sp.wayName)
		}
		out = append(out, Finding{
			Code:         "W009",
			Severity:     "warning",
			Message:      fmt.Sprintf("Rough surface for %s: %s%s (%s)", profile, sp.reason, nameSuffix, formatLength(sp.lengthM)),
			DistanceKm:   &km,
			Lat:          &lat,
			Lon:          &lon,
			LengthMeters: sp.lengthM,
			TrackIndex:   trackIdx,
			SegIndex:     segIdx,
			PointIndex:   sp.startPt,
			EndIndex:     sp.endPt,
		})
	}
	return out
}

func collectOffNetworkFindings(samples []sample, trackIdx, segIdx int) []Finding {
	spans := mergeRuns(samples,
		func(s sample) bool { return !s.matched },
		func(s sample) string { return "off-network" },
	)
	var out []Finding
	for _, sp := range spans {
		if sp.lengthM < minOffNetworkLenM {
			continue
		}
		km := roundKm(sp.startM)
		lat, lon := roundCoord(sp.startLat), roundCoord(sp.startLon)
		out = append(out, Finding{
			Code:         "W010",
			Severity:     "info",
			Message:      fmt.Sprintf("Off OSM road/trail network for %s — unmapped path or GPS drift?", formatLength(sp.lengthM)),
			DistanceKm:   &km,
			Lat:          &lat,
			Lon:          &lon,
			LengthMeters: sp.lengthM,
			TrackIndex:   trackIdx,
			SegIndex:     segIdx,
			PointIndex:   sp.startPt,
			EndIndex:     sp.endPt,
		})
	}
	return out
}

// mergeRuns coalesces matching samples into spans, bridging tiny gaps <= gapBridgeMeters.
func mergeRuns(samples []sample, match func(sample) bool, reasonFn func(sample) string) []runSpan {
	var spans []runSpan
	var cur *runSpan
	gapM := 0.0

	flush := func() {
		if cur == nil {
			return
		}
		// Pick dominant reason by matched length
		bestReason := cur.reason
		bestLen := -1.0
		for r, l := range cur.reasonCount {
			if l > bestLen {
				bestLen = l
				bestReason = r
			}
		}
		cur.reason = bestReason
		spans = append(spans, *cur)
		cur = nil
		gapM = 0
	}

	for _, s := range samples {
		if match(s) {
			r := reasonFn(s)
			if cur == nil {
				cur = &runSpan{
					startM:      s.cumStartM,
					startLat:    s.startLat,
					startLon:    s.startLon,
					lengthM:     s.lengthM,
					startPt:     s.ptIndex,
					endPt:       s.ptIndex,
					reason:      r,
					wayName:     s.wayName,
					hasSteps:    s.isSteps,
					reasonCount: map[string]float64{r: s.lengthM},
				}
			} else {
				cur.lengthM += s.lengthM
				cur.endPt = s.ptIndex
				if cur.wayName == "" && s.wayName != "" {
					cur.wayName = s.wayName
				}
				if s.isSteps {
					cur.hasSteps = true
				}
				cur.reasonCount[r] += s.lengthM
			}
			gapM = 0
		} else if cur != nil {
			gapM += s.lengthM
			if gapM > gapBridgeMeters {
				flush()
			}
		}
	}
	flush()
	return spans
}

func routeCentroid(doc *gpx.Document) (lat, lon float64, ok bool) {
	minLat, maxLat := 90.0, -90.0
	minLon, maxLon := 180.0, -180.0
	found := false

	scan := func(pts []gpx.Point) {
		for _, p := range pts {
			if math.IsNaN(p.Lat) || math.IsNaN(p.Lon) || p.Lat < -90 || p.Lat > 90 || p.Lon < -180 || p.Lon > 180 || (p.Lat == 0 && p.Lon == 0) {
				continue
			}
			if !found {
				minLat, maxLat = p.Lat, p.Lat
				minLon, maxLon = p.Lon, p.Lon
				found = true
			} else {
				if p.Lat < minLat {
					minLat = p.Lat
				}
				if p.Lat > maxLat {
					maxLat = p.Lat
				}
				if p.Lon < minLon {
					minLon = p.Lon
				}
				if p.Lon > maxLon {
					maxLon = p.Lon
				}
			}
		}
	}
	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			scan(seg.Points)
		}
	}
	for _, rte := range doc.Routes {
		scan(rte.Points)
	}
	if !found {
		return 0, 0, false
	}
	return (minLat + maxLat) / 2, (minLon + maxLon) / 2, true
}

func roundKm(meters float64) float64 {
	return math.Round(meters/100.0) / 10.0
}

func roundPct(p float64) float64 {
	return math.Round(p*10.0) / 10.0
}

func roundCoord(c float64) float64 {
	return math.Round(c*1e5) / 1e5
}

// barrierOnWay returns true if the barrier node coincides with (within 2m of) a geometry
// vertex or segment of way w, filtering out private driveway gates beside a main road.
func barrierOnWay(b BarrierNode, w Way) bool {
	bp := gpx.Point{Lat: b.Lat, Lon: b.Lon}
	for _, c := range w.Geometry {
		if gpx.Haversine(b.Lat, b.Lon, c.Lat, c.Lon) <= 2.0 {
			return true
		}
	}
	for i := 0; i < len(w.Geometry)-1; i++ {
		a := gpx.Point{Lat: w.Geometry[i].Lat, Lon: w.Geometry[i].Lon}
		e := gpx.Point{Lat: w.Geometry[i+1].Lat, Lon: w.Geometry[i+1].Lon}
		if gpx.PointToSegmentDistMeters(bp, a, e) <= 2.0 {
			return true
		}
	}
	return false
}

func formatLength(m float64) string {
	if m >= 1000 {
		return fmt.Sprintf("%.1f km", m/1000.0)
	}
	return fmt.Sprintf("%.0fm", math.Round(m/5.0)*5.0)
}
