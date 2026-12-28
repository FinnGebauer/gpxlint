package ops

import (
	"fmt"
	"math"
	"strings"

	"github.com/finngebauer/gpxlint/internal/gpx"
)

// MergeOptions configures GPX document merging.
type MergeOptions struct {
	Name          string // Track name for merged output
	SingleSegment bool   // Join all points sequentially into one continuous <trkseg>
}

// Merge combines multiple GPX documents in order into a single Document.
func Merge(docs []*gpx.Document, opts MergeOptions) (*gpx.Document, error) {
	if len(docs) == 0 {
		return nil, fmt.Errorf("merge requires at least one GPX document")
	}

	name := strings.TrimSpace(opts.Name)
	var segments []gpx.Segment
	var waypoints []gpx.Point
	seenWpt := make(map[string]bool)

	for _, doc := range docs {
		if doc == nil {
			continue
		}
		if name == "" && doc.Metadata != nil && strings.TrimSpace(doc.Metadata.Name) != "" {
			name = strings.TrimSpace(doc.Metadata.Name)
		}
		for _, w := range doc.Waypoints {
			key := fmt.Sprintf("%.5f,%.5f,%s", w.Lat, w.Lon, strings.TrimSpace(w.Name))
			if !seenWpt[key] {
				seenWpt[key] = true
				waypoints = append(waypoints, w.Clone())
			}
		}
		for _, trk := range doc.Tracks {
			if name == "" && strings.TrimSpace(trk.Name) != "" {
				name = strings.TrimSpace(trk.Name)
			}
			for _, seg := range trk.Segments {
				if len(seg.Points) == 0 {
					continue
				}
				cloned := make([]gpx.Point, len(seg.Points))
				for i, p := range seg.Points {
					cloned[i] = p.Clone()
				}
				segments = append(segments, gpx.Segment{Points: cloned})
			}
		}
		for _, rte := range doc.Routes {
			if len(rte.Points) == 0 {
				continue
			}
			if name == "" && strings.TrimSpace(rte.Name) != "" {
				name = strings.TrimSpace(rte.Name)
			}
			cloned := make([]gpx.Point, len(rte.Points))
			for i, p := range rte.Points {
				cloned[i] = p.Clone()
			}
			segments = append(segments, gpx.Segment{Points: cloned})
		}
	}

	if len(segments) == 0 {
		return nil, fmt.Errorf("no trackpoints or routepoints found in input files")
	}
	if name == "" {
		name = "Merged Route"
	}

	if opts.SingleSegment && len(segments) > 1 {
		var combined []gpx.Point
		for _, seg := range segments {
			for _, p := range seg.Points {
				if len(combined) > 0 && gpx.Dist(combined[len(combined)-1], p) < 0.1 {
					continue
				}
				combined = append(combined, p)
			}
		}
		segments = []gpx.Segment{{Points: combined}}
	}

	return &gpx.Document{
		Version:   "1.1",
		Creator:   "gpxlint",
		Metadata:  &gpx.Metadata{Name: name},
		Waypoints: waypoints,
		Tracks: []gpx.Track{
			{
				Name:     name,
				Segments: segments,
			},
		},
	}, nil
}

// SplitOptions configures distance-based GPX splitting.
type SplitOptions struct {
	EveryKm float64 // Split every N km (mutually exclusive with Parts)
	Parts   int     // Split into N equal-distance parts (mutually exclusive with EveryKm)
}

// SplitPart holds one resulting document slice and its distance in km.
type SplitPart struct {
	Index      int
	Doc        *gpx.Document
	DistanceKm float64
	Points     int
}

