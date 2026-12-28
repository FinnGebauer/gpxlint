package osm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/finngebauer/gpxlint/internal/gpx"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestClassifySurface(t *testing.T) {
	cases := []struct {
		name string
		tags map[string]string
		want SurfaceClass
	}{
		{"asphalt", map[string]string{"highway": "tertiary", "surface": "asphalt"}, SurfacePaved},
		{"implied paved road", map[string]string{"highway": "secondary"}, SurfacePaved},
		{"grade1 track", map[string]string{"highway": "track", "tracktype": "grade1"}, SurfacePaved},
		{"compacted gravel", map[string]string{"highway": "track", "surface": "compacted"}, SurfaceFirmGravel},
		{"grade2 track", map[string]string{"highway": "track", "tracktype": "grade2"}, SurfaceFirmGravel},
		{"grade4 track", map[string]string{"highway": "track", "tracktype": "grade4"}, SurfaceRough},
		{"muddy track", map[string]string{"highway": "track", "surface": "mud"}, SurfaceRough},
		{"cobblestone", map[string]string{"highway": "residential", "surface": "cobblestone"}, SurfaceRough},
		{"horrible asphalt", map[string]string{"highway": "residential", "surface": "asphalt", "smoothness": "horrible"}, SurfaceRough},
		{"untagged track", map[string]string{"highway": "track"}, SurfaceUnknown},
		{"untagged path", map[string]string{"highway": "path"}, SurfaceUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifySurface(tc.tags); got != tc.want {
				t.Errorf("ClassifySurface(%v) = %q, want %q", tc.tags, got, tc.want)
			}
		})
	}
}

func TestCheckAccessByProfile(t *testing.T) {
	cases := []struct {
		name    string
		tags    map[string]string
		profile Profile
		blocked bool
	}{
		{"private road gravel", map[string]string{"highway": "service", "access": "private"}, ProfileGravel, true},
		{"private road with bicycle=yes", map[string]string{"highway": "service", "access": "private", "bicycle": "yes"}, ProfileGravel, false},
		{"private road with bicycle=yes on run", map[string]string{"highway": "service", "access": "private", "bicycle": "yes"}, ProfileRun, true},
		{"forestry gravel track", map[string]string{"highway": "track", "access": "forestry", "tracktype": "grade2"}, ProfileGravel, false},
		{"agricultural track", map[string]string{"highway": "track", "access": "agricultural"}, ProfileRoad, false},
		{"bicycle=no on gravel", map[string]string{"highway": "path", "bicycle": "no"}, ProfileGravel, true},
		{"bicycle=no on run", map[string]string{"highway": "path", "bicycle": "no"}, ProfileRun, false},
		{"footway no bike tag on road", map[string]string{"highway": "footway"}, ProfileRoad, true},
		{"footway bicycle=yes on road", map[string]string{"highway": "footway", "bicycle": "yes"}, ProfileRoad, false},
		{"steps on gravel", map[string]string{"highway": "steps"}, ProfileGravel, true},
		{"steps on run", map[string]string{"highway": "steps"}, ProfileRun, false},
		{"motorway on gravel", map[string]string{"highway": "motorway"}, ProfileGravel, true},
		{"motorroad on run", map[string]string{"highway": "primary", "motorroad": "yes"}, ProfileRun, true},
		{"foot=no on run", map[string]string{"highway": "cycleway", "foot": "no"}, ProfileRun, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, got := CheckAccess(tc.tags, tc.profile)
			if got != tc.blocked {
				t.Errorf("CheckAccess(%v, %s) blocked=%v, want %v", tc.tags, tc.profile, got, tc.blocked)
			}
		})
	}
}

