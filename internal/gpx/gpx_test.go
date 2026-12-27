package gpx

import (
	"math"
	"testing"
)

func f64(v float64) *float64 { return &v }

func TestParseAndMarshalRoundTrip(t *testing.T) {
	raw := `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.1" creator="test" xmlns="http://www.topografix.com/GPX/1/1">
  <trk>
    <name>Hareskov Test</name>
    <trkseg>
      <trkpt lat="55.7700" lon="12.4000"><ele>25.5</ele><time>2026-12-27T09:00:00Z</time></trkpt>
      <trkpt lat="55.7710" lon="12.4000"><ele>28.0</ele><time>2026-12-27T09:01:00Z</time></trkpt>
    </trkseg>
  </trk>
</gpx>`

	doc, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if doc.TotalPoints() != 2 {
		t.Fatalf("expected 2 points, got %d", doc.TotalPoints())
	}
	if doc.Tracks[0].Name != "Hareskov Test" {
		t.Fatalf("unexpected track name %q", doc.Tracks[0].Name)
	}
	if doc.Tracks[0].Segments[0].Points[0].Ele == nil || *doc.Tracks[0].Segments[0].Points[0].Ele != 25.5 {
		t.Fatalf("expected elevation 25.5")
	}

	out, err := doc.Marshal()
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	doc2, err := Parse(out)
	if err != nil {
		t.Fatalf("re-parse failed: %v", err)
	}
	if doc2.TotalPoints() != 2 {
		t.Fatalf("round-trip lost points: got %d", doc2.TotalPoints())
	}
}

func TestHaversine(t *testing.T) {
	// ~111.195 km per degree of latitude
	d := Haversine(55.0, 12.0, 56.0, 12.0)
	if math.Abs(d-111195) > 200 {
		t.Fatalf("unexpected haversine distance: %.1fm", d)
	}
}

func TestSegmentsIntersect(t *testing.T) {
	a1 := Point{Lat: 55.700, Lon: 12.500}
	a2 := Point{Lat: 55.710, Lon: 12.510}
	b1 := Point{Lat: 55.700, Lon: 12.510}
	b2 := Point{Lat: 55.710, Lon: 12.500}
	if !SegmentsIntersect(a1, a2, b1, b2) {
		t.Fatal("expected X-crossing segments to intersect")
	}

	c1 := Point{Lat: 55.720, Lon: 12.500}
	c2 := Point{Lat: 55.720, Lon: 12.510}
	if SegmentsIntersect(a1, a2, c1, c2) {
		t.Fatal("expected disjoint segments not to intersect")
	}
}

func TestSimplifyToMaxPoints(t *testing.T) {
	// Build a 1,000-point gentle sine wave
	pts := make([]Point, 1000)
	for i := range pts {
		frac := float64(i) / 999.0
		pts[i] = Point{
			Lat: 55.70 + frac*0.10,
			Lon: 12.40 + 0.005*math.Sin(frac*6*math.Pi),
			Ele: f64(20 + 5*math.Sin(frac*4*math.Pi)),
		}
	}
	simplified, eps := SimplifyToMaxPoints(pts, 120, 1.0)
	if len(simplified) > 120 {
		t.Fatalf("expected <= 120 points, got %d (eps=%.2f)", len(simplified), eps)
	}
	if len(simplified) < 10 {
		t.Fatalf("over-simplified to %d points", len(simplified))
	}
}

func TestSimplifyPreservesElevationCrestOnStraightRoad(t *testing.T) {
	// Completely straight road with a 40m hill crest in the middle
	pts := []Point{
		{Lat: 55.700, Lon: 12.400, Ele: f64(10)},
		{Lat: 55.705, Lon: 12.400, Ele: f64(30)},
		{Lat: 55.710, Lon: 12.400, Ele: f64(50)}, // summit!
		{Lat: 55.715, Lon: 12.400, Ele: f64(30)},
		{Lat: 55.720, Lon: 12.400, Ele: f64(10)},
	}
	out := SimplifyRDP(pts, 5.0)
	if len(out) < 3 {
		t.Fatalf("expected 3D RDP to keep summit on straight road, got %d points", len(out))
	}
	foundSummit := false
	for _, p := range out {
		if p.Ele != nil && *p.Ele == 50 {
			foundSummit = true
		}
	}
	if !foundSummit {
		t.Fatalf("summit point (50m) was dropped during simplification")
	}
}
