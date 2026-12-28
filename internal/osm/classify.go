package osm

import (
	"fmt"
	"strconv"
	"strings"
)

// Profile defines the activity / bike type used to judge OSM surface and access tags.
type Profile string

const (
	ProfileRoad   Profile = "road"
	ProfileGravel Profile = "gravel"
	ProfileMTB    Profile = "mtb"
	ProfileRun    Profile = "run"
)

// ParseProfile validates and normalizes a profile name (defaults to gravel).
func ParseProfile(s string) (Profile, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "gravel":
		return ProfileGravel, nil
	case "road":
		return ProfileRoad, nil
	case "mtb":
		return ProfileMTB, nil
	case "run", "running", "trail":
		return ProfileRun, nil
	default:
		return "", fmt.Errorf("unknown OSM profile %q (valid: road, gravel, mtb, run)", s)
	}
}

// SurfaceClass groups OSM surface/tracktype tags into high-level riding/running buckets.
type SurfaceClass string

const (
	SurfacePaved      SurfaceClass = "paved"
	SurfaceFirmGravel SurfaceClass = "firm_gravel"
	SurfaceRough      SurfaceClass = "rough"
	SurfaceFerry      SurfaceClass = "ferry"
	SurfaceUnknown    SurfaceClass = "unknown"
	SurfaceOffNetwork SurfaceClass = "off_network"
)

func (p Profile) isCycling() bool {
	return p == ProfileRoad || p == ProfileGravel || p == ProfileMTB
}

func tagLower(tags map[string]string, key string) string {
	if tags == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(tags[key]))
}

func isAllowedModeVal(v string) bool {
	switch v {
	case "yes", "designated", "permissive", "official", "use_sidepath":
		return true
	}
	return false
}

func isDeniedAccessVal(v string) bool {
	switch v {
	case "no", "private", "military":
		return true
	}
	return false
}

// ClassifySurface maps OSM way tags into a coarse SurfaceClass.
func ClassifySurface(tags map[string]string) SurfaceClass {
	if tagLower(tags, "route") == "ferry" {
		return SurfaceFerry
	}
	hw := tagLower(tags, "highway")
	surf := tagLower(tags, "surface")
	tt := tagLower(tags, "tracktype")
	smooth := tagLower(tags, "smoothness")

	if hw == "steps" {
		return SurfaceRough
	}

	// Explicit surface tag takes priority
	if surf != "" {
		switch surf {
		case "paved", "asphalt", "concrete", "concrete:lanes", "concrete:plates",
			"paving_stones", "chipseal", "metal", "wood", "tartan", "artificial_turf":
			if smooth == "very_bad" || smooth == "horrible" || smooth == "very_horrible" || smooth == "impassable" {
				return SurfaceRough
			}
			return SurfacePaved
		case "compacted", "fine_gravel", "gravel", "crushed_limestone", "shells", "chalk":
			if tt == "grade4" || tt == "grade5" || smooth == "very_bad" || smooth == "horrible" || smooth == "very_horrible" || smooth == "impassable" {
				return SurfaceRough
			}
			return SurfaceFirmGravel
		case "unpaved", "dirt", "earth", "ground", "mud", "sand", "grass", "grass_paver",
			"rock", "stone", "pebblestone", "woodchips", "clay", "snow", "ice",
			"cobblestone", "sett", "unhewn_cobblestone":
			return SurfaceRough
		}
	}

	// Tracktype next (widely tagged in Europe even when surface= is omitted)
	switch tt {
	case "grade1":
		return SurfacePaved
	case "grade2", "grade3":
		return SurfaceFirmGravel
	case "grade4", "grade5":
		return SurfaceRough
	}

	// Implied paved highways when surface & tracktype are absent
	switch hw {
	case "motorway", "motorway_link", "trunk", "trunk_link",
		"primary", "primary_link", "secondary", "secondary_link",
		"tertiary", "tertiary_link", "residential", "living_street",
		"pedestrian", "cycleway", "service":
		return SurfacePaved
	}

	return SurfaceUnknown
}

