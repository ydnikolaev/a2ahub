package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/surface"
)

// skillInstall is one install of the a2ahub skill. `a2a skill install` and
// `a2a init` run the same steps through it: each step does its part, prints what
// it did or why it could not, and reports whether it worked. The verb decides
// which steps run and what a failure means for its exit code.
type skillInstall struct {
	files   fs.FS
	version string
	home    surface.Home
	// root is the current folder. recorded is its skill_dir: the copy the
	// repository asked to keep, or "" for none.
	root, recorded string
	force          bool

	stdio IO
	// said starts a line on stdout, failed a line on stderr.
	said, failed string
	// changed is set once a step changed a file of the repository.
	changed bool
}

func (s *skillInstall) sayf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.stdio.Stdout, s.said+": "+format+"\n", args...)
}

func (s *skillInstall) failf(format string, args ...any) {
	_, _ = fmt.Fprintf(s.stdio.Stderr, s.failed+": "+format+"\n", args...)
}

// machine writes the skill to this machine's own folder and, unless links is
// false, links it from the agents' folders in the user's home.
func (s *skillInstall) machine(links bool) bool {
	if s.home.IsZero() {
		s.failf("cannot find your home folder, so the skill was not installed. Set HOME and run the command again")
		return false
	}
	tree, err := surface.LoadTree(s.files, s.version)
	if err != nil {
		s.failf("cannot read the skill in this binary: %v", err)
		return false
	}
	if err := s.home.InstallSource(tree); err != nil {
		s.failf("cannot write the skill: %v", err)
		return false
	}
	s.sayf("installed %d files to %s", tree.Len(), s.home.Source)
	if !links {
		return true
	}
	ok := true
	for _, link := range s.home.InstallLinks(s.force) {
		switch {
		case errors.Is(link.Err, surface.ErrForeignTarget):
			s.failf("%s was not put there by a2ahub, so it was left alone. "+
				"Move it away, or run `a2a skill install --force` to replace it", link.Path)
		case link.Err != nil:
			s.failf("cannot link the skill: %v", link.Err)
		default:
			s.sayf("linked %s", link.Path)
		}
		ok = ok && link.Err == nil
	}
	return ok
}

// copyTo writes the copy the repository asked to keep, at rel.
func (s *skillInstall) copyTo(rel string) bool {
	tree, err := surface.LoadTree(s.files, s.version)
	if err != nil {
		s.failf("cannot read the skill in this binary: %v", err)
		return false
	}
	written, err := surface.Install(s.root, rel, tree, s.force)
	if errors.Is(err, surface.ErrForeignTarget) {
		s.failf("%s exists and is not an a2ahub skill install — refusing to overwrite. "+
			"Run `a2a skill install --force` to replace it, or `a2a skill install --dir <path>` to keep the copy elsewhere", rel)
		return false
	}
	if err != nil {
		s.failf("cannot write the copy of the skill: %v", err)
		return false
	}
	s.sayf("installed %d files to %s", written, rel)
	return true
}

// inRepository reports whether the repository steps may run in root: it has a
// project config, or an earlier install left something there. The user's home is
// never a repository.
func (s *skillInstall) inRepository(configured bool) bool {
	if s.root == "" || s.rootIsHome() {
		return false
	}
	return configured || surface.HasEarlierInstall(s.root)
}

func (s *skillInstall) rootIsHome() bool {
	root, err := os.Stat(s.root)
	if err != nil {
		return false
	}
	home, err := os.Stat(s.home.UserDir)
	return err == nil && os.SameFile(root, home)
}

// clean removes what earlier installs left in the repository.
func (s *skillInstall) clean() bool {
	removed, err := surface.CleanRepo(s.root, s.recorded)
	for _, name := range removed {
		s.changed = true
		s.sayf("removed %s", name)
	}
	return s.each(err)
}

// writeLine leaves the one a2ahub line in AGENTS.md.
func (s *skillInstall) writeLine() bool {
	changed, err := surface.WriteLine(s.root, s.version)
	if errors.Is(err, surface.ErrNotRelease) {
		s.sayf("this is a development build, so AGENTS.md was not changed")
		return true
	}
	for _, name := range changed {
		s.changed = true
		s.sayf("updated %s", name)
	}
	if errors.Is(err, surface.ErrOpenBlock) {
		s.failf("add the line `<!-- a2ahub:pointer:end -->` where the a2ahub block ends, then run `a2a skill install` again")
	}
	return s.each(err)
}

// each prints every failure err joins on a line of its own.
func (s *skillInstall) each(err error) bool {
	if err == nil {
		return true
	}
	for line := range strings.SplitSeq(err.Error(), "\n") {
		s.failf("%s", line)
	}
	return false
}
