package fix

import (
	"math"
	"testing"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
)

func ele(v float64) *float64 { return &v }

func TestFixResolvesAllFixableIssues(t *testing.T) {
	// Build a 950-point route with: duplicates, teleport spike, 100m spur, elevation spike, missing ele, and HR metadata
	const stepM = 20.0
	degLat := stepM / 111195.0
	degLon := 1.0 / (111195.0 * math.Cos(55.70*math.Pi/180.0))

	pts := make([]gpx.Point, 0, 960)
	for i := 0; i < 950; i++ {
		pts = append(pts, gpx.Point{
			Lat:        55.70 + float64(i)*degLat,
			Lon:        12.40 + 0.002*math.Sin(float64(i)/40.0),
			Ele:        ele(25.0),
			Time:       "2026-12-27T10:00:00Z",
			Extensions: &gpx.RawBlock{InnerXML: "<gpxtpx:hr>148</gpxtpx:hr>"},
		})
	}
	// Duplicate at index 50
	pts[51] = pts[50].Clone()
	// Teleport spike at index 150
	pts[150].Lon += 0.01
	// Elevation spike at index 300
	pts[300].Ele = ele(120.0)
	// Missing elevation at index 350
	pts[350].Ele = nil

	// Insert a 100m spur after index 500
	a := pts[500]
	spur := []gpx.Point{
		{Lat: a.Lat, Lon: a.Lon + 50*degLon, Ele: ele(25)},
		{Lat: a.Lat, Lon: a.Lon + 100*degLon, Ele: ele(25)},
		{Lat: a.Lat + 0.00001, Lon: a.Lon + 50*degLon, Ele: ele(25)},
		{Lat: a.Lat + 0.00002, Lon: a.Lon, Ele: ele(25)},
	}
	withSpur := append([]gpx.Point{}, pts[:501]...)
	withSpur = append(withSpur, spur...)
	withSpur = append(withSpur, pts[501:]...)

	doc := &gpx.Document{
		Tracks: []gpx.Track{{Name: "Messy", Segments: []gpx.Segment{{Points: withSpur}}}},
	}

	// Verify dirty doc has multiple warnings before fix
	lintOpts := lint.DefaultOptions()
	lintOpts.Target = "komoot"
	before, err := lint.Check(doc, "messy.gpx", lintOpts)
	if err != nil {
		t.Fatalf("lint before failed: %v", err)
	}
	if before.WarningCount < 4 {
		t.Fatalf("expected >=4 warnings before fix, got %d (%+v)", before.WarningCount, before.Issues)
	}

	// Apply fix targeting Komoot + strip metadata
	fixOpts := Options{
		Target:          "komoot",
		StripExtensions: true,
		TrimPrivacyM:    200,
	}
	cleaned, sum, err := Apply(doc, fixOpts)
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}

	if sum.DuplicatesRemoved == 0 {
		t.Errorf("expected duplicates removed")
	}
	if sum.TeleportsRemoved == 0 {
		t.Errorf("expected teleport spike removed")
	}
	if sum.SpursRemoved == 0 {
		t.Errorf("expected spur removed")
	}
	if sum.EleSpikesFixed == 0 || sum.EleMissingFilled == 0 {
		t.Errorf("expected elevation spike fixed and missing ele filled, got %+v", sum)
	}
	if !sum.Simplified || cleaned.TotalPoints() > 800 {
		t.Errorf("expected Komoot simplification <= 800 pts, got %d", cleaned.TotalPoints())
	}

	// Re-lint cleaned doc — should have 0 issues!
	after, err := lint.Check(cleaned, "clean.gpx", lintOpts)
	if err != nil {
		t.Fatalf("lint after failed: %v", err)
	}
	if len(after.Issues) != 0 {
		t.Fatalf("expected 0 issues after fix, got %+v", after.Issues)
	}
}

func TestFixDoesNotNibbleLongOutAndBackOrWaypointDetour(t *testing.T) {
	const stepM = 50.0
	degLat := stepM / 111195.0
	degLon := 1.0 / (111195.0 * math.Cos(55.70*math.Pi/180.0))

	pts := make([]gpx.Point, 0, 120)
	for i := 0; i < 20; i++ {
		pts = append(pts, gpx.Point{Lat: 55.70 + float64(i)*degLat, Lon: 12.40, Ele: ele(20)})
	}
	// Intentional 1.2 km out-and-back east
	anchor := pts[len(pts)-1]
	for s := 1; s <= 24; s++ {
		pts = append(pts, gpx.Point{Lat: anchor.Lat, Lon: anchor.Lon + float64(s)*50*degLon, Ele: ele(20)})
	}
	for s := 23; s >= 0; s-- {
		pts = append(pts, gpx.Point{Lat: anchor.Lat + 0.00002, Lon: anchor.Lon + float64(s)*50*degLon, Ele: ele(20)})
	}
	for i := 20; i < 40; i++ {
		pts = append(pts, gpx.Point{Lat: 55.70 + float64(i)*degLat, Lon: 12.40, Ele: ele(20)})
	}

	doc := &gpx.Document{
		Tracks: []gpx.Track{{Name: "Out and back", Segments: []gpx.Segment{{Points: pts}}}},
	}
	cleaned, sum, err := Apply(doc, DefaultOptions())
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if sum.SpursRemoved != 0 {
		t.Fatalf("expected 0 spurs removed on intentional 1.2km out-and-back, got %d", sum.SpursRemoved)
	}
	if cleaned.TotalPoints() != doc.TotalPoints() {
		t.Fatalf("points changed unexpectedly: %d -> %d", doc.TotalPoints(), cleaned.TotalPoints())
	}
}

func TestFixRepairsSentinelAndMultiPointElevationCliff(t *testing.T) {
	degLat := 30.0 / 111195.0
	pts := make([]gpx.Point, 20)
	for i := range pts {
		pts[i] = gpx.Point{Lat: 48.0 + float64(i)*degLat, Lon: -4.0, Ele: ele(20.0)}
	}
	// 3-point NoData sentinel (9999m)
	pts[4].Ele = ele(9999)
	pts[5].Ele = ele(9999)
	pts[6].Ele = ele(9999)
	// 3-point vertical plateau cliff (+1500m)
	pts[12].Ele = ele(1520)
	pts[13].Ele = ele(1520)
	pts[14].Ele = ele(1520)

	doc := &gpx.Document{Tracks: []gpx.Track{{Segments: []gpx.Segment{{Points: pts}}}}}
	before, err := lint.Check(doc, "cliff.gpx", lint.DefaultOptions())
	if err != nil {
		t.Fatalf("lint before: %v", err)
	}
	w003 := 0
	for _, iss := range before.Issues {
		if iss.Code == "W003" {
			w003++
		}
	}
	if w003 < 2 {
		t.Fatalf("expected >= 2 W003 findings (sentinel + plateau), got %d: %+v", w003, before.Issues)
	}

	cleaned, sum, err := Apply(doc, DefaultOptions())
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if sum.EleSpikesFixed < 6 {
		t.Errorf("expected >= 6 elevation points fixed, got %d", sum.EleSpikesFixed)
	}
	after, err := lint.Check(cleaned, "clean.gpx", lint.DefaultOptions())
	if err != nil {
		t.Fatalf("lint after: %v", err)
	}
	if len(after.Issues) != 0 {
		t.Fatalf("expected 0 issues after cliff repair, got %+v", after.Issues)
	}
}
