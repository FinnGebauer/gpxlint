# gpxlint

A fast, zero-dependency semantic linter and fixer for GPX routes — like `shellcheck` or `ruff`, but for cycling, gravel, running, and hiking `.gpx` files.

`xmllint` tells you if your XML parses. **`gpxlint`** tells you if your route is actually clean to ride or run, and fixes the annoying bits automatically.

## Example

```text
$ gpxlint check testdata/messy.gpx --target komoot

testdata/messy.gpx · 12.6 km · ↑ 142m · ↓ 138m · 1,105 pts [target: komoot]

  km   1.2 [W004] 3 duplicate consecutive point(s) (< 0.1m apart) (fixable)
  km   4.0 [W001] Out-and-back spur (120m detour) — likely routing artifact (fixable)
  km   6.8 [W002] GPS teleport spike (420m jump and immediate return) (fixable)
  km   9.1 [W003] Elevation spike (+85m over 25m) — GPS/DEM glitch (fixable)
  file     [W005] 1,105 pts — dense for Komoot editable import (recommend <= 800 pts) (fixable)
  file     [W007] Contains fitness extensions (HR/cadence/power) & per-point timestamps — strip with --strip-extensions before sharing (fixable)

Found 6 issue(s) (6 fixable). Run: gpxlint fix testdata/messy.gpx --target komoot -o clean.gpx
```

Fix it in one shot (or pipe through stdin/stdout):

```bash
gpxlint fix messy.gpx --target komoot -o clean.gpx
gpxlint fix messy.gpx --strip-extensions --trim-privacy 300 -o share.gpx
cat messy.gpx | gpxlint fix - > clean.gpx
```

## Rules

| Code | Name | Severity | Fixable | What it catches |
|---|---|---|---|---|
| `E001` | `invalid-geometry` | error | — | Empty files, out-of-bounds lat/lon, or Null Island `(0, 0)` |
| `W001` | `out-and-back-spur` | warning | yes | Accidental short out-and-back spurs / micro U-turns (`35m–600m`) |
| `W002` | `gps-teleport` | warning | yes | Single-point GPS teleport spikes & huge disconnected gaps |
| `W003` | `elevation-anomaly` | warning | yes | Sudden elevation cliffs/glitches & missing `<ele>` tags |
| `W004` | `duplicate-or-clock` | warning | yes | Consecutive duplicate points (`< 0.1m`) & backwards timestamps |
| `W005` | `point-density-bloat` | warning | yes | Point counts exceeding target presets (`generic`, `komoot`, `garmin`, `suunto`) |
| `W006` | `self-intersection` | info | — | Figure-8 track crossings that can confuse turn-by-turn nav |
| `W007` | `privacy-metadata` | info | yes | Fitness extensions (HR/cadence/power) & per-point timestamps before sharing |

## Install

### From source (Go 1.22+)

```bash
go install github.com/finngebauer/gpxlint/cmd/gpxlint@latest
```

### Local build

```bash
make build
./bin/gpxlint check testdata/messy.gpx
```

### Homebrew (once published via GoReleaser)

```bash
brew install finngebauer/tap/gpxlint
```

## Exit codes

* `0` — Clean route (no errors or warnings; use `--strict` to also fail on `info`)
* `1` — Lint issues found
* `2` — Usage or I/O error

## Roadmap

* **v0.1** (current): 100% offline geometry linter + auto-fixer (`check`, `fix`, `stats`, `rules`, `--json`, device presets, stdin/stdout piping).
* **v0.2**: Opt-in `--osm` surface & access audit (paved vs. firm gravel vs. muddy `grade4/5` tracks, `access=private` / `bicycle=no` warnings).
* **v0.3**: Multi-file globbing & GPX track merge/split helpers.

## License

MIT
