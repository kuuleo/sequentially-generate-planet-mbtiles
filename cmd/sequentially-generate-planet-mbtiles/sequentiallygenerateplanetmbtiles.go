package sequentiallygenerateplanetmbtiles

import (
	"bufio"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/extract"
	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/mbtiles"
	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/planet"
	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/system"
	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/update"
)

const (
	exitOK          = 0
	exitPermissions = iota + 100
	exitReadInput
	exitDownloadURL
	exitFlags
	exitInvalidJSON
	exitBuildContainers
)

var cfg = &configuration{}

func init() {
	helpMessage()
}

func EntryPoint(df []byte) int {
	initFlags()

	if fl.version {
		fmt.Printf("sequentially-generate-planet-mbtiles version %s\n", sgpmVersion)
		os.Exit(exitOK)
	}

	validateFlags()

	initConfig()

	initDirStructure()

	setTmPaths()

	initLoggers()

	lgInitStr := fmt.Sprintf("sequentially-generate-planet-mbtiles started: %+v\n", cfg)
	cfgCompare(lgInitStr)
	lg.rep.Printf(lgInitStr)

	cloneRepos()

	setupContainers(df)

	if fl.stage {
		lg.rep.Println("stage flag set; staging complete; exiting...")
		os.Exit(exitOK)
	}

	// **Bring the PBF up to date BEFORE anything reads it.** Everything
	// downstream -- slicing, linework, tilemaker -- consumes the source, so
	// the diffs have to land first or the build is of yesterday's data with
	// today's sequence number recorded against it.
	//
	// Exits early and deliberately when there is nothing to fetch, rather
	// than rebuilding a region that has not changed.
	if fl.updateRegion != "" {
		if !applyRegionUpdates() {
			lg.rep.Println("already up to date; nothing to rebuild")
			return exitOK
		}
	}

	if !cfg.MergeOnly {
		downloadOsmData()

		unzipSourceData()

		moveOcean()

		// Rank the waterways before tilemaker runs, because the lua reads
		// river-spans.lua as it processes ways. Non-fatal: without it the lua
		// falls back to its default zoom, which is the old behaviour.
		runLinework(installLinework())

		c := make(chan os.Signal)
		signal.Notify(c, os.Interrupt, syscall.SIGTERM)
		go func() {
			<-c
			cleanContainers()
			os.Exit(1)
		}()
		defer close(c)

		if !cfg.SkipSlicing {
			count := 0
			slicingDone := false

			filepath.Walk(pth.pbfSlicesDir, func(path string, info os.FileInfo, err error) error {
				if !info.IsDir() && !strings.Contains(path, "converted-") {
					count++
				}
				if strings.Contains(path, "converted-") {
					slicingDone = true
				}
				return nil
			})

			if count != 0 {
				lg.rep.Println("previous progress detected; attempting to continue...")
				pbb := extract.IncompleteProgress(cfg.PbfFile, pth.pbfSlicesDir, ct.gdal, lg.err, lg.rep)
				if pbb != "" {
					np, err := extract.Extract(cfg.PbfFile, filepath.Join(pth.pbfDir, "resume.osm.pbf"), pbb, ct.osmium)
					if err != nil || np == "" {
						lg.err.Println("failed to continue previous progress; will attempt to continue from scratch... ", err)
					}
					if np != "" {
						cfg.PbfFile = np
						filepath.Walk(pth.pbfDir, func(path string, info os.FileInfo, err error) error {
							if !info.IsDir() {
								if !strings.Contains(path, "slices") && !strings.Contains(path, "resume") {
									log.Println("removing dirty files: ", path)
									return os.Remove(path)
								}
							}
							return nil
						})
					}
				} else {
					lg.rep.Println("failed to get previous progress; starting from scratch...")
					filepath.Walk(pth.pbfDir, func(path string, info os.FileInfo, err error) error {
						if !info.IsDir() {
							if strings.Contains(path, "resume") || strings.Contains(path, "tmp") {
								log.Println("removing dirty files: ", path)
								return os.Remove(path)
							}
						}
						return nil
					})
				}
			}

			if !slicingDone {
				lg.rep.Println("slice generation started; there may be significant gaps between logs")
				lg.rep.Printf("target file size: %d MB\n", uint64(math.Floor(float64(cfg.MaxRamMb)/15)))
				runtime.GC()
				extract.TreeSlicer(cfg.PbfFile, pth.pbfSlicesDir, pth.pbfDir, uint64(math.Floor(float64(cfg.MaxRamMb)/15)), ct.gdal, ct.osmium, lg.err, lg.prog, lg.rep)
			} else {
				lg.rep.Println("slicing already complete; moving on to tile generation")
			}

			filepath.Walk(pth.pbfSlicesDir, func(path string, info os.FileInfo, err error) error {
				if err != nil {
					lg.rep.Fatalf(err.Error())
				}
				system.SetUserOwner(path)
				if !info.IsDir() {
					if !strings.Contains(path, "converted-") {
						runtime.GC()
						if !cfg.OutAsDir {
							mbtiles.Generate(path, pth.mbtilesDir, pth.coastlineDir, pth.landcoverDir, cfg.TilemakerConfig, cfg.TilemakerProcess, cfg.OutAsDir, ct.tilemaker, lg.err, lg.prog, lg.rep)
						} else {
							mbtiles.Generate(path, pth.outDir, pth.coastlineDir, pth.landcoverDir, cfg.TilemakerConfig, cfg.TilemakerProcess, cfg.OutAsDir, ct.tilemaker, lg.err, lg.prog, lg.rep)
						}
						os.Rename(path, filepath.Join(filepath.Dir(path), "converted-"+filepath.Base(path)))
					} else {
						lg.rep.Printf("already converted; skipping %s\n", path)
					}
				}
				return nil
			})
		}
	}

	final := pth.outDir

	if !cfg.OutAsDir {
		runtime.GC()
		f := planet.Generate(pth.mbtilesDir, pth.outDir, ct.tippecanoe, lg.err, lg.prog, lg.rep)
		final = f
	}

	if !cfg.OutAsDir && final == pth.outDir {
		lg.rep.Printf("Hmmm - we think you will find success at %s, but we can't quite tell for some reason... Maybe we don't have permission to see?\n", pth.outDir)
	} else {
		lg.rep.Println("success: ", final)
	}

	system.SetUserOwner(final)

	// **Splice last, and only when asked.** Everything above this line is
	// the build exactly as it was: -si only says that this output is a
	// REGION rather than a tileset in its own right, so merge it into the
	// one already serving instead of leaving it to be copied by hand.
	//
	// Copying by hand is what we do today, and it is why dropping a Croatia
	// build onto blip.im blanks the rest of the world.
	if fl.spliceInto != "" {
		update.Splice(final, fl.spliceInto, lg.err, lg.prog, lg.rep)
		final = fl.spliceInto
	}

	endMessage(final)

	return exitOK
}

