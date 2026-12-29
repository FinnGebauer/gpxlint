package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/finngebauer/gpxlint/internal/fix"
	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
	"github.com/finngebauer/gpxlint/internal/ops"
	"github.com/finngebauer/gpxlint/internal/osm"
	"github.com/finngebauer/gpxlint/internal/view"
)

var version = "0.3.0-dev"

const (
	ansiReset  = "\033[0m"
	ansiBold   = "\033[1m"
	ansiDim    = "\033[2m"
	ansiRed    = "\033[31m"
	ansiGreen  = "\033[32m"
	ansiYellow = "\033[33m"
	ansiCyan   = "\033[36m"
)

func useColor(w *os.File) bool {
	if os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	fi, err := w.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func paint(color bool, code, s string) string {
	if !color {
		return s
	}
	return code + s + ansiReset
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	if len(args) == 0 {
		printUsage()
		return 2
	}

	switch args[0] {
	case "check", "lint":
		return runCheck(args[1:])
	case "fix", "clean":
		return runFix(args[1:])
	case "view", "map", "inspect":
		return runView(args[1:])
	case "merge", "join":
		return runMerge(args[1:])
	case "split":
		return runSplit(args[1:])
	case "reverse", "rev":
		return runReverse(args[1:])
	case "stats", "info":
		return runStats(args[1:])
	case "rules":
		return runRules(args[1:])
	case "version", "-v", "--version":
		fmt.Printf("gpxlint %s\n", version)
		return 0
	case "help", "-h", "--help":
		printUsage()
		return 0
	default:
		// Convenience: allow `gpxlint route.gpx` as shorthand for `gpxlint check route.gpx`
		if strings.HasSuffix(strings.ToLower(args[0]), ".gpx") || args[0] == "-" {
			return runCheck(args)
		}
		fmt.Fprintf(os.Stderr, "gpxlint: unknown command %q\n\n", args[0])
		printUsage()
		return 2
	}
}

func printUsage() {
	fmt.Print(`gpxlint — a fast, zero-dependency semantic linter, OSM auditor, and fixer for GPX routes

Usage:
  gpxlint check   <file...|-> [flags]  Audit one or more GPX routes for geometry, device & OSM issues
  gpxlint fix     <file|->    [flags]  Auto-fix spurs, spikes, duplicates & simplify tracks
  gpxlint view    <file|->    [flags]  Generate an interactive HTML map & issue inspector
  gpxlint stats   <file...|-> [flags]  Print distance, smoothed elevation, point & surface summary
  gpxlint merge   <files...>  [flags]  Merge multiple GPX files in order into one route
  gpxlint split   <file|->    [flags]  Split a route by distance (--every km) or equal --parts
  gpxlint reverse <file|->    [flags]  Reverse track/route direction (clears timestamps)
  gpxlint rules   [--json]             List all built-in lint rules
  gpxlint version                      Print version

Examples:
  gpxlint check routes/*.gpx --target komoot --ignore W007
  gpxlint check route.gpx --osm --profile gravel --links
  gpxlint view  route.gpx --osm --open
  gpxlint fix   route.gpx --target komoot --strip-extensions --trim-privacy 300 -o share.gpx
  gpxlint merge day1.gpx day2.gpx --single-segment -o trip.gpx
  gpxlint split trip.gpx --every 100 -o day
  gpxlint reverse route.gpx -o reversed.gpx
  cat route.gpx | gpxlint fix - > clean.gpx
`)
}

func readInput(path string) (*gpx.Document, string, error) {
	if path == "" || path == "-" {
		doc, err := gpx.Read(os.Stdin)
		return doc, "<stdin>", err
	}
	doc, err := gpx.ReadFile(path)
	return doc, path, err
}

func expandInputPaths(args []string) ([]string, error) {
	if len(args) == 0 {
		return nil, nil
	}
	var paths []string
	for _, a := range args {
		if a != "-" && strings.ContainsAny(a, "*?[") {
			matches, err := filepath.Glob(a)
			if err != nil {
				return nil, fmt.Errorf("invalid glob %q: %w", a, err)
			}
			if len(matches) == 0 {
				return nil, fmt.Errorf("no files matched %q", a)
			}
			paths = append(paths, matches...)
		} else {
			paths = append(paths, a)
		}
	}
	return paths, nil
}

func runCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	target := fs.String("target", "generic", "Target device/platform preset: generic, komoot, garmin, suunto")
	minSpur := fs.Float64("min-spur", 35, "Minimum out-and-back spur length in meters")
	ignoreStr := fs.String("ignore", "", "Comma-separated rule codes to suppress (e.g. W007,W010)")
	useOSM := fs.Bool("osm", false, "Audit route surfaces & access against OpenStreetMap (Overpass API)")
	profileStr := fs.String("profile", "", "Activity profile for --osm: road, gravel (default), mtb, run")
	osmEndpoint := fs.String("osm-endpoint", "", "Custom Overpass API interpreter URL (overrides GPXLINT_OVERPASS_URL)")
	noCache := fs.Bool("no-cache", false, "Bypass local Overpass disk cache")
	links := fs.Bool("links", false, "Print clickable OpenStreetMap URLs for each spatial issue")
	htmlOut := fs.String("html", "", "Write interactive HTML map & issue report to file (single file only)")
	jsonOut := fs.Bool("json", false, "Output report as JSON")
	strict := fs.Bool("strict", false, "Exit with code 1 on info-level findings too")
	quiet := fs.Bool("quiet", false, "Suppress human-readable output (exit code only)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint check <file...|-> [--target generic|komoot|garmin|suunto] [--ignore W007,W010] [--osm] [--profile road|gravel|mtb|run] [--links] [--html report.html] [--min-spur 35] [--json] [--strict] [--quiet]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}

	var paths []string
	if fs.NArg() > 0 {
		var err error
		paths, err = expandInputPaths(fs.Args())
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	} else if !isTTY(os.Stdin) {
		paths = []string{"-"}
	} else {
		fs.Usage()
		return 2
	}

	if *htmlOut != "" && len(paths) > 1 {
		fmt.Fprintln(os.Stderr, "gpxlint: --html can only be used with a single input file")
		return 2
	}

	// Passing --profile explicitly implies --osm
	enableOSM := *useOSM || strings.TrimSpace(*profileStr) != ""
	var profile osm.Profile
	if enableOSM {
		var err error
		profile, err = osm.ParseProfile(*profileStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	}

	ignoreMap := lint.ParseIgnoreList(*ignoreStr)
	var client *osm.Client
	if enableOSM {
		client = osm.NewClient(*osmEndpoint, *noCache)
	}

	reports := make([]*lint.Report, 0, len(paths))
	anyProblems := false
	colorOut := useColor(os.Stdout)

	for i, path := range paths {
		doc, name, err := readInput(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}

		opts := lint.DefaultOptions()
		opts.Target = *target
		opts.Ignore = ignoreMap
		if *minSpur > 0 {
			opts.MinSpurApexM = *minSpur
		}

		if enableOSM && doc.TotalPoints() >= 2 {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			netData, err := client.FetchForDocument(ctx, doc)
			cancel()
			if err != nil {
				fmt.Fprintf(os.Stderr, "gpxlint: OSM audit failed for %s: %v\n", name, err)
				return 2
			}
			opts.OSMAudit = osm.Audit(doc, netData, profile)
		}

		report, err := lint.Check(doc, name, opts)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
		reports = append(reports, report)
		if report.HasProblems(*strict) {
			anyProblems = true
		}

		if *htmlOut != "" {
			if err := view.WriteHTMLFile(*htmlOut, doc, report); err != nil {
				fmt.Fprintf(os.Stderr, "gpxlint: writing HTML report: %v\n", err)
				return 2
			}
			if !*quiet && !*jsonOut {
				fmt.Fprintf(os.Stderr, "%s Wrote interactive map report → %s\n",
					paint(useColor(os.Stderr), ansiGreen, "✓"), *htmlOut)
			}
		}

		if !*jsonOut && !*quiet {
			if i > 0 {
				fmt.Fprintln(os.Stdout)
			}
			printReport(os.Stdout, report, colorOut, *links)
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if len(reports) == 1 {
			_ = enc.Encode(reports[0])
		} else {
			_ = enc.Encode(reports)
		}
	} else if !*quiet && len(reports) > 1 {
		cleanCount, issueFiles, totalIssues, totalFixable := 0, 0, 0, 0
		for _, r := range reports {
			if len(r.Issues) == 0 {
				cleanCount++
			} else {
				issueFiles++
				totalIssues += len(r.Issues)
				totalFixable += r.FixableCount
			}
		}
		fmt.Fprintf(os.Stdout, "\n%s Checked %d files: %d clean, %d with issues (%d total, %d fixable).\n",
			paint(colorOut, ansiBold, "Summary:"), len(reports), cleanCount, issueFiles, totalIssues, totalFixable)
	}

	if anyProblems {
		return 1
	}
	return 0
}

func runView(args []string) int {
	fs := flag.NewFlagSet("view", flag.ContinueOnError)
	outPath := fs.String("o", "", "Output HTML file path (default: <name>-report.html, or '-' for stdout)")
	openBrowser := fs.Bool("open", false, "Open the generated HTML report in your default browser")
	target := fs.String("target", "generic", "Target device/platform preset: generic, komoot, garmin, suunto")
	minSpur := fs.Float64("min-spur", 35, "Minimum out-and-back spur length in meters")
	ignoreStr := fs.String("ignore", "", "Comma-separated rule codes to suppress (e.g. W007,W010)")
	useOSM := fs.Bool("osm", false, "Audit route surfaces & access against OpenStreetMap (Overpass API)")
	profileStr := fs.String("profile", "", "Activity profile for --osm: road, gravel (default), mtb, run")
	osmEndpoint := fs.String("osm-endpoint", "", "Custom Overpass API interpreter URL (overrides GPXLINT_OVERPASS_URL)")
	noCache := fs.Bool("no-cache", false, "Bypass local Overpass disk cache")
	quiet := fs.Bool("quiet", false, "Suppress status output")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint view <file|-> [-o report.html] [--open] [--ignore W007,W010] [--osm] [--profile road|gravel|mtb|run] [--target generic|komoot|garmin|suunto]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	path := "-"
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	} else if isTTY(os.Stdin) {
		fs.Usage()
		return 2
	}

	enableOSM := *useOSM || strings.TrimSpace(*profileStr) != ""
	var profile osm.Profile
	if enableOSM {
		var err error
		profile, err = osm.ParseProfile(*profileStr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	}

	doc, name, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	opts := lint.DefaultOptions()
	opts.Target = *target
	opts.Ignore = lint.ParseIgnoreList(*ignoreStr)
	if *minSpur > 0 {
		opts.MinSpurApexM = *minSpur
	}
	if enableOSM && doc.TotalPoints() >= 2 {
		client := osm.NewClient(*osmEndpoint, *noCache)
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		netData, err := client.FetchForDocument(ctx, doc)
		cancel()
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: OSM audit failed: %v\n", err)
			return 2
		}
		opts.OSMAudit = osm.Audit(doc, netData, profile)
	}

	report, err := lint.Check(doc, name, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	dest := *outPath
	if dest == "-" {
		if err := view.RenderHTML(os.Stdout, doc, report); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
		return 0
	}
	if dest == "" {
		base := "gpxlint"
		if path != "" && path != "-" {
			b := filepath.Base(path)
			ext := filepath.Ext(b)
			base = strings.TrimSuffix(b, ext)
		}
		dest = base + "-report.html"
	}

	if err := view.WriteHTMLFile(dest, doc, report); err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	if !*quiet {
		c := useColor(os.Stderr)
		fmt.Fprintf(os.Stderr, "%s Wrote interactive route report (%d issue(s)) → %s\n",
			paint(c, ansiGreen, "✓"), len(report.Issues), dest)
	}

	if *openBrowser {
		absPath, err := filepath.Abs(dest)
		if err != nil {
			absPath = dest
		}
		if err := openInBrowser(absPath); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: could not open browser: %v\n", err)
		}
	}
	return 0
}

func openInBrowser(target string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", target).Start()
	case "linux":
		return exec.Command("xdg-open", target).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", target).Start()
	default:
		return fmt.Errorf("unsupported OS %q", runtime.GOOS)
	}
}

func printReport(w io.Writer, r *lint.Report, color, showLinks bool) {
	eleStr := "no <ele>"
	if r.Stats.HasElevation {
		eleStr = fmt.Sprintf("↑ %.0fm · ↓ %.0fm", r.Stats.ElevGainMeters, r.Stats.ElevLossMeters)
	}
	header := fmt.Sprintf("%s · %.1f km · %s · %s pts",
		paint(color, ansiBold, r.File),
		r.Stats.DistanceKm,
		eleStr,
		formatInt(r.Stats.Points),
	)
	var tags []string
	if r.Target != "generic" {
		tags = append(tags, fmt.Sprintf("target: %s", r.Target))
	}
	if r.OSM != nil {
		tags = append(tags, fmt.Sprintf("osm: %s", r.OSM.Profile))
	}
	if len(tags) > 0 {
		header += paint(color, ansiDim, fmt.Sprintf(" [%s]", strings.Join(tags, " · ")))
	}
	fmt.Fprintln(w, header)

	if r.OSM != nil && r.OSM.Surface.TotalMeters > 0 {
		fmt.Fprintf(w, "  %s %s\n",
			paint(color, ansiDim, "Surface:"),
			formatSurfaceLine(r.OSM.Surface),
		)
	}

	if len(r.Issues) == 0 {
		fmt.Fprintln(w, paint(color, ansiGreen, "✓ Clean route — no issues found."))
		return
	}

	fmt.Fprintln(w)
	for _, iss := range r.Issues {
		loc := "file"
		if iss.DistanceKm != nil {
			loc = fmt.Sprintf("km %5.1f", *iss.DistanceKm)
		}
		codeColor := ansiYellow
		switch iss.Severity {
		case lint.SeverityError:
			codeColor = ansiRed
		case lint.SeverityInfo:
			codeColor = ansiCyan
		}
		tag := ""
		if iss.Fixable {
			tag = paint(color, ansiDim, " (fixable)")
		}
		fmt.Fprintf(w, "  %-8s %s %s%s\n",
			paint(color, ansiDim, loc),
			paint(color, codeColor, "["+iss.Code+"]"),
			iss.Message,
			tag,
		)
		if showLinks && iss.Lat != nil && iss.Lon != nil {
			url := fmt.Sprintf("https://www.openstreetmap.org/?mlat=%.5f&mlon=%.5f#map=16/%.5f/%.5f",
				*iss.Lat, *iss.Lon, *iss.Lat, *iss.Lon)
			fmt.Fprintf(w, "           %s\n", paint(color, ansiDim, url))
		}
	}

	fmt.Fprintln(w)
	summary := fmt.Sprintf("Found %d issue(s)", len(r.Issues))
	if r.FixableCount > 0 {
		fileArg := r.File
		if strings.ContainsAny(fileArg, " \t") {
			fileArg = fmt.Sprintf("%q", fileArg)
		}
		summary += fmt.Sprintf(" (%d fixable). Run: gpxlint fix %s", r.FixableCount, fileArg)
		if r.Target != "generic" {
			summary += fmt.Sprintf(" --target %s", r.Target)
		}
		summary += " -o clean.gpx"
	}
	fmt.Fprintln(w, summary)
}

func formatSurfaceLine(s osm.SurfaceSummary) string {
	type bucket struct {
		label  string
		pct    float64
		meters float64
	}
	buckets := []bucket{
		{"paved", s.PavedPct, s.PavedMeters},
		{"firm gravel", s.FirmGravelPct, s.FirmGravelMeters},
		{"rough", s.RoughPct, s.RoughMeters},
		{"ferry", s.FerryPct, s.FerryMeters},
		{"unknown", s.UnknownPct, s.UnknownMeters},
		{"off-network", s.OffNetworkPct, s.OffNetworkMeters},
	}
	var parts []string
	for _, b := range buckets {
		if b.meters < 50 && b.pct < 0.5 {
			continue
		}
		pctStr := fmt.Sprintf("%.0f%%", b.pct)
		if b.pct < 0.5 {
			pctStr = "<1%"
		}
		parts = append(parts, fmt.Sprintf("%s %s (%.1f km)", pctStr, b.label, b.meters/1000.0))
	}
	if len(parts) == 0 {
		return "no matched ways"
	}
	return strings.Join(parts, " · ")
}

func runFix(args []string) int {
	fs := flag.NewFlagSet("fix", flag.ContinueOnError)
	outPath := fs.String("o", "", "Output file path (defaults to stdout)")
	inPlace := fs.Bool("in-place", false, "Overwrite input file in place")
	target := fs.String("target", "generic", "Target preset: generic, komoot, garmin, suunto")
	maxPts := fs.Int("max-points", 0, "Override max point budget for simplification")
	simplify := fs.Float64("simplify", 0, "Explicit elevation-aware RDP epsilon in meters")
	minSpur := fs.Float64("min-spur", 35, "Minimum out-and-back spur length in meters")
	stripExt := fs.Bool("strip-extensions", false, "Strip <extensions> (HR/cadence/power) and per-point <time>")
	trimPrivacy := fs.Float64("trim-privacy", 0, "Trim N meters from start and end of tracks/routes")
	keepSpurs := fs.Bool("keep-spurs", false, "Do not remove out-and-back spurs")
	keepEle := fs.Bool("keep-elevation", false, "Do not repair elevation spikes or missing <ele>")
	jsonOut := fs.Bool("json", false, "Print fix summary as JSON to stderr")
	quiet := fs.Bool("quiet", false, "Suppress summary output on stderr")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint fix <file|-> [-o clean.gpx | --in-place] [flags]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	path := "-"
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	} else if isTTY(os.Stdin) {
		fs.Usage()
		return 2
	}

	if *inPlace && path == "-" {
		fmt.Fprintln(os.Stderr, "gpxlint: --in-place cannot be used with stdin")
		return 2
	}
	if *inPlace && *outPath != "" {
		fmt.Fprintln(os.Stderr, "gpxlint: cannot combine -o and --in-place")
		return 2
	}

	doc, _, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	opts := fix.Options{
		Target:          *target,
		MaxPoints:       *maxPts,
		SimplifyMeters:  *simplify,
		KeepSpurs:       *keepSpurs,
		KeepEleSpikes:   *keepEle,
		StripExtensions: *stripExt,
		TrimPrivacyM:    *trimPrivacy,
		MinSpurApexM:    *minSpur,
	}

	fixed, sum, err := fix.Apply(doc, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	dest := *outPath
	if *inPlace {
		dest = path
	}

	if dest == "" || dest == "-" {
		if err := fixed.Write(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	} else {
		if err := fixed.WriteFile(dest); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stderr)
		enc.SetIndent("", "  ")
		_ = enc.Encode(sum)
	} else if !*quiet {
		printFixSummary(os.Stderr, sum, dest, useColor(os.Stderr))
	}
	return 0
}

func printFixSummary(w io.Writer, s fix.Summary, dest string, color bool) {
	var actions []string
	if s.DuplicatesRemoved > 0 {
		actions = append(actions, fmt.Sprintf("-%d dupes", s.DuplicatesRemoved))
	}
	if s.TeleportsRemoved > 0 {
		actions = append(actions, fmt.Sprintf("-%d teleport spike(s)", s.TeleportsRemoved))
	}
	if s.SpursRemoved > 0 {
		actions = append(actions, fmt.Sprintf("-%d spur(s) (%d pts)", s.SpursRemoved, s.SpurPointsRemoved))
	}
	if s.EleSpikesFixed > 0 {
		actions = append(actions, fmt.Sprintf("fixed %d ele spike(s)", s.EleSpikesFixed))
	}
	if s.EleMissingFilled > 0 {
		actions = append(actions, fmt.Sprintf("filled %d missing <ele>", s.EleMissingFilled))
	}
	if s.PrivacyTrimmedPts > 0 {
		actions = append(actions, fmt.Sprintf("trimmed %d end pts", s.PrivacyTrimmedPts))
	}
	if s.ExtensionsStripped > 0 {
		actions = append(actions, fmt.Sprintf("stripped metadata on %d pts", s.ExtensionsStripped))
	}
	if s.Simplified {
		actions = append(actions, fmt.Sprintf("simplified (ε=%.1fm)", s.SimplifyEpsilonM))
	}

	targetStr := "stdout"
	if dest != "" && dest != "-" {
		targetStr = dest
	}
	detail := "no changes needed"
	if len(actions) > 0 {
		detail = strings.Join(actions, ", ")
	}
	fmt.Fprintf(w, "%s %s → %s pts (%s) → %s\n",
		paint(color, ansiGreen, "✓"),
		formatInt(s.PointsBefore),
		formatInt(s.PointsAfter),
		detail,
		targetStr,
	)
}

func runMerge(args []string) int {
	fs := flag.NewFlagSet("merge", flag.ContinueOnError)
	outPath := fs.String("o", "", "Output GPX file path (defaults to stdout)")
	name := fs.String("name", "", "Name for the merged track/metadata")
	singleSeg := fs.Bool("single-segment", false, "Concatenate all points into one continuous track segment")
	quiet := fs.Bool("quiet", false, "Suppress summary output on stderr")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint merge <file1> <file2> [...] [-o merged.gpx] [--single-segment] [--name \"Trip\"]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	paths, err := expandInputPaths(fs.Args())
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}
	if len(paths) < 2 {
		fmt.Fprintln(os.Stderr, "gpxlint: merge requires at least 2 GPX input files")
		fs.Usage()
		return 2
	}

	docs := make([]*gpx.Document, 0, len(paths))
	for _, p := range paths {
		doc, _, err := readInput(p)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
		docs = append(docs, doc)
	}

	merged, err := ops.Merge(docs, ops.MergeOptions{
		Name:          *name,
		SingleSegment: *singleSeg,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	if *outPath == "" || *outPath == "-" {
		if err := merged.Write(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	} else {
		if err := merged.WriteFile(*outPath); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	}

	if !*quiet {
		stats := gpx.ComputeStats(merged)
		dest := "stdout"
		if *outPath != "" && *outPath != "-" {
			dest = *outPath
		}
		fmt.Fprintf(os.Stderr, "%s Merged %d files → %.1f km · %s pts (%d segment(s)) → %s\n",
			paint(useColor(os.Stderr), ansiGreen, "✓"),
			len(paths), stats.DistanceKm, formatInt(stats.Points), stats.Segments, dest)
	}
	return 0
}

func runSplit(args []string) int {
	fs := flag.NewFlagSet("split", flag.ContinueOnError)
	everyKm := fs.Float64("every", 0, "Split route every N kilometers")
	partsN := fs.Int("parts", 0, "Split route into N equal-distance parts")
	outPrefix := fs.String("o", "", "Output filename prefix (default: <input-basename>, writes <prefix>-part1.gpx, ...)")
	quiet := fs.Bool("quiet", false, "Suppress summary output")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint split <file|-> (--every <km> | --parts <N>) [-o prefix]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	path := "-"
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	} else if isTTY(os.Stdin) {
		fs.Usage()
		return 2
	}

	doc, _, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	parts, err := ops.Split(doc, ops.SplitOptions{
		EveryKm: *everyKm,
		Parts:   *partsN,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	prefix := *outPrefix
	if prefix == "" {
		if path != "" && path != "-" {
			b := filepath.Base(path)
			prefix = strings.TrimSuffix(b, filepath.Ext(b))
		} else {
			prefix = "route"
		}
	}

	c := useColor(os.Stderr)
	for _, part := range parts {
		outFile := fmt.Sprintf("%s-part%d.gpx", prefix, part.Index)
		if err := part.Doc.WriteFile(outFile); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: writing %s: %v\n", outFile, err)
			return 2
		}
		if !*quiet {
			fmt.Fprintf(os.Stderr, "%s Part %d: %.1f km · %s pts → %s\n",
				paint(c, ansiGreen, "✓"), part.Index, part.DistanceKm, formatInt(part.Points), outFile)
		}
	}
	return 0
}

func runReverse(args []string) int {
	fs := flag.NewFlagSet("reverse", flag.ContinueOnError)
	outPath := fs.String("o", "", "Output GPX file path (defaults to stdout)")
	inPlace := fs.Bool("in-place", false, "Overwrite input file in place")
	quiet := fs.Bool("quiet", false, "Suppress summary output on stderr")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint reverse <file|-> [-o reversed.gpx | --in-place]")
		fs.PrintDefaults()
	}

	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	path := "-"
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	} else if isTTY(os.Stdin) {
		fs.Usage()
		return 2
	}
	if *inPlace && path == "-" {
		fmt.Fprintln(os.Stderr, "gpxlint: --in-place cannot be used with stdin")
		return 2
	}
	if *inPlace && *outPath != "" {
		fmt.Fprintln(os.Stderr, "gpxlint: cannot combine -o and --in-place")
		return 2
	}

	doc, _, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	rev, cleared := ops.Reverse(doc)
	dest := *outPath
	if *inPlace {
		dest = path
	}
	if dest == "" || dest == "-" {
		if err := rev.Write(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	} else {
		if err := rev.WriteFile(dest); err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	}

	if !*quiet {
		targetStr := "stdout"
		if dest != "" && dest != "-" {
			targetStr = dest
		}
		extra := ""
		if cleared > 0 {
			extra = fmt.Sprintf(", cleared %d timestamps", cleared)
		}
		fmt.Fprintf(os.Stderr, "%s Reversed %s pts%s → %s\n",
			paint(useColor(os.Stderr), ansiGreen, "✓"), formatInt(rev.TotalPoints()), extra, targetStr)
	}
	return 0
}

func runStats(args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	useOSM := fs.Bool("osm", false, "Include OpenStreetMap surface breakdown (Overpass API)")
	osmEndpoint := fs.String("osm-endpoint", "", "Custom Overpass API interpreter URL")
	noCache := fs.Bool("no-cache", false, "Bypass local Overpass disk cache")
	jsonOut := fs.Bool("json", false, "Output stats as JSON")
	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}

	var paths []string
	if fs.NArg() > 0 {
		var err error
		paths, err = expandInputPaths(fs.Args())
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
	} else if !isTTY(os.Stdin) {
		paths = []string{"-"}
	} else {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint stats <file...|-> [--osm] [--json]")
		return 2
	}

	var client *osm.Client
	if *useOSM {
		client = osm.NewClient(*osmEndpoint, *noCache)
	}

	type statsRecord struct {
		File string `json:"file,omitempty"`
		gpx.RouteStats
		Surface *osm.SurfaceSummary `json:"surface,omitempty"`
	}

	records := make([]statsRecord, 0, len(paths))
	c := useColor(os.Stdout)
	var totalKm, totalGain, totalLoss float64
	var totalPts int

	for i, path := range paths {
		doc, name, err := readInput(path)
		if err != nil {
			fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
			return 2
		}
		stats := gpx.ComputeStats(doc)

		var surface *osm.SurfaceSummary
		if *useOSM && doc.TotalPoints() >= 2 {
			ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
			netData, err := client.FetchForDocument(ctx, doc)
			cancel()
			if err != nil {
				fmt.Fprintf(os.Stderr, "gpxlint: OSM surface lookup failed for %s: %v\n", name, err)
				return 2
			}
			audit := osm.Audit(doc, netData, osm.ProfileGravel)
			surface = &audit.Surface
		}

		records = append(records, statsRecord{
			File:       name,
			RouteStats: stats,
			Surface:    surface,
		})
		totalKm += stats.DistanceKm
		totalGain += stats.ElevGainMeters
		totalLoss += stats.ElevLossMeters
		totalPts += stats.Points

		if !*jsonOut {
			if i > 0 {
				fmt.Fprintln(os.Stdout)
			}
			fmt.Fprintf(os.Stdout, "%s\n", paint(c, ansiBold, name))
			fmt.Fprintf(os.Stdout, "  Distance:   %.2f km\n", stats.DistanceKm)
			if stats.HasElevation {
				fmt.Fprintf(os.Stdout, "  Elevation:  ↑ %.0f m · ↓ %.0f m", stats.ElevGainMeters, stats.ElevLossMeters)
				if stats.MinElevMeters != nil && stats.MaxElevMeters != nil {
					fmt.Fprintf(os.Stdout, " (min %.0f m, max %.0f m)", *stats.MinElevMeters, *stats.MaxElevMeters)
				}
				fmt.Fprintln(os.Stdout)
			} else {
				fmt.Fprintln(os.Stdout, "  Elevation:  none")
			}
			fmt.Fprintf(os.Stdout, "  Points:     %s (%d track(s), %d segment(s), %d route(s), %d waypoint(s))\n",
				formatInt(stats.Points), stats.Tracks, stats.Segments, stats.Routes, stats.Waypoints)
			if surface != nil && surface.TotalMeters > 0 {
				fmt.Fprintf(os.Stdout, "  Surface:    %s\n", formatSurfaceLine(*surface))
			}
		}
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if len(records) == 1 {
			if records[0].Surface != nil {
				_ = enc.Encode(struct {
					gpx.RouteStats
					Surface *osm.SurfaceSummary `json:"surface,omitempty"`
				}{
					RouteStats: records[0].RouteStats,
					Surface:    records[0].Surface,
				})
			} else {
				_ = enc.Encode(records[0].RouteStats)
			}
		} else {
			_ = enc.Encode(records)
		}
		return 0
	}

	if len(records) > 1 {
		fmt.Fprintf(os.Stdout, "\n%s %.2f km · ↑ %.0f m · ↓ %.0f m · %s pts\n",
			paint(c, ansiBold, fmt.Sprintf("Total (%d files):", len(records))),
			totalKm, totalGain, totalLoss, formatInt(totalPts))
	}
	return 0
}

func runRules(args []string) int {
	fs := flag.NewFlagSet("rules", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output rules as JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(lint.AllRules)
		return 0
	}
	c := useColor(os.Stdout)
	for _, r := range lint.AllRules {
		tag := "         "
		if r.Fixable {
			tag = paint(c, ansiGreen, "[fixable]")
		} else if r.RequiresOSM {
			tag = paint(c, ansiCyan, "[--osm]  ")
		}
		fmt.Fprintf(os.Stdout, "%-6s %-22s %-8s %s  %s\n",
			paint(c, ansiBold, r.Code),
			r.Name,
			string(r.Severity),
			tag,
			r.Description,
		)
	}
	return 0
}

// reorderFlags lets users place flags after positional arguments (e.g. `gpxlint check route.gpx --target komoot`),
// which Go's standard flag package otherwise stops parsing at the first positional arg.
func reorderFlags(args []string) []string {
	var flags, positional []string
	valueFlags := map[string]bool{
		"-o": true, "--o": true,
		"-target": true, "--target": true,
		"-max-points": true, "--max-points": true,
		"-simplify": true, "--simplify": true,
		"-trim-privacy": true, "--trim-privacy": true,
		"-min-spur": true, "--min-spur": true,
		"-profile": true, "--profile": true,
		"-osm-endpoint": true, "--osm-endpoint": true,
		"-html": true, "--html": true,
		"-ignore": true, "--ignore": true,
		"-name": true, "--name": true,
		"-every": true, "--every": true,
		"-parts": true, "--parts": true,
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			flags = append(flags, a)
			if valueFlags[a] && !strings.Contains(a, "=") && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
		} else {
			positional = append(positional, a)
		}
	}
	return append(flags, positional...)
}

func isTTY(f *os.File) bool {
	fi, err := f.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func formatInt(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var out []byte
	rem := len(s) % 3
	if rem > 0 {
		out = append(out, s[:rem]...)
	}
	for i := rem; i < len(s); i += 3 {
		if len(out) > 0 {
			out = append(out, ',')
		}
		out = append(out, s[i:i+3]...)
	}
	return string(out)
}
