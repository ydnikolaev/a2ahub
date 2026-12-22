// Package operation derives stable, private idempotency keys from semantic
// write intent. Keys identify an operation across retries; they are not
// protocol artifact IDs and never replace the date-bearing public ID grammar.
package operation

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const prefix = "op-v1-"

// BranchName renders the deterministic write branch shared by planning and
// the space write funnel. Keeping the protocol string here prevents a pure
// planner and the I/O adapter from deriving different retry heads.
// A multi-artifact write passes its sorted ids joined with "+"; see branchLeaf
// for the name it gets once that no longer fits.
// BranchName is part of the public package API.
func BranchName(system, verb, operationID string) string {
	return fmt.Sprintf("a2a/%s/%s/%s", system, verb, branchLeaf(operationID))
}

// maxBranchLeafBytes bounds the last part of a branch name: it is one file name
// in a ref store, which holds 255 bytes, and git adds ".lock" to it.
const maxBranchLeafBytes = 255 - len(".lock")

// branchLeaf returns operationID unchanged when it fits: recovery and older
// binaries find their open writes by that name. A longer one becomes its first
// id, the id count and a SHA-256 of the whole set, so one set of ids has one
// name in any order. Nothing can be parsed back out of it but the first id.
func branchLeaf(operationID string) string {
	if len(operationID) <= maxBranchLeafBytes {
		return operationID
	}
	ids := strings.Split(operationID, "+")
	sort.Strings(ids)
	sum := sha256.Sum256([]byte(strings.Join(ids, "+")))
	suffix := fmt.Sprintf("_%d-ids_%x", len(ids), sum)
	return ids[0][:min(len(ids[0]), maxBranchLeafBytes-len(suffix))] + suffix
}

const (
	// WorkActionStart is part of the public package API.
	WorkActionStart = "start"
	// WorkActionCheckpoint is part of the public package API.
	WorkActionCheckpoint = "checkpoint"
	// WorkActionWait is part of the public package API.
	WorkActionWait = "wait"
	// WorkActionStop is part of the public package API.
	WorkActionStop = "stop"
)

var (
	// ErrInvalidWorkOperation marks work identity inputs that cannot name a
	// durable semantic step.
	// ErrInvalidWorkOperation is part of the public package API.
	ErrInvalidWorkOperation = errors.New("operation: invalid work operation")

	workIDPattern = regexp.MustCompile(`^work:[0-9A-HJKMNP-TV-Z]{26}$`)
)

// Work derives the private retry identity for one durable work-report step.
// The domain, work ID, fixed-width semantic sequence, and action are all
// independently length-framed by the package's canonical v1 encoder. Local
// heartbeat activity deliberately has no action and therefore no key here.
// Work is part of the public package API.
func Work(workID string, semanticSequence int64, action string) (string, error) {
	if !workIDPattern.MatchString(workID) {
		return "", fmt.Errorf("%w: work id must be work:<ULID>", ErrInvalidWorkOperation)
	}
	if semanticSequence < 1 {
		return "", fmt.Errorf("%w: semantic sequence must be at least 1", ErrInvalidWorkOperation)
	}
	if !validWorkAction(action) {
		return "", fmt.Errorf("%w: action %q is not semantic", ErrInvalidWorkOperation, action)
	}

	encoder := newEncoder("work")
	encoder.add(workID)
	var sequence [8]byte
	binary.BigEndian.PutUint64(sequence[:], uint64(semanticSequence))
	encoder.addBytes(sequence[:])
	encoder.add(action)
	return encoder.key(), nil
}

func validWorkAction(action string) bool {
	switch action {
	case WorkActionStart, WorkActionCheckpoint, WorkActionWait, WorkActionStop:
		return true
	default:
		return false
	}
}