// applyRegionUpdates fetches and applies the Geofabrik diffs between the
// sequence our PBF was last brought to and the one published now. It reports
// whether anything changed, so an unchanged region does not trigger a
// pointless rebuild.
//
// The local sequence is recorded only AFTER osmium succeeds. An interrupted
// update therefore retries the same range next time rather than skipping it,
// which would leave a silent hole in the data.
func applyRegionUpdates() bool {
	remote, err := update.RemoteState(fl.updateRegion)
	if err != nil {
		lg.err.Fatalf("reading remote state for %s: %v", fl.updateRegion, err)
	}

	local, err := update.LocalState(cfg.PbfFile)
	if err != nil {
		// No sidecar yet. Record where we are and rebuild once, rather than
		// guessing a start point and applying diffs the PBF already contains.
		lg.rep.Printf("no recorded sequence for %s; adopting %d and rebuilding once\n",
			filepath.Base(cfg.PbfFile), remote.Sequence)
		if err := update.SetLocalState(cfg.PbfFile, remote); err != nil {
			lg.err.Fatal(err)
		}
		return true
	}

	if local.Sequence >= remote.Sequence {
		lg.rep.Printf("%s is at sequence %d, remote is %d\n",
			filepath.Base(cfg.PbfFile), local.Sequence, remote.Sequence)
		return false
	}

	changes := update.Fetch(fl.updateRegion, local.Sequence, remote.Sequence,
		filepath.Join(pth.pbfDir, "changes"), lg.err, lg.prog, lg.rep)

	update.Apply(cfg.PbfFile, changes, ct.osmium, lg.err, lg.prog, lg.rep)

	if err := update.SetLocalState(cfg.PbfFile, remote); err != nil {
		lg.err.Fatal(err)
	}
	lg.prog.Printf("UPDATE: %s advanced from sequence %d to %d\n",
		filepath.Base(cfg.PbfFile), local.Sequence, remote.Sequence)
	return true
}