// Split divides a GPX document sequentially along cumulative distance into multiple parts.
func Split(doc *gpx.Document, opts SplitOptions) ([]SplitPart, error) {
	if opts.EveryKm > 0 && opts.Parts > 0 {
		return nil, fmt.Errorf("specify either --every or --parts, not both")
	}
	if opts.EveryKm <= 0 && opts.Parts <= 0 {
		return nil, fmt.Errorf("specify --every <km> or --parts <N>")
	}
	if opts.Parts == 1 {
		stats := gpx.ComputeStats(doc)
		return []SplitPart{{Index: 1, Doc: doc.Clone(), DistanceKm: stats.DistanceKm, Points: doc.TotalPoints()}}, nil
	}

	// Flatten all points sequentially
	var allPts []gpx.Point
	baseName := ""
	if doc.Metadata != nil && strings.TrimSpace(doc.Metadata.Name) != "" {
		baseName = strings.TrimSpace(doc.Metadata.Name)
	}
	for _, trk := range doc.Tracks {
		if baseName == "" && strings.TrimSpace(trk.Name) != "" {
			baseName = strings.TrimSpace(trk.Name)
		}
		for _, seg := range trk.Segments {
			for _, p := range seg.Points {
				allPts = append(allPts, p.Clone())
			}
		}
	}
	for _, rte := range doc.Routes {
		if baseName == "" && strings.TrimSpace(rte.Name) != "" {
			baseName = strings.TrimSpace(rte.Name)
		}
		for _, p := range rte.Points {
			allPts = append(allPts, p.Clone())
		}
	}
	if len(allPts) < 2 {
		return nil, fmt.Errorf("need at least 2 points to split")
	}
	if baseName == "" {
		baseName = "Route"
	}

	cum := gpx.CumulativeDistances(allPts)
	totalM := cum[len(cum)-1]
	if totalM <= 0 {
		return nil, fmt.Errorf("route has zero length")
	}

	var stepM float64
	var targetParts int
	if opts.Parts > 0 {
		targetParts = opts.Parts
		stepM = totalM / float64(targetParts)
	} else {
		stepM = opts.EveryKm * 1000.0
		targetParts = int(math.Ceil(totalM / stepM))
		if targetParts < 1 {
			targetParts = 1
		}
	}

	var parts []SplitPart
	curPts := []gpx.Point{allPts[0].Clone()}
	partIdx := 1
	nextBoundaryM := stepM

	flushPart := func() {
		if len(curPts) < 2 {
			return
		}
		partName := fmt.Sprintf("%s (Part %d)", baseName, partIdx)
		partDoc := &gpx.Document{
			Version:   "1.1",
			Creator:   "gpxlint",
			Metadata:  &gpx.Metadata{Name: partName},
			Waypoints: filterNearbyWaypoints(doc.Waypoints, curPts, 2000.0),
			Tracks: []gpx.Track{
				{
					Name:     partName,
					Segments: []gpx.Segment{{Points: curPts}},
				},
			},
		}
		partCum := gpx.CumulativeDistances(curPts)
		parts = append(parts, SplitPart{
			Index:      partIdx,
			Doc:        partDoc,
			DistanceKm: partCum[len(partCum)-1] / 1000.0,
			Points:     len(curPts),
		})
		partIdx++
	}

	for i := 1; i < len(allPts); i++ {
		prevM, curM := cum[i-1], cum[i]
		prevPt, curPt := allPts[i-1], allPts[i]

		// Handle segments that cross one or more split boundaries
		for partIdx < targetParts && curM >= nextBoundaryM && curM > prevM {
			frac := (nextBoundaryM - prevM) / (curM - prevM)
			if frac < 0 {
				frac = 0
			} else if frac > 1 {
				frac = 1
			}
			cutPt := interpolatePoint(prevPt, curPt, frac)
			if gpx.Dist(curPts[len(curPts)-1], cutPt) >= 0.1 {
				curPts = append(curPts, cutPt.Clone())
			}
			flushPart()
			curPts = []gpx.Point{cutPt.Clone()}
			nextBoundaryM = float64(partIdx) * stepM
		}

		if gpx.Dist(curPts[len(curPts)-1], curPt) >= 0.1 || i == len(allPts)-1 {
			curPts = append(curPts, curPt.Clone())
		}
	}
	flushPart()

	return parts, nil
}

func interpolatePoint(a, b gpx.Point, t float64) gpx.Point {
	p := gpx.Point{
		Lat: a.Lat + t*(b.Lat-a.Lat),
		Lon: a.Lon + t*(b.Lon-a.Lon),
	}
	if a.Ele != nil && b.Ele != nil {
		e := *a.Ele + t*(*b.Ele-*a.Ele)
		p.Ele = &e
	} else if a.Ele != nil {
		e := *a.Ele
		p.Ele = &e
	} else if b.Ele != nil {
		e := *b.Ele
		p.Ele = &e
	}
	return p
}

func filterNearbyWaypoints(wpts []gpx.Point, pts []gpx.Point, maxDistM float64) []gpx.Point {
	if len(wpts) == 0 || len(pts) == 0 {
		return nil
	}
	var out []gpx.Point
	for _, w := range wpts {
		for _, p := range pts {
			if gpx.Dist(w, p) <= maxDistM {
				out = append(out, w.Clone())
				break
			}
		}
	}
	return out
}

// Reverse returns a copy of doc with all tracks, segments, and routes reversed in direction.
// Per-point timestamps are cleared so reversed tracks don't violate clock monotonicity.
func Reverse(doc *gpx.Document) (*gpx.Document, int) {
	out := doc.Clone()
	timestampsCleared := 0

	reversePts := func(pts []gpx.Point) {
		for i, j := 0, len(pts)-1; i < j; i, j = i+1, j-1 {
			pts[i], pts[j] = pts[j], pts[i]
		}
		for i := range pts {
			if pts[i].Time != "" {
				pts[i].Time = ""
				timestampsCleared++
			}
		}
	}

	// Reverse tracks order, segments within each track, and points within each segment
	for i, j := 0, len(out.Tracks)-1; i < j; i, j = i+1, j-1 {
		out.Tracks[i], out.Tracks[j] = out.Tracks[j], out.Tracks[i]
	}
	for ti := range out.Tracks {
		segs := out.Tracks[ti].Segments
		for i, j := 0, len(segs)-1; i < j; i, j = i+1, j-1 {
			segs[i], segs[j] = segs[j], segs[i]
		}
		for si := range segs {
			reversePts(segs[si].Points)
		}
	}

	// Reverse routes order and routepoints
	for i, j := 0, len(out.Routes)-1; i < j; i, j = i+1, j-1 {
		out.Routes[i], out.Routes[j] = out.Routes[j], out.Routes[i]
	}
	for ri := range out.Routes {
		reversePts(out.Routes[ri].Points)
	}

	return out, timestampsCleared
}
