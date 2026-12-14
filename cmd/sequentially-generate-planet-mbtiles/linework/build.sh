#!/usr/bin/env bash
#
# linework -- work out which waterways deserve an early zoom, and write the
# answer where process-drifter.lua can read it.
#
#   ./build.sh -p ./data/pbf/britain-and-ireland-latest.osm.pbf
#
# Output is ONE FILE:  <tilemaker resources>/river-spans.lua
#
# It produces no tiles, adds no tile source, changes no style and touches
# nothing in data/mbtiles. The lua and the config still shape the output; this
# only hands the lua a number it cannot compute for itself.
#
# ---------------------------------------------------------------------------
# WHY ANYTHING AT ALL LIVES OUTSIDE THE LUA
#
# tilemaker's Length() is per OSM WAY and returns 0 for a relation -- that is
# in the C++, not a guess:
#
#     double OsmLuaProcessing::Length() {
#         if (isWay && !isRelation) { ... }
#         return 0;
#     }
#
# And a river is many ways. Measured on britain-and-ireland:
#
#     River Thames   558 ways, longest piece 9.4km of a 378km river  (2.5%)
#     Blackwater     523 ways, longest piece 4.5km of 317km          (1.4%)
#
# A per-way rule ranks the Thames below a 10km stream that happens to be one
# way; at a 40km threshold it misses 93% of real rivers. relation_scan_function
# does not rescue it -- it sees tags, not geometry.
#
# So the MEASUREMENT has to happen outside. Only the measurement.
#
# WHY THIS DOES NOT PRODUCE A TILESET, which is what it did first.
#
# Because merging is lossy, and the lost things are ones we need. tilemaker
# puts 16 attributes on the waterway layer:
#
#     brunnel  intermittent  class  name:latin
#     name_ar name_cy name_en name_es name_fr name_ga name_gd
#     name_it name_ja name_pt name_ru name_zh
#
# A merged geometry can carry 2 of those. It cannot say "this 200m is a
# tunnel", because brunnel is per-segment; and it cannot choose between two
# ways that disagree about name:cy. Drawing merged rivers would have silently
# killed the tunnel layer, the intermittent layer, and all thirteen languages
# wired up the same evening.
#
# It also could not be merged in cleanly: tile-join MERGES same-named layers
# rather than replacing them -- tested -- so a layer called "waterway" would
# have poured our rivers on top of tilemaker's, drawing everything twice.
#
# Measuring on merged geometry and DRAWING the original ways has none of that.
# Every attribute survives because nothing is replaced.
# ---------------------------------------------------------------------------
set -euo pipefail

HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
PBF=""
RESOURCES=${RESOURCES:-$HOME/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources}
FORCE=0
BUCKETS=${BUCKETS:-64}
MEMLIMIT=${MEMLIMIT:-24GB}

while [ $# -gt 0 ]; do
  case "$1" in
    -p|--pbf-file)   PBF=$2;        shift 2 ;;
    -r|--resources)  RESOURCES=$2;  shift 2 ;;
    -b|--buckets)    BUCKETS=$2;    shift 2 ;;
    -f|--force)      FORCE=1;       shift   ;;
    -h|--help)       sed -n '2,14p' "$0"; exit 0 ;;
    *) echo "unknown flag: $1" >&2; exit 2 ;;
  esac
done
[ -n "$PBF" ] || { echo "  -p <pbf> is required" >&2; exit 2; }
[ -s "$PBF" ] || { echo "  no such pbf: $PBF" >&2; exit 2; }
[ -d "$RESOURCES" ] || { echo "  no resources dir: $RESOURCES" >&2; exit 2; }

OSMIUM=${OSMIUM:-osmium}
DUCKDB=${DUCKDB:-$HERE/duckdb}
[ -x "$DUCKDB" ] || DUCKDB=$(command -v duckdb || echo "$HOME/bin/duckdb")
PARAMS="$HERE/linework.params.json"
CACHE="$HERE/cache"
SPILL="$CACHE/spill"
OUT="$RESOURCES/river-spans.lua"

