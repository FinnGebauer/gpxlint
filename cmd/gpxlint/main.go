package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/finngebauer/gpxlint/internal/fix"
	"github.com/finngebauer/gpxlint/internal/gpx"
	"github.com/finngebauer/gpxlint/internal/lint"
)

var version = "0.1.0-dev"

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
	fmt.Print(`gpxlint — a fast, zero-dependency semantic linter and fixer for GPX routes

Usage:
  gpxlint check <file|-> [flags]    Audit a GPX route for geometry, elevation & device issues
  gpxlint fix   <file|-> [flags]    Auto-fix spurs, spikes, duplicates & simplify tracks
  gpxlint stats <file|-> [flags]    Print distance, smoothed elevation & point summary
  gpxlint rules [--json]            List all built-in lint rules
  gpxlint version                   Print version

Examples:
  gpxlint check route.gpx
  gpxlint check route.gpx --target komoot
  gpxlint fix route.gpx --target komoot -o clean.gpx
  gpxlint fix route.gpx --strip-extensions --trim-privacy 300 -o share.gpx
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

func runCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	target := fs.String("target", "generic", "Target device/platform preset: generic, komoot, garmin, suunto")
	minSpur := fs.Float64("min-spur", 35, "Minimum out-and-back spur length in meters")
	jsonOut := fs.Bool("json", false, "Output report as JSON")
	strict := fs.Bool("strict", false, "Exit with code 1 on info-level findings too")
	quiet := fs.Bool("quiet", false, "Suppress human-readable output (exit code only)")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint check <file|-> [--target generic|komoot|garmin|suunto] [--min-spur 35] [--json] [--strict] [--quiet]")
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

	doc, name, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	opts := lint.DefaultOptions()
	opts.Target = *target
	if *minSpur > 0 {
		opts.MinSpurApexM = *minSpur
	}
	report, err := lint.Check(doc, name, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(report)
	} else if !*quiet {
		printReport(os.Stdout, report, useColor(os.Stdout))
	}

	if report.HasProblems(*strict) {
		return 1
	}
	return 0
}

func printReport(w io.Writer, r *lint.Report, color bool) {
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
	if r.Target != "generic" {
		header += paint(color, ansiDim, fmt.Sprintf(" [target: %s]", r.Target))
	}
	fmt.Fprintln(w, header)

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
	}

	fmt.Fprintln(w)
	summary := fmt.Sprintf("Found %d issue(s)", len(r.Issues))
	if r.FixableCount > 0 {
		summary += fmt.Sprintf(" (%d fixable). Run: gpxlint fix %s", r.FixableCount, r.File)
		if r.Target != "generic" {
			summary += fmt.Sprintf(" --target %s", r.Target)
		}
		summary += " -o clean.gpx"
	}
	fmt.Fprintln(w, summary)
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

func runStats(args []string) int {
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "Output stats as JSON")
	reordered := reorderFlags(args)
	if err := fs.Parse(reordered); err != nil {
		return 2
	}
	path := "-"
	if fs.NArg() > 0 {
		path = fs.Arg(0)
	} else if isTTY(os.Stdin) {
		fmt.Fprintln(os.Stderr, "Usage: gpxlint stats <file|-> [--json]")
		return 2
	}

	doc, name, err := readInput(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "gpxlint: %v\n", err)
		return 2
	}
	stats := gpx.ComputeStats(doc)
	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(stats)
		return 0
	}

	c := useColor(os.Stdout)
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
		fixTag := "         "
		if r.Fixable {
			fixTag = paint(c, ansiGreen, "[fixable]")
		}
		fmt.Fprintf(os.Stdout, "%-6s %-20s %-8s %s  %s\n",
			paint(c, ansiBold, r.Code),
			r.Name,
			string(r.Severity),
			fixTag,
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
