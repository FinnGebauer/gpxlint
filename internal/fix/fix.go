package fix

import (
	"math"

	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
)

// Options controls which fixes are applied to a GPX document.
type Options struct {
	Target          string  // generic, komoot, garmin, suunto
	MaxPoints       int     // Override target max points if > 0
	SimplifyMeters  float64 // Explicit RDP epsilon in meters if > 0
	KeepSpurs       bool    // Skip W001 spur removal
	KeepTeleports   bool    // Skip W002 GPS teleport spike removal
	KeepEleSpikes   bool    // Skip W003 elevation spike repair
	KeepDuplicates  bool    // Skip W004 consecutive duplicate removal
	StripExtensions bool    // Strip <extensions> and per-point <time> (W007)
	TrimPrivacyM    float64 // Trim N meters from start and end of tracks/routes
	MinSpurApexM    float64 // Minimum spur apex distance in meters (default 35m)
}

// DefaultOptions returns sensible default fix options.
func DefaultOptions() Options {
	return Options{
		Target: "generic",
	}
}

// Summary reports all modifications performed by Apply.
type Summary struct {
	PointsBefore       int     `json:"points_before"`
	PointsAfter        int     `json:"points_after"`
	DuplicatesRemoved  int     `json:"duplicates_removed"`
	TeleportsRemoved   int     `json:"teleports_removed"`
	SpursRemoved       int     `json:"spurs_removed"`
	SpurPointsRemoved  int     `json:"spur_points_removed"`
	EleSpikesFixed     int     `json:"elevation_spikes_fixed"`
	EleMissingFilled   int     `json:"elevation_missing_filled"`
	ExtensionsStripped int     `json:"extensions_stripped"`
	PrivacyTrimmedPts  int     `json:"privacy_trimmed_points"`
	Simplified         bool    `json:"simplified"`
	SimplifyEpsilonM   float64 `json:"simplify_epsilon_meters,omitempty"`
}

// Apply returns a cleaned copy of doc along with a Summary of changes.
func Apply(doc *gpx.Document, opts Options) (*gpx.Document, Summary, error) {
	preset, err := lint.GetTargetPreset(opts.Target)
	if err != nil {
		return nil, Summary{}, err
	}

	out := doc.Clone()
	sum := Summary{
		PointsBefore: doc.TotalPoints(),
	}

	lintOpts := lint.DefaultOptions()
	lintOpts.Target = preset.Name
	lintOpts.Waypoints = out.Waypoints
	if opts.MinSpurApexM > 0 {
		lintOpts.MinSpurApexM = opts.MinSpurApexM
	}

	maxPts := preset.MaxPoints
	if opts.MaxPoints > 0 {
		maxPts = opts.MaxPoints
	}

	// Count total sequences to allocate proportional max-point budgets if multiple segments exist
	seqCount := 0
	for _, trk := range out.Tracks {
		for _, seg := range trk.Segments {
			if len(seg.Points) > 0 {
				seqCount++
			}
		}
	}
	for _, rte := range out.Routes {
		if len(rte.Points) > 0 {
			seqCount++
		}
	}

	fixSeq := func(pts []gpx.Point) []gpx.Point {
		if len(pts) == 0 {
			return pts
		}

		// 1. Remove consecutive duplicates (< 0.1m)
		if !opts.KeepDuplicates {
			var removed int
			pts, removed = removeDuplicates(pts)
			sum.DuplicatesRemoved += removed
		}

		// 2. Remove single-point GPS teleport spikes
		if !opts.KeepTeleports {
			var removed int
			pts, removed = removeTeleports(pts)
			sum.TeleportsRemoved += removed
		}

		// 3. Snip accidental out-and-back spurs (single pass matching `check`, protecting
		// intentional long out-and-backs and waypoint detours)
		if !opts.KeepSpurs {
			cum := gpx.CumulativeDistances(pts)
			total := 0.0
			if len(cum) > 0 {
				total = cum[len(cum)-1]
			}
			if spurs := lint.DetectSpurs(pts, cum, total, lintOpts); len(spurs) > 0 {
				var ptsRemoved int
				pts, ptsRemoved = removeSpurs(pts, spurs)
				sum.SpursRemoved += len(spurs)
				sum.SpurPointsRemoved += ptsRemoved
			}
		}

		// Clean any duplicate points created at the weld after teleport/spur removal
		if !opts.KeepDuplicates && (sum.TeleportsRemoved > 0 || sum.SpursRemoved > 0) {
			var weldDups int
			pts, weldDups = removeDuplicates(pts)
			sum.DuplicatesRemoved += weldDups
		}

		// 4. Repair missing elevation & elevation spikes
		if !opts.KeepEleSpikes {
			filled, fixed := repairElevation(pts)
			sum.EleMissingFilled += filled
			sum.EleSpikesFixed += fixed
		}

		// 5. Optional privacy trim at start & end
		if opts.TrimPrivacyM > 0 {
			var trimmed int
			pts, trimmed = trimEnds(pts, opts.TrimPrivacyM)
			sum.PrivacyTrimmedPts += trimmed
		}

		// 6. Optional strip extensions & per-point timestamps
		if opts.StripExtensions {
			for i := range pts {
				if pts[i].Extensions != nil || pts[i].Time != "" {
					sum.ExtensionsStripped++
					pts[i].Extensions = nil
					pts[i].Time = ""
				}
			}
		}

		// 7. Simplify if explicit epsilon or over target point budget
		seqBudget := maxPts
		if seqCount > 1 && maxPts > 0 {
			seqBudget = maxPts / seqCount
			if seqBudget < 20 {
				seqBudget = 20
			}
		}
		if opts.SimplifyMeters > 0 {
			pts = gpx.SimplifyRDP(pts, opts.SimplifyMeters)
			sum.Simplified = true
			sum.SimplifyEpsilonM = opts.SimplifyMeters
		} else if seqBudget > 0 && len(pts) > seqBudget {
			var eps float64
			pts, eps = gpx.SimplifyToMaxPoints(pts, seqBudget, preset.DefaultEpsilonM*0.5)
			sum.Simplified = true
			sum.SimplifyEpsilonM = math.Round(eps*10) / 10
		}

		return pts
	}

	for ti := range out.Tracks {
		if opts.StripExtensions {
			out.Tracks[ti].Extensions = nil
		}
		for si := range out.Tracks[ti].Segments {
			out.Tracks[ti].Segments[si].Points = fixSeq(out.Tracks[ti].Segments[si].Points)
		}
	}
	for ri := range out.Routes {
		if opts.StripExtensions {
			out.Routes[ri].Extensions = nil
		}
		out.Routes[ri].Points = fixSeq(out.Routes[ri].Points)
	}
	if opts.StripExtensions {
		out.Extensions = nil
	}

	sum.PointsAfter = out.TotalPoints()
	return out, sum, nil
}