func TestCheckSurfaceByProfile(t *testing.T) {
	cases := []struct {
		name    string
		tags    map[string]string
		profile Profile
		rough   bool
	}{
		{"compacted on road", map[string]string{"highway": "track", "surface": "compacted"}, ProfileRoad, true},
		{"compacted on gravel", map[string]string{"highway": "track", "surface": "compacted"}, ProfileGravel, false},
		{"grade2 on gravel", map[string]string{"highway": "track", "tracktype": "grade2"}, ProfileGravel, false},
		{"grade4 on gravel", map[string]string{"highway": "track", "tracktype": "grade4"}, ProfileGravel, true},
		{"grade4 on mtb", map[string]string{"highway": "track", "tracktype": "grade4"}, ProfileMTB, false},
		{"mud on gravel", map[string]string{"highway": "track", "surface": "mud"}, ProfileGravel, true},
		{"mtb:scale=2 on gravel", map[string]string{"highway": "path", "mtb:scale": "2+"}, ProfileGravel, true},
		{"mtb:scale=2 on mtb", map[string]string{"highway": "path", "mtb:scale": "2+"}, ProfileMTB, false},
		{"mtb:scale=4 on mtb", map[string]string{"highway": "path", "mtb:scale": "4"}, ProfileMTB, true},
		{"alpine_hiking on run", map[string]string{"highway": "path", "sac_scale": "alpine_hiking"}, ProfileRun, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, got := CheckSurface(tc.tags, tc.profile)
			if got != tc.rough {
				t.Errorf("CheckSurface(%v, %s) rough=%v, want %v", tc.tags, tc.profile, got, tc.rough)
			}
		})
	}
}

// makeLinePoints generates straight east-bound GPX points from startLon at fixed lat.
// At lat=48.0, 1 degree lon ≈ 74.3 km => 0.001 deg ≈ 74.3m.
func makeEastTrack(lat, lonStart, lonEnd float64, steps int) *gpx.Document {
	pts := make([]gpx.Point, steps+1)
	for i := 0; i <= steps; i++ {
		t := float64(i) / float64(steps)
		pts[i] = gpx.Point{
			Lat: lat,
			Lon: lonStart + t*(lonEnd-lonStart),
		}
	}
	return &gpx.Document{
		Tracks: []gpx.Track{{Segments: []gpx.Segment{{Points: pts}}}},
	}
}

func TestAuditMultiSegmentAndProfiles(t *testing.T) {
	// 5 segments of ~297m each (0.004 deg lon at lat 48.0) => total ~1.48 km:
	// [0.000..0.004] paved asphalt road
	// [0.004..0.008] firm gravel (tracktype=grade2, surface=compacted)
	// [0.008..0.012] muddy rough track (tracktype=grade4, surface=mud)
	// [0.012..0.016] private forestry road (access=private, name="Privatweg")
	// [0.016..0.020] off-network (no OSM way at all)
	const lat = 48.0
	doc := makeEastTrack(lat, 11.000, 11.020, 40)

	net := &NetworkData{
		Ways: []Way{
			{
				ID:       1,
				Tags:     map[string]string{"highway": "tertiary", "surface": "asphalt"},
				Geometry: []Coord{{lat, 11.000}, {lat, 11.004}},
			},
			{
				ID:       2,
				Tags:     map[string]string{"highway": "track", "surface": "compacted", "tracktype": "grade2"},
				Geometry: []Coord{{lat, 11.004}, {lat, 11.008}},
			},
			{
				ID:       3,
				Tags:     map[string]string{"highway": "track", "surface": "mud", "tracktype": "grade4", "name": "Schlammweg"},
				Geometry: []Coord{{lat, 11.008}, {lat, 11.012}},
			},
			{
				ID:       4,
				Tags:     map[string]string{"highway": "service", "surface": "asphalt", "access": "private", "name": "Privatweg"},
				Geometry: []Coord{{lat, 11.012}, {lat, 11.016}},
			},
		},
		Barriers: []BarrierNode{
			{
				ID:   99,
				Lat:  lat,
				Lon:  11.0121,
				Tags: map[string]string{"barrier": "gate", "access": "private"},
			},
		},
	}

	// Gravel profile: firm gravel is OK, mud/grade4 triggers W009, private triggers W008, barrier triggers W008, off-network triggers W010.
	gravelRes := Audit(doc, net, ProfileGravel)
	if gravelRes.Surface.PavedPct < 35 || gravelRes.Surface.PavedPct > 45 {
		t.Errorf("expected ~40%% paved (seg 1 + seg 4), got %.1f%%", gravelRes.Surface.PavedPct)
	}
	if gravelRes.Surface.FirmGravelPct < 15 || gravelRes.Surface.FirmGravelPct > 25 {
		t.Errorf("expected ~20%% firm gravel, got %.1f%%", gravelRes.Surface.FirmGravelPct)
	}
	if gravelRes.Surface.RoughPct < 15 || gravelRes.Surface.RoughPct > 25 {
		t.Errorf("expected ~20%% rough, got %.1f%%", gravelRes.Surface.RoughPct)
	}
	if gravelRes.Surface.OffNetworkPct < 15 || gravelRes.Surface.OffNetworkPct > 25 {
		t.Errorf("expected ~20%% off-network, got %.1f%%", gravelRes.Surface.OffNetworkPct)
	}

	codes := map[string]int{}
	for _, f := range gravelRes.Findings {
		codes[f.Code]++
	}
	if codes["W008"] != 2 { // 1 private way + 1 locked barrier
		t.Errorf("gravel: expected 2 W008 findings (private way + barrier), got %d: %+v", codes["W008"], gravelRes.Findings)
	}
	if codes["W009"] != 1 { // mud/grade4 only (not compacted grade2)
		t.Errorf("gravel: expected 1 W009 finding, got %d: %+v", codes["W009"], gravelRes.Findings)
	}
	if codes["W010"] != 1 { // ~297m off-network
		t.Errorf("gravel: expected 1 W010 finding, got %d: %+v", codes["W010"], gravelRes.Findings)
	}

	// Road profile: BOTH firm gravel (seg 2) and mud (seg 3) merge/flag as W009!
	roadRes := Audit(doc, net, ProfileRoad)
	roadRoughM := 0.0
	for _, f := range roadRes.Findings {
		if f.Code == "W009" {
			roadRoughM += f.LengthMeters
		}
	}
	if roadRoughM < 500 {
		t.Errorf("road: expected >= 500m flagged as W009 (both gravel + mud), got %.0fm", roadRoughM)
	}

	// MTB profile: neither grade2 nor grade4 mud flags W009, only private access + barrier + off-network
	mtbRes := Audit(doc, net, ProfileMTB)
	for _, f := range mtbRes.Findings {
		if f.Code == "W009" {
			t.Errorf("mtb: unexpected W009 finding: %+v", f)
		}
	}
}

