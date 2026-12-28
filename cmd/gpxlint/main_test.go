package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/finngebauer/gpxlint/internal/osm"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCheckWithMockOSM(t *testing.T) {
	origTransport := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	payload := map[string]any{
		"elements": []map[string]any{
			{
				"type": "way",
				"id":   101,
				"tags": map[string]string{
					"highway":   "track",
					"tracktype": "grade4",
					"surface":   "mud",
					"name":      "Moorpfad",
				},
				"geometry": []osm.Coord{
					{Lat: 48.0, Lon: 11.000},
					{Lat: 48.0, Lon: 11.004},
				},
			},
		},
	}
	raw, _ := json.Marshal(payload)

	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		hdr := make(http.Header)
		hdr.Set("Content-Type", "application/json")
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(bytes.NewReader(raw)),
			Header:     hdr,
		}, nil
	})

	gpxContent := `<?xml version="1.0" encoding="UTF-8"?>
<gpx version="1.1" creator="test">
  <trk><name>Muddy Test</name><trkseg>
    <trkpt lat="48.0000" lon="11.0000"><ele>500</ele></trkpt>
    <trkpt lat="48.0000" lon="11.0010"><ele>501</ele></trkpt>
    <trkpt lat="48.0000" lon="11.0020"><ele>502</ele></trkpt>
    <trkpt lat="48.0000" lon="11.0030"><ele>503</ele></trkpt>
    <trkpt lat="48.0000" lon="11.0040"><ele>504</ele></trkpt>
  </trkseg></trk>
</gpx>`

	tmpGPX := filepath.Join(t.TempDir(), "mud.gpx")
	if err := os.WriteFile(tmpGPX, []byte(gpxContent), 0o644); err != nil {
		t.Fatal(err)
	}

	const mockEndpoint = "https://mock.overpass.test/api/interpreter"

	// Gravel profile should exit 1 (W009 rough surface)
	code := run([]string{"check", tmpGPX, "--osm", "--profile", "gravel", "--osm-endpoint", mockEndpoint, "--no-cache", "--quiet"})
	if code != 1 {
		t.Errorf("gravel check expected exit code 1 (W009), got %d", code)
	}

	// MTB profile should exit 0 (grade4/mud is allowed on MTB)
	code = run([]string{"check", tmpGPX, "--profile", "mtb", "--osm-endpoint", mockEndpoint, "--no-cache", "--quiet"})
	if code != 0 {
		t.Errorf("mtb check expected exit code 0, got %d", code)
	}

	// Invalid profile should exit 2
	code = run([]string{"check", tmpGPX, "--profile", "spaceship", "--quiet"})
	if code != 2 {
		t.Errorf("invalid profile expected exit code 2, got %d", code)
	}

	// check --html writes interactive HTML map report
	htmlPath := filepath.Join(t.TempDir(), "check-map.html")
	code = run([]string{"check", tmpGPX, "--osm", "--osm-endpoint", mockEndpoint, "--no-cache", "--html", htmlPath, "--links", "--quiet"})
	if code != 1 {
		t.Errorf("check --html expected exit code 1, got %d", code)
	}
	if data, err := os.ReadFile(htmlPath); err != nil || len(data) < 1000 {
		t.Errorf("expected non-empty HTML report at %s, err=%v len=%d", htmlPath, err, len(data))
	}

	// view subcommand writes HTML report and exits 0
	viewPath := filepath.Join(t.TempDir(), "view-map.html")
	code = run([]string{"view", tmpGPX, "--osm", "--osm-endpoint", mockEndpoint, "--no-cache", "-o", viewPath, "--quiet"})
	if code != 0 {
		t.Errorf("view expected exit code 0, got %d", code)
	}
	if data, err := os.ReadFile(viewPath); err != nil || len(data) < 1000 {
		t.Errorf("expected non-empty view HTML at %s, err=%v len=%d", viewPath, err, len(data))
	}
}
