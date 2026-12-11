package planet

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/docker"
)

func Generate(src, dst string, tippecanoe *docker.Container, elg, plg, rlg *log.Logger) string {
	fi, err := os.ReadDir(src)
	if err != nil {
		elg.Fatal(err)
	}

	var b []string
	for _, f := range fi {
		if !f.IsDir() {
			b = append(b, "/data/"+f.Name())
		}
	}

	if len(b) == 0 {
		elg.Fatalf("cannot find any tiles to merge in %s - have you generated any?", src)
	}

	if _, err := os.Stat(filepath.Join(dst, "planet.mbtiles")); os.IsNotExist(err) {
		f, err := os.Create(filepath.Join(dst, "planet.mbtiles"))
		if err != nil {
			elg.Fatal(err)
		}
		f.Close()
	}

	tippecanoe.Volumes = []docker.Volume{
		{
			Container: "/data",
			Host:      src,
		},
		{
			Container: "/merged",
			Host:      dst,
		},
	}

	rlg.Println("merging: ", strings.ReplaceAll(strings.Join(b, " "), "/data/", "..."))

	err = tippecanoe.Execute(append([]string{"/usr/local/bin/tile-join", "--force", "--output=/merged/planet.mbtiles"}, b...))
	if err != nil {
		elg.Fatalf("failed to merge mbtiles: %V", err)
	}
	plg.Println("MERGING: successfully merged: ", strings.ReplaceAll(strings.Join(b, " "), "/data/", "..."))
	unlockOut, unlockErr := exec.Command("docker", "run", "--rm", "-v", dst+":/merged", "alpine", "chmod", "666", "/merged/planet.mbtiles").CombinedOutput()
	if unlockErr != nil {
		elg.Fatalf("failed to unlock planet.mbtiles: %v (%s)", unlockErr, strings.TrimSpace(string(unlockOut)))
	}
	plg.Println("PERMISSIONS: successfully unlocked planet.mbtiles for Python script")

	pyScript := `import glob, json, os, sqlite3, sys
src, dst = sys.argv[1], sys.argv[2]
layers = {}
for f in sorted(glob.glob(os.path.join(src, "*.mbtiles"))):
    for row in sqlite3.connect(f).execute("SELECT value FROM metadata WHERE name='json'"):
        for l in json.loads(row[0]).get("vector_layers", []):
            layers.setdefault(l["id"], l)
db = sqlite3.connect(os.path.join(dst, "planet.mbtiles"))
meta = {}
meta["vector_layers"] = list(layers.values())
db.execute("INSERT OR REPLACE INTO metadata (name, value) VALUES ('json', ?)", (json.dumps(meta),))
db.commit()
print(f"merged {len(layers)} vector_layers")
`
	if out, err := exec.Command("python3", "-c", pyScript, src, dst).CombinedOutput(); err != nil {
		rlg.Printf("could not merge vector_layers metadata: %v (%s)", err, strings.TrimSpace(string(out)))
	} else {
		plg.Printf("METADATA: %s into planet.mbtiles", strings.TrimSpace(string(out)))
	}

	return filepath.Join(dst, "planet.mbtiles")
}
