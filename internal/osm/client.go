package osm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/finngebauer/gpxlint/internal/gpx"
)

// DefaultEndpoints lists public Overpass API interpreters tried in order.
var DefaultEndpoints = []string{
	"https://overpass-api.de/api/interpreter",
	"https://overpass.kumi.systems/api/interpreter",
}

const (
	defaultCorridorRadiusM = 40.0
	defaultBarrierRadiusM  = 15.0
	maxQueryPointsPerChunk = 250
	queryChunkOverlap      = 2
	defaultCacheTTL        = 24 * time.Hour
	defaultHTTPTimeout     = 45 * time.Second
	userAgent              = "gpxlint/0.2 (+https://github.com/finngebauer/gpxlint)"
)

// Coord is a WGS84 latitude/longitude pair returned by Overpass.
type Coord struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// Bounds is the bounding box of an Overpass way.
type Bounds struct {
	MinLat float64 `json:"minlat"`
	MinLon float64 `json:"minlon"`
	MaxLat float64 `json:"maxlat"`
	MaxLon float64 `json:"maxlon"`
}

// Way represents an OSM highway way with its tags and geometry.
type Way struct {
	ID       int64             `json:"id"`
	Tags     map[string]string `json:"tags"`
	Bounds   *Bounds           `json:"bounds,omitempty"`
	Geometry []Coord           `json:"geometry"`
}

// BarrierNode represents a restricted OSM barrier node near the route.
type BarrierNode struct {
	ID   int64             `json:"id"`
	Lat  float64           `json:"lat"`
	Lon  float64           `json:"lon"`
	Tags map[string]string `json:"tags"`
}

// NetworkData holds all OSM ways and restricted barrier nodes fetched along a route corridor.
type NetworkData struct {
	Ways     []Way
	Barriers []BarrierNode
	FromCache bool
}

type overpassResponse struct {
	Elements []overpassElement `json:"elements"`
	Remark   string            `json:"remark,omitempty"`
}

type overpassElement struct {
	Type     string            `json:"type"`
	ID       int64             `json:"id"`
	Lat      float64           `json:"lat,omitempty"`
	Lon      float64           `json:"lon,omitempty"`
	Tags     map[string]string `json:"tags,omitempty"`
	Bounds   *Bounds           `json:"bounds,omitempty"`
	Geometry []Coord           `json:"geometry,omitempty"`
}

// Client fetches and caches OSM corridor data via the Overpass API.
type Client struct {
	Endpoints  []string
	HTTPClient *http.Client
	CacheDir   string
	CacheTTL   time.Duration
	NoCache    bool
}

// NewClient constructs a Client using defaults and optional GPXLINT_OVERPASS_URL override.
func NewClient(endpoint string, noCache bool) *Client {
	endpoints := make([]string, 0, len(DefaultEndpoints))
	if strings.TrimSpace(endpoint) != "" {
		endpoints = append(endpoints, strings.TrimSpace(endpoint))
	} else if envURL := strings.TrimSpace(os.Getenv("GPXLINT_OVERPASS_URL")); envURL != "" {
		endpoints = append(endpoints, envURL)
	} else {
		endpoints = append(endpoints, DefaultEndpoints...)
	}

	cacheDir := ""
	if !noCache {
		if base, err := os.UserCacheDir(); err == nil && base != "" {
			cacheDir = filepath.Join(base, "gpxlint", "osm")
		}
	}

	return &Client{
		Endpoints:  endpoints,
		HTTPClient: &http.Client{Timeout: defaultHTTPTimeout},
		CacheDir:   cacheDir,
		CacheTTL:   defaultCacheTTL,
		NoCache:    noCache,
	}
}

// FetchForDocument retrieves OSM highway ways and restricted barrier nodes along every
// track segment and route in doc.
func (c *Client) FetchForDocument(ctx context.Context, doc *gpx.Document) (*NetworkData, error) {
	var polylines [][]gpx.Point
	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			if len(seg.Points) >= 2 {
				polylines = append(polylines, seg.Points)
			}
		}
	}
	for _, rte := range doc.Routes {
		if len(rte.Points) >= 2 {
			polylines = append(polylines, rte.Points)
		}
	}
	if len(polylines) == 0 {
		return &NetworkData{}, nil
	}

	// Build compact query polylines (RDP simplified + long edges densified) and chunk them
	var chunks [][]Coord
	for _, pl := range polylines {
		compact := prepareQueryPolyline(pl, 25.0, 250.0)
		for _, ch := range splitPolylineChunks(compact, maxQueryPointsPerChunk, queryChunkOverlap) {
			chunks = append(chunks, ch)
		}
	}

	seenWays := make(map[int64]bool)
	seenBarriers := make(map[int64]bool)
	result := &NetworkData{FromCache: len(chunks) > 0}

	for _, chunk := range chunks {
		query := buildOverpassQuery(chunk, defaultCorridorRadiusM, defaultBarrierRadiusM)
		resp, cached, err := c.executeQuery(ctx, query)
		if err != nil {
			return nil, err
		}
		if !cached {
			result.FromCache = false
		}
		for _, el := range resp.Elements {
			switch el.Type {
			case "way":
				if seenWays[el.ID] || len(el.Geometry) < 2 {
					continue
				}
				seenWays[el.ID] = true
				result.Ways = append(result.Ways, Way{
					ID:       el.ID,
					Tags:     el.Tags,
					Bounds:   el.Bounds,
					Geometry: el.Geometry,
				})
			case "node":
				if seenBarriers[el.ID] {
					continue
				}
				seenBarriers[el.ID] = true
				result.Barriers = append(result.Barriers, BarrierNode{
					ID:   el.ID,
					Lat:  el.Lat,
					Lon:  el.Lon,
					Tags: el.Tags,
				})
			}
		}
	}

	return result, nil
}

