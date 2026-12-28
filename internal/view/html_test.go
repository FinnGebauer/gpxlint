package view

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
	"github.com/finngebauer/gpxlint/internal/osm"
)

func ele(v float64) *float64 { return &v }

func TestRenderHTMLIncludesSurfaceSegmentsIssuesAndEscapesScriptTag(t *testing.T) {
	pts := []gpx.Point{
		{Lat: 48.0000, Lon: 11.0000, Ele: ele(500)},
		{Lat: 48.0000, Lon: 11.0020, Ele: ele(510)},
		{Lat: 48.0000, Lon: 11.0040, Ele: ele(520)},
	}
	doc := &gpx.Document{
		Tracks: []gpx.Track{{Segments: []gpx.Segment{{Points: pts}}}},
		Waypoints: []gpx.Point{
			{Lat: 48.0000, Lon: 11.0020, Name: `Camp </script><script>alert(1)</script>`},
		},
	}

	net := &osm.NetworkData{
		Ways: []osm.Way{
			{
				ID:       1,
				Tags:     map[string]string{"highway": "tertiary", "surface": "asphalt"},
				Geometry: []osm.Coord{{Lat: 48.0, Lon: 11.000}, {Lat: 48.0, Lon: 11.002}},
			},
			{
				ID:       2,
				Tags:     map[string]string{"highway": "track", "tracktype": "grade4", "surface": "mud"},
				Geometry: []osm.Coord{{Lat: 48.0, Lon: 11.002}, {Lat: 48.0, Lon: 11.004}},
			},
		},
	}

	opts := lint.DefaultOptions()
	opts.OSMAudit = osm.Audit(doc, net, osm.ProfileGravel)
	rep, err := lint.Check(doc, "route.gpx", opts)
	if err != nil {
		t.Fatalf("lint.Check: %v", err)
	}

	var buf bytes.Buffer
	if err := RenderHTML(&buf, doc, rep); err != nil {
		t.Fatalf("RenderHTML: %v", err)
	}
	htmlStr := buf.String()

	if !strings.Contains(htmlStr, "<!DOCTYPE html>") {
		t.Errorf("missing DOCTYPE")
	}
	if strings.Contains(htmlStr, `</script><script>alert(1)`) {
		t.Errorf("raw </script> breakout was not escaped!")
	}

	// Extract embedded JSON payload and validate structure
	const startTag = `<script id="gpxlint-data" type="application/json">`
	idx := strings.Index(htmlStr, startTag)
	if idx < 0 {
		t.Fatalf("embedded JSON script tag not found")
	}
	rest := htmlStr[idx+len(startTag):]
	endIdx := strings.Index(rest, "</script>")
	if endIdx < 0 {
		t.Fatalf("closing script tag not found")
	}
	jsonText := strings.ReplaceAll(rest[:endIdx], `<\/`, "</")

	var decoded payload
	if err := json.Unmarshal([]byte(jsonText), &decoded); err != nil {
		t.Fatalf("invalid embedded JSON: %v", err)
	}
	if decoded.OSMProfile != "gravel" {
		t.Errorf("expected osm_profile=gravel, got %q", decoded.OSMProfile)
	}
	if len(decoded.SurfaceSegments) < 2 {
		t.Errorf("expected >= 2 surface segments (paved + rough), got %d", len(decoded.SurfaceSegments))
	}
	if len(decoded.Issues) == 0 || decoded.Issues[0].Lat == nil || decoded.Issues[0].Lon == nil {
		t.Errorf("expected W009 issue with lat/lon, got %+v", decoded.Issues)
	}
	if len(decoded.Elevation) != 3 {
		t.Errorf("expected 3 elevation points, got %d", len(decoded.Elevation))
	}
	if len(decoded.Waypoints) != 1 {
		t.Errorf("expected 1 waypoint, got %d", len(decoded.Waypoints))
	}
}

func TestDownsampleElevation(t *testing.T) {
	in := make([]elevPoint, 2000)
	for i := range in {
		in[i] = elevPoint{Km: float64(i) * 0.1, Ele: float64(i % 100)}
	}
	out := downsampleElevation(in, 650)
	if len(out) != 650 {
		t.Fatalf("expected 650 points, got %d", len(out))
	}
	if out[0] != in[0] || out[len(out)-1] != in[len(in)-1] {
		t.Errorf("downsampling did not preserve endpoints")
	}
}
