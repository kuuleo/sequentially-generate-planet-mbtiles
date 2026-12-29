package update

import (
	"compress/gzip"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Geofabrik publishes a daily change file for every extract it offers, beside
// the extract itself:
//
//	https://download.geofabrik.de/north-america-updates/state.txt
//	https://download.geofabrik.de/north-america-updates/000/005/018.osc.gz
//
// The sequence number is zero-padded to nine digits and split into three
// directories, so 5018 becomes 000/005/018. Confirmed against the live server
// before this was written: both the state file and that diff return 200.
const geofabrik = "https://download.geofabrik.de"

// State is what a Geofabrik .state.txt carries. Only the sequence matters for
// deciding what to fetch; the timestamp is kept because it is the only
// human-readable answer to "how stale is this tileset".
type State struct {
	Sequence  int
	Timestamp time.Time
}

// RemoteState reads the current state for a region, e.g. "north-america" or
// "europe/croatia" — the same path used for the extract itself.
func RemoteState(region string) (State, error) {
	return fetchState(fmt.Sprintf("%s/%s-updates/state.txt", geofabrik, region))
}

// LocalState reads the sequence a PBF was last updated to. It lives in a
// sidecar beside the PBF rather than inside it, because a PBF carries no
// such field and guessing from its timestamps is how a pipeline silently
// applies the same diff twice.
func LocalState(pbf string) (State, error) {
	return fetchStateFile(pbf + ".state.txt")
}

// SetLocalState records the sequence a PBF has been brought up to. Written
// only after osmium has succeeded, so an interrupted update is retried rather
// than skipped.
func SetLocalState(pbf string, s State) error {
	body := fmt.Sprintf("timestamp=%s\nsequenceNumber=%d\n",
		s.Timestamp.UTC().Format("2006-01-02T15\\:04\\:05Z"), s.Sequence)
	return os.WriteFile(pbf+".state.txt", []byte(body), 0o644)
}

// ChangeURLs lists the diffs needed to go from one sequence to another,
// oldest first. osmium applies them in order and the order is not optional:
// a later diff may delete an object an earlier one created.
func ChangeURLs(region string, from, to int) []string {
	var urls []string
	for s := from + 1; s <= to; s++ {
		urls = append(urls, fmt.Sprintf("%s/%s-updates/%s.osc.gz", geofabrik, region, seqPath(s)))
	}
	return urls
}

// seqPath turns 5018 into "000/005/018".
func seqPath(seq int) string {
	p := fmt.Sprintf("%09d", seq)
	return p[0:3] + "/" + p[3:6] + "/" + p[6:9]
}

// Fetch downloads the change files into dir and returns their local paths,
// oldest first. A diff that fails to download stops the run: applying a gap
// would leave the PBF quietly wrong, which is worse than being out of date.
func Fetch(region string, from, to int, dir string, elg, plg, rlg *log.Logger) []string {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		elg.Fatal(err)
	}
	urls := ChangeURLs(region, from, to)
	rlg.Printf("fetching %d change file(s) for %s, sequence %d -> %d\n", len(urls), region, from, to)

	var paths []string
	for i, u := range urls {
		dst := filepath.Join(dir, fmt.Sprintf("%09d.osc.gz", from+1+i))
		if err := download(u, dst); err != nil {
			elg.Fatalf("fetching %s: %v", u, err)
		}
		paths = append(paths, dst)
	}
	plg.Printf("CHANGES: downloaded %d file(s) for %s\n", len(paths), region)
	return paths
}

func download(url, dst string) error {
	resp, err := http.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %s", resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	// Rename last, so an interrupted download never looks like a complete
	// one on the next run.
	return os.Rename(tmp, dst)
}

func fetchState(url string) (State, error) {
	resp, err := http.Get(url)
	if err != nil {
		return State{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return State{}, fmt.Errorf("status %s for %s", resp.Status, url)
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		return State{}, err
	}
	return parseState(string(b))
}

func fetchStateFile(path string) (State, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return State{}, err
	}
	return parseState(string(b))
}

// parseState reads the two fields we need. The timestamp arrives with its
// colons backslash-escaped, because the format is a Java properties file:
//
//	timestamp=2026-12-28T21\:21\:02Z
//	sequenceNumber=5018
func parseState(s string) (State, error) {
	var out State
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		switch strings.TrimSpace(k) {
		case "sequenceNumber":
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return out, fmt.Errorf("sequenceNumber %q: %w", v, err)
			}
			out.Sequence = n
		case "timestamp":
			t, err := time.Parse(time.RFC3339, strings.ReplaceAll(strings.TrimSpace(v), "\\:", ":"))
			if err == nil {
				out.Timestamp = t
			}
		}
	}
	if out.Sequence == 0 {
		return out, fmt.Errorf("no sequenceNumber found")
	}
	return out, nil
}

// Gunzip expands a .osc.gz in place, returning the .osc path. osmium reads
// gzipped change files directly, so this exists only for inspecting a diff by
// hand when something looks wrong — which, on this project's record, it will.
func Gunzip(src string) (string, error) {
	dst := strings.TrimSuffix(src, ".gz")
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	zr, err := gzip.NewReader(in)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", err
	}
	defer out.Close()
	_, err = io.Copy(out, zr)
	return dst, err
}
