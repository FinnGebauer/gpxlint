package lint

import (
	"math"
	"testing"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/osm"
)

func ele(v float64) *float64 { return &v }

// makeStraightTrack creates n points heading north from (55.70, 12.40) spaced by stepMeters.
func makeStraightTrack(n int, stepMeters float64) []gpx.Point {
	degLat := stepMeters / 111195.0
	pts := make([]gpx.Point, n)
	for i := 0; i < n; i++ {
		pts[i] = gpx.Point{
			Lat: 55.70 + float64(i)*degLat,
			Lon: 12.40,
			Ele: ele(20.0),
		}
	}
	return pts
}

func docFromPoints(pts []gpx.Point) *gpx.Document {
	return &gpx.Document{
		Tracks: []gpx.Track{
			{
				Name:     "Test Track",
				Segments: []gpx.Segment{{Points: pts}},
			},
		},
	}
}

func hasCode(r *Report, code string) bool {
	for _, iss := range r.Issues {
		if iss.Code == code {
			return true
		}
	}
	return false
}

func TestCleanTrackHasNoIssues(t *testing.T) {
	pts := makeStraightTrack(50, 50) // 2.5 km clean track
	rep, err := Check(docFromPoints(pts), "clean.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if len(rep.Issues) != 0 {
		t.Fatalf("expected 0 issues on clean track, got %+v", rep.Issues)
	}
}

func TestEmptyTrackTriggersE001(t *testing.T) {
	rep, err := Check(&gpx.Document{}, "empty.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !hasCode(rep, "E001") {
		t.Fatalf("expected E001 on empty doc, got %+v", rep.Issues)
	}
}

func TestSpurDetectionW001(t *testing.T) {
	pts := makeStraightTrack(40, 50) // 2 km track
	// Insert a 100m east-and-back spur right after index 20
	anchor := pts[20]
	degLon := 1.0 / (111195.0 * math.Cos(anchor.Lat*math.Pi/180.0))
	spur := []gpx.Point{
		{Lat: anchor.Lat, Lon: anchor.Lon + 50*degLon, Ele: ele(20)},
		{Lat: anchor.Lat, Lon: anchor.Lon + 100*degLon, Ele: ele(20)},
		{Lat: anchor.Lat + 0.00001, Lon: anchor.Lon + 50*degLon, Ele: ele(20)},
		{Lat: anchor.Lat + 0.00002, Lon: anchor.Lon, Ele: ele(20)},
	}
	combined := append([]gpx.Point{}, pts[:21]...)
	combined = append(combined, spur...)
	combined = append(combined, pts[21:]...)

	rep, err := Check(docFromPoints(combined), "spur.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !hasCode(rep, "W001") {
		t.Fatalf("expected W001 spur warning, got %+v", rep.Issues)
	}
}

func TestRealLoopDoesNotFalsePositiveW001(t *testing.T) {
	// A circular 600m-perimeter scenic loop (radius ~95m) should NOT be flagged as a slim spur!
	const n = 40
	const radiusM = 95.0
	centerLat, centerLon := 55.70, 12.40
	degLat := 1.0 / 111195.0
	degLon := 1.0 / (111195.0 * math.Cos(centerLat*math.Pi/180.0))

	pts := make([]gpx.Point, 0, n+20)
	// Approach
	for i := 0; i < 10; i++ {
		pts = append(pts, gpx.Point{Lat: centerLat - float64(10-i)*50*degLat, Lon: centerLon + radiusM*degLon, Ele: ele(20)})
	}
	// Circle
	for i := 0; i <= n; i++ {
		theta := 2 * math.Pi * float64(i) / float64(n)
		pts = append(pts, gpx.Point{
			Lat: centerLat + radiusM*math.Sin(theta)*degLat,
			Lon: centerLon + radiusM*math.Cos(theta)*degLon,
			Ele: ele(20),
		})
	}
	// Continue north
	for i := 1; i <= 10; i++ {
		pts = append(pts, gpx.Point{Lat: centerLat + float64(i)*50*degLat, Lon: centerLon + radiusM*degLon, Ele: ele(20)})
	}

	rep, err := Check(docFromPoints(pts), "circle.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if hasCode(rep, "W001") {
		t.Fatalf("false positive W001 on real circular loop: %+v", rep.Issues)
	}
}

