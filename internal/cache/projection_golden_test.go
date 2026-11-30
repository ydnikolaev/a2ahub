package cache

import (
	"strings"
	"testing"
)

// goldenProjectionCodecVersion and goldenProjectionLayout pin the shape of
// everything the projection persists: every struct reachable from
// foldedArtifact and SkippedFile, field by field, unexported fields marked.
//
// This test is the guard the codec cannot be for itself. The generic walk in
// projection_codec.go carries every EXPORTED field of every nested type
// automatically, so a field added anywhere in the graph (here, in fold, in
// provenance) would be written and read back correctly — but a new
// UNEXPORTED field of foldedArtifact, or an unexported field appearing in a
// nested type, is not carried at all, and the warm path would hand it out
// zeroed while the equality tests stayed green on a fixture that never set it.
//
// When this fails:
//  1. read the diff between the two listings;
//  2. extend projection_codec.go if a field needs explicit handling
//     (folded/pdec.folded name the four unexported ones);
//  3. extend projection_test.go's fixture so the new field is non-zero in it;
//  4. bump projectionCodecVersion, and update BOTH constants below together.
const goldenProjectionCodecVersion = 2

const goldenProjectionLayout = `cache.foldedArtifact
  SpaceID string
  RelPath string
  Raw []uint8
  Digest string
  Env cache.envelopeProbe
  Result fold.Result
  Events []fold.Event
  EventEvidence map[string]provenance.EventEvidence
  ReceiptMismatches map[string]cache.ReceiptMismatch
  EventRefs map[string][]cache.refEntry
  LatestEventAt time.Time
  LatestEventSeq int64
  LatestEventID string
  StateEventID string
  StateBy string
  StateSince time.Time
  EventAt map[string]time.Time
  EventNotes map[string]string
  EventReasonCodes map[string]string
  EventVerdicts map[string][]cache.eventVerdictEntry
  LatestPublishVersion string
  ContractNonAdoptable bool
  Seq int64
  OrderKnown bool
  DeprecatesMyDependency bool
  FulfillingResponse bool
  BlockedByOwner string
  ParentDisputeReopenFailed bool
  DeliveryUnresolvable bool
  OperationalDebtOwed bool
  OperationalItems []cache.OperationalItem
  registryLateAdopters []string (unexported)
  observedDeprecatedConsumption bool (unexported)
  moveOwed bool (unexported)
  expired bool (unexported)
cache.envelopeProbe
  Schema string
  ID string
  Type string
  Title string
  Space string
  From string
  To interface {}
  Priority string
  Blocking bool
  AckRequested bool
  NeededBy string
  Thread string
  Category string
  SchemaFormat string
  CompatPolicy string
  GeneratedFrom struct { Tool string "yaml:\"tool\""; SourceDigest string "yaml:\"source_digest\"" }
  Created string
  Refs []cache.refEntry
  Classification string
  Actor struct { Kind string "yaml:\"kind\""; Name string "yaml:\"name\"" }
  RequiredApprovers []string
  Parent string
  Result string
  BlockedBy struct { ReasonCode string "yaml:\"reason_code\""; Owner string "yaml:\"owner\""; Needs string "yaml:\"needs\"" }
  Deprecates string
  ValidUntil string
struct { Tool string "yaml:\"tool\""; SourceDigest string "yaml:\"source_digest\"" }
  Tool string
  SourceDigest string
cache.refEntry
  Ref string
  Note string
struct { Kind string "yaml:\"kind\""; Name string "yaml:\"name\"" }
  Kind string
  Name string
struct { ReasonCode string "yaml:\"reason_code\""; Owner string "yaml:\"owner\""; Needs string "yaml:\"needs\"" }
  ReasonCode string
  Owner string
  Needs string
fold.Result
  Kind fold.Kind
  State fold.State
  PreBlockState fold.State
  Responses map[string]fold.State
  Acks map[string]bool
  Approvals map[string]bool
  Versions map[string]fold.State
  Flags []fold.Flag
  Applied map[string]bool
fold.Flag
  Kind fold.FlagKind
  EventULID string
  Subject string
fold.Event
  ULID string
  CommitSeq int64
  Subject string
  Transition string
  ClaimedState fold.State
  Actor fold.Actor
  ResponseID string
  Version string
fold.Actor
  Kind string
  Name string
  System string
provenance.EventEvidence
  Receipt string
  Actor provenance.Actor
  Producer provenance.Producer
provenance.Actor
  Kind string
  Name string
  System string
  Model string
  Session string
provenance.Producer
  Tool string
  Version string
cache.ReceiptMismatch
  Kind string
  EventULID string
  Subject string
  Scope cache.ReceiptScope
  Actual string
  Claimed string
  Actor provenance.Actor
  Producer provenance.Producer
  Cause string
cache.ReceiptScope
  Kind string
  Subject string
  Version string
cache.eventVerdictEntry
  Index int64
  Verdict string
  CauseOwner string
cache.OperationalItem
  Name string
  State string
cache.SkippedFile
  Path string
  Reason string
`

func TestProjectionLayoutIsPinned(t *testing.T) {
	t.Parallel()
	got := projectionLayout()
	if got != goldenProjectionLayout || projectionCodecVersion != goldenProjectionCodecVersion {
		t.Fatalf("the persisted type graph or projectionCodecVersion changed.\n"+
			"A field added to (or removed from) foldedArtifact or a type it reaches must be carried by the "+
			"projection codec: bump projectionCodecVersion, extend the codec, extend the fixture, then update "+
			"goldenProjectionCodecVersion and goldenProjectionLayout together.\n"+
			"codec version: %d (golden %d)\nlayout now:\n%s", projectionCodecVersion, goldenProjectionCodecVersion, indent(got))
	}
}

func indent(s string) string {
	return "\t" + strings.ReplaceAll(strings.TrimRight(s, "\n"), "\n", "\n\t")
}
