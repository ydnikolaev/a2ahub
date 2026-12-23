// `a2a skill install` and `a2a skill link`: flags, text and exit codes. The
// mechanism is internal/surface; the steps `a2a init` shares are in
// skill_install.go.
package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/space"
	"github.com/ydnikolaev/a2ahub/internal/surface"
	"gopkg.in/yaml.v3"
)

// SkillCommand implements `a2a skill <subcommand>`: `install` puts the skill on
// this machine and brings the repository in the current folder up to date, and
// `link` links a copy the repository asked to keep. The dispatch shape leaves
// room for `a2a skill path`/`list` later without a second top-level verb.
type SkillCommand struct {
	// files is the embedded skill tree, rooted at "a2ahub/" (skill.Files).
	files fs.FS
	// version is this build's version stamp, written into the installed skill.
	version string

	// Home is where this machine keeps the skill, DI'd from cmd/a2a. Zero
	// (the catalog path) makes `install` fail rather than guess a folder.
	Home surface.Home
	// ProjectRoot is the current folder, DI'd from wire.go. Empty (catalog
	// path) skips the repository steps, and `link` refuses.
	ProjectRoot string
	// ProjectConfigPath is the config that records a copy the repository
	// keeps. It is wired by cmd/a2a; direct tests may leave it empty.
	ProjectConfigPath string
	loadProjectConfig func(string) (space.ProjectConfig, error)
	writeFile         func(string, []byte, os.FileMode) error
}

// NewSkillCommand constructs the command. files is the embedded a2ahub skill
// tree (cmd/a2a passes skill.Files); version is the binary's version stamp.
func NewSkillCommand(files fs.FS, version string) *SkillCommand {
	return &SkillCommand{
		files: files, version: version,
		loadProjectConfig: space.LoadProjectConfig,
		writeFile:         os.WriteFile,
	}
}

// Name implements Command.
func (c *SkillCommand) Name() string { return "skill" }

// Synopsis implements Command.
func (c *SkillCommand) Synopsis() string {
	return "install the a2ahub skill once for this machine, link it from the agents' home folders, and update this repository's a2ahub line"
}

// SkillSubcommands is the SSOT list used by shell completion and the command's
// own dispatch surface. Keep the returned slice isolated from callers so a
// renderer cannot mutate the command vocabulary.
func SkillSubcommands() []string {
	return []string{"install", "link"}
}

const skillInstallUsage = "a2a skill install [--dir <path>] [--refresh] [--force]"

// Run implements Command. Exit codes: 2 = usage; 1 = an install or link step
// failed; 0 = ok.
func (c *SkillCommand) Run(_ context.Context, args []string, stdio IO) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: "+skillInstallUsage+" | a2a skill link [--surface <id>] [--force]")
		return 2
	}
	switch args[0] {
	case "install":
		return c.runInstall(args[1:], stdio)
	case "link":
		return c.runLink(args[1:], stdio)
	default:
		_, _ = fmt.Fprintf(stdio.Stderr, "a2a skill: unknown subcommand %q (want: %s)\n", args[0], strings.Join(SkillSubcommands(), ", "))
		return 2
	}
}

func (c *SkillCommand) runInstall(args []string, stdio IO) int {
	fset := flag.NewFlagSet("skill install", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	dir := fset.String("dir", "", "also keep a copy of the skill in this repository, at this path (stored in .a2a/config.yaml)")
	refresh := fset.Bool("refresh", false, "write the skill, its links and a kept copy only; leave the rest of the repository alone")
	force := fset.Bool("force", false, "replace a link or a folder that a2ahub did not put there")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if fset.NArg() != 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: "+skillInstallUsage)
		return 2
	}

	run := skillInstall{
		files: c.files, version: c.version, home: c.Home, root: c.ProjectRoot, force: *force,
		stdio: stdio, said: "a2a skill", failed: "a2a skill install",
	}
	cfg, configured, cfgErr := c.skillConfig()
	run.recorded = cfg.SkillDir
	if *dir != "" {
		// Judged before the first write, so a refused path leaves nothing half done.
		if cfgErr != nil {
			run.failf("custom --dir requires a readable project config: %v", cfgErr)
			return 1
		}
		if !configured {
			run.failf("cannot store custom --dir without .a2a/config.yaml")
			return 1
		}
		rel, err := space.NormalizeSkillDir(*dir)
		if err != nil {
			run.failf("%v", err)
			return 1
		}
		run.recorded = rel
	}

	linked := run.machine(true)
	ok := linked
	if run.recorded != "" {
		copied := run.copyTo(run.recorded)
		if copied && *dir != "" {
			cfg.SkillDir = run.recorded
			copied = c.storeConfig(cfg, &run)
		}
		if !copied {
			return 1 // the clean-up must not remove a copy whose record did not land
		}
	}
	if !*refresh {
		ok = c.updateRepository(&run, configured, cfgErr, linked) && ok
	}
	if !ok {
		return 1
	}
	return 0
}