func removeDuplicates(pts []gpx.Point) ([]gpx.Point, int) {
	if len(pts) <= 1 {
		return pts, 0
	}
	out := make([]gpx.Point, 0, len(pts))
	out = append(out, pts[0])
	removed := 0
	for i := 1; i < len(pts); i++ {
		if gpx.Dist(out[len(out)-1], pts[i]) < 0.1 {
			removed++
			continue
		}
		out = append(out, pts[i])
	}
	return out, removed
}

func removeTeleports(pts []gpx.Point) ([]gpx.Point, int) {
	if len(pts) < 3 {
		return pts, 0
	}
	out := make([]gpx.Point, 0, len(pts))
	out = append(out, pts[0])
	removed := 0
	for i := 1; i < len(pts)-1; i++ {
		prev := out[len(out)-1]
		cur := pts[i]
		next := pts[i+1]
		dPrev := gpx.Dist(prev, cur)
		dNext := gpx.Dist(cur, next)
		dBridge := gpx.Dist(prev, next)
		if dPrev > 150 && dNext > 150 && dBridge < 0.25*(dPrev+dNext) {
			removed++
			continue
		}
		out = append(out, cur)
	}
	out = append(out, pts[len(pts)-1])
	return out, removed
}

func removeSpurs(pts []gpx.Point, spurs []lint.Spur) ([]gpx.Point, int) {
	drop := make([]bool, len(pts))
	removed := 0
	for _, sp := range spurs {
		for idx := sp.Start + 1; idx < sp.End; idx++ {
			if !drop[idx] {
				drop[idx] = true
				removed++
			}
		}
	}
	out := make([]gpx.Point, 0, len(pts)-removed)
	for i, p := range pts {
		if !drop[i] {
			out = append(out, p)
		}
	}
	return out, removed
}