func TestPerpendicularPrivateDrivewayDoesNotFalsePositive(t *testing.T) {
	// Eastbound clean asphalt main road, crossed at midpoint by a north-south access=private driveway
	const lat = 48.0
	doc := makeEastTrack(lat, 11.000, 11.006, 20)

	net := &NetworkData{
		Ways: []Way{
			{
				ID:       10,
				Tags:     map[string]string{"highway": "secondary", "surface": "asphalt"},
				Geometry: []Coord{{lat, 11.000}, {lat, 11.006}},
			},
			{
				ID:       11,
				Tags:     map[string]string{"highway": "service", "access": "private"},
				Geometry: []Coord{{lat - 0.001, 11.003}, {lat + 0.001, 11.003}},
			},
		},
	}

	res := Audit(doc, net, ProfileRoad)
	if len(res.Findings) != 0 {
		t.Errorf("expected 0 findings when crossing perpendicular private driveway, got: %+v", res.Findings)
	}
}

func TestClientCachingAndFallback(t *testing.T) {
	var primaryHits atomic.Int32
	var fallbackHits atomic.Int32

	const primaryURL = "https://primary.overpass.test/api/interpreter"
	const fallbackURL = "https://fallback.overpass.test/api/interpreter"

	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case primaryURL:
			primaryHits.Add(1)
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Body:       io.NopCloser(strings.NewReader("rate limited")),
				Header:     make(http.Header),
			}, nil
		case fallbackURL:
			fallbackHits.Add(1)
			if err := r.ParseForm(); err != nil {
				t.Errorf("parse form: %v", err)
			}
			q := r.FormValue("data")
			if !strings.Contains(q, `way["highway"](around:40,`) {
				t.Errorf("unexpected Overpass query: %s", q)
			}
			resp := overpassResponse{
				Elements: []overpassElement{
					{
						Type: "way",
						ID:   42,
						Tags: map[string]string{"highway": "residential", "surface": "asphalt"},
						Geometry: []Coord{
							{Lat: 48.0, Lon: 11.000},
							{Lat: 48.0, Lon: 11.002},
						},
					},
				},
			}
			raw, _ := json.Marshal(resp)
			hdr := make(http.Header)
			hdr.Set("Content-Type", "application/json")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(bytes.NewReader(raw)),
				Header:     hdr,
			}, nil
		default:
			t.Fatalf("unexpected request URL: %s", r.URL.String())
			return nil, nil
		}
	})

	doc := makeEastTrack(48.0, 11.000, 11.002, 5)
	cacheDir := t.TempDir()

	client := &Client{
		Endpoints:  []string{primaryURL, fallbackURL},
		HTTPClient: &http.Client{Transport: transport},
		CacheDir:   cacheDir,
		CacheTTL:   defaultCacheTTL,
	}

	// First call: primary returns 429 -> falls back to mirror -> writes cache
	net1, err := client.FetchForDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("FetchForDocument failed: %v", err)
	}
	if net1.FromCache {
		t.Errorf("expected first fetch FromCache=false")
	}
	if len(net1.Ways) != 1 || net1.Ways[0].ID != 42 {
		t.Fatalf("unexpected ways: %+v", net1.Ways)
	}
	if primaryHits.Load() != 1 || fallbackHits.Load() != 1 {
		t.Errorf("expected 1 hit each on primary & fallback, got %d / %d", primaryHits.Load(), fallbackHits.Load())
	}

	// Second call: served from disk cache (0 additional HTTP hits)
	net2, err := client.FetchForDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("second FetchForDocument failed: %v", err)
	}
	if !net2.FromCache {
		t.Errorf("expected second fetch FromCache=true")
	}
	if fallbackHits.Load() != 1 {
		t.Errorf("expected cache hit without HTTP call, fallbackHits=%d", fallbackHits.Load())
	}

	// Third call with NoCache=true: hits network again
	client.NoCache = true
	net3, err := client.FetchForDocument(context.Background(), doc)
	if err != nil {
		t.Fatalf("third FetchForDocument failed: %v", err)
	}
	if net3.FromCache {
		t.Errorf("expected NoCache fetch FromCache=false")
	}
	if fallbackHits.Load() != 2 {
		t.Errorf("expected fallbackHits=2 with NoCache, got %d", fallbackHits.Load())
	}
}

