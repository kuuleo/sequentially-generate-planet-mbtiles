package sequentiallygenerateplanetmbtiles

import (
	"embed"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/system"
)

// linework works out how far each named waterway actually reaches, and writes
// the answer where process-drifter.lua can read it.
//
// IT EXISTS BECAUSE TILEMAKER CANNOT DO IT. Length() is per OSM WAY and
// returns 0 for a relation -- that is in the C++, not a guess -- and a river
// is many ways. The Thames is 558 of them, the longest being 9.4km of a 378km
// river; the Blackwater is 523 whose longest is 4.5km of 317km. A per-way
// rule ranks the Thames below a 10km stream that happens to be one way, and
// at a 40km threshold misses 93% of real rivers.
//
// Only the MEASUREMENT happens out here. The output is one lua table of
// way id -> minzoom, and tilemaker still draws the original ways with all
// sixteen of their attributes -- brunnel, intermittent and the thirteen
// name_<lang> among them. An earlier version produced a TILESET of merged
// rivers instead and was wrong three ways over: merging drops fifteen of
// those sixteen attributes, brunnel is per-segment and unanswerable on a
// merged line, and tile-join MERGES same-named layers rather than replacing
// them, so it would have drawn every river twice.
//
// Without it the map still builds: the lua falls back to its default zoom,
// which is what the map did before any of this. That is why a failure here
// is logged and stepped over rather than fatal.

//go:embed linework/build.sh linework/emit-lua.py linework/linework.params.json
var lineworkFS embed.FS

// installLinework puts the scripts in the cache directory beside gdal,
// osmium, tilemaker and tippecanoe.
//
// Code is rewritten every run so it tracks this binary. The params file is
// NOT: it is the edit list -- K, the class floors, the cutoff -- and is meant
// to be changed in place on the server and survive the next build.
func installLinework() string {
	dir := filepath.Join(pth.temp, "linework")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		lg.err.Printf("linework: cannot create %s: %v", dir, err)
		return ""
	}

	type asset struct {
		name         string
		mode         os.FileMode
		keepExisting bool
	}
	for _, a := range []asset{
		{"build.sh", 0o755, false},
		{"emit-lua.py", 0o755, false},
		{"linework.params.json", 0o644, true},
	} {
		dst := filepath.Join(dir, a.name)
		if a.keepExisting {
			if _, err := os.Stat(dst); err == nil {
				lg.rep.Printf("linework: keeping the existing %s", a.name)
				continue
			}
		}
		b, err := lineworkFS.ReadFile("linework/" + a.name)
		if err != nil {
			lg.err.Printf("linework: cannot read embedded %s: %v", a.name, err)
			return ""
		}
		if err := os.WriteFile(dst, b, a.mode); err != nil {
			lg.err.Printf("linework: cannot write %s: %v", dst, err)
			return ""
		}
	}

	// DuckDB does the merge tilemaker cannot, and is vendored next to its
	// scripts so linework is self-contained like its neighbours rather than
	// dependent on whatever is in ~/bin. Copied rather than downloaded: one
	// less network dependency in a build that already has several.
	duck := filepath.Join(dir, "duckdb")
	if _, err := os.Stat(duck); err != nil {
		for _, src := range []string{
			filepath.Join(system.UserHomeDir(), "bin", "duckdb"),
			"/usr/local/bin/duckdb",
			"/usr/bin/duckdb",
		} {
			if b, err := os.ReadFile(src); err == nil {
				if err := os.WriteFile(duck, b, 0o755); err == nil {
					lg.rep.Printf("linework: vendored duckdb from %s", src)
				}
				break
			}
		}
	}

	system.SetUserOwner(dir)
	return dir
}

// runLinework executes the script against the pbf being built.
//
// ORDER MATTERS: after the pbf is on disk, before tilemaker, because the lua
// reads river-spans.lua at tilemaker time.
func runLinework(dir string) {
	if dir == "" {
		return
	}
	if cfg.TilemakerProcess == "" {
		lg.rep.Println("linework: no -tp lua given; skipping")
		return
	}
	if cfg.PbfFile == "" {
		lg.rep.Println("linework: no -p pbf given; skipping")
		return
	}
	resources := filepath.Dir(cfg.TilemakerProcess)

	cmd := exec.Command(filepath.Join(dir, "build.sh"),
		"-p", cfg.PbfFile, "-r", resources)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l != "" {
			lg.rep.Println("linework: " + l)
		}
	}
	if err != nil {
		// Not fatal, deliberately. A missing ranking is a busier map; a dead
		// build is no map at all.
		lg.err.Printf("linework failed (%v) -- continuing without a river "+
			"ranking, so waterways take the lua's default zoom", err)
		return
	}
	lg.prog.Printf("LINEWORK: wrote %s",
		filepath.Join(resources, "river-spans.lua"))
}