// prepareQueryPolyline simplifies a GPX polyline for Overpass around: queries while
// keeping vertices dense enough that straight stretches don't pull the corridor off-route.
func prepareQueryPolyline(pts []gpx.Point, rdpEpsM, maxEdgeM float64) []Coord {
	// Filter invalid coordinates first
	valid := make([]gpx.Point, 0, len(pts))
	for _, p := range pts {
		if p.Lat >= -90 && p.Lat <= 90 && p.Lon >= -180 && p.Lon <= 180 && !(p.Lat == 0 && p.Lon == 0) {
			valid = append(valid, p)
		}
	}
	if len(valid) == 0 {
		return nil
	}
	simplified := gpx.SimplifyRDP(valid, rdpEpsM)

	out := make([]Coord, 0, len(simplified))
	out = append(out, Coord{Lat: simplified[0].Lat, Lon: simplified[0].Lon})
	for i := 1; i < len(simplified); i++ {
		a, b := simplified[i-1], simplified[i]
		d := gpx.Dist(a, b)
		if maxEdgeM > 0 && d > maxEdgeM {
			steps := int(d/maxEdgeM) + 1
			for s := 1; s < steps; s++ {
				t := float64(s) / float64(steps)
				out = append(out, Coord{
					Lat: a.Lat + t*(b.Lat-a.Lat),
					Lon: a.Lon + t*(b.Lon-a.Lon),
				})
			}
		}
		out = append(out, Coord{Lat: b.Lat, Lon: b.Lon})
	}
	return out
}

func splitPolylineChunks(pts []Coord, maxPts, overlap int) [][]Coord {
	if len(pts) == 0 {
		return nil
	}
	if maxPts < 2 || len(pts) <= maxPts {
		return [][]Coord{pts}
	}
	if overlap >= maxPts {
		overlap = 1
	}
	var chunks [][]Coord
	step := maxPts - overlap
	for start := 0; start < len(pts); start += step {
		end := start + maxPts
		if end > len(pts) {
			end = len(pts)
		}
		chunks = append(chunks, pts[start:end])
		if end == len(pts) {
			break
		}
	}
	return chunks
}

func buildOverpassQuery(coords []Coord, wayRadiusM, barrierRadiusM float64) string {
	var coordBuf strings.Builder
	coordBuf.Grow(len(coords) * 20)
	for i, c := range coords {
		if i > 0 {
			coordBuf.WriteByte(',')
		}
		fmt.Fprintf(&coordBuf, "%.5f,%.5f", c.Lat, c.Lon)
	}
	coordStr := coordBuf.String()
	return fmt.Sprintf(
		"[out:json][timeout:30];\n(\n  way[\"highway\"](around:%.0f,%s);\n  way[\"route\"=\"ferry\"](around:%.0f,%s);\n  node[\"barrier\"][\"access\"~\"^(no|private)$\"](around:%.0f,%s);\n);\nout tags geom;",
		wayRadiusM, coordStr, wayRadiusM, coordStr, barrierRadiusM, coordStr,
	)
}

func (c *Client) cachePath(query string) string {
	if c.NoCache || c.CacheDir == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(query))
	return filepath.Join(c.CacheDir, hex.EncodeToString(sum[:])+".json")
}

func (c *Client) readCache(path string) (*overpassResponse, bool) {
	if path == "" {
		return nil, false
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, false
	}
	if c.CacheTTL > 0 && time.Since(fi.ModTime()) > c.CacheTTL {
		return nil, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var resp overpassResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, false
	}
	return &resp, true
}

func (c *Client) writeCache(path string, raw []byte) {
	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, path)
}

func (c *Client) executeQuery(ctx context.Context, query string) (*overpassResponse, bool, error) {
	cacheFile := c.cachePath(query)
	if cached, ok := c.readCache(cacheFile); ok {
		return cached, true, nil
	}

	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}

	endpoints := c.Endpoints
	if len(endpoints) == 0 {
		endpoints = DefaultEndpoints
	}

	formBody := url.Values{"data": {query}}.Encode()
	var lastErr error

	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep, strings.NewReader(formBody))
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", userAgent)

		res, err := httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("overpass request to %s failed: %w", ep, err)
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(res.Body, 64<<20)) // 64 MiB safety cap
		_ = res.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("reading overpass response from %s: %w", ep, readErr)
			continue
		}
		if res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusGatewayTimeout || res.StatusCode >= 500 {
			lastErr = fmt.Errorf("overpass %s returned HTTP %d", ep, res.StatusCode)
			continue
		}
		if res.StatusCode != http.StatusOK {
			return nil, false, fmt.Errorf("overpass %s returned HTTP %d: %s", ep, res.StatusCode, truncateErr(string(body), 200))
		}

		var parsed overpassResponse
		if err := json.Unmarshal(body, &parsed); err != nil {
			lastErr = fmt.Errorf("invalid JSON from overpass %s: %w", ep, err)
			continue
		}
		if parsed.Remark != "" && len(parsed.Elements) == 0 {
			lastErr = fmt.Errorf("overpass %s remark: %s", ep, parsed.Remark)
			continue
		}
		c.writeCache(cacheFile, body)
		return &parsed, false, nil
	}

	if lastErr == nil {
		lastErr = errors.New("no Overpass API endpoints configured")
	}
	return nil, false, lastErr
}

func truncateErr(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