mkdir -p "$CACHE" "$SPILL"

# The negative is keyed on the PBF's identity, so a new extract rebuilds it and
# the same one never does. Lightroom: the expensive input is computed once and
# everything later develops from it.
STAMP=$(stat -c '%s-%Y' "$PBF")
KEY=$(printf '%s' "$(basename "$PBF")-$STAMP" | md5sum | cut -c1-12)
NEG="$CACHE/spans-$KEY.parquet"

echo "  linework"
echo "    pbf       $PBF"
echo "    negative  $NEG"
echo "    output    $OUT"

if [ -s "$NEG" ] && [ "$FORCE" = "0" ]; then
  echo "  [1/3] negative is current, skipping extraction and merge"
else
  echo "  [1/3] extract, merge by name, measure span, map back to ways"
  cat > "$CACHE/export.json" <<'JSON'
{ "include_tags": ["waterway", "name"] }
JSON
  # Only waterway and name are needed: this computes a NUMBER, it does not
  # draw anything, so the thirteen language tags and brunnel stay where they
  # belong -- on the ways, read by the lua, written by tilemaker.
  #
  # include_tags also dodges a real trap: OSM carries both "fixme" and
  # "FIXME", which DuckDB rejects as a duplicate column.
  $OSMIUM tags-filter -F pbf "$PBF" \
      w/waterway=river,stream,canal,drain \
      -o "$CACHE/w.osm.pbf" --overwrite
  # -a id puts the OSM way id in properties as "@id", which is the same number
  # tilemaker's Id() returns. That is the join key, and it is why this can
  # stamp a per-WAY answer from a per-RIVER measurement.
  $OSMIUM export "$CACHE/w.osm.pbf" --geometry-types=linestring \
      -c "$CACHE/export.json" -a id -f geojsonseq \
      -o "$CACHE/w.geojsonl" --overwrite

  rm -rf "$CACHE"/bucket-*.parquet "$CACHE/parts"

  # ONE PASS to partition, then one pass per bucket over its OWN partition.
  #
  # The first version filtered by hash inside each bucket's query, which meant
  # 64 full scans of the input -- an hour for britain's 409 MB, and 64 x ~15 GB
  # of reading for a planet extract. The bucketing was right; re-reading
  # everything to find one 64th of it was not.
  echo "        partitioning once"
  $DUCKDB <<SQL
INSTALL spatial; LOAD spatial;
SET geometry_always_xy = true;
SET memory_limit = '$MEMLIMIT';
SET temp_directory = '$SPILL';
SET preserve_insertion_order = false;

COPY (
  SELECT "@id" AS way_id, name, waterway AS class, ST_AsWKB(geom) AS wkb,
         abs(hash(name)) % $BUCKETS AS b
  FROM ST_Read('$CACHE/w.geojsonl')
  WHERE name IS NOT NULL AND name <> ''
) TO '$CACHE/parts' (FORMAT PARQUET, PARTITION_BY (b), OVERWRITE_OR_IGNORE);
SQL

  # BUCKETING, and it preserves correctness rather than sampling.
  # GROUP BY name with list(geom) materialises every group before ST_LineMerge
  # runs, and ST_LineMerge is one single-threaded GEOS call. A planet extract
  # is ~15 GB of waterways (extrapolated 37x from britain) against 41 GB
  # available -- no headroom for a 2-3x working set.
  #
  # A name never spans buckets, so grouping inside one is COMPLETE: every
  # "Mill Stream" on Earth still lands together. Peak memory becomes
  # 1/BUCKETS of the data by construction, and the arithmetic is identical
  # for britain and for the planet.
  echo "        merging in $BUCKETS buckets (bounded memory)"
  for b in $(seq 0 $((BUCKETS-1))); do
    $DUCKDB <<SQL
INSTALL spatial; LOAD spatial;
SET geometry_always_xy = true;
SET memory_limit = '$MEMLIMIT';
SET temp_directory = '$SPILL';
SET preserve_insertion_order = false;

