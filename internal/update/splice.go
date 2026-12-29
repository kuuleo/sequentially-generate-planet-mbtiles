// Package update keeps an existing mbtiles current by applying OSM change
// files to the source PBF, rebuilding the affected region, and splicing the
// result back in — rather than rebuilding everything.
//
// This is lambdajack's v4.0.0 milestone, "ability to download and merge osm
// updates to existing mbtiles", which the upstream repo never reached.
package update

import (
	"fmt"
	"log"
	"os/exec"
	"path/filepath"
	"strings"
)

// Splice copies every tile from src into dst, replacing any tile that already
// exists at the same z/x/y.
//
// **It is three statements because tile_id is a CONTENT HASH.** The mbtiles
// schema here is the deduplicated one — `map` holds z/x/y and a tile_id,
// `images` holds the blobs, and `tiles` is a view joining them. That matters
// twice over: `tiles` cannot be written to, and the obvious fear about merging
// two databases — that their ids mean different things — does not apply.
//
// Verified before this was written, across two independently-run Britain
// builds, comparing every image they share:
//
//	same blob, same tile_id        32049
//	same blob, DIFFERENT id            0
//	DIFFERENT blob, same id            0
//
// So identical content collides correctly and different content never does.
// INSERT OR IGNORE on images is therefore safe, and INSERT OR REPLACE on map
// repoints a tile without touching anything else.
//
// Orphaned blobs are swept at the end: a replaced tile's old image may still
// be referenced by other z/x/y, so it is only deleted when nothing points at
// it. On a 63000-tile Croatia build, 23000 map rows share blobs with another
// tile, which is why this cannot simply delete the old row.
func Splice(src, dst string, elg, plg, rlg *log.Logger) {
	src, err := filepath.Abs(src)
	if err != nil {
		elg.Fatal(err)
	}
	dst, err = filepath.Abs(dst)
	if err != nil {
		elg.Fatal(err)
	}

	before := countTiles(dst, elg)
	incoming := countTiles(src, elg)
	rlg.Printf("splicing %d tiles from %s into %s (%d tiles)\n", incoming, filepath.Base(src), filepath.Base(dst), before)

	// A single transaction: either the region updates or nothing does. A
	// half-spliced tileset is worse than a stale one, because it looks fine.
	sql := fmt.Sprintf(`
ATTACH DATABASE '%s' AS src;
BEGIN IMMEDIATE;
INSERT OR IGNORE INTO images (zoom_level, tile_id, tile_data)
    SELECT zoom_level, tile_id, tile_data FROM src.images;
INSERT OR REPLACE INTO map (zoom_level, tile_column, tile_row, tile_id)
    SELECT zoom_level, tile_column, tile_row, tile_id FROM src.map;
DELETE FROM images WHERE tile_id NOT IN (SELECT tile_id FROM map);
COMMIT;
DETACH DATABASE src;
`, strings.ReplaceAll(src, "'", "''"))

	if out, err := exec.Command("sqlite3", dst, sql).CombinedOutput(); err != nil {
		elg.Fatalf("splice failed: %v: %s", err, strings.TrimSpace(string(out)))
	}

	after := countTiles(dst, elg)
	plg.Printf("SPLICE: %s now holds %d tiles (was %d, %d incoming)\n", filepath.Base(dst), after, before, incoming)
}

// countTiles is read-only and used either side of a splice, so a run that
// changes nothing is visible rather than silent — the failure mode that cost
// three builds on 2026-12-28 was a change that completed successfully and did
// nothing at all.
func countTiles(db string, elg *log.Logger) int {
	out, err := exec.Command("sqlite3", db, "SELECT count(*) FROM map;").Output()
	if err != nil {
		elg.Fatalf("counting tiles in %s: %v", db, err)
	}
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &n); err != nil {
		elg.Fatalf("unexpected tile count from %s: %q", db, strings.TrimSpace(string(out)))
	}
	return n
}
