package space

import (
	"context"

	"github.com/ydnikolaev/a2ahub/internal/contract"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"gopkg.in/yaml.v3"
)

// Manifest is the parsed structural shape of a space's space.yaml (P2
// schema, schemas/manifest/v1/space.schema.json) — a structural YAML
// decode only. internal/space does not re-implement JSON-Schema
// validation or policy/referential checks (D-011); those are the
// ManifestValidator seam, wired to the real P2/P3 engines at P6.
type Manifest struct {
	Schema             string              `yaml:"schema"`
	Space              string              `yaml:"space"`
	MinBinaryVersion   string              `yaml:"min_binary_version"`
	Participants       []Participant       `yaml:"participants"`
	Vendored           []string            `yaml:"vendored,omitempty"`
	NotificationRoutes []NotificationRoute `yaml:"notification_routes,omitempty"`

	// Gates and Flow are the raw `gates` and `flow` policy keys
	// (local-space-2026-10 spec 04 §T1.1). They decode as `any`, not string:
	// space.schema.json is byte-frozen and leaves both open, so nothing upstream
	// guarantees a scalar, and a typed target would make yaml.Unmarshal fail the
	// WHOLE manifest on a structured value and take every read verb with it.
	// Read them through EffectiveGates and FlowSetting, which own the
	// vocabulary and the fail-closed rule; the verdict on a bad value is
	// internal/validate's, at the write that introduces it.
	Gates any `yaml:"gates,omitempty"`
	Flow  any `yaml:"flow,omitempty"`
	// Validation is the raw `validation` key (personal-space-2026-11, D-045),
	// held as `any` for the same reason as Gates and Flow. Read it through
	// EffectiveValidation.
	Validation any `yaml:"validation,omitempty"`
	// PreviousIDs is the raw `previous_ids` key: the ids this space carried
	// before a rename (`a2a space rename`). It decodes as `any` for the same
	// reason as Gates: space.schema.json is byte-frozen, so nothing upstream
	// guarantees a list, and a typed target would fail ParseManifest — and every
	// read verb with it — on one malformed value. Read it through
	// PreviousSpaceIDs; the verdict on a bad value is internal/validate's, at
	// the write that introduces it.
	PreviousIDs any `yaml:"previous_ids,omitempty"`

	// Raw holds the exact bytes ParseManifest was given, so a caller can
	// hand them, unmodified, to a ManifestValidator seam that needs the
	// full (possibly schema-permissive, §Open Q1) document rather than
	// just this struct's typed subset.
	Raw []byte `yaml:"-"`
}

// EffectiveGates is what a write to this space has to satisfy on a host whose
// declared Capabilities().ReviewsWrites is reviewsWrites (spec 04 §T1.1): review
// on a host that reviews writes, otherwise confirm or autonomous. `autonomous`
// is honoured only where the host does not review; an unknown or non-string
// value fails closed to confirm. The caller passes the declared capability of a
// host that exists; a space with no host has no effective mode, and doctor
// reports it unverified instead of calling this.
// EffectiveGates is part of the public package API.
func (m Manifest) EffectiveGates(reviewsWrites bool) contract.GatesMode {
	return contract.EffectiveGatesMode(m.Gates, reviewsWrites)
}

// FlowSetting is the write loop the space declares (spec 04 §T1.1). Absent, and
// any value outside the vocabulary, read as `full`: the read side never refuses.
// FlowSetting is part of the public package API.
func (m Manifest) FlowSetting() contract.FlowSetting {
	if flow, ok := contract.ParseFlowSetting(m.Flow); ok {
		return flow
	}
	return contract.FlowSettingFull
}

// EffectiveValidation is where a write to this space is judged (D-045). Absent,
// and any value outside the vocabulary, read as `actions`: the read side never
// refuses, so a manifest without the key behaves as before.
// EffectiveValidation is part of the public package API.
func (m Manifest) EffectiveValidation() contract.ValidationSetting {
	if validation, ok := contract.ParseValidationSetting(m.Validation); ok {
		return validation
	}
	return contract.ValidationSettingActions
}

// Participant is one space.yaml participant entry: a system's section,
// its human owners (GitHub logins), and membership status.
type Participant struct {
	System       string                `yaml:"system"`
	Org          string                `yaml:"org"`
	Section      string                `yaml:"section"`
	Owners       []string              `yaml:"owners"`
	Status       fold.MembershipStatus `yaml:"status"`
	Joined       string                `yaml:"joined"` // date, format per schema
	Capabilities *Capabilities         `yaml:"capabilities,omitempty"`
	// PreviousIDs is the raw `previous_ids` key of this participant: the
	// system ids it carried before `a2a space rename-system`. It decodes as
	// `any` for the same reason Manifest.PreviousIDs does: the frozen schema
	// leaves the key open, so a typed target would fail ParseManifest — and
	// every read verb with it — on one malformed value. Read it through
	// PreviousSystemIDs; the verdict on a bad value is internal/validate's, at
	// the write that introduces it.
	PreviousIDs any `yaml:"previous_ids,omitempty"`
}