// CheckAccess evaluates whether an OSM way has restricted/prohibited access for the profile.
// Returns (humanReason, isBlocked).
func CheckAccess(tags map[string]string, profile Profile) (string, bool) {
	if tagLower(tags, "route") == "ferry" {
		bicycle := tagLower(tags, "bicycle")
		foot := tagLower(tags, "foot")
		if profile.isCycling() && (bicycle == "no" || bicycle == "private") {
			return fmt.Sprintf("route=ferry (bicycle=%s)", bicycle), true
		}
		if profile == ProfileRun && (foot == "no" || foot == "private") {
			return fmt.Sprintf("route=ferry (foot=%s)", foot), true
		}
		return "", false
	}

	hw := tagLower(tags, "highway")
	access := tagLower(tags, "access")
	bicycle := tagLower(tags, "bicycle")
	foot := tagLower(tags, "foot")
	motorroad := tagLower(tags, "motorroad")

	// Construction / non-existent ways
	if hw == "construction" || hw == "proposed" {
		return fmt.Sprintf("highway=%s", hw), true
	}

	// Motorways, trunks, and motorroads
	if hw == "motorway" || hw == "motorway_link" || motorroad == "yes" {
		if (profile.isCycling() && isAllowedModeVal(bicycle)) || (profile == ProfileRun && isAllowedModeVal(foot)) {
			// explicit override
		} else if motorroad == "yes" {
			return "motorroad=yes (motor vehicles only)", true
		} else {
			return fmt.Sprintf("highway=%s (prohibited)", hw), true
		}
	}
	if hw == "trunk" || hw == "trunk_link" {
		if profile.isCycling() && !isAllowedModeVal(bicycle) {
			return fmt.Sprintf("highway=%s (high-speed road, bicycle not allowed/designated)", hw), true
		}
		if profile == ProfileRun && !isAllowedModeVal(foot) {
			return fmt.Sprintf("highway=%s (high-speed road)", hw), true
		}
	}

	// Mode-specific checks
	if profile.isCycling() {
		if hw == "steps" {
			return "highway=steps (must dismount/carry)", true
		}
		if bicycle == "no" || bicycle == "private" {
			return fmt.Sprintf("bicycle=%s", bicycle), true
		}
		if bicycle == "dismount" {
			return "bicycle=dismount", true
		}
		// General access restriction unless overridden by bicycle=yes/designated/permissive
		if isDeniedAccessVal(access) && !isAllowedModeVal(bicycle) {
			return fmt.Sprintf("access=%s", access), true
		}
		if (hw == "footway" || hw == "pedestrian") && !isAllowedModeVal(bicycle) {
			return fmt.Sprintf("highway=%s (cycling not permitted)", hw), true
		}
		if hw == "bridleway" && !isAllowedModeVal(bicycle) {
			return "highway=bridleway (cycling not permitted)", true
		}
		return "", false
	}

	// Running profile
	if foot == "no" || foot == "private" {
		return fmt.Sprintf("foot=%s", foot), true
	}
	if isDeniedAccessVal(access) && !isAllowedModeVal(foot) {
		return fmt.Sprintf("access=%s", access), true
	}
	return "", false
}