func TestTeleportAndElevationSpikesW002W003(t *testing.T) {
	pts := makeStraightTrack(30, 50)
	// Teleport spike at index 10 (~500m east)
	pts[10].Lon += 0.008
	// Elevation spike at index 20 (+80m)
	pts[20].Ele = ele(100.0)

	rep, err := Check(docFromPoints(pts), "glitches.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !hasCode(rep, "W002") {
		t.Fatalf("expected W002 teleport warning, got %+v", rep.Issues)
	}
	if !hasCode(rep, "W003") {
		t.Fatalf("expected W003 elevation spike warning, got %+v", rep.Issues)
	}
}

func TestDuplicatesAndKomootDensityW004W005(t *testing.T) {
	pts := makeStraightTrack(900, 15)
	// Inject duplicate consecutive point
	pts[50] = pts[49].Clone()

	opts := DefaultOptions()
	opts.Target = "komoot"
	rep, err := Check(docFromPoints(pts), "dense.gpx", opts)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !hasCode(rep, "W004") {
		t.Fatalf("expected W004 duplicate warning")
	}
	if !hasCode(rep, "W005") {
		t.Fatalf("expected W005 komoot density warning")
	}
}

func TestPrivacyMetadataW007(t *testing.T) {
	pts := makeStraightTrack(10, 50)
	pts[0].Time = "2026-12-27T09:00:00Z"
	pts[0].Extensions = &gpx.RawBlock{InnerXML: "<gpxtpx:TrackPointExtension><gpxtpx:hr>152</gpxtpx:hr></gpxtpx:TrackPointExtension>"}

	rep, err := Check(docFromPoints(pts), "private.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if !hasCode(rep, "W007") {
		t.Fatalf("expected W007 privacy info finding, got %+v", rep.Issues)
	}
}

func TestOSMAuditMergesAndSortsByDistance(t *testing.T) {
	pts := makeStraightTrack(30, 50) // ~1.45 km
	pts[20].Ele = ele(100.0)         // W003 at km ~1.0

	kmEarly := 0.2
	opts := DefaultOptions()
	opts.OSMAudit = &osm.AuditResult{
		Profile: osm.ProfileGravel,
		Surface: osm.SurfaceSummary{
			TotalMeters: 1450,
			PavedMeters: 1000,
			RoughMeters: 450,
			PavedPct:    69.0,
			RoughPct:    31.0,
		},
		Findings: []osm.Finding{
			{
				Code:       "W009",
				Severity:   "warning",
				Message:    "Rough surface for gravel: tracktype=grade4 (450m)",
				DistanceKm: &kmEarly,
				PointIndex: 4,
			},
			{
				Code:       "W011",
				Severity:   "info",
				Message:    "30% of matched route lacks OSM surface tags",
				PointIndex: -1,
			},
		},
	}

	rep, err := Check(docFromPoints(pts), "osm.gpx", opts)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if rep.OSM == nil || rep.OSM.Profile != osm.ProfileGravel {
		t.Fatalf("expected report.OSM to be populated")
	}
	if len(rep.Issues) != 3 {
		t.Fatalf("expected 3 issues (W009 at 0.2km, W003 at 1.0km, W011 file-level), got %+v", rep.Issues)
	}
	if rep.Issues[0].Code != "W009" || rep.Issues[1].Code != "W003" || rep.Issues[2].Code != "W011" {
		t.Errorf("unexpected sort order: %s, %s, %s", rep.Issues[0].Code, rep.Issues[1].Code, rep.Issues[2].Code)
	}
	if rep.WarningCount != 2 || rep.InfoCount != 1 {
		t.Errorf("expected 2 warnings & 1 info, got %d / %d", rep.WarningCount, rep.InfoCount)
	}
}