func TestSplitPolylineChunks(t *testing.T) {
	coords := make([]Coord, 600)
	for i := range coords {
		coords[i] = Coord{Lat: 48.0, Lon: 11.0 + float64(i)*0.0001}
	}
	chunks := splitPolylineChunks(coords, 250, 2)
	if len(chunks) != 3 {
		t.Fatalf("expected 3 chunks for 600 pts (max 250, overlap 2), got %d", len(chunks))
	}
	// Verify overlap continuity
	if chunks[0][len(chunks[0])-2] != chunks[1][0] {
		t.Errorf("chunk 0/1 overlap mismatch")
	}
	if chunks[2][len(chunks[2])-1] != coords[599] {
		t.Errorf("last chunk must end at final coordinate")
	}
}

func TestFerryClassificationAndAccess(t *testing.T) {
	const lat = 48.0
	doc := makeEastTrack(lat, 11.000, 11.008, 20)

	net := &NetworkData{
		Ways: []Way{
			{
				ID:       200,
				Tags:     map[string]string{"route": "ferry", "name": "Helsingborg–Helsingør"},
				Geometry: []Coord{{lat, 11.000}, {lat, 11.004}},
			},
			{
				ID:       201,
				Tags:     map[string]string{"route": "ferry", "bicycle": "no", "name": "Foot Ferry"},
				Geometry: []Coord{{lat, 11.004}, {lat, 11.008}},
			},
		},
	}

	gravelRes := Audit(doc, net, ProfileGravel)
	if gravelRes.Surface.FerryPct < 95 {
		t.Errorf("expected ~100%% ferry, got %.1f%%", gravelRes.Surface.FerryPct)
	}
	w008 := 0
	for _, f := range gravelRes.Findings {
		if f.Code == "W010" || f.Code == "W009" {
			t.Errorf("ferry should not trigger %s: %+v", f.Code, f)
		}
		if f.Code == "W008" {
			w008++
		}
	}
	if w008 != 1 {
		t.Errorf("expected 1 W008 for bicycle=no ferry on gravel, got %d", w008)
	}

	// Run profile should have 0 warnings on both ferries
	runRes := Audit(doc, net, ProfileRun)
	if len(runRes.Findings) != 0 {
		t.Errorf("expected 0 findings for run on ferries, got %+v", runRes.Findings)
	}
}