// CheckSurface evaluates whether an OSM way's surface or technical difficulty is unsuited
// for the chosen profile. Returns (humanReason, isRough).
func CheckSurface(tags map[string]string, profile Profile) (string, bool) {
	if tagLower(tags, "route") == "ferry" {
		return "", false
	}
	hw := tagLower(tags, "highway")
	surf := tagLower(tags, "surface")
	tt := tagLower(tags, "tracktype")
	smooth := tagLower(tags, "smoothness")
	mtbScale, hasMTB := parseLeadingInt(tagLower(tags, "mtb:scale"))
	sac := tagLower(tags, "sac_scale")

	// Steps are already reported as W008 for cycling profiles
	if hw == "steps" {
		return "", false
	}

	var reasons []string

	switch profile {
	case ProfileRoad:
		sc := ClassifySurface(tags)
		if sc == SurfaceFirmGravel || sc == SurfaceRough {
			reasons = appendSurfaceDetail(reasons, surf, tt, smooth)
		} else if hw == "track" && sc == SurfaceUnknown {
			reasons = append(reasons, "highway=track (untagged surface)")
		} else if hw == "path" && sc == SurfaceUnknown && tagLower(tags, "bicycle") != "designated" {
			reasons = append(reasons, "highway=path (untagged surface)")
		}
		if smooth == "bad" || smooth == "very_bad" || smooth == "horrible" || smooth == "very_horrible" || smooth == "impassable" {
			reasons = appendUnique(reasons, "smoothness="+smooth)
		}
		if hasMTB && mtbScale >= 1 {
			reasons = appendUnique(reasons, "mtb:scale="+tagLower(tags, "mtb:scale"))
		}
		if sac != "" {
			reasons = appendUnique(reasons, "sac_scale="+sac)
		}

	case ProfileGravel:
		if tt == "grade4" || tt == "grade5" {
			reasons = appendUnique(reasons, "tracktype="+tt)
		}
		switch surf {
		case "mud", "sand", "rock", "stone", "pebblestone", "grass", "woodchips", "unhewn_cobblestone", "snow", "ice":
			reasons = appendUnique(reasons, "surface="+surf)
		}
		if smooth == "very_bad" || smooth == "horrible" || smooth == "very_horrible" || smooth == "impassable" {
			reasons = appendUnique(reasons, "smoothness="+smooth)
		}
		if hasMTB && mtbScale >= 2 {
			reasons = appendUnique(reasons, "mtb:scale="+tagLower(tags, "mtb:scale"))
		}
		switch sac {
		case "mountain_hiking", "demanding_mountain_hiking", "alpine_hiking", "demanding_alpine_hiking", "difficult_alpine_hiking":
			reasons = appendUnique(reasons, "sac_scale="+sac)
		}

	case ProfileMTB:
		if smooth == "impassable" {
			reasons = appendUnique(reasons, "smoothness=impassable")
		}
		if hasMTB && mtbScale >= 4 {
			reasons = appendUnique(reasons, "mtb:scale="+tagLower(tags, "mtb:scale"))
		}
		switch sac {
		case "alpine_hiking", "demanding_alpine_hiking", "difficult_alpine_hiking":
			reasons = appendUnique(reasons, "sac_scale="+sac)
		}

	case ProfileRun:
		if smooth == "impassable" {
			reasons = appendUnique(reasons, "smoothness=impassable")
		}
		switch sac {
		case "alpine_hiking", "demanding_alpine_hiking", "difficult_alpine_hiking":
			reasons = appendUnique(reasons, "sac_scale="+sac)
		}
	}

	if len(reasons) == 0 {
		return "", false
	}
	return strings.Join(reasons, ", "), true
}

// CheckBarrier evaluates whether a barrier node blocks passage for the profile.
func CheckBarrier(tags map[string]string, profile Profile) (string, bool) {
	barrier := tagLower(tags, "barrier")
	if barrier == "" {
		return "", false
	}
	access := tagLower(tags, "access")
	bicycle := tagLower(tags, "bicycle")
	foot := tagLower(tags, "foot")

	if profile.isCycling() {
		if isAllowedModeVal(bicycle) {
			return "", false
		}
		if isDeniedAccessVal(access) || bicycle == "no" || bicycle == "private" {
			if bicycle == "no" || bicycle == "private" {
				return fmt.Sprintf("barrier=%s (bicycle=%s)", barrier, bicycle), true
			}
			return fmt.Sprintf("barrier=%s (access=%s)", barrier, access), true
		}
		return "", false
	}

	if isAllowedModeVal(foot) {
		return "", false
	}
	if isDeniedAccessVal(access) || foot == "no" || foot == "private" {
		if foot == "no" || foot == "private" {
			return fmt.Sprintf("barrier=%s (foot=%s)", barrier, foot), true
		}
		return fmt.Sprintf("barrier=%s (access=%s)", barrier, access), true
	}
	return "", false
}

func appendSurfaceDetail(reasons []string, surf, tt, smooth string) []string {
	if surf != "" {
		reasons = appendUnique(reasons, "surface="+surf)
	}
	if tt != "" {
		reasons = appendUnique(reasons, "tracktype="+tt)
	}
	if len(reasons) == 0 && smooth != "" {
		reasons = appendUnique(reasons, "smoothness="+smooth)
	}
	if len(reasons) == 0 {
		reasons = append(reasons, "unpaved surface")
	}
	return reasons
}

func appendUnique(slice []string, item string) []string {
	for _, s := range slice {
		if s == item {
			return slice
		}
	}
	return append(slice, item)
}

func parseLeadingInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	end := 0
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	if end == 0 {
		return 0, false
	}
	v, err := strconv.Atoi(s[:end])
	if err != nil {
		return 0, false
	}
	return v, true
}