func TestLongIntentionalOutAndBackNotFlaggedW001(t *testing.T) {
	// 2 km north, then a 1.2 km east-and-back (2.4 km round trip > MaxSpurPathM 1200m), then 2 km north.
	pts := makeStraightTrack(40, 50)
	anchor := pts[20]
	degLon := 1.0 / (111195.0 * math.Cos(anchor.Lat*math.Pi/180.0))

	var detour []gpx.Point
	for step := 1; step <= 24; step++ { // 1200m east
		detour = append(detour, gpx.Point{Lat: anchor.Lat, Lon: anchor.Lon + float64(step)*50*degLon, Ele: ele(20)})
	}
	for step := 23; step >= 0; step-- { // 1200m back west
		detour = append(detour, gpx.Point{Lat: anchor.Lat + 0.00002, Lon: anchor.Lon + float64(step)*50*degLon, Ele: ele(20)})
	}

	combined := append([]gpx.Point{}, pts[:21]...)
	combined = append(combined, detour...)
	combined = append(combined, pts[21:]...)

	rep, err := Check(docFromPoints(combined), "out-and-back.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if hasCode(rep, "W001") {
		t.Fatalf("false positive W001 on intentional 1.2km out-and-back: %+v", rep.Issues)
	}
}

func TestWaypointProtectedSpurNotFlaggedW001(t *testing.T) {
	pts := makeStraightTrack(40, 50)
	anchor := pts[20]
	degLon := 1.0 / (111195.0 * math.Cos(anchor.Lat*math.Pi/180.0))
	apex := gpx.Point{Lat: anchor.Lat, Lon: anchor.Lon + 120*degLon, Ele: ele(20)}
	spur := []gpx.Point{
		{Lat: anchor.Lat, Lon: anchor.Lon + 60*degLon, Ele: ele(20)},
		apex,
		{Lat: anchor.Lat + 0.00001, Lon: anchor.Lon + 60*degLon, Ele: ele(20)},
		{Lat: anchor.Lat + 0.00002, Lon: anchor.Lon, Ele: ele(20)},
	}
	combined := append([]gpx.Point{}, pts[:21]...)
	combined = append(combined, spur...)
	combined = append(combined, pts[21:]...)

	doc := docFromPoints(combined)
	doc.Waypoints = []gpx.Point{{Lat: apex.Lat, Lon: apex.Lon, Name: "Wind Shelter"}}

	rep, err := Check(doc, "shelter.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if hasCode(rep, "W001") {
		t.Fatalf("waypoint-protected spur should not trigger W001: %+v", rep.Issues)
	}
}

func TestMultiSegmentCumulativeDistanceKm(t *testing.T) {
	seg1 := makeStraightTrack(41, 50) // 2.0 km
	seg2 := makeStraightTrack(41, 50) // 2.0 km
	seg2[10].Ele = ele(120.0)         // elevation spike 0.5 km into seg2 -> cumulative 2.5 km

	doc := &gpx.Document{
		Tracks: []gpx.Track{{
			Name:     "Multi-seg",
			Segments: []gpx.Segment{{Points: seg1}, {Points: seg2}},
		}},
	}
	rep, err := Check(doc, "multi.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	found := false
	for _, iss := range rep.Issues {
		if iss.Code == "W003" && iss.DistanceKm != nil {
			found = true
			if math.Abs(*iss.DistanceKm-2.5) > 0.2 {
				t.Errorf("expected cumulative km ~2.5, got %.1f", *iss.DistanceKm)
			}
		}
	}
	if !found {
		t.Fatalf("expected W003 issue on seg2, got %+v", rep.Issues)
	}
}

func TestSparseOutAndBackTurnaroundNotTeleportW002(t *testing.T) {
	// Sparse planned Komoot-style out-and-back (250m steps at normal cycling speed)
	degLat := 250.0 / 111195.0
	pts := []gpx.Point{
		{Lat: 56.50, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:00:00Z"},
		{Lat: 56.50 + 1*degLat, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:00:45Z"},
		{Lat: 56.50 + 2*degLat, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:01:30Z"},
		{Lat: 56.50 + 3*degLat, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:02:15Z"}, // turnaround apex
		{Lat: 56.50 + 2*degLat, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:03:00Z"},
		{Lat: 56.50 + 1*degLat, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:03:45Z"},
		{Lat: 56.50, Lon: 12.95, Ele: ele(20), Time: "2026-10-17T10:04:30Z"},
	}
	rep, err := Check(docFromPoints(pts), "turnaround.gpx", DefaultOptions())
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if hasCode(rep, "W002") {
		t.Fatalf("sparse out-and-back turnaround should not trigger W002 teleport: %+v", rep.Issues)
	}
}
