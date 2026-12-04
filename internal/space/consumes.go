package space

import "gopkg.in/yaml.v3"

// Consumes is a system's `consumes.yaml` — its declared dependencies on other
// systems' contracts (the D-022 registry: space-visible artifacts, not
// project-local config). It is the source of the dashboard's contract-dependency
// edges (consumer→provider). Schema: schemas/consumes/v1.
type Consumes struct {
	Schema       string       `yaml:"schema"`
	System       string       `yaml:"system"`
	Dependencies []Dependency `yaml:"dependencies"`
}

// Dependency is one declared dependency on a contract at a pinned major.
type Dependency struct {
	// Contract is the depended-on contract id (XC-<provider>-<slug>).
	Contract string `yaml:"contract"`
	// Major is the pinned major version the consumer builds against.
	Major int `yaml:"major"`
	// Since is the ISO date the dependency was declared.
	Since string `yaml:"since"`
	// Note is an optional free-text rationale.
	Note string `yaml:"note,omitempty"`
}

// ParseConsumes structurally parses a consumes.yaml. A syntax failure is a
// typed error wrapping ErrConsumesInvalid; this is a parse check only, not a
// schema-class validation (that is the engine's job).
func ParseConsumes(raw []byte) (Consumes, error) {
	const op = "ParseConsumes"
	var c Consumes
	if err := yaml.Unmarshal(raw, &c); err != nil {
		return Consumes{}, &Error{Op: op, Err: ErrConsumesInvalid}
	}
	return c, nil
}

// RemoveDependency drops every entry for contractID and reports
// changed=false when none was listed — the idempotent re-run of
// `contract unadopt`, which must not open a PR. The dependency list stays
// non-nil, so removing the last entry serializes as `dependencies: []`, the
// shape consumes/v1 and a fresh registry both use. The receiver is a value,
// so the caller's registry is never mutated.
//
// Both transports (internal/cli and internal/mcp) need this rule and neither
// may import the other, so it lives here (ADR-019).
func (c Consumes) RemoveDependency(contractID string) (Consumes, bool) {
	kept := make([]Dependency, 0, len(c.Dependencies))
	for _, dep := range c.Dependencies {
		if dep.Contract != contractID {
			kept = append(kept, dep)
		}
	}
	if len(kept) == len(c.Dependencies) {
		return c, false
	}
	c.Dependencies = kept
	return c, true
}