// updateRepository runs the steps that change the repository in the current
// folder. They wait for the links, so a repository never loses its copy while
// the agents cannot reach the new one, and for a config that can be read, which
// says whether the copy is wanted.
func (c *SkillCommand) updateRepository(run *skillInstall, configured bool, cfgErr error, linked bool) bool {
	if cfgErr != nil && !errors.Is(cfgErr, fs.ErrNotExist) {
		run.failf("this repository was not changed, because its config cannot be read: %v", cfgErr)
		return false
	}
	if !run.inRepository(configured) {
		run.sayf("this folder is not set up for a2ahub, so only this machine was changed. To set up a repository, run `a2a init` in it")
		return true
	}
	if !linked {
		run.failf("this repository was not changed, because the skill is not linked yet. Fix the problem above and run the command again")
		return false
	}
	cleaned := run.clean()
	wrote := run.writeLine()
	if run.changed {
		run.sayf("commit these changes, so everyone who works in this repository gets them")
	}
	return cleaned && wrote
}

func (c *SkillCommand) storeConfig(cfg space.ProjectConfig, run *skillInstall) bool {
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		run.failf("encode project config: %v", err)
		return false
	}
	if err := c.writeFile(c.ProjectConfigPath, raw, 0o644); err != nil {
		run.failf("store custom --dir: %v", err)
		return false
	}
	return true
}

// runLink implements `a2a skill link` (P32, spec 32 §2/AC-916.*/AC-917.*) for a
// repository that keeps its own copy: it installs a discovery entry (symlink, or
// a stub fallback) for one or every detected agent surface, pointing at that
// copy. It never invents a harness directory a consumer has not opted into
// (surface.Detect only sees a marker dir that already exists), and it refuses to
// link a target that is not a2ahub-owned unless --force.
func (c *SkillCommand) runLink(args []string, stdio IO) int {
	fset := flag.NewFlagSet("skill link", flag.ContinueOnError)
	fset.SetOutput(stdio.Stderr)
	surfaceID := fset.String("surface", "", "link only this surface id (default: every detected surface)")
	force := fset.Bool("force", false, "overwrite a link target that is not an a2ahub-managed link")
	if err := fset.Parse(args); err != nil {
		return 2
	}
	if fset.NArg() != 0 {
		_, _ = fmt.Fprintln(stdio.Stderr, "usage: a2a skill link [--surface <id>] [--force]")
		return 2
	}
	if c.ProjectRoot == "" {
		_, _ = fmt.Fprintln(stdio.Stderr, "a2a skill link: no project root configured")
		return 1
	}

	cfg, _, err := c.skillConfig()
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		_, _ = fmt.Fprintf(stdio.Stderr, "a2a skill link: cannot load project config: %v\n", err)
		return 1
	}
	if cfg.SkillDir == "" {
		_, _ = fmt.Fprintln(stdio.Stderr, "a2a skill link: this repository keeps no copy of the skill, so there is nothing to link. "+
			"Run `a2a skill install` to install and link the skill for this machine, or `a2a skill install --dir <path>` to keep a copy here")
		return 1
	}
	if _, err := os.Stat(filepath.Join(c.ProjectRoot, filepath.FromSlash(cfg.SkillDir), "SKILL.md")); err != nil {
		_, _ = fmt.Fprintf(stdio.Stderr, "a2a skill link: no a2ahub skill at %s — run 'a2a skill install' first\n", cfg.SkillDir)
		return 1
	}

	explicit := *surfaceID != ""
	var targets []surface.Surface
	if explicit {
		s, ok := surface.ByID(*surfaceID)
		if !ok {
			_, _ = fmt.Fprintf(stdio.Stderr, "a2a skill link: unknown surface %q (known: %s)\n", *surfaceID, surface.KnownIDs())
			return 2
		}
		targets = []surface.Surface{s}
	} else {
		targets = surface.Detect(c.ProjectRoot)
		if len(targets) == 0 {
			_, _ = fmt.Fprintf(stdio.Stdout, "a2a skill link: no known agent surface detected (%s) — nothing to link\n", surface.KnownMarkerDirs())
			return 0
		}
	}

	hardFail := false
	for _, s := range targets {
		result, err := surface.Link(c.ProjectRoot, s, cfg.SkillDir, *force)
		switch {
		case errors.Is(err, surface.ErrForeignTarget):
			_, _ = fmt.Fprintf(stdio.Stderr,
				"a2a skill link: %s already exists and is not an a2ahub link — refusing (pass --force)\n",
				filepath.Join(s.SkillsHome, "a2ahub"))
			if explicit {
				hardFail = true
			}
		case err != nil:
			_, _ = fmt.Fprintf(stdio.Stderr, "a2a skill link: %v\n", err)
			hardFail = true
		default:
			_, _ = fmt.Fprintf(stdio.Stdout, "linked %s: %s (%s)\n", s.ID, result.Path, result.Mode)
		}
	}

	if hardFail {
		return 1
	}
	return 0
}

// skillConfig loads the project config. The bool is true when there is one.
func (c *SkillCommand) skillConfig() (space.ProjectConfig, bool, error) {
	if c.ProjectConfigPath == "" {
		return space.ProjectConfig{}, false, nil
	}
	cfg, err := c.loadProjectConfig(c.ProjectConfigPath)
	if err != nil {
		return space.ProjectConfig{}, false, err
	}
	return cfg, true, nil
}

var _ Command = (*SkillCommand)(nil)