// RespondIncompleteness carries P6's per-criterion shortfall facts: the
// `unmet[]` / `standing` / `blocked_by` a response may declare (defects-fix
// P2, envelope/v2/response). A plain value type for the same reason
// VerdictEntry below is one: this package stays stdlib-only.
//
// The zero value means "declared nothing", and it MUST encode to nothing at
// all — see Respond's own comment on why.
// RespondIncompleteness is part of the public package API.
type RespondIncompleteness struct {
	Unmet           []int  // indices into the parent's acceptance_criteria[]
	Standing        string // authoritative | provisional | advisory, "" when undeclared
	BlockedByReason string
	BlockedByOwner  string
	BlockedByNeeds  string
}

// canonical renders the facts as one deterministic string, or "" when nothing
// was declared. Unmet is sorted: the wire array's order carries no meaning
// (unlike `refs[]`), so two calls differing only in flag order are the SAME
// operation and must dedup onto one key — the same reasoning parents already
// documents.
func (r RespondIncompleteness) canonical() string {
	if len(r.Unmet) == 0 && r.Standing == "" && r.BlockedByReason == "" && r.BlockedByOwner == "" && r.BlockedByNeeds == "" {
		return ""
	}
	unmet := append([]int(nil), r.Unmet...)
	sort.Ints(unmet)
	parts := make([]string, 0, len(unmet)+4)
	for _, i := range unmet {
		parts = append(parts, "u"+strconv.Itoa(i))
	}
	parts = append(parts, "s="+r.Standing, "br="+r.BlockedByReason, "bo="+r.BlockedByOwner, "bn="+r.BlockedByNeeds)
	return strings.Join(parts, "\x1f")
}

