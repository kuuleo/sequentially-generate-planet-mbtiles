# sequentially-generate-planet-mbtiles — the Drifter fork

Slices a PBF into chunks, runs tilemaker on each, and tile-joins the results
into one `planet.mbtiles`. Forked so the pipeline can carry our own tilemaker
config and lua, and one extra stage of our own.

Upstream: [lambdajack/sequentially-generate-planet-mbtiles](https://github.com/lambdajack/sequentially-generate-planet-mbtiles).
Reasoning for everything below lives in
[`kuuleo/drifter`](https://github.com/kuuleo/drifter) under `docs/tiles.md`.

## What we actually run

```sh
cd ~/drifter-map-server/map-repos/kuuleo/sequentially-generate-planet-mbtiles
rm -rf ./data/logs/* ./data/mbtiles/* ./data/out/* ./data/pbf/slices/*
./bin/sequentially-generate-planet-mbtiles--unix-amd64-v3.1.0 \
  -p ./data/pbf/britain-and-ireland-latest.osm.pbf \
  -w ./data \
  -tc "$HOME/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources/config-drifter.json" \
  -tp "$HOME/.cache/sequentially-generate-planet-mbtiles/tilemaker/resources/process-drifter.lua"
```

Britain and Ireland end to end: about 21 minutes. The output lands in
`data/out/planet.mbtiles` and **nothing is deployed** — the live map keeps
serving until you copy it across, and that copy is `cp` to a new name then
`mv`, never `cp` over the live file.

## What this fork adds

**`linework`** — a stage between `moveOcean()` and the slicing loop
(`cmd/.../linework.go`). It measures how far each named waterway actually
reaches and writes `river-spans.lua` into the tilemaker resources directory,
which the lua reads while processing ways.

It exists because tilemaker cannot do it: `Length()` is per OSM **way** and
returns 0 for a relation, and a river is many ways — the Thames is 558 of
them whose longest piece is 9.4km of a 378km river. Ranking by way puts the
Thames below a 10km stream that happens to be a single way.

Non-fatal by design. Without the table the lua falls back to a default zoom,
which is the behaviour before the stage existed.

Also: `coastlines-split-4326.zip` added to the downloader, and the merge log
line fixed so `METADATA:` carries its separator.

## Where our config lives

```
~/.cache/sequentially-generate-planet-mbtiles/
  tilemaker/resources/config-drifter.json   layers, zoom ranges, sources
  tilemaker/resources/process-drifter.lua   OSM tags -> layers, attributes
  linework/                                 installed by this program
  gdal/  osmium/  tippecanoe/               cloned by cloneRepos()
```

The program clones those into `~/.cache/` on every run and skips any that
already exist.

---


## Upstream's documentation

Everything above is ours. What follows is upstream's reference material,
kept because it answers questions that would otherwise mean reading the Go:
the full option list, the flags, and the hardware it needs.

The sales copy, FAQ, serving advice and roadmap have been removed — we serve
with martin, style with our own files, and upstream's roadmap is not ours to
track. The original is one click away at the upstream link above.


### config.json

```bash
sudo ./sequentially-generate-planet-mbtiles--unix-amd64-v3.1.0 -c /path/to/config.json
```

```json
// config.json
// Note if a config.json is provided, the program will ignore all other flags set.
{
  "pbfFile": "",
  "workingDir": "",
  "outDir": "",
  "excludeOcean": false,
  "excludeLanduse": false,
  "TilemakerConfig": "",
  "TilemakerProcess": "",
  "maxRamMb": 0,
  "outAsDir": false,
  "skipSlicing": false,
  "mergeOnly": false,
  "skipDownload": false
}
```

**_pbfFile_** - By default, the program downloads the latest planet data directrly from [OpenStreetMaps](https://planet.openstreetmap.org/). However, if you already have your own pbf file that you would like to use (for example, you may have a historical data set, or subset of the planet), you can provide the path to it here.

**_workingDir_** - This is where files will be downloaded to and files generated as a result of processing osm data will be stored. Temporary files will be stored here. Please ensure your designated working directory has at least 300 GB of space available. If none is provided, a 'data' folder will be created in the current working directory.

**_outDir_** - This is where the final planet.mbtiles file (or folder tree if outAsDir is true) will be placed.

**_excludeOcean_** - By default the program will download the appropriate ocean/sea data and include it in the final output planet.mbtiles. If you do not wish to include the sea tiles (for example to save a little space), then you can set this option to true. If true, the ocean data will not be downloaded either. This can significantly increase the overall speed of generation as there are a lot of ocean tiles and writing them all often manifests as a filesystem io bottleneck. A planet map without ocean tiles however does look strange and empty (it can be hard to identify continent borders etc) - if your target end user is, for example, a customer who expects a pretty map, we would recommend they be included.

**_excludeLanduse_** - By default the program will download the appropriate landuse/landcover data and include it in the final output planet.mbtiles. If you do not wish to include the landcover overlay (for example to save a little space), then you can set this option to true. If true, the landuse data will not be downloaded either.

**_TilemakerConfig_** - **_[note capitalisation]_** The path to the config file that will be passed to [Tilemaker](https://github.com/systemed/tilemaker). See the default used [here](https://github.com/lambdajack/tilemaker/blob/b90347b2a4fd475470b9870b8e44e2829d8e4d6d/resources/config-openmaptiles.json). This will affect things like tags etc which will affect your front end styles when serving. It is reccomended to leave as default (blank) unless you have a specific reason to make changes (for example, you require a language other than english to be the primary language for the generated maps, or wish to change the zoom level (14 by default)).

**_TilemakerProcess_** - **_[note capitalisation]_** The path to the process file that will be passed to [Tilemaker](https://github.com/systemed/tilemaker). See the default used [here](https://github.com/lambdajack/tilemaker/blob/b90347b2a4fd475470b9870b8e44e2829d8e4d6d/resources/process-openmaptiles.lua). Leaving blank will use the default. You can also use a special value to select one of the provided process files to match a given style. The special values are "**tileserver-gl-basic**", "**sgpm-bright**". Copies of the target styles can be viewed [here](configs/styles/). Feel free to copy one of the target styles to your front end project if necessary.

**_maxRamMb_** - Provide the maximum amount of RAM in MB that the process should use. If a linux os is detected, the total system RAM will be detected from /proc/meminfo and a default will be set to a reasonably safe level, maximising the available resources. This assumes that only a minimal amount of system RAM is currently being used (such as an idle desktop environment (<2G)). If you are having memory problems, consider manually setting this flag to a reduced value. Note this is not guaranteed and some margin should be allowed for. The default is set to 4096 if the amount of available ram cannot be detected. This setting is not a hard cap and the program will bleed over if necessary and possible.

**_outAsDir_** - The final output will be a directory of tiles rather than a single mbtiles file. This will generate hundreds of thousands of files in a predetermined directory structure. More information can ba found about this format and why you might use it over a single mbtiles file can be found [here](https://documentation.maptiler.com/hc/en-us/articles/360020886878-Folder-vs-MBTiles-vs-GeoPackage)

**_skipSlicing_** - Skips the intermediate data processing/slicing and looks for existing files to convert into mbtiles in [workingDir]/pbf/slices. This is useful if you wish to experiment with different Tilemaker configs/process (for example if you wish to change the zoom levels or style tagging of the final output). Once the existing files have been converted to mbtiles, they will be merged either to a single file, or to a directory, respecting the -od flag.

**_mergeOnly_** - Skips the entire generation process and instead looks for existing mbtiles in [workingDir]/mbtiles and merges them into a single planet.mbtiles file in the [outDir]. This is useful if you already have a tilesets you wish to merge.

**_skipDownload_** - Skips planet downloading - must be set with skip slicing or merge only. Note, this should not be used if you have your own pbf file you wish to slice. In that case, just supply a path to the file in the pbfFile option and the download will be skipped anyway.


### Flags

**_All options in the config.json can be set with flags. Options unique to flags are:_**

**_-h, --help_** - Print the help message listing all available flags.

**_-v, --version_** - Print version information.

**_-s, --stage_** - Initialise required containers, Dirs and logs based on the supplied config file and then exit. Can be useful to check you are running with correct permissions etc (for example Docker and filesystem), but without running the hard work. It will take some time to build the required containers.

**_-c, --config_** - Provide path to a config.json. No configuration is required. If a config.json is provided, all other "config flags" are ignored and runtime params are derived solely from the config.json. See documentation for example config.json

**_-t, --test_** - Will run the entire program on a much smaller dataset (morocco-latest.osm.pbf). The program will download the test data and generate a planet.mbtiles from it. This is useful for testing both the output and that your system meets the requirements. You cannot set any other flags in conjunction with this flag. if you wish to run your own custom test then please set a config.json file with your own smaller dataset and other options.


## Requirements

### Hardware

1. About 300 GB clear disk space for the entire planet. Probably an SSD unless you like pain, suffering and the watching the slow creep of old age.
2. About 3 GB of clear RAM (so maybe 4/5 GB if used on a desktop pc). We are working on options in the future for lower RAM requirements.
3. Time. As above, this has been written to massively streamline the process of getting a planetary vector tile set for the average person who might not have the strongest hardware or the desire to spend £££ on a 64 core 128 GB RAM server. Unfortunately, if you cut out the cost, you increase the time. Expect the process to take a couple of days from start to finish on small/old hardware.

### Software

1. Have [Docker](https://www.docker.com/) installed.


## Attribution

Please attribute openmaptiles, openstreemap contributors and tippecanoe if any data derived from this program is used in production.


## Licenses

Files generated by `sequentially-generate-planet-mbtiles` are subject to the licenses described by [tippecanoe](https://github.com/mapbox/tippecanoe) and [OpenStreetMap](https://www.openstreetmap.org/copyright). All third party licences can be found in the relevant submodule to this repo. We encourage you to consider them carefully, as always.

`sequentially-generate-planet-mbtiles` is subject to the MIT [license](LICENSE).

