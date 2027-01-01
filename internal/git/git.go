package git

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Repo struct {
	Url string
	Dst string

	// Branch is the branch to clone, and empty means whatever the remote
	// calls its default. Naming it matters because a re-clone is how this
	// package recovers from a wrong remote, and an unnamed branch recovers
	// onto the default one -- which for a fork whose work lives elsewhere is
	// the wrong place to land. Setting it makes the recovery land where the
	// pipeline actually builds from.
	Branch string
}

func (r Repo) Clone() error {
	if _, err := os.Stat(r.Dst); err == nil {
		// A directory existing is not evidence that it holds what we asked
		// for. On 2026-03-23 the repo list was repointed -- three mirrors
		// back to upstream, tilemaker and tippecanoe to our own forks -- and
		// nothing re-cloned, because existence was the only test. Ten months
		// later all five cached clones still pointed at the abandoned fork,
		// and the pipeline reported success the whole time.
		have, err := originUrl(r.Dst)
		switch {
		case err != nil:
			log.Printf("%s exists but its origin cannot be read (%v); re-cloning", r.Dst, err)
		case sameRepo(have, r.Url):
			log.Printf("git repo %s already exists at %s, skipping clone", r.Dst, have)
			log.Print(r.describe())
			r.warnIfOffBranch()
			return nil
		default:
			log.Printf("%s was cloned from %s, want %s; re-cloning", r.Dst, have, r.Url)
		}

		if err := os.RemoveAll(r.Dst); err != nil {
			return err
		}
	}

	args := []string{"clone"}
	if r.Branch != "" {
		args = append(args, "--branch", r.Branch)
	}
	args = append(args, r.Url, r.Dst)

	cmd := exec.Command("git", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	cmd.Wait()

	log.Print(r.describe())
	return nil
}

// warnIfOffBranch says so when an existing checkout is not on the branch the
// pipeline names, and does nothing about it. Checking out the right branch
// here would be the destructive move this package refuses: the server's
// checkout is pushed to directly, so a commit can exist there and nowhere
// else, and switching branches under it would hide work rather than fix it.
func (r Repo) warnIfOffBranch() {
	if r.Branch == "" {
		return
	}

	out, err := exec.Command("git", "-C", r.Dst, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return
	}

	if on := strings.TrimSpace(string(out)); on != r.Branch {
		log.Printf("WARNING: %s is on branch %s but the pipeline builds %s from %s - the build will use %s",
			r.Dst, on, filepath.Base(r.Dst), r.Branch, on)
	}
}

// describe names the commit the clone is sitting on, for the log.
//
// It reports and does not enforce, and that asymmetry is deliberate. The
// obvious companion to the origin check above is a fetch and reset, and here
// it would be destructive: the server's checkout is pushed to directly from
// the Mac, because its deploy key is read-only by design, and it sits on a
// branch the configured Url does not name. Resetting to that remote would
// silently revert a hand-pushed commit. Rebuilding an image from a stale
// checkout is idempotent and costs minutes, so that side acts (see
// internal/docker) while this one only says what it has.
//
// Saying it is the part that was missing. On 2026-12-31 a checkout 105
// commits behind its image produced working builds for months with nothing
// in any log naming either commit.
func (r Repo) describe() string {
	rev, err := exec.Command("git", "-C", r.Dst, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return "  " + r.Dst + " is not a readable git checkout"
	}

	branch, err := exec.Command("git", "-C", r.Dst, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		branch = []byte("unknown")
	}

	state := "clean"
	if st, err := exec.Command("git", "-C", r.Dst, "status", "--porcelain").Output(); err == nil {
		if len(strings.TrimSpace(string(st))) > 0 {
			state = "UNCOMMITTED CHANGES"
		}
	}

	return "  " + r.Dst + " at " + strings.TrimSpace(string(rev)) +
		" (" + state + "), branch " + strings.TrimSpace(string(branch))
}

func originUrl(dst string) (string, error) {
	out, err := exec.Command("git", "-C", dst, "remote", "get-url", "origin").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// sameRepo compares two remotes by host and path, so the ssh and https
// spellings of one repository are not mistaken for two.
func sameRepo(a, b string) bool {
	return normalise(a) == normalise(b)
}

func normalise(u string) string {
	u = strings.TrimSpace(strings.ToLower(u))
	u = strings.TrimSuffix(u, "/")
	u = strings.TrimSuffix(u, ".git")
	u = strings.TrimPrefix(u, "https://")
	u = strings.TrimPrefix(u, "http://")
	u = strings.TrimPrefix(u, "ssh://")
	u = strings.TrimPrefix(u, "git@")
	// git@host:owner/repo and https://host/owner/repo differ only here.
	u = strings.Replace(u, ":", "/", 1)
	return u
}
