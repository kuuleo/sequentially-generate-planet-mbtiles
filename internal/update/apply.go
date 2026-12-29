package update

import (
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/kuuleo/sequentially-generate-planet-mbtiles/internal/docker"
)

// Apply brings a PBF up to date by handing the change files to osmium, in the
// same container the extract step already uses.
//
// **osmium writes a new file rather than editing in place**, which is why this
// writes beside the source and renames at the end. The pipeline has been bitten
// by the opposite habit: it CONSUMES its source PBF during a build, leaving a
// 118-byte resume.osm.pbf, and every run has to restore the original first.
// An update that destroyed its own input on failure would be the same trap
// with a longer fuse, since the input here is the only copy that is current.
//
// The changes are applied in ONE osmium invocation rather than one per diff.
// osmium merges them internally and applies the result, which is both faster
// and correct where a later diff deletes something an earlier one created —
// applying them one at a time is also correct, but only if nothing fails
// halfway, and this way there is no halfway.
func Apply(pbf string, changes []string, osmium *docker.Container, elg, plg, rlg *log.Logger) {
	if len(changes) == 0 {
		rlg.Printf("no change files to apply to %s\n", filepath.Base(pbf))
		return
	}

	pbf, err := filepath.Abs(pbf)
	if err != nil {
		elg.Fatal(err)
	}
	changeDir, err := filepath.Abs(filepath.Dir(changes[0]))
	if err != nil {
		elg.Fatal(err)
	}

	out := pbf + ".updated"

	osmium.Volumes = []docker.Volume{
		{Container: "/pbf", Host: filepath.Dir(pbf)},
		{Container: "/changes", Host: changeDir},
	}

	args := []string{"osmium", "apply-changes", "--overwrite",
		"-o", "/pbf/" + filepath.Base(out),
		"/pbf/" + filepath.Base(pbf)}
	for _, c := range changes {
		args = append(args, "/changes/"+filepath.Base(c))
	}

	rlg.Printf("applying %d change file(s) to %s\n", len(changes), filepath.Base(pbf))
	if err := osmium.Execute(args); err != nil {
		os.Remove(out)
		elg.Fatalf("applying changes to %s: %v", filepath.Base(pbf), err)
	}

	// Only now is the original replaced. If osmium failed, the source is
	// untouched and the next run retries the same range.
	st, err := os.Stat(out)
	if err != nil || st.Size() == 0 {
		os.Remove(out)
		elg.Fatalf("osmium produced no output for %s", filepath.Base(pbf))
	}
	if err := os.Rename(out, pbf); err != nil {
		elg.Fatal(err)
	}

	plg.Printf("CHANGES: %s updated with %d change file(s), now %s\n",
		filepath.Base(pbf), len(changes), humanBytes(st.Size()))
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/float64(1<<20))
	default:
		return fmt.Sprintf("%d B", n)
	}
}
