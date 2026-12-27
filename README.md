# gpxo

Your **GPX Executive Officer** — a fast, zero-dependency semantic linter, OpenStreetMap surface/access auditor, and auto-fixer for GPX routes. Like `shellcheck` or `ruff`, but for cycling, gravel, running, and hiking `.gpx` files.

`xmllint` tells you if your XML parses. **`gpxo`** inspects your route before launch, tells you if it's actually clean to ride or run, and fixes the annoying bits automatically.

## Example

```text
$ gpxo check testdata/messy.gpx --target komoot

testdata/messy.gpx · 12.6 km · ↑ 142m · ↓ 138m · 1,105 pts [target: komoot]

  km   1.2 [W004] 3 duplicate consecutive point(s) (< 0.1m apart) (fixable)
  km   4.0 [W001] Out-and-back spur (120m detour) — likely routing artifact (fixable)
  km   6.8 [W002] GPS teleport spike (420m jump and immediate return) (fixable)
  km   9.1 [W003] Elevation spike (+85m over 25m) — GPS/DEM glitch (fixable)
  file     [W005] 1,105 pts — dense for Komoot editable import (recommend <= 800 pts) (fixable)
  file     [W007] Contains fitness extensions (HR/cadence/power) & per-point timestamps — strip with --strip-extensions before sharing (fixable)

Found 6 issue(s) (6 fixable). Run: gpxo fix testdata/messy.gpx --target komoot -o clean.gpx
```

Fix it in one shot (or pipe through stdin/stdout):

```bash
gpxo fix messy.gpx --target komoot -o clean.gpx
gpxo fix messy.gpx --strip-extensions --trim-privacy 300 -o share.gpx
cat messy.gpx | gpxo fix - > clean.gpx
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
| `W008` | `osm-access-restricted` | warning | `--osm` | `access=private/no`, `bicycle=no/dismount`, `highway=steps`, motorways, locked barriers |
| `W009` | `osm-rough-surface` | warning | `--osm` | Surface/tracktype unsuited for `--profile` (e.g. gravel on `road`; `grade4/5`, mud, sand on `gravel`) |
| `W010` | `osm-off-network` | info | `--osm` | Extended segment (`> 150m`) not matched to any OSM road, track, or path |
| `W011` | `osm-surface-unknown` | info | `--osm` | High share (`>= 25%`) of matched route lacks OSM `surface`/`tracktype` tags |

## OpenStreetMap Surface & Access Audit (`--osm`)

`gpxo` is 100% offline by default. Pass `--osm` (or `--profile <road|gravel|mtb|run>`) to audit surfaces, access restrictions, and locked barriers against OpenStreetMap via the Overpass API:

```bash
# Gravel audit (default profile): paved & firm gravel OK; warns on grade4/5, mud, steps, private roads
gpxo check route.gpx --osm

# Road bike audit: warns on gravel, cobbles, compacted tracks, and non-cycling paths
gpxo check route.gpx --profile road

# Trail run audit: ignores bicycle=no/steps; warns on foot=no, private access, motorways, alpine terrain
gpxo check route.gpx --profile run

# Surface breakdown in stats
gpxo stats route.gpx --osm
```

Example output:

```text
route.gpx · 42.3 km · ↑ 510m · ↓ 508m · 1,240 pts [osm: gravel]
  Surface: 62% paved (26.2 km) · 24% firm gravel (10.1 km) · 9% rough (3.8 km) · 5% unknown (2.2 km)

  km   8.4 [W008] Access restricted: access=private on "Forstweg" (320m)
  km  19.2 [W009] Rough surface for gravel: tracktype=grade4, surface=mud (640m)
  km  31.5 [W008] Access restricted: highway=steps (must dismount/carry) (15m)
```

Overpass corridor queries are simplified, automatically chunked for long routes, and cached locally for 24 hours (`--no-cache` to force a refresh, `--osm-endpoint` or `GPXO_OVERPASS_URL` to use a custom Overpass instance).

## Install

### From source (Go 1.22+)

```bash
go install github.com/finngebauer/gpxo/cmd/gpxo@latest
```

### Local build

```bash
make build
./bin/gpxo check testdata/messy.gpx
```

### Homebrew (once published via GoReleaser)

```bash
brew install finngebauer/tap/gpxo
```

## Exit codes

* `0` — Clean route (no errors or warnings; use `--strict` to also fail on `info`)
* `1` — Lint issues found
* `2` — Usage or I/O error

## Roadmap

* **v0.1**: 100% offline geometry linter + auto-fixer (`check`, `fix`, `stats`, `rules`, `--json`, device presets, stdin/stdout piping).
* **v0.2** (current): Opt-in `--osm` surface & access audit (`road`, `gravel`, `mtb`, `run` profiles, surface breakdown, Overpass corridor queries with local caching).
* **v0.3**: Multi-file globbing & GPX track merge/split helpers.

## License

MIT
