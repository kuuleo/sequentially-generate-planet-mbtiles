package sequentiallygenerateplanetmbtiles

import (
	"bufio"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/lambdajack/lj_go/pkg/lj_json"
)

type configuration struct {
	srcFileProvided  bool
	PbfFile          string `json:"pbfFile"`
	WorkingDir       string `json:"workingDir"`
	OutDir           string `json:"outDir"`
	ExcludeOcean     bool   `json:"excludeOcean"`
	ExcludeLanduse   bool   `json:"excludeLanduse"`
	TilemakerConfig  string `json:"TilemakerConfig"`
	TilemakerProcess string `json:"TilemakerProcess"`
	MaxRamMb         uint64 `json:"maxRamMb"`
	OutAsDir         bool   `json:"outAsDir"`
	SkipSlicing      bool   `json:"skipSlicing"`
	MergeOnly        bool   `json:"mergeOnly"`
	SkipDownload     bool   `json:"skipDownload"`
}

func initConfig() {
	if fl.config == "" {
		setConfigByFlags()
	} else {
		setConfigByJSON()
	}

	verifyPaths()

	cfg.PbfFile = convertAbs(cfg.PbfFile)
	cfg.WorkingDir = convertAbs(cfg.WorkingDir)
	cfg.OutDir = convertAbs(cfg.OutDir)
}

func setConfigByJSON() {
	err := lj_json.DecodeTo(cfg, fl.config, 1000)
	if err != nil {
		log.Printf("Unable to decode config: %s", err)
		os.Exit(exitInvalidJSON)
	}
	if cfg.MaxRamMb == 0 {
		cfg.MaxRamMb = getRam()
	}
}

func setConfigByFlags() {
	cfg.PbfFile = fl.pbfFile
	cfg.WorkingDir = fl.workingDir
	cfg.OutDir = fl.outDir
	cfg.ExcludeOcean = fl.excludeOcean
	cfg.ExcludeLanduse = fl.excludeLanduse
	cfg.TilemakerConfig = fl.tilemakerConfig
	cfg.TilemakerProcess = fl.tilemakerProcess
	cfg.MaxRamMb = getRam()
	cfg.OutAsDir = fl.outAsDir
	cfg.SkipSlicing = fl.skipSlicing
	cfg.MergeOnly = fl.mergeOnly
	cfg.SkipDownload = fl.skipDownload
}

func setTmPaths() {
	if cfg.TilemakerProcess == "" || strings.ToLower(cfg.TilemakerProcess) == "tileserver-gl-basic" {
		cfg.TilemakerProcess = filepath.Join(pth.temp, "tilemaker", "resources", "process-openmaptiles.lua")
		log.Println("using tileserver-gl-basic style target")
	}

	if cfg.TilemakerProcess == "sgpm-bright" {
		cfg.TilemakerProcess = filepath.Join(pth.temp, "tilemaker", "resources", "process-bright.lua")
		log.Println("using sgpm-bright style target")
	}

	if cfg.TilemakerConfig == "" {
		cfg.TilemakerConfig = filepath.Join(pth.temp, "tilemaker", "resources", "config-openmaptiles.json")
	}

	cfg.TilemakerConfig = convertAbs(cfg.TilemakerConfig)
	cfg.TilemakerProcess = convertAbs(cfg.TilemakerProcess)
}

func verifyPaths() {
	if cfg.PbfFile != "" {
		if _, err := os.Stat(cfg.PbfFile); os.IsNotExist(err) {
			log.Fatalf("planet file does not exist: %s", cfg.PbfFile)
		}
		cfg.srcFileProvided = true
	} else {
		if fl.test {
			cfg.PbfFile = filepath.Join(cfg.WorkingDir, "pbf", "morocco-latest.osm.pbf")
		} else {
			cfg.PbfFile = filepath.Join(cfg.WorkingDir, "pbf", "planet-latest.osm.pbf")
		}
	}

	if cfg.TilemakerConfig != "" {
		if _, err := os.Stat(cfg.TilemakerConfig); os.IsNotExist(err) {
			log.Fatalf("tilemaker config does not exist: %s", cfg.TilemakerConfig)
		}
	}

	if cfg.TilemakerProcess != "" && cfg.TilemakerProcess != "sgpm-bright" && cfg.TilemakerProcess != "tileserver-gl-basic" {
		if _, err := os.Stat(cfg.TilemakerProcess); os.IsNotExist(err) {
			log.Fatalf("tilemaker process does not exist: %s", cfg.TilemakerProcess)
		}
	}
}

func getRam() uint64 {
	if fl.maxRamMb != 0 {
		return fl.maxRamMb
	}

	var memTotalKb uint64

	f, err := os.Open("/proc/meminfo")
	if err != nil {
		log.Printf("Unable to open /proc/meminfo: %s", err)
		memTotalKb = 4096 * 1024
	} else {
		defer f.Close()

		scanner := bufio.NewScanner(f)

		// **MemAvailable, not MemTotal.** MemTotal is the size of the
		// machine; MemAvailable is what this process can actually get. On a
		// box reserving 15.4 GB as idle hugepages they differ by 36%, and
		// since the slice target is MaxRamMb/15 every slice came out sized
		// for a machine that much larger than the one it ran on. North
		// America OOM-killed twice on 2026-12-29 for exactly this, and the
		// diagnosis is in drifter/docs/why-builds-run-out-of-memory.md.
		//
		// MemTotal is kept as the fallback: MemAvailable is absent on
		// kernels before 3.14, and a wrong-but-large number is better than
		// refusing to run.
		memAvailStr := ""
		memTotalStr := ""

		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "MemAvailable:") {
				memAvailStr = regexp.MustCompile(`[0-9]+`).FindString(line)
			} else if strings.HasPrefix(line, "MemTotal:") {
				memTotalStr = regexp.MustCompile(`[0-9]+`).FindString(line)
			}
		}

		memSrc := "MemAvailable"
		memStr := memAvailStr
		if memStr == "" {
			memSrc = "MemTotal (MemAvailable absent)"
			memStr = memTotalStr
		}

		memTotalKb, err = strconv.ParseUint(memStr, 10, 64)
		if err != nil {
			log.Printf("Unable to parse %s: %s", memSrc, err)
			memTotalKb = 4096 * 1024
		} else {
			log.Printf("usable ram: %d MB (from %s)", memTotalKb/1024, memSrc)
		}
	}

	if (memTotalKb / 1024) < 2048 {
		log.Printf("system ram is less than 2 GB; this is dangerously low, but we will do our best!")
		return 1024
	}

	memTotalMb := memTotalKb / 1024

	totalRamToUse := memTotalMb - 2048

	if totalRamToUse < 1024 {
		totalRamToUse = 1024
	}

	log.Printf("attempting to use not more than %d MB of ram", totalRamToUse)

	return totalRamToUse
}