func repairElevation(pts []gpx.Point) (missingFilled, spikesFixed int) {
	n := len(pts)
	if n == 0 {
		return 0, 0
	}

	// Step 0: Clear physically impossible sentinel elevations (< -500m or > 9000m, e.g. 9999m)
	// and multi-point vertical cliff plateaus so Step A interpolates them cleanly.
	hadMissing := make([]bool, n)
	for i := range pts {
		if pts[i].Ele == nil {
			hadMissing[i] = true
		} else if math.IsNaN(*pts[i].Ele) || *pts[i].Ele < -500.0 || *pts[i].Ele > 9000.0 {
			pts[i].Ele = nil
			spikesFixed++
		}
	}
	for i := 0; i < n-2; i++ {
		if pts[i].Ele == nil || pts[i+1].Ele == nil {
			continue
		}
		eBase := *pts[i].Ele
		eNext := *pts[i+1].Ele
		dStep := math.Max(gpx.Dist(pts[i], pts[i+1]), 1.0)
		jump := eNext - eBase
		if math.Abs(jump) < 40.0 || math.Abs(jump)/dStep < 1.2 {
			continue
		}
		maxLook := i + 26
		if maxLook >= n {
			maxLook = n - 1
		}
		peakDelta := jump
		for k := i + 2; k <= maxLook; k++ {
			if pts[k].Ele == nil {
				continue
			}
			ek := *pts[k].Ele
			if math.Abs(ek-eBase) < 0.35*math.Abs(peakDelta) && math.Abs(ek-eBase) < 40.0 {
				if k > i+2 {
					for m := i + 1; m < k; m++ {
						if pts[m].Ele != nil {
							pts[m].Ele = nil
							spikesFixed++
						}
					}
					i = k - 1
				}
				break
			}
			if math.Abs(ek-eBase) > math.Abs(peakDelta) {
				peakDelta = ek - eBase
			}
		}
	}

	// Count valid elevations remaining
	validCount := 0
	for _, p := range pts {
		if p.Ele != nil {
			validCount++
		}
	}
	if validCount == 0 {
		return 0, spikesFixed
	}

	// Step A: Fill missing (and cleared corrupt) <ele> values by linear interpolation
	if validCount < n {
		cum := gpx.CumulativeDistances(pts)
		for i := 0; i < n; i++ {
			if pts[i].Ele != nil {
				continue
			}
			prevIdx, nextIdx := -1, -1
			for p := i - 1; p >= 0; p-- {
				if pts[p].Ele != nil {
					prevIdx = p
					break
				}
			}
			for q := i + 1; q < n; q++ {
				if pts[q].Ele != nil {
					nextIdx = q
					break
				}
			}
			var val float64
			switch {
			case prevIdx >= 0 && nextIdx >= 0:
				span := cum[nextIdx] - cum[prevIdx]
				ratio := 0.5
				if span > 0 {
					ratio = (cum[i] - cum[prevIdx]) / span
				}
				val = *pts[prevIdx].Ele + ratio*(*pts[nextIdx].Ele-*pts[prevIdx].Ele)
			case prevIdx >= 0:
				val = *pts[prevIdx].Ele
			case nextIdx >= 0:
				val = *pts[nextIdx].Ele
			}
			v := math.Round(val*10) / 10
			pts[i].Ele = &v
			if hadMissing[i] {
				missingFilled++
			}
		}
	}

	// Step B: Fix single-point elevation spikes
	for i := 1; i < n-1; i++ {
		if pts[i-1].Ele == nil || pts[i].Ele == nil || pts[i+1].Ele == nil {
			continue
		}
		ePrev, eCur, eNext := *pts[i-1].Ele, *pts[i].Ele, *pts[i+1].Ele
		dPrev := gpx.Dist(pts[i-1], pts[i])
		dNext := gpx.Dist(pts[i], pts[i+1])
		ratio := 0.5
		if dPrev+dNext > 0 {
			ratio = dPrev / (dPrev + dNext)
		}
		interp := ePrev + ratio*(eNext-ePrev)
		delta := eCur - interp
		jumpPrev := eCur - ePrev
		jumpNext := eCur - eNext
		if math.Abs(delta) >= 15.0 && ((jumpPrev >= 15.0 && jumpNext >= 15.0) || (jumpPrev <= -15.0 && jumpNext <= -15.0)) {
			v := math.Round(interp*10) / 10
			pts[i].Ele = &v
			spikesFixed++
		}
	}
	return missingFilled, spikesFixed
}

func trimEnds(pts []gpx.Point, meters float64) ([]gpx.Point, int) {
	if len(pts) < 4 || meters <= 0 {
		return pts, 0
	}
	cum := gpx.CumulativeDistances(pts)
	total := cum[len(cum)-1]
	if total <= 2*meters+50 {
		return pts, 0
	}

	start := 0
	for start < len(pts)-2 && cum[start] < meters {
		start++
	}
	end := len(pts) - 1
	for end > start+1 && (total-cum[end]) < meters {
		end--
	}
	trimmed := start + (len(pts) - 1 - end)
	return pts[start : end+1], trimmed
}