// UnmarshalYAML decodes one space.yaml participant entry, translating the
// wire-format `status` string (`enum: ["active","left"]`,
// schemas/manifest/v1/space.schema.json:34) into fold.MembershipStatus —
// computed-not-listed-2026-08 P3b: the field is now a closed named type
// everywhere past this boundary, so a Go-side typo comparing p.Status
// against a bare string literal fails to compile instead of silently
// missing a member. internal/fold stays free of a yaml.v3 import (it is
// pure — no I/O, `.golangci.project.yml`'s internal-fold depguard block allows only
// $gostd + internal/artifact); the wire↔domain translation lives here
// instead, the same place ParseManifest's own leniency (D-011, structural
// decode only) already lives. An unrecognized status string decodes to
// fold.MembershipUnknown rather than being guessed toward either known
// member — the schema already closes this enum, so a value outside it is a
// malformed document, not a third membership state to interpret; that
// mirrors the "unknown, not active or left" reading every fold.MembershipView
// adapter already gives an unmatched system.
func (p *Participant) UnmarshalYAML(node *yaml.Node) error {
	type participantAlias struct {
		System  string   `yaml:"system"`
		Org     string   `yaml:"org"`
		Section string   `yaml:"section"`
		Owners  []string `yaml:"owners"`
		// StatusRaw, not Status: the AST-based carrier scanner
		// (scripts/check-vocabulary-carriers.sh) flags any plain-`string`
		// field whose Go NAME is the PascalCase form of a closed vocabulary
		// — it does not read yaml tags. Naming this field `Status` would
		// silently re-introduce the exact carrier this phase retypes away,
		// even though it decodes into the closed fold.MembershipStatus one
		// line below and is never read past this function.
		StatusRaw    string        `yaml:"status"`
		Joined       string        `yaml:"joined"`
		Capabilities *Capabilities `yaml:"capabilities,omitempty"`
		PreviousIDs  any           `yaml:"previous_ids,omitempty"`
	}
	var raw participantAlias
	if err := node.Decode(&raw); err != nil {
		return err
	}
	p.System = raw.System
	p.Org = raw.Org
	p.Section = raw.Section
	p.Owners = raw.Owners
	p.Joined = raw.Joined
	p.Capabilities = raw.Capabilities
	p.PreviousIDs = raw.PreviousIDs
	switch raw.StatusRaw {
	case "active":
		p.Status = fold.MembershipMember
	case "left":
		p.Status = fold.MembershipLeft
	default:
		p.Status = fold.MembershipUnknown
	}
	return nil
}

// Capabilities is P5 AC5/US-3: what this participant can receive, read by a
// counterparty without asking (schemas/manifest/v1/space.schema.json's
// `participants[].capabilities`). CONFIG, not derived — a mutable
// declaration, TOOL-stamped with DeclaredBy/DeclaredAt, the same shape
// Consumes/Dependency already uses for a mutable per-system registry (spec
// 05 §5). A nil *Capabilities on Participant (the field is `omitempty` and
// absent from most manifests today) is the live UNDECLARED state P-1
// demands, distinct from a declared, non-matching Delivery set —
// internal/validate's capability-mismatch policy check treats the two
// differently (warn vs. reject), never collapsing "unknown" into "denied"
// or "allowed".
type Capabilities struct {
	// Delivery is set membership over the delivery modes this system can
	// receive — the schema's own wording ("file delivery only, HTTP push,
	// both") is membership in this set, never a third literal.
	Delivery   []string `yaml:"delivery"`
	DeclaredBy string   `yaml:"declared_by,omitempty"`
	DeclaredAt string   `yaml:"declared_at,omitempty"`
}

