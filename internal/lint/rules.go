package lint

import "fmt"

// Severity represents the importance of a lint finding.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
	SeverityInfo    Severity = "info"
)

// RuleDef describes a built-in gpxlint rule.
type RuleDef struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Severity    Severity `json:"severity"`
	Fixable     bool     `json:"fixable"`
	RequiresOSM bool     `json:"requires_osm,omitempty"`
	Description string   `json:"description"`
}

// AllRules is the catalog of all built-in gpxlint rules.
var AllRules = []RuleDef{
	{
		Code:        "E001",
		Name:        "invalid-geometry",
		Severity:    SeverityError,
		Fixable:     false,
		Description: "Empty track/route or invalid WGS84 coordinates (out of bounds or Null Island 0,0).",
	},
	{
		Code:        "W001",
		Name:        "out-and-back-spur",
		Severity:    SeverityWarning,
		Fixable:     true,
		Description: "Accidental short out-and-back spur or micro U-turn artifact (35m–600m).",
	},
	{
		Code:        "W002",
		Name:        "gps-teleport",
		Severity:    SeverityWarning,
		Fixable:     true,
		Description: "Single-point GPS teleport spike or huge disconnected gap between consecutive points.",
	},
	{
		Code:        "W003",
		Name:        "elevation-anomaly",
		Severity:    SeverityWarning,
		Fixable:     true,
		Description: "Sudden elevation glitch/cliff or missing <ele> values on points.",
	},
	{
		Code:        "W004",
		Name:        "duplicate-or-clock",
		Severity:    SeverityWarning,
		Fixable:     true,
		Description: "Duplicate consecutive points (< 0.1m apart) or non-monotonic timestamps.",
	},
	{
		Code:        "W005",
		Name:        "point-density-bloat",
		Severity:    SeverityWarning,
		Fixable:     true,
		Description: "Track exceeds recommended point count for the target device or platform.",
	},
	{
		Code:        "W006",
		Name:        "self-intersection",
		Severity:    SeverityInfo,
		Fixable:     false,
		Description: "Track crosses over itself (figure-8 intersection), which can confuse turn-by-turn navigation.",
	},
	{
		Code:        "W007",
		Name:        "privacy-metadata",
		Severity:    SeverityInfo,
		Fixable:     true,
		Description: "Fitness extensions (HR, cadence, power) or per-point timestamps present before sharing.",
	},
	{
		Code:        "W008",
		Name:        "osm-access-restricted",
		Severity:    SeverityWarning,
		Fixable:     false,
		RequiresOSM: true,
		Description: "Restricted or prohibited access on OpenStreetMap (access=private/no, bicycle=no, steps, motorways, locked barriers).",
	},
	{
		Code:        "W009",
		Name:        "osm-rough-surface",
		Severity:    SeverityWarning,
		Fixable:     false,
		RequiresOSM: true,
		Description: "Surface or track quality unsuited for the chosen activity profile (e.g. gravel on road, grade4/5 or mud on gravel).",
	},
	{
		Code:        "W010",
		Name:        "osm-off-network",
		Severity:    SeverityInfo,
		Fixable:     false,
		RequiresOSM: true,
		Description: "Extended segment (> 150m) not matched to any OpenStreetMap road, track, or path.",
	},
	{
		Code:        "W011",
		Name:        "osm-surface-unknown",
		Severity:    SeverityInfo,
		Fixable:     false,
		RequiresOSM: true,
		Description: "High share (>= 25%) of matched route lacks OSM surface/tracktype tags.",
	},
}

// TargetPreset defines point-budget defaults for a destination platform or device.
type TargetPreset struct {
	Name             string
	MaxPoints        int
	DefaultEpsilonM  float64
	Recommendation   string
}

var targetPresets = map[string]TargetPreset{
	"generic": {
		Name:            "generic",
		MaxPoints:       10000,
		DefaultEpsilonM: 3.0,
		Recommendation:  "recommend <= 10,000 pts",
	},
	"komoot": {
		Name:            "komoot",
		MaxPoints:       800,
		DefaultEpsilonM: 8.0,
		Recommendation:  "dense for Komoot editable import (recommend <= 800 pts)",
	},
	"suunto": {
		Name:            "suunto",
		MaxPoints:       1000,
		DefaultEpsilonM: 6.0,
		Recommendation:  "dense for Suunto App route import (recommend <= 1,000 pts)",
	},
	"garmin": {
		Name:            "garmin",
		MaxPoints:       5000,
		DefaultEpsilonM: 4.0,
		Recommendation:  "dense for older Garmin course limits (recommend <= 5,000 pts)",
	},
}

// GetTargetPreset returns the preset for a target name (case-sensitive lowercase).
func GetTargetPreset(name string) (TargetPreset, error) {
	if name == "" {
		name = "generic"
	}
	p, ok := targetPresets[name]
	if !ok {
		return TargetPreset{}, fmt.Errorf("unknown target %q (valid: generic, komoot, garmin, suunto)", name)
	}
	return p, nil
}
