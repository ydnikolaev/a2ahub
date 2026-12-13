package contractlag

import (
	"fmt"
	"strings"
	"time"
)

// Lines is the human text of the report: the mirror line, one line per
// space's last sync, one line per row grouped by side, and one line per input
// the read could not include. It does no I/O; the CLI prints it as it is.
func (r Report) Lines() []string {
	lines := []string{"read from the local mirror (source: " + r.Source + ")"}
	for _, space := range r.Spaces {
		lines = append(lines, spaceLine(space))
	}
	if len(r.Rows) == 0 {
		lines = append(lines, "no pairing is pinned below its provider's latest major")
	}
	side := ""
	for _, row := range r.Rows {
		if row.Side != side {
			side = row.Side
			lines = append(lines, "as "+side+":")
		}
		lines = append(lines, "  "+rowLine(row))
	}
	for _, degradation := range r.Degradations {
		lines = append(lines, fmt.Sprintf("not measured: %s in %s/%s (%s): %s",
			degradation.Code, degradation.Space, degradation.System, degradation.Path, degradation.Reason))
	}
	return lines
}

// PastSummary is the one-line summary of the pairings past grace, or empty when
// there are none. The doctor line adds the pointer at the verb.
func (r Report) PastSummary() string {
	var past []string
	for _, row := range r.Rows {
		if row.GraceState == GracePast {
			past = append(past, fmt.Sprintf("%s pinned v%d by %s (grace ended %s)", row.Contract, row.PinnedMajor, row.Consumer, row.GraceEnds))
		}
	}
	if len(past) == 0 {
		return ""
	}
	return fmt.Sprintf("%d pairing(s) past grace: %s", len(past), strings.Join(past, "; "))
}

func spaceLine(space SpaceSync) string {
	if space.LastSync == nil || space.AgeSeconds == nil {
		return "space " + space.Name + ": never synced"
	}
	line := fmt.Sprintf("space %s: last sync %s (%s ago)", space.Name, *space.LastSync, humanAge(*space.AgeSeconds))
	if space.Stale {
		line += ", stale: run `a2a sync`"
	}
	return line
}

func humanAge(seconds int64) string {
	age := time.Duration(seconds) * time.Second
	switch {
	case age >= 48*time.Hour:
		return fmt.Sprintf("%dd", int(age/(24*time.Hour)))
	case age >= time.Hour:
		return fmt.Sprintf("%dh", int(age/time.Hour))
	case age >= time.Minute:
		return fmt.Sprintf("%dm", int(age/time.Minute))
	}
	return "under a minute"
}

func rowLine(row Row) string {
	head := fmt.Sprintf("%s [%s]: %s pinned v%d, %s latest %s", row.Contract, row.Space, row.Consumer, row.PinnedMajor, row.Provider, row.LatestVersion)
	switch row.GraceState {
	case GraceWithin:
		return head + ": within grace until " + row.GraceEnds
	case GracePast:
		return head + ": past grace since " + row.GraceEnds
	case GraceUnjudged:
		return head + ": grace could not be judged: " + row.Reason
	}
	return head + ": no grace declared"
}
