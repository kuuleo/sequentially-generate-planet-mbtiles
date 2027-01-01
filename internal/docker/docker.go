package docker

import (
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
)

// revisionLabel names the commit an image's source was at when it was built.
// It is the OCI standard key, so docker inspect and anything else that knows
// the spec can read an image's provenance without knowing about us.
const revisionLabel = "org.opencontainers.image.revision"

type Container struct {
	Built      bool
	Context    string
	Dockerfile string
	Flags      []string
	Name       string
	Volumes    []Volume

	// SourceDir is the git checkout the build context comes from. Set it and
	// the image is stamped with that checkout's commit, then rebuilt whenever
	// the two disagree. Leave it empty -- as the osmium container must, since
	// its Dockerfile is generated from two separate repos and has no single
	// source commit -- and the old existence check applies unchanged.
	SourceDir string

	// VersionArg is a --build-arg the Dockerfile reads to bake the revision
	// into the binary it compiles, so the program's own --version reports the
	// commit instead of "+nogit". Only set it where the Dockerfile declares
	// such an ARG; docker warns about build-args nothing consumes.
	VersionArg string
}

type Volume struct {
	Container string
	Host      string
}

// decision is what Build does about an image that is already present.
type decision int

const (
	buildFresh   decision = iota // nothing there yet
	buildSkip                    // the image matches, or provenance is unknowable
	buildReplace                 // the image came from a different commit
)

// decide is the whole provenance rule, kept pure so it can be tested without
// a docker daemon. An image carrying no revision label is of unknown origin
// and gets rebuilt once, which is how images predating this code are brought
// under it.
func decide(imageFound bool, have, want string) decision {
	switch {
	case !imageFound:
		return buildFresh
	case want == "":
		return buildSkip
	case have == want:
		return buildSkip
	default:
		return buildReplace
	}
}

func (c *Container) Build() error {
	if c.Built {
		return nil
	}

	if c.Name == "" {
		return fmt.Errorf("container name is empty")
	}

	if c.Dockerfile == "" {
		return fmt.Errorf("dockerfile is empty")
	}

	if c.Context == "" {
		return fmt.Errorf("context is empty")
	}

	// Asking only whether an image exists is what let a stale binary build
	// regions for months: on 2026-12-31 the tilemaker checkout was 105
	// commits ahead of the image running beside it, and every build in
	// between reported success. Existence is not provenance -- the commit is.
	want := c.sourceRevision()
	have, found := imageRevision(c.Name)

	switch decide(found, have, want) {
	case buildSkip:
		if want == "" {
			log.Printf("docker image %s already built, and its source commit cannot be read - proceeding without a rebuild", c.Name)
		} else {
			log.Printf("docker image %s was built from %s, which is where the source still is - proceeding without a rebuild", c.Name, want)
		}
		c.Built = true
		return nil
	case buildReplace:
		log.Printf("docker image %s was built from %s but the source is now at %s - rebuilding", c.Name, describeRevision(have), want)
		c.keepOldImage(have)
	case buildFresh:
		log.Printf("docker image %s does not exist - building", c.Name)
	}

	args := []string{"build", "-t", c.Name, "-f", c.Dockerfile}
	if want != "" {
		args = append(args, "--label", revisionLabel+"="+want)
		if c.VersionArg != "" {
			args = append(args, "--build-arg", c.VersionArg+"="+want)
		}
	}
	args = append(args, c.Context)

	cmd := exec.Command("docker", args...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	cmd.Wait()
	c.Built = true
	return nil
}

// keepOldImage gives the image about to be replaced a name of its own, so a
// rebuild never costs the ability to go back. Nothing is deleted: docker
// moves the bare name onto the new build, and the old image keeps the tag
// written here. A failure to tag is logged and tolerated -- it costs a
// rollback, not the build.
func (c Container) keepOldImage(have string) {
	if strings.Contains(c.Name, ":") {
		return
	}

	tag := have
	if tag == "" {
		id := imageID(c.Name)
		if id == "" {
			return
		}
		tag = "pre-provenance-" + id
	}

	if err := exec.Command("docker", "tag", c.Name, c.Name+":"+tag).Run(); err != nil {
		log.Printf("could not keep the previous %s image as :%s (%v); it will be left untagged", c.Name, tag, err)
		return
	}
	log.Printf("kept the previous image as %s:%s", c.Name, tag)
}

// sourceRevision is the commit SourceDir is sitting on, with -dirty appended
// when the checkout has uncommitted changes: a dirty tree holds content no
// commit describes, so it must never be mistaken for a clean build of that
// commit. Returns "" when there is no source dir or it is not a git
// checkout, which is the signal to fall back to the existence check.
func (c Container) sourceRevision() string {
	if c.SourceDir == "" {
		return ""
	}

	out, err := exec.Command("git", "-C", c.SourceDir, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	rev := strings.TrimSpace(string(out))
	if rev == "" {
		return ""
	}

	st, err := exec.Command("git", "-C", c.SourceDir, "status", "--porcelain").Output()
	if err == nil && len(strings.TrimSpace(string(st))) > 0 {
		rev += "-dirty"
	}
	return rev
}

// imageRevision reads the revision label off an image. The second return
// distinguishes "no such image" from "an image with no label", which decide
// treats differently.
func imageRevision(name string) (string, bool) {
	out, err := exec.Command("docker", "image", "inspect", name,
		"--format", "{{index .Config.Labels \""+revisionLabel+"\"}}").Output()
	if err != nil {
		return "", false
	}

	rev := strings.TrimSpace(string(out))
	// An absent label formats as <no value>, an empty one as the empty
	// string. Both mean the same thing here.
	if rev == "<no value>" {
		rev = ""
	}
	return rev, true
}

func imageID(name string) string {
	out, err := exec.Command("docker", "image", "inspect", name, "--format", "{{.Id}}").Output()
	if err != nil {
		return ""
	}

	id := strings.TrimPrefix(strings.TrimSpace(string(out)), "sha256:")
	if len(id) > 12 {
		id = id[:12]
	}
	return id
}

func describeRevision(rev string) string {
	if rev == "" {
		return "an unrecorded commit"
	}
	return rev
}

func (c *Container) Execute(command []string) error {
	if !c.Built {
		err := c.Build()
		if err != nil {
			return err
		}
	}

	ex := []string{"docker", "run", "--name", c.Name}
	ex = append(ex, c.Flags...)
	for _, v := range c.Volumes {
		ex = append(ex, "-v", v.Host+":"+v.Container)
	}
	ex = append(ex, c.Name)
	ex = append(ex, command...)

	cmd := exec.Command(ex[0], ex[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	cmd.Wait()
	return nil
}

func (c Container) Clean() error {
	out, err := exec.Command("docker", "ps", "-q", "--filter", "name="+c.Name).Output()
	if err != nil {
		return err
	}
	if len(out) < 1 {
		return nil
	}

	log.Printf("attempting to clean up container: %s, ( %s)\n", c.Name, strings.ReplaceAll(string(out), "\n", " "))

	cmd := exec.Command("docker", "stop", c.Name)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return err
	}
	cmd.Wait()
	return nil
}

// Returns a container with the --rm flag set by default.
func New(c Container) *Container {
	rm := false
	for _, f := range c.Flags {
		if f == "--rm" {
			rm = true
		}
	}

	if !rm {
		c.Flags = append(c.Flags, "--rm")
	}

	c.Built = false
	return &c
}
