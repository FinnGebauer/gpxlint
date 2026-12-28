package ops

import (
	"math"
	"testing"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
)

func ele(v float64) *float64 { return &v }

func makeLineDoc(name string, latStart float64, n int, stepMeters float64) *gpx.Document {
	degLat := stepMeters / 111195.0
	pts := make([]gpx.Point, n)
	for i := 0; i < n; i++ {
		pts[i] = gpx.Point{
			Lat:  latStart + float64(i)*degLat,
			Lon:  12.40,
			Ele:  ele(20.0 + float64(i)*0.5),
			Time: "2026-12-28T09:00:00Z",
		}
	}
	return &gpx.Document{
		Metadata: &gpx.Metadata{Name: name},
		Tracks: []gpx.Track{
			{Name: name, Segments: []gpx.Segment{{Points: pts}}},
		},
	}
}

func TestMergeMultiAndSingleSegment(t *testing.T) {
	d1 := makeLineDoc("Day 1", 55.70, 21, 50) // 1.0 km
	d2 := makeLineDoc("Day 2", 55.70+20*(50.0/111195.0), 21, 50)
	d1.Waypoints = []gpx.Point{{Lat: 55.705, Lon: 12.40, Name: "Water"}}
	d2.Waypoints = []gpx.Point{
		{Lat: 55.705, Lon: 12.40, Name: "Water"}, // duplicate should be deduped
		{Lat: 55.715, Lon: 12.40, Name: "Camp"},
	}

	merged, err := Merge([]*gpx.Document{d1, d2}, MergeOptions{Name: "Full Trip"})
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if len(merged.Tracks) != 1 || len(merged.Tracks[0].Segments) != 2 {
		t.Fatalf("expected 1 track with 2 segments, got %d tracks / %d segs", len(merged.Tracks), len(merged.Tracks[0].Segments))
	}
	if len(merged.Waypoints) != 2 {
		t.Errorf("expected 2 deduplicated waypoints, got %d", len(merged.Waypoints))
	}

	single, err := Merge([]*gpx.Document{d1, d2}, MergeOptions{Name: "Full Trip", SingleSegment: true})
	if err != nil {
		t.Fatalf("Merge SingleSegment failed: %v", err)
	}
	if len(single.Tracks[0].Segments) != 1 {
		t.Fatalf("expected 1 welded segment, got %d", len(single.Tracks[0].Segments))
	}
	// 21 + 21 - 1 seam duplicate = 41 pts
	if single.TotalPoints() != 41 {
		t.Errorf("expected 41 welded points (seam duplicate dropped), got %d", single.TotalPoints())
	}
}

func TestSplitEveryKmAndParts(t *testing.T) {
	doc := makeLineDoc("Overnighter", 55.70, 51, 100) // 5.0 km
	doc.Waypoints = []gpx.Point{
		{Lat: 55.705, Lon: 12.40, Name: "Start Cafe"},
		{Lat: 55.740, Lon: 12.40, Name: "End Camp"},
	}

	// Split every 2 km -> 3 parts (2.0, 2.0, 1.0 km)
	parts, err := Split(doc, SplitOptions{EveryKm: 2.0})
	if err != nil {
		t.Fatalf("Split EveryKm failed: %v", err)
	}
	if len(parts) != 3 {
		t.Fatalf("expected 3 parts, got %d", len(parts))
	}
	if math.Abs(parts[0].DistanceKm-2.0) > 0.05 || math.Abs(parts[1].DistanceKm-2.0) > 0.05 || math.Abs(parts[2].DistanceKm-1.0) > 0.05 {
		t.Errorf("unexpected part lengths: %.2f, %.2f, %.2f", parts[0].DistanceKm, parts[1].DistanceKm, parts[2].DistanceKm)
	}
	// Part 1 end coordinate must match Part 2 start coordinate (zero gap)
	p1End := parts[0].Doc.Tracks[0].Segments[0].Points[parts[0].Points-1]
	p2Start := parts[1].Doc.Tracks[0].Segments[0].Points[0]
	if gpx.Dist(p1End, p2Start) > 0.1 {
		t.Errorf("gap between split parts: %.2fm", gpx.Dist(p1End, p2Start))
	}

	// Split into 2 equal parts -> 2.5 km each
	halves, err := Split(doc, SplitOptions{Parts: 2})
	if err != nil {
		t.Fatalf("Split Parts failed: %v", err)
	}
	if len(halves) != 2 {
		t.Fatalf("expected 2 halves, got %d", len(halves))
	}
	if math.Abs(halves[0].DistanceKm-2.5) > 0.05 || math.Abs(halves[1].DistanceKm-2.5) > 0.05 {
		t.Errorf("unexpected half lengths: %.2f, %.2f", halves[0].DistanceKm, halves[1].DistanceKm)
	}
}

func TestReverseClearsTimestampsAndReversesOrder(t *testing.T) {
	doc := makeLineDoc("Loop", 55.70, 10, 50)
	firstBefore := doc.Tracks[0].Segments[0].Points[0]
	lastBefore := doc.Tracks[0].Segments[0].Points[9]

	rev, cleared := Reverse(doc)
	if cleared != 10 {
		t.Errorf("expected 10 timestamps cleared, got %d", cleared)
	}
	pts := rev.Tracks[0].Segments[0].Points
	if pts[0].Lat != lastBefore.Lat || pts[9].Lat != firstBefore.Lat {
		t.Errorf("points were not reversed properly")
	}

	// Reversed doc must pass lint cleanly with 0 W004 clock issues
	rep, err := lint.Check(rev, "rev.gpx", lint.DefaultOptions())
	if err != nil {
		t.Fatalf("lint.Check failed: %v", err)
	}
	if len(rep.Issues) != 0 {
		t.Errorf("expected 0 issues on reversed doc, got %+v", rep.Issues)
	}
}