// Respond derives the operation key for one `a2a respond` invocation. Parent order
// and field map iteration cannot affect the result; body bytes are represented
// only by their digest.
//
// refs are the envelope `refs[]` entries the response carries (`a2a respond
// --ref`), and they are encoded IN GIVEN ORDER, unlike parents and field keys.
// That asymmetry is deliberate: parents and fields are sets whose order is not
// on the wire, while `refs[]` is an ordered array in the envelope, so two calls
// differing only in ref order produce two different artifacts and must not
// dedup onto one key.
//
// They are an explicit parameter rather than a synthetic entry in `fields`.
// The first implementation smuggled them through as `fields["__respond_refs"]`
// to avoid widening this signature, and that is the wrong shape twice over: it
// hides part of what the operation IS inside a map documented as the caller's
// schema-field overrides, and it makes the magic key's uniqueness a thing
// somebody has to keep being right about.
//
// The `incompleteness` parameter is why this WIDENS the signature instead of taking
// the second-entry-point shape LegalNextFor and ValidateEventWithContext use,
// and the distinction is worth stating because this epic applies both:
//
//   - a SECOND ENTRY POINT is right when the narrow answer stays TRUE for a
//     caller that genuinely holds only the narrow facts (fold.OutcomeOf: two
//     facts still answer correctly for nineteen of twenty-one pairs);
//   - a WIDENED SIGNATURE is right when the narrow answer becomes WRONG. A key
//     minted without these facts is not a narrower key, it is a COLLIDING one:
//     two responses differing only in `unmet[]` mint the same key, so a
//     corrected response dedups as already-done and its correction is never
//     committed. Leaving a callable narrow form would leave that bug reachable
//     by accident, which is precisely how it was found.
//
// The compiler therefore visits every call site, which is the point.
//
// Respond is part of the public package API.
func Respond(system, actorKind, actorName string, parentIDs []string, result string, fields map[string]string, refs []string, body []byte, incompleteness RespondIncompleteness, delivers []string) string {
	parents := append([]string(nil), parentIDs...)
	sort.Strings(parents)
	fieldKeys := make([]string, 0, len(fields))
	for key := range fields {
		fieldKeys = append(fieldKeys, key)
	}
	sort.Strings(fieldKeys)
	bodyDigest := sha256.Sum256(body)

	encoder := newEncoder("respond")
	encoder.add(system)
	encoder.add(actorKind)
	encoder.add(actorName)
	for _, parent := range parents {
		encoder.add(parent)
	}
	encoder.add(result)
	for _, key := range fieldKeys {
		encoder.add(key)
		encoder.add(fields[key])
	}
	encoder.addBytes(bodyDigest[:])
	// refs go AFTER the body digest, and the position is the disambiguation
	// rather than a stylistic choice. Every entry is length-prefixed, which
	// stops two strings from running together, but it does NOT separate two
	// variable-length SECTIONS: with refs written inside the fields region,
	// `fields{"X": "Y"}` and `refs["X", "Y"]` produce byte-identical input
	// and therefore one key. The first version of this did exactly that, and
	// the assertion below caught it. Nothing can follow the fields loop into
	// this position except refs, because the digest is a fixed 32 bytes that
	// always separates them.
	//
	// It also keeps every pre-existing key BYTE-IDENTICAL: an empty refs
	// writes nothing at all, so every caller that has no refs to give — MCP's
	// respond, the conformance driver, every historical operation — derives
	// exactly the key it derived before this parameter existed.
	for _, ref := range refs {
		encoder.add(ref)
	}
	// The incompleteness facts go LAST and are written ONLY when something was
	// declared, and both halves matter.
	//
	// Written only when non-empty keeps every pre-existing key BYTE-IDENTICAL,
	// the same guarantee refs earned above: a caller that declares none of the
	// three derives exactly the key it derived before this parameter existed.
	//
	// Written as ONE length-prefixed entry with a NUL-prefixed domain tag is
	// what keeps it unambiguous against the variable-length `refs` region it
	// follows. The section-separation problem this file already documents
	// applies again: nothing structurally separates two adjacent
	// variable-length regions, so `refs["X"]` with no facts and no refs with a
	// facts string of "X" would otherwise collide. A leading NUL byte cannot
	// begin an artifact id — refs are `[A-Z]{2}-...` by §3.3's grammar — so the
	// disjointness is structural rather than a vocabulary coincidence somebody
	// has to keep being right about.
	if canonical := incompleteness.canonical(); canonical != "" {
		encoder.add("\x00respond-incompleteness-v1|" + canonical)
	}
	// delivers goes LAST, in GIVEN order, and it is here because P1 made the
	// collision reachable: `delivers[]` names the data packages a response
	// announces, so two responses on ONE parent differing ONLY in --delivers
	// are two distinct acts. Without this they derive the same key, hence the
	// same branch, and the second meets funnel.go's already-open short-circuit
	// and is read as a RETRY OF THE FIRST — a second delivery on one
	// work_request silently disappearing. This file's own comment above puts
	// it plainly: a key minted without a distinguishing fact is a COLLIDING
	// key, not a narrower one.
	//
	// Third use of the section discipline this file documents twice already,
	// and both halves are inherited rather than re-argued. Written only when
	// non-empty, so every pre-existing key stays BYTE-IDENTICAL — no response
	// authored before this field existed carries it, so nothing in any space
	// re-derives a different branch. Written as ONE length-prefixed entry
	// behind a NUL-prefixed domain tag, so it cannot run together with the
	// variable-length region before it; a leading NUL cannot begin a DP id.
	//
	// The separator is US (0x1f) rather than a printable character: package
	// ids are `DP-<system>-<date>-<suffix>` and a control byte cannot occur
	// inside one, so two orderings can never encode alike by coincidence.
	if len(delivers) > 0 {
		encoder.add("\x00respond-delivers-v1|" + strings.Join(delivers, "\x1f"))
	}
	return encoder.key()
}

// VerdictEntry is one verify/close event's per-criterion judgment — this
// package's own copy of the wire shape `{index, verdict, cause_owner}`
// (schemas/event/v2/event.schema.json's `verdicts[]`, P6 wave C, threat-model
// T5). A plain value type, not internal/cli's own wire-encoding struct: this
// package stays stdlib-only and importable from any layer (this file's own
// doc comment), so it never imports internal/cli, and internal/cli maps its
// own yaml-tagged type onto this one at the one call site that needs both.
// VerdictEntry is part of the public package API.
type VerdictEntry struct {
	Index      int
	Verdict    string
	CauseOwner string
}