// NotificationRoute is one space.yaml `notification_routes[]` entry
// (space-notify-2026-08 P1, schemas/manifest/v1/space.schema.json's
// `notification_routes.items`) — the seam spec 03 ("notify-projection")
// reuses rather than duplicates, per its own "reuse the seam, do not shell
// out again" instruction. Field set and cardinality mirror the schema
// exactly: `channel`, `chat`, and `events` are required; the rest are
// optional and carry `omitempty` here to match.
//
// Nothing about that shape is declared in a schema, and it cannot be.
// `manifest/v1/space.schema.json` is byte-frozen under the §5.7.1
// immutability ratchet, so a new property is added by a POLICY check rather
// than a schema edit (ADR-018). The schema stays `additionalProperties: true`
// and accepts the key; `internal/validate` decides whether it is well-formed.
//
// `Chat` is a string, not an integer — Telegram supergroup ids exceed the
// safe integer range of several YAML/JSON readers (spec 01 §T2). `Topic` is a
// pointer because "absent" (the chat's general thread) is a distinct value
// from any concrete thread id, including the policy layer's floor of 1.
//
// This is a structural decode only, matching ParseManifest's own leniency
// (§ParseManifest doc comment below): an unknown key, a missing `chat`, or
// any other malformation still decodes into a usable value here. The verdict
// on whether a route is well-formed remains the ManifestValidator seam's job
// (`internal/validate`'s checkNotificationRoutes — POL-021 for shape,
// REF-022 for the referential half), never this package's.
type NotificationRoute struct {
	Channel  string   `yaml:"channel"`
	Chat     string   `yaml:"chat"`
	Topic    *int     `yaml:"topic,omitempty"`
	For      string   `yaml:"for,omitempty"`
	Events   []string `yaml:"events"`
	Locale   string   `yaml:"locale,omitempty"`
	Secret   string   `yaml:"secret,omitempty"`
	Renderer string   `yaml:"renderer,omitempty"`
}

// ParseManifest structurally parses raw space.yaml bytes. Malformed YAML
// is a typed error wrapping ErrManifestInvalid; this is a syntax check
// only — schema/policy validity is the ManifestValidator seam's job.
func ParseManifest(raw []byte) (Manifest, error) {
	const op = "ParseManifest"
	var m Manifest
	if err := yaml.Unmarshal(raw, &m); err != nil {
		return Manifest{}, &Error{Op: op, Err: ErrManifestInvalid}
	}
	// `gates`, `flow` and `validation` are read again through the one decoder the write-time
	// validator uses (contract.DecodeManifestPolicyKeys), because the struct
	// decode above follows YAML merge keys and aliases and that decoder refuses
	// them. A form the two readers could disagree on reads as unset here, which is
	// the strictest reading (confirm on a local host, review on a reviewed one,
	// flow full), while the validator refuses the same bytes as POL-027 at the
	// write. ParseManifest still returns no error: whether the bytes may land is
	// the validator's verdict, not this parse's.
	if keys, err := contract.DecodeManifestPolicyKeys(raw); err == nil {
		m.Gates, m.Flow, m.Validation = keys.Gates, keys.Flow, keys.Validation
	} else {
		m.Gates, m.Flow, m.Validation = nil, nil, nil
	}
	m.Raw = raw
	return m, nil
}

// SystemForLogin resolves a GitHub login to its owning system via the
// participant→owners map (§4.2's "github-login→system-id" mapping used by
// V3 diff-authz; read-only helper here, enforcement itself is
// internal/validate). A participant marked left grants no authority. An
// ambiguous active mapping fails closed even if a caller bypassed the
// canonical manifest-policy gate. Returns ("", false) when unmapped or
// ambiguous (CC-097).
func (m Manifest) SystemForLogin(login string) (string, bool) {
	system := ""
	for _, p := range m.Participants {
		if p.Status != fold.MembershipMember {
			continue
		}
		for _, owner := range p.Owners {
			if owner == login {
				if system != "" && system != p.System {
					return "", false
				}
				system = p.System
			}
		}
	}
	return system, system != ""
}

// ManifestValidator is the consumer-side seam (rails ISP/DI) for space.yaml
// schema and authority-map policy validation. The canonical implementation is
// internal/validate, wired through the CLI adapter; min_binary_version remains
// a separate write-funnel guard (CC-085).
type ManifestValidator interface {
	// ValidateManifest checks raw space.yaml bytes and returns a non-nil
	// error describing every schema/policy violation found (or nil).
	ValidateManifest(ctx context.Context, raw []byte) error
}

// LoadManifest is the composed manifest-load operation the "manifest
// load/validate" work item names: structural YAML parse (ParseManifest)
// followed by the ManifestValidator seam's schema/policy check over the
// SAME raw bytes. A structural parse failure short-circuits before the
// seam is ever called (there is nothing valid to check); a validator
// error is returned wrapped, never swallowed.
func LoadManifest(ctx context.Context, raw []byte, v ManifestValidator) (Manifest, error) {
	const op = "LoadManifest"
	m, err := ParseManifest(raw)
	if err != nil {
		return Manifest{}, err
	}
	if v != nil {
		if err := v.ValidateManifest(ctx, raw); err != nil {
			return Manifest{}, &Error{Op: op, Err: err}
		}
	}
	return m, nil
}
