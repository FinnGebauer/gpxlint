package view

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
	"github.com/finngebauer/gpxlint/internal/osm"
)

type payload struct {
	File            string               `json:"file"`
	BaseName        string               `json:"base_name"`
	Target          string               `json:"target"`
	Stats           gpx.RouteStats       `json:"stats"`
	OSMProfile      string               `json:"osm_profile,omitempty"`
	Surface         *osm.SurfaceSummary  `json:"surface,omitempty"`
	SurfaceSegments []osm.SurfaceSegment `json:"surface_segments,omitempty"`
	Tracks          [][][2]float64       `json:"tracks"`
	Waypoints       []waypointItem       `json:"waypoints,omitempty"`
	Elevation       []elevPoint          `json:"elevation,omitempty"`
	Issues          []lint.Issue         `json:"issues"`
}

type waypointItem struct {
	Name string  `json:"name"`
	Lat  float64 `json:"lat"`
	Lon  float64 `json:"lon"`
}

type elevPoint struct {
	Km  float64 `json:"km"`
	Ele float64 `json:"ele"`
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

// RenderHTML writes a self-contained interactive HTML map & issue inspector to w.
func RenderHTML(w io.Writer, doc *gpx.Document, report *lint.Report) error {
	p := buildPayload(doc, report)
	rawJSON, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("marshal html payload: %w", err)
	}
	// Prevent accidental </script> breakout inside JSON script tag
	safeJSON := strings.ReplaceAll(string(rawJSON), "</", `<\/`)

	title := "gpxlint · " + p.BaseName
	page := strings.Replace(htmlTemplate, "__TITLE__", html.EscapeString(title), 1)
	page = strings.Replace(page, "__DATA_JSON__", safeJSON, 1)

	_, err = io.WriteString(w, page)
	return err
}

// WriteHTMLFile writes the interactive HTML report to path atomically.
func WriteHTMLFile(path string, doc *gpx.Document, report *lint.Report) error {
	var buf bytes.Buffer
	if err := RenderHTML(&buf, doc, report); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, buf.Bytes(), 0o644)
}

func buildPayload(doc *gpx.Document, report *lint.Report) payload {
	displayName := filepath.Base(report.File)
	if doc != nil {
		if doc.Metadata != nil && strings.TrimSpace(doc.Metadata.Name) != "" {
			displayName = strings.TrimSpace(doc.Metadata.Name)
		} else if len(doc.Tracks) > 0 && strings.TrimSpace(doc.Tracks[0].Name) != "" {
			displayName = strings.TrimSpace(doc.Tracks[0].Name)
		} else if len(doc.Routes) > 0 && strings.TrimSpace(doc.Routes[0].Name) != "" {
			displayName = strings.TrimSpace(doc.Routes[0].Name)
		}
	}
	if displayName == "" || displayName == "." {
		displayName = "route.gpx"
	}

	p := payload{
		File:     report.File,
		BaseName: displayName,
		Target:   report.Target,
		Stats:    report.Stats,
		Issues:   report.Issues,
	}

	if report.OSM != nil {
		p.OSMProfile = string(report.OSM.Profile)
		s := report.OSM.Surface
		p.Surface = &s
		p.SurfaceSegments = report.OSM.SurfaceSegments
	}

	// Collect all valid track/route polylines and build a downsampled elevation profile
	var elevRaw []elevPoint
	distOffsetM := 0.0

	addSeq := func(pts []gpx.Point) {
		valid := make([]gpx.Point, 0, len(pts))
		for _, pt := range pts {
			if math.IsNaN(pt.Lat) || math.IsNaN(pt.Lon) || pt.Lat < -90 || pt.Lat > 90 || pt.Lon < -180 || pt.Lon > 180 || (pt.Lat == 0 && pt.Lon == 0) {
				continue
			}
			valid = append(valid, pt)
		}
		if len(valid) == 0 {
			return
		}
		line := make([][2]float64, len(valid))
		cum := gpx.CumulativeDistances(valid)
		for i, pt := range valid {
			la := round5(pt.Lat)
			lo := round5(pt.Lon)
			line[i] = [2]float64{la, lo}
			if pt.Ele != nil {
				elevRaw = append(elevRaw, elevPoint{
					Km:  math.Round((distOffsetM+cum[i])/10.0) / 100.0,
					Ele: math.Round(*pt.Ele*10.0) / 10.0,
					Lat: la,
					Lon: lo,
				})
			}
		}
		distOffsetM += cum[len(cum)-1]
		p.Tracks = append(p.Tracks, line)
	}

	for _, trk := range doc.Tracks {
		for _, seg := range trk.Segments {
			addSeq(seg.Points)
		}
	}
	for _, rte := range doc.Routes {
		addSeq(rte.Points)
	}

	// Downsample elevation profile to <= 650 points for snappy canvas rendering
	p.Elevation = downsampleElevation(elevRaw, 650)

	for _, wpt := range doc.Waypoints {
		if math.IsNaN(wpt.Lat) || math.IsNaN(wpt.Lon) || wpt.Lat < -90 || wpt.Lat > 90 || wpt.Lon < -180 || wpt.Lon > 180 {
			continue
		}
		name := strings.TrimSpace(wpt.Name)
		if name == "" {
			name = "Waypoint"
		}
		p.Waypoints = append(p.Waypoints, waypointItem{
			Name: name,
			Lat:  round5(wpt.Lat),
			Lon:  round5(wpt.Lon),
		})
	}

	return p
}