-- Reads ONLY this bucket's partition, written in the single pass above.
CREATE OR REPLACE TEMP TABLE w AS
SELECT way_id, name, class, ST_GeomFromWKB(wkb) AS geom
FROM read_parquet('$CACHE/parts/b=$b/*.parquet');

-- Name groups the pieces; GEOMETRY decides what is one watercourse. Britain
-- has 144 separate streams called "Mill Stream", and grouping by name alone
-- gave a span of 12.7 degrees -- the spread of unrelated streams across the
-- islands, which would have ranked "Mill Stream" the most important river in
-- the country.
--
-- ST_LineMerge joins ONLY at shared endpoints (tested: crossing lines are not
-- fused, three lines meeting at a point are not fused), so two unrelated
-- rivers cannot become one. ST_Dump then splits the unconnected chains apart.
CREATE OR REPLACE TEMP TABLE comp AS
SELECT name, class,
       UNNEST(ST_Dump(ST_LineMerge(ST_Collect(list(geom))))).geom AS geom
FROM w GROUP BY name, class;

CREATE OR REPLACE TEMP TABLE comp_span AS
SELECT name, class, geom,
       sqrt(power(ST_XMax(geom)-ST_XMin(geom), 2)
          + power(ST_YMax(geom)-ST_YMin(geom), 2)) AS span
FROM comp;

-- Map each ORIGINAL way back to the component it belongs to, so the answer is
-- per way rather than per river. The candidate set is only components sharing
-- the way's name, so this is a small join and not a global spatial one --
-- the Thames is 558 ways against its own 220 components, not against Earth.
--
-- LineMerge does not move coordinates, so a way's start point is a vertex of
-- its component and lands exactly on it. A way that somehow matches nothing
-- keeps its own span, which is the old per-way behaviour: wrong, but no worse
-- than having no rule at all.
COPY (
  SELECT w.way_id,
         w.class,
         COALESCE(MAX(c.span),
                  sqrt(power(ST_XMax(w.geom)-ST_XMin(w.geom), 2)
                     + power(ST_YMax(w.geom)-ST_YMin(w.geom), 2))) AS span
  FROM w
  LEFT JOIN comp_span c
    ON c.name = w.name AND c.class = w.class
   AND ST_Intersects(ST_StartPoint(w.geom), c.geom)
  GROUP BY w.way_id, w.class, w.geom
) TO '$CACHE/bucket-$b.parquet' (FORMAT PARQUET);
SQL
    printf '\r        bucket %d/%d' "$((b+1))" "$BUCKETS"
  done
  echo

  # Unnamed ways are never in the table at all. They cannot be merged -- there
  # is no key to group them by -- so a span measured on one is a fragment's
  # span and means nothing. The lua floors them, which costs no lookup and no
  # bytes.
  echo "        collect"
  $DUCKDB <<SQL
INSTALL spatial; LOAD spatial;
SET memory_limit = '$MEMLIMIT';
SET temp_directory = '$SPILL';
SET preserve_insertion_order = false;

-- parquet, not FlatGeobuf: nothing reads this but emit-lua.py, through duckdb
-- either way. Measured on 571,278 britain features, FGB was 4.55s/292MB
-- against parquet 3.20s/221MB, and the FGB round-trip bought a spatial index
-- nothing uses.
COPY (SELECT * FROM read_parquet('$CACHE/bucket-*.parquet'))
  TO '$NEG' (FORMAT PARQUET);
SQL
  rm -rf "$CACHE"/bucket-*.parquet "$CACHE/parts"
  # Older negatives are left alone, not deleted -- going back is free.
fi

echo "  [2/3] turn spans into zooms and write the lua table"
DUCKDB="$DUCKDB" python3 "$HERE/emit-lua.py" "$NEG" "$OUT" "$PARAMS"

echo "  [3/3] check the lua parses"
if command -v luac >/dev/null 2>&1; then
  luac -p "$OUT" && echo "    luac -p OK"
else
  echo "    luac not present, skipped"
fi
ls -l "$OUT" | awk '{printf "    %.1f MB  %s\n", $5/1e6, $9}'
echo
echo "    process-drifter.lua must require it -- see the header of $OUT"
