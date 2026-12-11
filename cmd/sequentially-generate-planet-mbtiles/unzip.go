package sequentiallygenerateplanetmbtiles

import (
	"path/filepath"
	"strings"
)

type unzipInformation struct {
	srcPath  string
	destPath string
}

func unzipSourceData() {
	unzipInfo := []unzipInformation{
		{srcPath: filepath.Join(pth.workingDir, "water-polygons-split-4326.zip"), destPath: pth.coastlineDir},
		{srcPath: filepath.Join(pth.workingDir, "coastlines-split-4326.zip"), destPath: pth.coastlineDir},
		{srcPath: filepath.Join(pth.workingDir, "ne_10m_urban_areas.zip"), destPath: pth.landCoverUrbanDepth},
		{srcPath: filepath.Join(pth.workingDir, "ne_10m_antarctic_ice_shelves_polys.zip"), destPath: pth.landCoverIceShelvesDepth},
		{srcPath: filepath.Join(pth.workingDir, "ne_10m_glaciated_areas.zip"), destPath: pth.landCoverGlaciatedDepth},
	}

	for _, info := range unzipInfo {
		if cfg.ExcludeOcean && strings.Contains(info.srcPath, "water") {
			continue
		}

		if cfg.ExcludeLanduse && strings.Contains(info.srcPath, "ne_") {
			continue
		}

		lg.rep.Println("unzipping", info.srcPath)
		// lj_archive.Unzip(info.srcPath, info.destPath)
		unzipSource(info.srcPath, info.destPath)
	}
}
