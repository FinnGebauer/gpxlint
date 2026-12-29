package lint

import (
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/osm"
)

// Options configures a lint run.
type Options struct {
	Target          string
	MaxSpurPathM    float64         // Max total out-and-back path length considered a spur (default 1200m => 600m out)
	MinSpurApexM    float64         // Min apex distance from anchor to distinguish from GPS jitter (default 35m)
	SpurCloseRadius float64         // Max distance between entry and exit point of spur (default 25m)
	Waypoints       []gpx.Point     // Waypoints that protect intentional out-and-back detours from W001
	Ignore          map[string]bool // Rule codes to suppress (uppercase, e.g. "W007", "W010")
	OSMAudit        *osm.AuditResult
}

// ParseIgnoreList parses a comma-separated list of rule codes (e.g. "w007,W010") into a lookup map.
func ParseIgnoreList(csv string) map[string]bool {
	out := make(map[string]bool)
	for _, part := range strings.Split(csv, ",") {
		code := strings.ToUpper(strings.TrimSpace(part))
		if code != "" {
			out[code] = true
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// DefaultOptions returns sensible default lint options.
func DefaultOptions() Options {
	return Options{
		Target:          "generic",
		MaxSpurPathM:    1200.0,
		MinSpurApexM:    35.0,
		SpurCloseRadius: 25.0,
	}
}

// Issue represents a single lint diagnostic on a GPX document.
type Issue struct {
	Code       string   `json:"code"`
	Severity   Severity `json:"severity"`
	Message    string   `json:"message"`
	DistanceKm *float64 `json:"distance_km,omitempty"`
	Lat        *float64 `json:"lat,omitempty"`
	Lon        *float64 `json:"lon,omitempty"`
	Fixable    bool     `json:"fixable"`
	TrackIndex int      `json:"track_index,omitempty"`
	SegIndex   int      `json:"segment_index,omitempty"`
	PointIndex int      `json:"point_index"`
	EndIndex   int      `json:"end_index,omitempty"`
}

// Report is the complete output of linting a GPX document.
type Report struct {
	File         string           `json:"file"`
	Target       string           `json:"target"`
	Stats        gpx.RouteStats   `json:"stats"`
	OSM          *osm.AuditResult `json:"osm,omitempty"`
	Issues       []Issue          `json:"issues"`
	ErrorCount   int              `json:"error_count"`
	WarningCount int              `json:"warning_count"`
	InfoCount    int              `json:"info_count"`
	FixableCount int              `json:"fixable_count"`
}

// HasProblems returns true if the report contains any errors or warnings (or infos in strict mode).
func (r *Report) HasProblems(strict bool) bool {
	if r.ErrorCount > 0 || r.WarningCount > 0 {
		return true
	}
	return strict && r.InfoCount > 0
}

// Check runs all lint rules against a GPX document.
func Check(doc *gpx.Document, filename string, opts Options) (*Report, error) {
	if opts.MaxSpurPathM <= 0 {
		opts.MaxSpurPathM = 1200.0
	}
	if opts.MinSpurApexM <= 0 {
		opts.MinSpurApexM = 35.0
	}
	if opts.SpurCloseRadius <= 0 {
		opts.SpurCloseRadius = 25.0
	}
	preset, err := GetTargetPreset(opts.Target)
	if err != nil {
		return nil, err
	}

	report := &Report{
		File:   filename,
		Target: preset.Name,
		Stats:  gpx.ComputeStats(doc),
		Issues: []Issue{},
	}

	if doc.TotalPoints() == 0 {
		report.Issues = append(report.Issues, Issue{
			Code:       "E001",
			Severity:   SeverityError,
			Message:    "No trackpoints or routepoints found in GPX file",
			PointIndex: -1,
		})
		finalizeCounts(report)
		return report, nil
	}

	if opts.Waypoints == nil && len(doc.Waypoints) > 0 {
		opts.Waypoints = doc.Waypoints
	}

	// Lint every track segment with cumulative route distance offset
	distOffsetM := 0.0
	for ti, trk := range doc.Tracks {
		for si, seg := range trk.Segments {
			issues, segLen := checkPointSequence(seg.Points, ti, si, distOffsetM, opts)
			report.Issues = append(report.Issues, issues...)
			distOffsetM += segLen
		}
	}
	// Lint every route
	for ri, rte := range doc.Routes {
		issues, segLen := checkPointSequence(rte.Points, ri, -1, distOffsetM, opts)
		report.Issues = append(report.Issues, issues...)
		distOffsetM += segLen
	}

	// File-level W005: Point density bloat
	totalPts := doc.TotalPoints()
	if totalPts > preset.MaxPoints {
		report.Issues = append(report.Issues, Issue{
			Code:       "W005",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("%d pts — %s", totalPts, preset.Recommendation),
			Fixable:    true,
			PointIndex: -1,
		})
	}

	// File-level W007: Privacy / fitness metadata check
	if metaIssue := checkPrivacyMetadata(doc); metaIssue != nil {
		report.Issues = append(report.Issues, *metaIssue)
	}

	// Optional OSM audit findings (W008–W011)
	if opts.OSMAudit != nil {
		report.OSM = opts.OSMAudit
		for _, f := range opts.OSMAudit.Findings {
			sev := SeverityWarning
			if f.Severity == string(SeverityInfo) {
				sev = SeverityInfo
			} else if f.Severity == string(SeverityError) {
				sev = SeverityError
			}
			report.Issues = append(report.Issues, Issue{
				Code:       f.Code,
				Severity:   sev,
				Message:    f.Message,
				DistanceKm: f.DistanceKm,
				Lat:        f.Lat,
				Lon:        f.Lon,
				Fixable:    false,
				TrackIndex: f.TrackIndex,
				SegIndex:   f.SegIndex,
				PointIndex: f.PointIndex,
				EndIndex:   f.EndIndex,
			})
		}
	}

	// Filter ignored rules if requested
	if len(opts.Ignore) > 0 {
		filtered := make([]Issue, 0, len(report.Issues))
		for _, iss := range report.Issues {
			if !opts.Ignore[strings.ToUpper(iss.Code)] {
				filtered = append(filtered, iss)
			}
		}
		report.Issues = filtered
	}

	// Sort issues: spatial issues in order of distance_km, then file-level issues at the bottom
	sort.SliceStable(report.Issues, func(i, j int) bool {
		di, dj := report.Issues[i].DistanceKm, report.Issues[j].DistanceKm
		if di == nil && dj == nil {
			return report.Issues[i].Code < report.Issues[j].Code
		}
		if di == nil {
			return false
		}
		if dj == nil {
			return true
		}
		return *di < *dj
	})

	finalizeCounts(report)
	return report, nil
}

func finalizeCounts(r *Report) {
	for _, iss := range r.Issues {
		switch iss.Severity {
		case SeverityError:
			r.ErrorCount++
		case SeverityWarning:
			r.WarningCount++
		case SeverityInfo:
			r.InfoCount++
		}
		if iss.Fixable {
			r.FixableCount++
		}
	}
}

func kmPtr(meters float64) *float64 {
	v := math.Round(meters/100.0) / 10.0 // 1 decimal place
	return &v
}

func coordPtr(p gpx.Point) (*float64, *float64) {
	if math.IsNaN(p.Lat) || math.IsNaN(p.Lon) || p.Lat < -90 || p.Lat > 90 || p.Lon < -180 || p.Lon > 180 {
		return nil, nil
	}
	lat := math.Round(p.Lat*1e5) / 1e5
	lon := math.Round(p.Lon*1e5) / 1e5
	return &lat, &lon
}

func checkPointSequence(pts []gpx.Point, trackIdx, segIdx int, distOffsetM float64, opts Options) ([]Issue, float64) {
	var issues []Issue
	n := len(pts)
	if n == 0 {
		return issues, 0
	}

	cum := gpx.CumulativeDistances(pts)
	totalDist := cum[n-1]
	absKm := func(localM float64) *float64 {
		return kmPtr(distOffsetM + localM)
	}

	// E001: Coordinate validity
	for i, p := range pts {
		if math.IsNaN(p.Lat) || math.IsNaN(p.Lon) || p.Lat < -90 || p.Lat > 90 || p.Lon < -180 || p.Lon > 180 {
			issues = append(issues, Issue{
				Code:       "E001",
				Severity:   SeverityError,
				Message:    fmt.Sprintf("Invalid coordinates (lat=%.6f, lon=%.6f)", p.Lat, p.Lon),
				DistanceKm: absKm(cum[i]),
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i,
			})
		} else if p.Lat == 0 && p.Lon == 0 {
			issues = append(issues, Issue{
				Code:       "E001",
				Severity:   SeverityError,
				Message:    "Point located at Null Island (0, 0) — likely corrupt GPS record",
				DistanceKm: absKm(cum[i]),
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i,
			})
		}
	}

	// W004: Duplicates and non-monotonic timestamps
	dupCount := 0
	var firstDupKm *float64
	var firstDupLat, firstDupLon *float64
	nonMonoCount := 0
	var firstNonMonoKm *float64
	var firstNonMonoLat, firstNonMonoLon *float64
	var lastTimeOK bool
	var lastTimeVal int64

	for i := 0; i < n; i++ {
		if i > 0 && gpx.Dist(pts[i-1], pts[i]) < 0.1 {
			if dupCount == 0 {
				firstDupKm = absKm(cum[i])
				firstDupLat, firstDupLon = coordPtr(pts[i])
			}
			dupCount++
		}
		if t, ok := pts[i].ParsedTime(); ok {
			ns := t.UnixNano()
			if lastTimeOK && ns < lastTimeVal {
				if nonMonoCount == 0 {
					firstNonMonoKm = absKm(cum[i])
					firstNonMonoLat, firstNonMonoLon = coordPtr(pts[i])
				}
				nonMonoCount++
			}
			lastTimeVal = ns
			lastTimeOK = true
		}
	}
	if dupCount > 0 {
		issues = append(issues, Issue{
			Code:       "W004",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("%d duplicate consecutive point(s) (< 0.1m apart)", dupCount),
			DistanceKm: firstDupKm,
			Lat:        firstDupLat,
			Lon:        firstDupLon,
			Fixable:    true,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: -1,
		})
	}
	if nonMonoCount > 0 {
		issues = append(issues, Issue{
			Code:       "W004",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("%d non-monotonic timestamp(s) going backwards in time", nonMonoCount),
			DistanceKm: firstNonMonoKm,
			Lat:        firstNonMonoLat,
			Lon:        firstNonMonoLon,
			Fixable:    false,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: -1,
		})
	}

	// W002: GPS teleport spikes & large gaps
	spikeSet := make(map[int]bool)
	for i := 1; i < n-1; i++ {
		if jumpM, ok := IsTeleportSpike(pts, i); ok {
			spikeSet[i] = true
			lat, lon := coordPtr(pts[i])
			issues = append(issues, Issue{
				Code:       "W002",
				Severity:   SeverityWarning,
				Message:    fmt.Sprintf("GPS teleport spike (%.0fm jump and immediate return)", jumpM),
				DistanceKm: absKm(cum[i]),
				Lat:        lat,
				Lon:        lon,
				Fixable:    true,
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i,
			})
		}
	}
	for i := 1; i < n; i++ {
		if spikeSet[i] || spikeSet[i-1] {
			continue
		}
		d := gpx.Dist(pts[i-1], pts[i])
		if d > 2500 {
			lat, lon := coordPtr(pts[i-1])
			issues = append(issues, Issue{
				Code:       "W002",
				Severity:   SeverityWarning,
				Message:    fmt.Sprintf("Large gap (%.2f km) between consecutive points — disconnected segment?", d/1000.0),
				DistanceKm: absKm(cum[i-1]),
				Lat:        lat,
				Lon:        lon,
				Fixable:    false,
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i,
			})
		}
	}

	// W003: Elevation anomalies, impossible sentinels (< -500m or > 9000m), multi-point cliffs & missing <ele>
	missingEle := 0
	badEle := make([]bool, n)
	for i, p := range pts {
		if p.Ele == nil {
			missingEle++
			badEle[i] = true
		} else if math.IsNaN(*p.Ele) || *p.Ele < -500.0 || *p.Ele > 9000.0 {
			badEle[i] = true
		}
	}
	if missingEle == n {
		issues = append(issues, Issue{
			Code:       "W003",
			Severity:   SeverityInfo,
			Message:    "No elevation data (<ele>) present in track",
			Fixable:    false,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: -1,
		})
	} else if missingEle > 0 {
		issues = append(issues, Issue{
			Code:       "W003",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("%d of %d points missing <ele> tags", missingEle, n),
			Fixable:    true,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: -1,
		})
	}
	// Report consecutive runs of impossible/sentinel elevations (e.g. 9999m, -9999m)
	for i := 0; i < n; i++ {
		if pts[i].Ele == nil || (!math.IsNaN(*pts[i].Ele) && *pts[i].Ele >= -500.0 && *pts[i].Ele <= 9000.0) {
			continue
		}
		j := i
		worst := *pts[i].Ele
		for j+1 < n && pts[j+1].Ele != nil && (math.IsNaN(*pts[j+1].Ele) || *pts[j+1].Ele < -500.0 || *pts[j+1].Ele > 9000.0) {
			j++
			if math.Abs(*pts[j].Ele) > math.Abs(worst) {
				worst = *pts[j].Ele
			}
		}
		lat, lon := coordPtr(pts[i])
		issues = append(issues, Issue{
			Code:       "W003",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("Corrupt elevation (%.0fm on %d point(s)) — DEM/GPS NoData glitch", worst, j-i+1),
			DistanceKm: absKm(cum[i]),
			Lat:        lat,
			Lon:        lon,
			Fixable:    true,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: i,
			EndIndex:   j,
		})
		i = j
	}
	// Detect multi-point vertical elevation cliff plateaus (2..25 pts jumping >40m at >120% grade and returning)
	for i := 0; i < n-2; i++ {
		if badEle[i] || badEle[i+1] {
			continue
		}
		eBase := *pts[i].Ele
		eNext := *pts[i+1].Ele
		dStep := math.Max(gpx.Dist(pts[i], pts[i+1]), 1.0)
		jump := eNext - eBase
		if math.Abs(jump) < 40.0 || math.Abs(jump)/dStep < 1.2 {
			continue
		}
		// Look ahead up to 25 points for return to baseline
		returnIdx := -1
		peakDelta := jump
		maxLook := i + 26
		if maxLook >= n {
			maxLook = n - 1
		}
		for k := i + 2; k <= maxLook; k++ {
			if badEle[k] {
				continue
			}
			ek := *pts[k].Ele
			if math.Abs(ek-eBase) < 0.35*math.Abs(peakDelta) && math.Abs(ek-eBase) < 40.0 {
				returnIdx = k
				break
			}
			if math.Abs(ek-eBase) > math.Abs(peakDelta) {
				peakDelta = ek - eBase
			}
		}
		if returnIdx > i+2 { // multi-point plateau (single-point handled below)
			for m := i + 1; m < returnIdx; m++ {
				badEle[m] = true
			}
			lat, lon := coordPtr(pts[i+1])
			issues = append(issues, Issue{
				Code:       "W003",
				Severity:   SeverityWarning,
				Message:    fmt.Sprintf("Elevation cliff glitch (%+.0fm plateau over %d pts) — GPS/DEM glitch", peakDelta, returnIdx-i-1),
				DistanceKm: absKm(cum[i+1]),
				Lat:        lat,
				Lon:        lon,
				Fixable:    true,
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i + 1,
				EndIndex:   returnIdx - 1,
			})
			i = returnIdx - 1
		}
	}
	for i := 1; i < n-1; i++ {
		if badEle[i] || badEle[i-1] || badEle[i+1] {
			continue
		}
		ePrev, eCur, eNext := *pts[i-1].Ele, *pts[i].Ele, *pts[i+1].Ele
		dPrev := gpx.Dist(pts[i-1], pts[i])
		dNext := gpx.Dist(pts[i], pts[i+1])
		ratio := 0.5
		if dPrev+dNext > 0 {
			ratio = dPrev / (dPrev + dNext)
		}
		interp := ePrev + ratio*(eNext-ePrev)
		delta := eCur - interp
		jumpPrev := eCur - ePrev
		jumpNext := eCur - eNext

		// Single-point spike (shoots up or down and immediately returns)
		isSpike := math.Abs(delta) >= 15.0 && ((jumpPrev >= 15.0 && jumpNext >= 15.0) || (jumpPrev <= -15.0 && jumpNext <= -15.0))
		if isSpike {
			lat, lon := coordPtr(pts[i])
			issues = append(issues, Issue{
				Code:       "W003",
				Severity:   SeverityWarning,
				Message:    fmt.Sprintf("Elevation spike (%+.0fm over %.0fm) — GPS/DEM glitch", delta, math.Max(dPrev, 1)),
				DistanceKm: absKm(cum[i]),
				Lat:        lat,
				Lon:        lon,
				Fixable:    true,
				TrackIndex: trackIdx,
				SegIndex:   segIdx,
				PointIndex: i,
			})
		}
	}

	// W001: Out-and-back spurs
	spurs := DetectSpurs(pts, cum, totalDist, opts)
	inSpur := make([]bool, n)
	for _, sp := range spurs {
		for idx := sp.Start; idx <= sp.End; idx++ {
			inSpur[idx] = true
		}
		lat, lon := coordPtr(pts[sp.Start])
		issues = append(issues, Issue{
			Code:       "W001",
			Severity:   SeverityWarning,
			Message:    fmt.Sprintf("Out-and-back spur (%.0fm detour) — likely routing artifact", sp.ApexMeters),
			DistanceKm: absKm(cum[sp.Start]),
			Lat:        lat,
			Lon:        lon,
			Fixable:    true,
			TrackIndex: trackIdx,
			SegIndex:   segIdx,
			PointIndex: sp.Start,
			EndIndex:   sp.End,
		})
	}

	// W006: Track self-intersections (figure-8 crossings) via spatial grid
	if n >= 8 && totalDist > 200 {
		issues = append(issues, detectSelfIntersections(pts, cum, totalDist, distOffsetM, inSpur, spikeSet, trackIdx, segIdx)...)
	}

	return issues, totalDist
}

// IsTeleportSpike reports whether pts[i] is a single-point GPS teleport glitch,
// filtering out legitimate normal-speed out-and-back turnarounds on sparse tracks.
func IsTeleportSpike(pts []gpx.Point, i int) (float64, bool) {
	n := len(pts)
	if i <= 0 || i >= n-1 {
		return 0, false
	}
	dPrev := gpx.Dist(pts[i-1], pts[i])
	dNext := gpx.Dist(pts[i], pts[i+1])
	dBridge := gpx.Dist(pts[i-1], pts[i+1])
	if !(dPrev > 150 && dNext > 150 && dBridge < 0.25*(dPrev+dNext)) {
		return 0, false
	}

	// Symmetric turnaround check: if pts[i-2] and pts[i+2] also retrace each other,
	// pts[i] is the turnaround apex of an intentional out-and-back, not a GPS glitch.
	if i >= 2 && i+2 < n && gpx.Dist(pts[i-2], pts[i+2]) <= 45.0 {
		return 0, false
	}

	// Timestamp speed check: real GPS teleports imply impossible speed (> 40 m/s = 144 km/h).
	// Normal cycling/running speed on both legs means it's a real route turnaround or spur.
	tPrev, ok1 := pts[i-1].ParsedTime()
	tCur, ok2 := pts[i].ParsedTime()
	tNext, ok3 := pts[i+1].ParsedTime()
	if ok1 && ok2 && ok3 {
		dt1 := tCur.Sub(tPrev).Seconds()
		dt2 := tNext.Sub(tCur).Seconds()
		if dt1 > 0 && dt2 > 0 && dPrev/dt1 < 40.0 && dNext/dt2 < 40.0 {
			return 0, false
		}
	}

	return (dPrev + dNext) / 2, true
}

func detectSelfIntersections(pts []gpx.Point, cum []float64, totalDist, distOffsetM float64, inSpur []bool, spikeSet map[int]bool, trackIdx, segIdx int) []Issue {
	const cellSizeM = 200.0
	const minSinAngle = 0.25 // ~14.5 deg; ignores parallel/anti-parallel weaving along out-and-backs

	n := len(pts)
	refLat, refLon := pts[n/2].Lat, pts[n/2].Lon
	xy := make([]gpx.XY, n)
	for i, p := range pts {
		xy[i] = gpx.Project(p, refLat, refLon)
	}

	type cellKey struct{ gx, gy int }
	grid := make(map[cellKey][]int, n)
	validSeg := make([]bool, n-1)
	segUX := make([]float64, n-1)
	segUY := make([]float64, n-1)

	for a := 0; a < n-1; a++ {
		if inSpur[a] || inSpur[a+1] || spikeSet[a] || spikeSet[a+1] {
			continue
		}
		dx, dy := xy[a+1].X-xy[a].X, xy[a+1].Y-xy[a].Y
		l := math.Hypot(dx, dy)
		if l < 0.01 {
			continue
		}
		validSeg[a] = true
		segUX[a] = dx / l
		segUY[a] = dy / l

		gx0 := int(math.Floor(math.Min(xy[a].X, xy[a+1].X) / cellSizeM))
		gx1 := int(math.Floor(math.Max(xy[a].X, xy[a+1].X) / cellSizeM))
		gy0 := int(math.Floor(math.Min(xy[a].Y, xy[a+1].Y) / cellSizeM))
		gy1 := int(math.Floor(math.Max(xy[a].Y, xy[a+1].Y) / cellSizeM))
		// Cap span for ultra-long gap segments so we never flood the grid
		if (gx1-gx0+1)*(gy1-gy0+1) > 400 {
			continue
		}
		for gx := gx0; gx <= gx1; gx++ {
			for gy := gy0; gy <= gy1; gy++ {
				k := cellKey{gx: gx, gy: gy}
				grid[k] = append(grid[k], a)
			}
		}
	}

	var issues []Issue
	lastReportedKm := -1.0
	checked := make(map[int]int) // b -> last 'a' checked, avoids per-a map allocations

	for a := 0; a < n-4; a++ {
		if !validSeg[a] {
			continue
		}
		gx0 := int(math.Floor(math.Min(xy[a].X, xy[a+1].X) / cellSizeM))
		gx1 := int(math.Floor(math.Max(xy[a].X, xy[a+1].X) / cellSizeM))
		gy0 := int(math.Floor(math.Min(xy[a].Y, xy[a+1].Y) / cellSizeM))
		gy1 := int(math.Floor(math.Max(xy[a].Y, xy[a+1].Y) / cellSizeM))
		if (gx1-gx0+1)*(gy1-gy0+1) > 400 {
			continue
		}

		bestB := -1
		for gx := gx0; gx <= gx1; gx++ {
			for gy := gy0; gy <= gy1; gy++ {
				for _, b := range grid[cellKey{gx: gx, gy: gy}] {
					if b < a+4 || (bestB >= 0 && b >= bestB) {
						continue
					}
					if checked[b] == a+1 {
						continue
					}
					checked[b] = a + 1
					if cum[b]-cum[a] < 150 {
						continue
					}
					if cum[a] < 60 && totalDist-cum[b+1] < 60 {
						continue
					}
					// Reject nearly parallel/anti-parallel crossings (weaving along out-and-backs)
					sinTheta := math.Abs(segUX[a]*segUY[b] - segUY[a]*segUX[b])
					if sinTheta < minSinAngle {
						continue
					}
					if gpx.SegmentsIntersect(pts[a], pts[a+1], pts[b], pts[b+1]) {
						bestB = b
					}
				}
			}
		}

		if bestB >= 0 {
			curKm := (distOffsetM + cum[a]) / 1000.0
			if lastReportedKm < 0 || curKm-lastReportedKm > 0.3 {
				lat, lon := coordPtr(pts[a])
				issues = append(issues, Issue{
					Code:       "W006",
					Severity:   SeverityInfo,
					Message:    fmt.Sprintf("Track self-intersection (crosses km %.1f)", (distOffsetM+cum[bestB])/1000.0),
					DistanceKm: kmPtr(distOffsetM + cum[a]),
					Lat:        lat,
					Lon:        lon,
					Fixable:    false,
					TrackIndex: trackIdx,
					SegIndex:   segIdx,
					PointIndex: a,
					EndIndex:   bestB,
				})
				lastReportedKm = curKm
			}
		}
	}
	return issues
}

// Spur represents a detected out-and-back detour from Start to End.
type Spur struct {
	Start      int
	End        int
	ApexIndex  int
	ApexMeters float64
	PathMeters float64
}

// DetectSpurs finds short out-and-back spur artifacts along a point sequence.
func DetectSpurs(pts []gpx.Point, cum []float64, totalDist float64, opts Options) []Spur {
	n := len(pts)
	if n < 4 || totalDist < 100 {
		return nil
	}

	var spurs []Spur
	for i := 0; i < n-2; i++ {
		bestJ := -1
		for j := i + 2; j < n; j++ {
			pathLen := cum[j] - cum[i]
			if pathLen > opts.MaxSpurPathM {
				break
			}
			// Never treat more than half the whole track as an accidental spur
			if pathLen > 0.5*totalDist {
				break
			}
			if gpx.Dist(pts[i], pts[j]) <= opts.SpurCloseRadius {
				bestJ = j
			}
		}
		if bestJ == -1 {
			continue
		}

		// Find apex (furthest point from anchor pts[i])
		apexIdx := i
		apexDist := 0.0
		for k := i + 1; k < bestJ; k++ {
			d := gpx.Dist(pts[i], pts[k])
			if d > apexDist {
				apexDist = d
				apexIdx = k
			}
		}
		if apexDist < opts.MinSpurApexM {
			continue
		}

		pathLen := cum[bestJ] - cum[i]
		// An out-and-back spur has path length close to 2 * apexDist
		if pathLen < 1.75*apexDist || pathLen > 3.2*apexDist {
			continue
		}

		// Slimness check: every point on the return leg (apex..bestJ) must stay close to the outbound leg (i..apex)
		maxAllowedWidth := math.Max(22.0, 0.22*apexDist)
		isSlim := true
		for m := apexIdx + 1; m < bestJ; m++ {
			minToOutbound := math.MaxFloat64
			for o := i; o < apexIdx; o++ {
				d := gpx.PointToSegmentDistMeters(pts[m], pts[o], pts[o+1])
				if d < minToOutbound {
					minToOutbound = d
				}
			}
			if minToOutbound > maxAllowedWidth {
				isSlim = false
				break
			}
		}
		if !isSlim {
			continue
		}

		// Outward stem check: if the track just before i and just after bestJ ALSO retrace
		// the same path for longer than MaxSpurPathM, this is just the tip of an intentional
		// long out-and-back (e.g. to a summit/camp), NOT an accidental routing spur!
		if isTipOfLongOutAndBack(pts, cum, i, bestJ, opts.MaxSpurPathM) {
			i = bestJ // skip past the turnaround tip without skipping later legs
			continue
		}

		// Waypoint protection: if a GPX <wpt> sits near the outer half of this detour,
		// treat it as an intentional POI/camp/shelter detour rather than an artifact.
		if isProtectedByWaypoint(pts, i, bestJ, apexIdx, apexDist, opts.Waypoints) {
			i = bestJ
			continue
		}

		spurs = append(spurs, Spur{
			Start:      i,
			End:        bestJ,
			ApexIndex:  apexIdx,
			ApexMeters: apexDist,
			PathMeters: pathLen,
		})
		i = bestJ // skip past this spur
	}
	return spurs
}

// isTipOfLongOutAndBack expands outward from a candidate turnaround (start..end)
// to test whether the route retraces the same path beyond maxSpurPathM.
func isTipOfLongOutAndBack(pts []gpx.Point, cum []float64, start, end int, maxSpurPathM float64) bool {
	const stemToleranceM = 45.0
	const lookaheadM = 250.0

	n := len(pts)
	a, b := start, end

	for {
		advanced := false

		// Try stepping a backward if pts[a-1] stays close to the forward leg near b
		if a > 0 {
			minD := math.MaxFloat64
			matchB := b
			for k := b; k < n-1; k++ {
				if cum[k]-cum[b] > lookaheadM {
					break
				}
				d := gpx.PointToSegmentDistMeters(pts[a-1], pts[k], pts[k+1])
				if d < minD {
					minD = d
					matchB = k + 1
				}
			}
			if minD <= stemToleranceM {
				a--
				if matchB > b {
					b = matchB
				}
				advanced = true
			}
		}

		// Try stepping b forward if pts[b+1] stays close to the backward leg near a
		if !advanced && b < n-1 {
			minD := math.MaxFloat64
			matchA := a
			for k := a; k > 0; k-- {
				if cum[a]-cum[k] > lookaheadM {
					break
				}
				d := gpx.PointToSegmentDistMeters(pts[b+1], pts[k-1], pts[k])
				if d < minD {
					minD = d
					matchA = k - 1
				}
			}
			if minD <= stemToleranceM {
				b++
				if matchA < a {
					a = matchA
				}
				advanced = true
			}
		}

		if cum[b]-cum[a] > maxSpurPathM {
			return true
		}
		if !advanced {
			return false
		}
	}
}

// isProtectedByWaypoint returns true if any waypoint lies within 100m of the spur's
// apex or outer half, indicating an intentional out-and-back POI detour.
func isProtectedByWaypoint(pts []gpx.Point, start, end, apexIdx int, apexDist float64, wpts []gpx.Point) bool {
	if len(wpts) == 0 {
		return false
	}
	const protectRadiusM = 100.0
	for _, w := range wpts {
		if gpx.Dist(pts[apexIdx], w) <= protectRadiusM {
			return true
		}
		for k := start + 1; k < end; k++ {
			if gpx.Dist(pts[start], pts[k]) >= 0.5*apexDist && gpx.Dist(pts[k], w) <= protectRadiusM {
				return true
			}
		}
	}
	return false
}

func checkPrivacyMetadata(doc *gpx.Document) *Issue {
	hasFitnessExt := false
	hasTimestamps := false

	inspect := func(pts []gpx.Point) {
		for _, p := range pts {
			if strings.TrimSpace(p.Time) != "" {
				hasTimestamps = true
			}
			if p.Extensions != nil {
				lower := strings.ToLower(p.Extensions.InnerXML)
				if strings.Contains(lower, "hr") ||
					strings.Contains(lower, "cad") ||
					strings.Contains(lower, "power") ||
					strings.Contains(lower, "atemp") ||
					strings.Contains(lower, "trackpointextension") {
					hasFitnessExt = true
				}
			}
		}
	}

	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			inspect(seg.Points)
		}
	}
	for _, rte := range doc.Routes {
		inspect(rte.Points)
	}

	if !hasFitnessExt && !hasTimestamps {
		return nil
	}
	var parts []string
	if hasFitnessExt {
		parts = append(parts, "fitness extensions (HR/cadence/power)")
	}
	if hasTimestamps {
		parts = append(parts, "per-point timestamps")
	}
	return &Issue{
		Code:       "W007",
		Severity:   SeverityInfo,
		Message:    fmt.Sprintf("Contains %s — strip with --strip-extensions before sharing", strings.Join(parts, " & ")),
		Fixable:    true,
		PointIndex: -1,
	}
}