func downsampleElevation(pts []elevPoint, maxPts int) []elevPoint {
	n := len(pts)
	if n <= maxPts || maxPts < 2 {
		return pts
	}
	out := make([]elevPoint, 0, maxPts)
	step := float64(n-1) / float64(maxPts-1)
	for i := 0; i < maxPts; i++ {
		idx := int(math.Round(float64(i) * step))
		if idx >= n {
			idx = n - 1
		}
		out = append(out, pts[idx])
	}
	return out
}

func round5(v float64) float64 {
	return math.Round(v*1e5) / 1e5
}

const htmlTemplate = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8" />
<meta name="viewport" content="width=device-width, initial-scale=1" />
<title>__TITLE__</title>
<link rel="stylesheet" href="https://unpkg.com/leaflet@1.9.4/dist/leaflet.css" crossorigin="" />
<style>
  :root {
    --bg: #0f172a;
    --panel: #111827;
    --card: #1e293b;
    --card-hover: #273549;
    --border: #334155;
    --text: #f1f5f9;
    --muted: #94a3b8;
    --paved: #3b82f6;
    --gravel: #f59e0b;
    --rough: #ef4444;
    --unknown: #64748b;
    --offnet: #a855f7;
    --err: #ef4444;
    --warn: #f59e0b;
    --info: #38bdf8;
    --ok: #22c55e;
  }
  * { box-sizing: border-box; }
  html, body {
    margin: 0; padding: 0; height: 100%; width: 100%;
    background: var(--bg); color: var(--text);
    font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, Inter, sans-serif;
    overflow: hidden;
  }
  .layout {
    display: grid;
    grid-template-columns: 370px 1fr;
    height: 100vh; width: 100vw;
  }
  .sidebar {
    background: var(--panel);
    border-right: 1px solid var(--border);
    display: flex; flex-direction: column;
    min-height: 0; overflow: hidden;
  }
  .header {
    padding: 16px 18px 14px;
    border-bottom: 1px solid var(--border);
  }
  .brand-row {
    display: flex; align-items: center; justify-content: space-between; gap: 8px;
    margin-bottom: 6px;
  }
  .brand {
    font-size: 11px; font-weight: 700; letter-spacing: 0.08em; text-transform: uppercase;
    color: var(--info);
  }
  .badges { display: flex; gap: 6px; flex-wrap: wrap; }
  .badge {
    font-size: 11px; font-weight: 600; padding: 2px 7px; border-radius: 999px;
    background: #1e293b; border: 1px solid var(--border); color: var(--muted);
  }
  .badge.osm { color: #93c5fd; border-color: #1d4ed8; background: rgba(37, 99, 235, 0.15); }
  .title {
    font-size: 15px; font-weight: 700; line-height: 1.3;
    word-break: break-word; margin: 0 0 10px;
  }
  .stats-grid {
    display: grid; grid-template-columns: repeat(3, 1fr); gap: 8px;
  }
  .stat {
    background: var(--card); border: 1px solid var(--border); border-radius: 8px;
    padding: 7px 9px;
  }
  .stat-val { font-size: 14px; font-weight: 700; }
  .stat-lbl { font-size: 11px; color: var(--muted); margin-top: 1px; }

  .surface-box {
    padding: 12px 18px;
    border-bottom: 1px solid var(--border);
  }
  .surface-bar {
    display: flex; height: 10px; border-radius: 999px; overflow: hidden;
    background: #1e293b; margin-bottom: 8px;
  }
  .surface-seg { height: 100%; transition: opacity 0.15s; }
  .surface-legend {
    display: flex; flex-wrap: wrap; gap: 6px 12px; font-size: 11.5px; color: var(--muted);
  }
  .legend-item { display: inline-flex; align-items: center; gap: 5px; }
  .dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; }

  .filters {
    padding: 10px 18px;
    border-bottom: 1px solid var(--border);
    display: flex; gap: 6px; flex-wrap: wrap; align-items: center;
  }
  .chip {
    background: var(--card); border: 1px solid var(--border); color: var(--muted);
    font-size: 11.5px; font-weight: 600; padding: 4px 9px; border-radius: 999px;
    cursor: pointer; transition: all 0.12s;
  }
  .chip:hover { color: var(--text); border-color: #475569; }
  .chip.active { background: #2563eb; border-color: #3b82f6; color: #fff; }
  .fit-btn {
    margin-left: auto; background: transparent; border: 1px solid var(--border);
    color: var(--muted); font-size: 11px; padding: 4px 8px; border-radius: 6px;
    cursor: pointer;
  }
  .fit-btn:hover { color: var(--text); border-color: #64748b; }

  .issues-list {
    flex: 1; overflow-y: auto; padding: 10px 12px 18px;
    display: flex; flex-direction: column; gap: 7px;
  }
  .issue-card {
    background: var(--card); border: 1px solid var(--border); border-radius: 9px;
    padding: 9px 11px; cursor: pointer; transition: all 0.12s;
    border-left: 3px solid var(--warn);
  }
  .issue-card:hover { background: var(--card-hover); border-color: #475569; }
  .issue-card.active { background: #1e3a5f; border-color: #38bdf8; }
  .issue-card.sev-error { border-left-color: var(--err); }
  .issue-card.sev-warning { border-left-color: var(--warn); }
  .issue-card.sev-info { border-left-color: var(--info); }
  .issue-card.no-loc { cursor: default; }
  .issue-top {
    display: flex; align-items: center; gap: 6px; margin-bottom: 4px; font-size: 11.5px;
  }
  .issue-num {
    width: 19px; height: 19px; border-radius: 50%; display: inline-flex;
    align-items: center; justify-content: center; font-size: 10.5px; font-weight: 700;
    color: #0f172a; flex-shrink: 0;
  }
  .sev-error .issue-num { background: var(--err); color: #fff; }
  .sev-warning .issue-num { background: var(--warn); }
  .sev-info .issue-num { background: var(--info); }
  .issue-code { font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-weight: 700; }
  .issue-km { color: var(--muted); }
  .issue-links { margin-left: auto; display: flex; gap: 6px; }
  .issue-links a {
    color: #93c5fd; text-decoration: none; font-size: 10.5px; font-weight: 600;
  }
  .issue-links a:hover { text-decoration: underline; }
  .issue-msg { font-size: 12.5px; line-height: 1.38; color: var(--text); }
  .clean-state {
    margin: 24px 12px; padding: 18px; text-align: center;
    background: rgba(34, 197, 94, 0.1); border: 1px solid rgba(34, 197, 94, 0.35);
    border-radius: 10px; color: #86efac; font-weight: 600; font-size: 13.5px;
  }

  .main {
    display: flex; flex-direction: column; min-width: 0; min-height: 0; position: relative;
  }
  #map { flex: 1; width: 100%; min-height: 0; background: #0b1220; }
  .elev-wrap {
    height: 138px; background: var(--panel); border-top: 1px solid var(--border);
    padding: 8px 14px 6px; position: relative; flex-shrink: 0;
  }
  .elev-header {
    display: flex; justify-content: space-between; align-items: center;
    font-size: 11px; color: var(--muted); margin-bottom: 4px;
  }
  #elev-hover { color: var(--text); font-weight: 600; font-family: ui-monospace, Menlo, monospace; }
  #elev-canvas { width: 100%; height: 100px; display: block; cursor: crosshair; }

  .pin-badge {
    width: 24px; height: 24px; border-radius: 50%;
    display: flex; align-items: center; justify-content: center;
    font-size: 11px; font-weight: 800; color: #0f172a;
    border: 2px solid #0f172a; box-shadow: 0 2px 6px rgba(0,0,0,0.45);
  }
  .pin-error { background: #ef4444; color: #fff; }
  .pin-warning { background: #f59e0b; }
  .pin-info { background: #38bdf8; }
  .pin-end {
    width: 22px; height: 22px; border-radius: 50%;
    display: flex; align-items: center; justify-content: center;
    font-size: 11px; font-weight: 800; color: #fff;
    border: 2px solid #0f172a; box-shadow: 0 2px 6px rgba(0,0,0,0.45);
  }
  .pin-start { background: #16a34a; }
  .pin-finish { background: #dc2626; }
  .pin-wpt {
    width: 11px; height: 11px; transform: rotate(45deg);
    background: #e2e8f0; border: 2px solid #0f172a;
    box-shadow: 0 1px 4px rgba(0,0,0,0.45);
  }
  .leaflet-popup-content-wrapper {
    background: #1e293b; color: #f1f5f9; border: 1px solid #334155; border-radius: 10px;
  }
  .leaflet-popup-tip { background: #1e293b; }
  .popup-title { font-weight: 700; font-size: 13px; margin-bottom: 4px; }
  .popup-msg { font-size: 12.5px; line-height: 1.4; margin-bottom: 8px; }
  .popup-links { display: flex; gap: 10px; font-size: 11.5px; }
  .popup-links a { color: #60a5fa; text-decoration: none; font-weight: 600; }
  .popup-links a:hover { text-decoration: underline; }

  @media (max-width: 820px) {
    .layout { grid-template-columns: 1fr; grid-template-rows: 52vh 48vh; }
    .sidebar { order: 2; border-right: none; border-top: 1px solid var(--border); }
    .main { order: 1; }
    .elev-wrap { display: none; }
  }
</style>
</head>
<body>
<div class="layout">
  <aside class="sidebar">
    <div class="header">
      <div class="brand-row">
        <span class="brand">gpxlint inspector</span>
        <div class="badges" id="badges"></div>
      </div>
      <h1 class="title" id="route-title"></h1>
      <div class="stats-grid" id="stats-grid"></div>
    </div>
    <div class="surface-box" id="surface-box" style="display:none">
      <div class="surface-bar" id="surface-bar"></div>
      <div class="surface-legend" id="surface-legend"></div>
    </div>
    <div class="filters" id="filters"></div>
    <div class="issues-list" id="issues-list"></div>
  </aside>
  <main class="main">
    <div id="map"></div>
    <div class="elev-wrap" id="elev-wrap" style="display:none">
      <div class="elev-header">
        <span>Elevation profile (hover to inspect · click to zoom)</span>
        <span id="elev-hover"></span>
      </div>
      <canvas id="elev-canvas"></canvas>
    </div>
  </main>
</div>

<script id="gpxlint-data" type="application/json">__DATA_JSON__</script>
<script src="https://unpkg.com/leaflet@1.9.4/dist/leaflet.js" crossorigin=""></script>
<script>
(function() {
  const data = JSON.parse(document.getElementById('gpxlint-data').textContent);

  function escHtml(s) {
    return String(s).replace(/[&<>"']/g, c => ({
      '&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'
    }[c]));
  }
  function fmtInt(n) { return Number(n || 0).toLocaleString('en-US'); }
  function osmUrl(lat, lon) {
    return 'https://www.openstreetmap.org/?mlat=' + lat.toFixed(5) + '&mlon=' + lon.toFixed(5) + '#map=16/' + lat.toFixed(5) + '/' + lon.toFixed(5);
  }
  function gmapsUrl(lat, lon) {
    return 'https://www.google.com/maps/search/?api=1&query=' + lat.toFixed(5) + ',' + lon.toFixed(5);
  }
  function osmEditUrl(lat, lon) {
    return 'https://www.openstreetmap.org/edit#map=17/' + lat.toFixed(5) + '/' + lon.toFixed(5);
  }

  // Header & stats
  document.getElementById('route-title').textContent = data.base_name || data.file;
  const badgesEl = document.getElementById('badges');
  if (data.target && data.target !== 'generic') {
    badgesEl.innerHTML += '<span class="badge">target: ' + escHtml(data.target) + '</span>';
  }
  if (data.osm_profile) {
    badgesEl.innerHTML += '<span class="badge osm">osm: ' + escHtml(data.osm_profile) + '</span>';
  }

  const eleText = data.stats.has_elevation
    ? '↑ ' + Math.round(data.stats.elevation_gain_meters) + 'm · ↓ ' + Math.round(data.stats.elevation_loss_meters) + 'm'
    : 'none';
  document.getElementById('stats-grid').innerHTML =
    '<div class="stat"><div class="stat-val">' + data.stats.distance_km.toFixed(1) + ' km</div><div class="stat-lbl">Distance</div></div>' +
    '<div class="stat"><div class="stat-val">' + escHtml(eleText) + '</div><div class="stat-lbl">Elevation</div></div>' +
    '<div class="stat"><div class="stat-val">' + fmtInt(data.stats.points) + '</div><div class="stat-lbl">Points</div></div>';

  // Surface bar
  const SURFACE_META = [
    { key: 'paved', label: 'Paved', pctKey: 'paved_pct', mKey: 'paved_meters', color: '#3b82f6' },
    { key: 'firm_gravel', label: 'Firm gravel', pctKey: 'firm_gravel_pct', mKey: 'firm_gravel_meters', color: '#f59e0b' },
    { key: 'rough', label: 'Rough', pctKey: 'rough_pct', mKey: 'rough_meters', color: '#ef4444' },
    { key: 'ferry', label: 'Ferry', pctKey: 'ferry_pct', mKey: 'ferry_meters', color: '#14b8a6' },
    { key: 'unknown', label: 'Unknown', pctKey: 'unknown_pct', mKey: 'unknown_meters', color: '#64748b' },
    { key: 'off_network', label: 'Off-network', pctKey: 'off_network_pct', mKey: 'off_network_meters', color: '#a855f7' },
  ];
  const SURFACE_COLOR = Object.fromEntries(SURFACE_META.map(m => [m.key, m.color]));

  if (data.surface && data.surface.total_meters > 0) {
    document.getElementById('surface-box').style.display = 'block';
    const bar = document.getElementById('surface-bar');
    const legend = document.getElementById('surface-legend');
    for (const m of SURFACE_META) {
      const pct = data.surface[m.pctKey] || 0;
      const meters = data.surface[m.mKey] || 0;
      if (meters < 50 && pct < 0.5) continue;
      bar.innerHTML += '<div class="surface-seg" style="width:' + pct + '%;background:' + m.color + '" title="' + m.label + ': ' + Math.round(pct) + '% (' + (meters/1000).toFixed(1) + ' km)"></div>';
      legend.innerHTML += '<span class="legend-item"><span class="dot" style="background:' + m.color + '"></span>' + Math.round(pct) + '% ' + m.label + ' (' + (meters/1000).toFixed(1) + ' km)</span>';
    }
  }

  // Initialize Leaflet map
  if (typeof L === 'undefined') {
    document.getElementById('map').innerHTML = '<div style="padding:32px;color:#94a3b8">Map tiles require an internet connection (Leaflet CDN could not be loaded).</div>';
    return;
  }

  const map = L.map('map', { zoomControl: true, preferCanvas: true });

  const layers = {
    'CyclOSM': L.tileLayer('https://{s}.tile-cyclosm.openstreetmap.fr/cyclosm/{z}/{x}/{y}.png', {
      maxZoom: 20, attribution: '&copy; OpenStreetMap · CyclOSM'
    }),
    'OpenStreetMap': L.tileLayer('https://{s}.tile.openstreetmap.org/{z}/{x}/{y}.png', {
      maxZoom: 19, attribution: '&copy; OpenStreetMap contributors'
    }),
    'OpenTopoMap': L.tileLayer('https://{s}.tile.opentopomap.org/{z}/{x}/{y}.png', {
      maxZoom: 17, attribution: '&copy; OpenTopoMap (CC-BY-SA)'
    }),
    'Satellite (Esri)': L.tileLayer('https://server.arcgisonline.com/ArcGIS/rest/services/World_Imagery/MapServer/tile/{z}/{y}/{x}', {
      maxZoom: 19, attribution: 'Tiles &copy; Esri'
    })
  };
  layers['CyclOSM'].addTo(map);
  L.control.layers(layers, null, { position: 'topright' }).addTo(map);

  const bounds = L.latLngBounds();

  // Draw base dark casing for contrast on all map tiles
  for (const trk of (data.tracks || [])) {
    if (trk.length < 2) continue;
    L.polyline(trk, { color: '#0f172a', weight: 6.5, opacity: 0.75 }).addTo(map);
    for (const pt of trk) bounds.extend(pt);
  }

  // Draw colored surface segments (when --osm) or crisp route line (offline)
  if (data.surface_segments && data.surface_segments.length > 0) {
    for (const seg of data.surface_segments) {
      if (!seg.points || seg.points.length < 2) continue;
      const color = SURFACE_COLOR[seg.surface] || '#38bdf8';
      const opts = { color, weight: 4, opacity: 0.95 };
      if (seg.surface === 'off_network' || seg.surface === 'ferry') opts.dashArray = '6 6';
      L.polyline(seg.points, opts).addTo(map);
    }
  } else {
    for (const trk of (data.tracks || [])) {
      if (trk.length < 2) continue;
      L.polyline(trk, { color: '#38bdf8', weight: 4, opacity: 0.95 }).addTo(map);
    }
  }

  // Start & finish pins
  if (data.tracks && data.tracks.length > 0) {
    const first = data.tracks[0][0];
    const lastTrk = data.tracks[data.tracks.length - 1];
    const last = lastTrk[lastTrk.length - 1];
    if (first) {
      L.marker(first, {
        icon: L.divIcon({ className: '', html: '<div class="pin-end pin-start">S</div>', iconSize: [22,22], iconAnchor: [11,11] })
      }).bindPopup('<div class="popup-title">Start</div>').addTo(map);
    }
    if (last) {
      L.marker(last, {
        icon: L.divIcon({ className: '', html: '<div class="pin-end pin-finish">F</div>', iconSize: [22,22], iconAnchor: [11,11] })
      }).bindPopup('<div class="popup-title">Finish</div>').addTo(map);
    }
  }

  // Waypoints
  for (const w of (data.waypoints || [])) {
    L.marker([w.lat, w.lon], {
      icon: L.divIcon({ className: '', html: '<div class="pin-wpt"></div>', iconSize: [11,11], iconAnchor: [5,5] })
    }).bindPopup('<div class="popup-title">' + escHtml(w.name) + '</div>').addTo(map);
  }

  if (bounds.isValid()) {
    map.fitBounds(bounds, { padding: [32, 32] });
  } else {
    map.setView([48.0, 11.0], 6);
  }

  // Issues + markers
  const issues = data.issues || [];
  const markers = new Map();
  const markerLayer = L.layerGroup().addTo(map);
  let activeIdx = -1;
  let activeFilter = 'all';

  function isOSMCode(code) {
    return code === 'W008' || code === 'W009' || code === 'W010' || code === 'W011';
  }

  issues.forEach((iss, idx) => {
    if (typeof iss.lat === 'number' && typeof iss.lon === 'number') {
      const sevClass = 'pin-' + (iss.severity || 'warning');
      const m = L.marker([iss.lat, iss.lon], {
        icon: L.divIcon({
          className: '',
          html: '<div class="pin-badge ' + sevClass + '">' + (idx + 1) + '</div>',
          iconSize: [24, 24],
          iconAnchor: [12, 12]
        }),
        zIndexOffset: iss.severity === 'error' ? 500 : (iss.severity === 'warning' ? 300 : 100)
      });
      const kmLabel = typeof iss.distance_km === 'number' ? ' · km ' + iss.distance_km.toFixed(1) : '';
      m.bindPopup(
        '<div class="popup-title">#' + (idx + 1) + ' [' + escHtml(iss.code) + ']' + kmLabel + '</div>' +
        '<div class="popup-msg">' + escHtml(iss.message) + '</div>' +
        '<div class="popup-links">' +
          '<a href="' + osmUrl(iss.lat, iss.lon) + '" target="_blank" rel="noopener">OpenStreetMap ↗</a>' +
          '<a href="' + gmapsUrl(iss.lat, iss.lon) + '" target="_blank" rel="noopener">Google Maps ↗</a>' +
          '<a href="' + osmEditUrl(iss.lat, iss.lon) + '" target="_blank" rel="noopener">Edit OSM ↗</a>' +
        '</div>'
      );
      m.on('click', () => selectIssue(idx, false));
      markers.set(idx, m);
    }
  });

  function matchesFilter(iss) {
    if (activeFilter === 'all') return true;
    if (activeFilter === 'warnings') return iss.severity === 'warning' || iss.severity === 'error';
    if (activeFilter === 'info') return iss.severity === 'info';
    if (activeFilter === 'osm') return isOSMCode(iss.code);
    if (activeFilter === 'geom') return !isOSMCode(iss.code);
    return true;
  }

  function selectIssue(idx, fly) {
    activeIdx = idx;
    document.querySelectorAll('.issue-card').forEach(el => {
      el.classList.toggle('active', Number(el.dataset.idx) === idx);
    });
    const activeCard = document.querySelector('.issue-card[data-idx="' + idx + '"]');
    if (activeCard) activeCard.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
    const m = markers.get(idx);
    if (m) {
      if (fly) {
        const ll = m.getLatLng();
        map.flyTo(ll, Math.max(map.getZoom(), 15), { duration: 0.45 });
      }
      m.openPopup();
    }
  }

  function renderFilters() {
    const counts = {
      all: issues.length,
      warnings: issues.filter(i => i.severity === 'warning' || i.severity === 'error').length,
      osm: issues.filter(i => isOSMCode(i.code)).length,
      geom: issues.filter(i => !isOSMCode(i.code)).length,
    };
    const defs = [
      ['all', 'All (' + counts.all + ')'],
      ['warnings', 'Warnings (' + counts.warnings + ')'],
    ];
    if (counts.osm > 0) defs.push(['osm', 'OSM (' + counts.osm + ')']);
    if (counts.geom > 0 && counts.osm > 0) defs.push(['geom', 'Geometry (' + counts.geom + ')']);

    const el = document.getElementById('filters');
    el.innerHTML = defs.map(([k, lbl]) =>
      '<button class="chip ' + (activeFilter === k ? 'active' : '') + '" data-f="' + k + '">' + lbl + '</button>'
    ).join('') + '<button class="fit-btn" id="fit-btn" title="Zoom to full route">Fit route</button>';

    el.querySelectorAll('.chip').forEach(btn => {
      btn.addEventListener('click', () => {
        activeFilter = btn.dataset.f;
        renderFilters();
        renderIssues();
      });
    });
    document.getElementById('fit-btn').addEventListener('click', () => {
      if (bounds.isValid()) map.fitBounds(bounds, { padding: [32, 32] });
    });
  }

  function renderIssues() {
    markerLayer.clearLayers();
    const list = document.getElementById('issues-list');
    if (issues.length === 0) {
      list.innerHTML = '<div class="clean-state">✓ Clean route — no issues found.</div>';
      return;
    }
    const htmlParts = [];
    issues.forEach((iss, idx) => {
      if (!matchesFilter(iss)) return;
      const m = markers.get(idx);
      if (m) markerLayer.addLayer(m);
      const hasLoc = typeof iss.lat === 'number' && typeof iss.lon === 'number';
      const kmStr = typeof iss.distance_km === 'number' ? 'km ' + iss.distance_km.toFixed(1) : 'file';
      const linksHtml = hasLoc
        ? '<span class="issue-links">' +
            '<a href="' + osmUrl(iss.lat, iss.lon) + '" target="_blank" rel="noopener" onclick="event.stopPropagation()">OSM</a>' +
            '<a href="' + gmapsUrl(iss.lat, iss.lon) + '" target="_blank" rel="noopener" onclick="event.stopPropagation()">Maps</a>' +
          '</span>'
        : '';
      htmlParts.push(
        '<div class="issue-card sev-' + escHtml(iss.severity) + (hasLoc ? '' : ' no-loc') + (idx === activeIdx ? ' active' : '') + '" data-idx="' + idx + '">' +
          '<div class="issue-top">' +
            '<span class="issue-num">' + (idx + 1) + '</span>' +
            '<span class="issue-code">[' + escHtml(iss.code) + ']</span>' +
            '<span class="issue-km">' + kmStr + '</span>' +
            linksHtml +
          '</div>' +
          '<div class="issue-msg">' + escHtml(iss.message) + '</div>' +
        '</div>'
      );
    });
    if (htmlParts.length === 0) {
      list.innerHTML = '<div style="padding:20px;text-align:center;color:#94a3b8;font-size:13px">No issues match this filter.</div>';
      return;
    }
    list.innerHTML = htmlParts.join('');
    list.querySelectorAll('.issue-card').forEach(card => {
      const idx = Number(card.dataset.idx);
      if (markers.has(idx)) {
        card.addEventListener('click', () => selectIssue(idx, true));
      }
    });
  }

  renderFilters();
  renderIssues();

  // Interactive Elevation Profile Canvas
  const elev = data.elevation || [];
  if (elev.length >= 2) {
    const wrap = document.getElementById('elev-wrap');
    const canvas = document.getElementById('elev-canvas');
    const hoverLbl = document.getElementById('elev-hover');
    wrap.style.display = 'block';
    map.invalidateSize();

    const maxKm = elev[elev.length - 1].km || 1;
    let minE = Infinity, maxE = -Infinity;
    for (const p of elev) {
      if (p.ele < minE) minE = p.ele;
      if (p.ele > maxE) maxE = p.ele;
    }
    if (maxE - minE < 10) { maxE = minE + 10; }
    const padE = (maxE - minE) * 0.1;
    minE -= padE; maxE += padE;

    let hoverMarker = null;

    function drawElev(hoverIdx) {
      const dpr = window.devicePixelRatio || 1;
      const rect = canvas.getBoundingClientRect();
      const W = Math.max(200, Math.floor(rect.width));
      const H = Math.max(60, Math.floor(rect.height));
      if (canvas.width !== W * dpr || canvas.height !== H * dpr) {
        canvas.width = W * dpr;
        canvas.height = H * dpr;
      }
      const ctx = canvas.getContext('2d');
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, W, H);

      const padL = 42, padR = 12, padT = 8, padB = 18;
      const plotW = W - padL - padR;
      const plotH = H - padT - padB;
      const xOf = km => padL + (km / maxKm) * plotW;
      const yOf = e => padT + (1 - (e - minE) / (maxE - minE)) * plotH;

      // Grid lines
      ctx.strokeStyle = 'rgba(148,163,184,0.16)';
      ctx.lineWidth = 1;
      ctx.fillStyle = '#94a3b8';
      ctx.font = '10px ui-monospace, Menlo, monospace';
      for (let g = 0; g <= 2; g++) {
        const eVal = minE + (g / 2) * (maxE - minE);
        const y = yOf(eVal);
        ctx.beginPath(); ctx.moveTo(padL, y); ctx.lineTo(W - padR, y); ctx.stroke();
        ctx.fillText(Math.round(eVal) + 'm', 4, y + 3);
      }
      for (let g = 0; g <= 4; g++) {
        const kmVal = (g / 4) * maxKm;
        const x = xOf(kmVal);
        ctx.fillText(kmVal.toFixed(0) + 'k', Math.min(W - 26, Math.max(padL, x - 8)), H - 4);
      }

      // Fill area
      const grad = ctx.createLinearGradient(0, padT, 0, padT + plotH);
      grad.addColorStop(0, 'rgba(56, 189, 248, 0.35)');
      grad.addColorStop(1, 'rgba(56, 189, 248, 0.02)');
      ctx.beginPath();
      ctx.moveTo(xOf(elev[0].km), padT + plotH);
      for (const p of elev) ctx.lineTo(xOf(p.km), yOf(p.ele));
      ctx.lineTo(xOf(elev[elev.length - 1].km), padT + plotH);
      ctx.closePath();
      ctx.fillStyle = grad;
      ctx.fill();

      // Stroke profile line
      ctx.beginPath();
      elev.forEach((p, i) => {
        if (i === 0) ctx.moveTo(xOf(p.km), yOf(p.ele));
        else ctx.lineTo(xOf(p.km), yOf(p.ele));
      });
      ctx.strokeStyle = '#38bdf8';
      ctx.lineWidth = 1.75;
      ctx.stroke();

      // Plot issue markers along profile
      issues.forEach(iss => {
        if (typeof iss.distance_km !== 'number') return;
        const x = xOf(Math.min(maxKm, Math.max(0, iss.distance_km)));
        ctx.strokeStyle = iss.severity === 'error' ? '#ef4444' : (iss.severity === 'warning' ? 'rgba(245,158,11,0.75)' : 'rgba(56,189,248,0.6)');
        ctx.lineWidth = 1.5;
        ctx.beginPath(); ctx.moveTo(x, padT); ctx.lineTo(x, padT + plotH); ctx.stroke();
      });

      // Hover crosshair
      if (typeof hoverIdx === 'number' && hoverIdx >= 0 && hoverIdx < elev.length) {
        const hp = elev[hoverIdx];
        const hx = xOf(hp.km);
        const hy = yOf(hp.ele);
        ctx.strokeStyle = '#f8fafc';
        ctx.lineWidth = 1;
        ctx.beginPath(); ctx.moveTo(hx, padT); ctx.lineTo(hx, padT + plotH); ctx.stroke();
        ctx.fillStyle = '#f8fafc';
        ctx.beginPath(); ctx.arc(hx, hy, 4, 0, Math.PI * 2); ctx.fill();
      }
    }

    function idxFromClientX(clientX) {
      const rect = canvas.getBoundingClientRect();
      const padL = 42, padR = 12;
      const t = Math.min(1, Math.max(0, (clientX - rect.left - padL) / Math.max(1, rect.width - padL - padR)));
      const targetKm = t * maxKm;
      let lo = 0, hi = elev.length - 1;
      while (lo < hi) {
        const mid = (lo + hi) >> 1;
        if (elev[mid].km < targetKm) lo = mid + 1; else hi = mid;
      }
      return lo;
    }

    canvas.addEventListener('mousemove', e => {
      const idx = idxFromClientX(e.clientX);
      const hp = elev[idx];
      hoverLbl.textContent = 'km ' + hp.km.toFixed(1) + ' · ' + Math.round(hp.ele) + ' m';
      drawElev(idx);
      if (!hoverMarker) {
        hoverMarker = L.circleMarker([hp.lat, hp.lon], {
          radius: 7, color: '#0f172a', weight: 2, fillColor: '#f8fafc', fillOpacity: 1
        }).addTo(map);
      } else {
        hoverMarker.setLatLng([hp.lat, hp.lon]);
      }
    });
    canvas.addEventListener('mouseleave', () => {
      hoverLbl.textContent = '';
      drawElev(-1);
      if (hoverMarker) { map.removeLayer(hoverMarker); hoverMarker = null; }
    });
    canvas.addEventListener('click', e => {
      const idx = idxFromClientX(e.clientX);
      const hp = elev[idx];
      map.flyTo([hp.lat, hp.lon], Math.max(map.getZoom(), 15), { duration: 0.4 });
    });

    window.addEventListener('resize', () => drawElev(-1));
    drawElev(-1);
  }
})();
</script>
</body>
</html>
`