// Verify derives the operation key for one `a2a verify` invocation, covering
// every response id it batches (and, when D-024's same-PR convenience close
// fires, the paired close event — both ride the ONE branch this key names,
// since they commit together).
//
// targets are sorted (batch order carries no wire meaning, the same
// reasoning Respond's own parents parameter documents). verdicts are
// canonicalised by INDEX, not by --verdict argument order: unlike Respond's
// `refs[]` (a genuinely ordered envelope array whose written sequence is
// part of the document), a verdict entry names its own position via `index`,
// so two invocations naming the SAME judgement set in a different flag order
// describe one identical judgement and must mint the SAME key — sorting by
// argument order instead would let a caller that assembles flags from an
// unordered map (a map range, a shell glob) mint two different branches for
// one retried write. Two invocations that judge the SAME targets
// DIFFERENTLY, however, must NOT collide onto one branch — that silent
// collision (the second write treated as a retry of the first, its distinct
// verdicts never committed) is this function's whole reason to exist; before
// it, verify/close had no operation key at all and fell back to the
// artifact-id-only branch every OP-211 verb without one still uses, which
// cannot distinguish two batches naming identical targets with different
// content.
// Verify is part of the public package API.
func Verify(system, actorKind, actorName string, targets []string, verdicts []VerdictEntry) string {
	sortedTargets := append([]string(nil), targets...)
	sort.Strings(sortedTargets)
	sortedVerdicts := append([]VerdictEntry(nil), verdicts...)
	sort.Slice(sortedVerdicts, func(i, j int) bool { return sortedVerdicts[i].Index < sortedVerdicts[j].Index })

	encoder := newEncoder("verify")
	encoder.add(system)
	encoder.add(actorKind)
	encoder.add(actorName)
	for _, target := range sortedTargets {
		encoder.add(target)
	}
	for _, v := range sortedVerdicts {
		// Decimal, not the fixed-width uint64 Work() uses above, and the
		// reason is narrower than it first looks — recorded because the first
		// version of this comment claimed more and was wrong.
		//
		// gosec G115 flags `uint64(v.Index)`: `Index` is an `int` and nothing
		// in this signature refuses a negative one. The tempting story is that
		// the wrap makes -1 collide with a huge positive index. It CANNOT:
		// uint64(-1) is 2^64-1, which no `int` can hold, so int -> uint64 is
		// injective and no two distinct indices ever encode alike. That was
		// checked by mutation — restoring the wrap left the collision test
		// green, which is how the claim was found to be false.
		//
		// What remains is the honest reason: the conversion is safe by an
		// argument the linter cannot see, and the choice is between a
		// suppression carrying that argument and an encoding that does not
		// need one. Decimal costs nothing here (the encoder length-frames
		// every entry, so "1" and "11" cannot run together) and leaves no
		// standing exception for someone to widen later.
		encoder.add(strconv.Itoa(v.Index))
		encoder.add(v.Verdict)
		encoder.add(v.CauseOwner)
	}
	return encoder.key()
}

