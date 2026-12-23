package main

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/ydnikolaev/a2ahub/internal/surface"
	"github.com/ydnikolaev/a2ahub/skill"
)

// skillHome is where this machine keeps the a2ahub skill: one folder in the
// data root, linked from the agents' folders in the user's home. A machine with
// no home folder gets the zero value, which every consumer names or skips.
func skillHome() surface.Home {
	home, err := os.UserHomeDir()
	if err != nil {
		return surface.Home{}
	}
	return surface.Home{UserDir: home, Source: filepath.Join(a2aDataRootIn(home), "skill", "a2ahub")}
}

// skillRefreshSilentVerbs do not refresh the machine's skill: completion and
// statusline must stay fast, skill and init install it themselves.
var skillRefreshSilentVerbs = map[string]bool{
	"completion": true, "statusline": true, "skill": true, "init": true,
}

// refreshSkillHome keeps the machine's skill at this binary's version, whatever
// put the binary there. It runs before the verb, so a long `a2a mcp` is covered
// at its start, and prints nothing: a refusal's stderr stays the same bytes on
// the CLI and MCP (REF-023).
func refreshSkillHome(name string) {
	if skillRefreshSilentVerbs[name] || strings.HasPrefix(name, "__") {
		return
	}
	_ = skillHome().Refresh(skill.Files, version) // reason: best effort; `a2a doctor` names a skill that is behind
}