func endMessage(out string) {
	fmt.Printf(`
   __________________________________________________
  |                                                  |
  |               DRIFTER MAP SERVER                 |
  |             PLANET.MBTILES FORGED                |
  |__________________________________________________|

PAYLOAD: %s

[ 1. DEPLOY IT ]
    cp <payload> /home/blip/tiles-serve/planet.mbtiles
    docker restart martin

[ 2. THE TILE SERVER ]
Martin reads /home/blip/tiles-serve as /data, so adding a tileset needs no
root: drop the .mbtiles in, add a line to the config, restart.

    config:  ~/.config/martin/martin.config.yaml   (bind-mounted to /etc)
    bounce:  docker restart martin
    fresh:   docker run -d --name martin --restart unless-stopped \
               -p 3000:3000 -v /home/blip/tiles-serve:/data \
               ghcr.io/maplibre/martin

Served at https://blip.im/<source-name> -- e.g. /planet, /roads, /graticule.
A TileJSON of 0 layers means the metadata JSON is unparseable, not that the
tiles are empty: tile-join writes a bare inf for infinite values and that
is not valid JSON.

[ 3. THE FRONTEND ]
    /var/www/blip          repo github.com/kuuleo/www
    blip/index.html        reads ?style=, falls back to blip/style.json
    blip/sprite/           sprite.png + sprite.json, and @2x
    blip/fonts/            PBF glyph ranges

    live:  https://blip.im/
    test:  https://blip.im/?style=style-coast-b

[ 4. THE STYLE RULES LIVE IN TWO PLACES ]
Which roads exist at a zoom, and what a shield is called, are decided in the
LUA -- not the style. The style can only change how things look.

    ~/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources/
        config-drifter.json    the -tc argument: layers, zooms, shapefiles
        process-drifter.lua    the -tp argument: OSM tags -> layers

[ 5. REBUILD FROM SCRATCH ]
    cd /home/blip/drifter-map-server/map-repos/kuuleo/sequentially-generate-planet-mbtiles && \
    rm -rf ./data/logs/* ./data/mbtiles/* ./data/out/* ./data/pbf/slices/* && \
    ./bin/sequentially-generate-planet-mbtiles--unix-amd64-v3.1.0 \
      -p ./data/pbf/britain-and-ireland-latest.osm.pbf \
      -w ./data \
      -tc "$HOME/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources/config-drifter.json" \
      -tp "$HOME/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources/process-drifter.lua" && \
    cp ./data/out/planet.mbtiles /home/blip/tiles-serve/planet.mbtiles && \
    docker restart martin

Source data lives in ./data/coastline (water_polygons.shp for ocean areas,
lines.shp for the coast itself) and ./data/landcover. moveOcean flattens
coastline/ before the build, so nested subfolders will not be found.

[ 6. DIAGNOSTICS ]
The HUD top-left prints the style file, zoom, centre, and every layer
currently drawing with a feature count. Click any label or road to dump its
layer, source-layer, class, network and sprite id.

A hard refresh is part of reading it: a cached index.html reports on a style
it is not drawing.

`, out)
}

func cfgCompare(lgInitStr string) {
	f, err := os.Open(filepath.Join(pth.logsDir, "rep.log"))
	if err != nil {
		lg.err.Println("unable to open log file: ", filepath.Join(pth.logsDir, "rep.log"))
		return
	}
	s, err := io.ReadAll(f)
	if err != nil {
		lg.err.Println("unable to read log file: ", filepath.Join(pth.logsDir, "rep.log"))
		return
	}
	idx := strings.LastIndex(string(s), "sequentially-generate-planet-mbtiles started: ")
	if idx > 0 {
		ss := strings.Split(string(s)[idx:], "\n")
		if strings.TrimSpace(ss[0]) != strings.TrimSpace(lgInitStr) {
			lg.rep.Println("resumption of a previously stopped execution with different parameters detected")
			fmt.Println("UNKNOWN THINGS CAN HAPPEN WHEN RESUMING WITH DIFFERENT PARAMETERS. You should only proceed if you are confident that your changed parameters will have no adverse affect on the end result or are prepared to accept the outcome; otherwise you should clean the working/output directories and start again (you can save and replace downloaded files if requried). DO YOU WISH TO CONTINUE? yes/no")
			r := bufio.NewReader(os.Stdin)
			a, err := r.ReadString('\n')
			if err != nil {
				lg.err.Fatal("unable to read answer to resumption question; aborting; recommend starting fresh")
			}
			if a != "yes\n" && a != "y\n" {
				os.Exit(exitOK)
			}
		}
	}
}