// Close derives the operation key for one standalone `a2a close`
// invocation (B24, agent-exchange-2026-08 epic-backlog.md): a batch of N
// parent ids, with an optional per-criterion `verdicts[]` set (the same
// `--verdict` flag machinery Verify's own caller parses) judging EVERY id
// in the batch alike.
//
// This is a SEPARATE function from Verify, not a call-through to it, even
// though the two derivations are structurally identical (sorted ids,
// verdicts canonical by index) and even though the funnel's own BranchName
// already folds `req.Verb` into the branch path — so a verify branch and a
// close branch never actually collide on one write regardless of what this
// function does. The reason to keep them apart is what Verify's own doc
// comment SAYS, not what the branch does: it describes verify's semantics
// (a target names a response id; D-024's paired convenience close rides
// verify's OWN key) that do not hold for a standalone close invocation (a
// target IS the parent id directly, and there is no paired write to
// describe). Reusing Verify's key for close would leave that doc comment
// false the moment anyone reads it next to this call site — the same class
// of drift this package's own Respond/Verify split (this file, above)
// exists to avoid.
//
// ids and verdicts follow Verify's own canonicalisation exactly: ids carry
// no wire-meaningful order (sorted), verdicts are canonicalised by their own
// `index` field rather than `--verdict` argument order (sorted by index) —
// see Verify's doc comment for the full reasoning, which applies here
// unchanged.
// Close is part of the public package API.
func Close(system, actorKind, actorName string, ids []string, verdicts []VerdictEntry) string {
	sortedIDs := append([]string(nil), ids...)
	sort.Strings(sortedIDs)
	sortedVerdicts := append([]VerdictEntry(nil), verdicts...)
	sort.Slice(sortedVerdicts, func(i, j int) bool { return sortedVerdicts[i].Index < sortedVerdicts[j].Index })

	encoder := newEncoder("close")
	encoder.add(system)
	encoder.add(actorKind)
	encoder.add(actorName)
	for _, id := range sortedIDs {
		encoder.add(id)
	}
	for _, v := range sortedVerdicts {
		// Decimal — see Verify's own comment on why the int->string
		// conversion here is deliberate rather than a fixed-width encoding.
		encoder.add(strconv.Itoa(v.Index))
		encoder.add(v.Verdict)
		encoder.add(v.CauseOwner)
	}
	return encoder.key()
}

// ContractDeprecate derives the operation key for deprecating one resolved
// contract version. Successor is intentionally included: changing the
// migration target is a different semantic write even though the legacy
// announcement-ID seed did not distinguish it.
// ContractDeprecate is part of the public package API.
func ContractDeprecate(system, contractID, version, successor, sunset string) string {
	encoder := newEncoder("contract-deprecate")
	encoder.add(system)
	encoder.add(contractID)
	encoder.add(version)
	encoder.add(successor)
	encoder.add(sunset)
	return encoder.key()
}

// ContractActivate derives the operation key for one `a2a contract activate`
// invocation — P5's AC1 discharge write (specs/05-declared-nature.md,
// 2026-08-10 amendment): an activation event naming which `x_operational[]`
// items (satisfies) a published contract version has reached readiness on.
//
// satisfies is SORTED before encoding — set semantics, the same reasoning
// Verify's own targets parameter documents: the schema's `satisfies[]` array
// carries no relative-order meaning of its own (unlike Respond's refs[],
// which IS an ordered envelope array), so two invocations naming the SAME
// item set in a different --satisfies flag order describe one identical
// activation and must mint the SAME key.
// ContractActivate is part of the public package API.
func ContractActivate(system, contractID, version string, satisfies []string, note string) string {
	sorted := append([]string(nil), satisfies...)
	sort.Strings(sorted)

	encoder := newEncoder("contract-activate")
	encoder.add(system)
	encoder.add(contractID)
	encoder.add(version)
	for _, s := range sorted {
		encoder.add(s)
	}
	encoder.add(note)
	return encoder.key()
}

// Valid reports whether key is the canonical v1 full-SHA-256 representation.
func Valid(key string) bool {
	if len(key) != len(prefix)+sha256.Size*2 || key[:len(prefix)] != prefix {
		return false
	}
	_, err := hex.DecodeString(key[len(prefix):])
	return err == nil
}

type encoder struct {
	hash [sha256.Size]byte
	data []byte
}

func newEncoder(kind string) *encoder {
	encoder := &encoder{}
	encoder.add("a2ahub-operation-v1")
	encoder.add(kind)
	return encoder
}

func (e *encoder) add(value string) {
	e.addBytes([]byte(value))
}

func (e *encoder) addBytes(value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	e.data = append(e.data, length[:]...)
	e.data = append(e.data, value...)
}

func (e *encoder) key() string {
	e.hash = sha256.Sum256(e.data)
	return prefix + hex.EncodeToString(e.hash[:])
}
