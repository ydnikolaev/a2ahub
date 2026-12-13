package html

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/internal/fold"
	"github.com/ydnikolaev/a2ahub/internal/operational"
)

// The dashboard embeds two large, text-heavy payloads as PACKED fields of the
// view model rather than as plain JSON: the release notes and the document
// block. A packed field is the JSON text of its value, gzip-compressed and
// base64-encoded, and the browser reverses it once, on first use, with
// DecompressionStream("gzip").
//
// The shape is decided in specs/04-dashboard-complete.md §11 ("from step 4a").
// Measured on the live mirror, 1,016 bodies are 984 KB as text and 394 KB as
// gzip+base64; the 66 release notes are 564 KB plain and 235 KB packed. Both
// ceilings (DefaultMaxShellBytes, DefaultMaxDashboardBytes) stay where they
// are: compression is what buys the room, not a raised limit.
const (
	// maximumDashboardDocumentBlockBytes is the CAP on the base64 byte budget
	// of the document block; documentBlockBudget lowers it to what the shell
	// ceiling leaves (document_budget.go). Documents are admitted newest-first
	// until the next one would cross the budget; the window then says how many
	// are readable offline.
	maximumDashboardDocumentBlockBytes = 640 << 10

	// maximumPackedJSONBytes bounds what Unpack* will inflate. It is a
	// reader-side limit on hostile or corrupted input (a gzip bomb), well
	// above any admitted block.
	maximumPackedJSONBytes = 32 << 20
)

// DocumentEntry is one document's offline text: its body with the frontmatter
// already stripped, and its event history as lean rows. It carries no
// envelope, no rendered HTML and no references; the eager ArtifactDetail keeps
// those for the few documents that earn one.
type DocumentEntry struct {
	Body   string          `json:"body"`
	Events []DocumentEvent `json:"events"`
}

// DocumentEvent is one lean history row. Transition, actor, system and time
// are always carried; the note, the machine-readable reason and the
// per-criterion verdicts ("result") only when the event has them.
type DocumentEvent struct {
	Transition fold.Transition           `json:"transition"`
	Actor      string                    `json:"actor,omitempty"`
	System     string                    `json:"system,omitempty"`
	At         string                    `json:"at,omitempty"`
	Note       string                    `json:"note,omitempty"`
	Reason     string                    `json:"reason,omitempty"`
	Verdicts   []cache.TranscriptVerdict `json:"verdicts,omitempty"`
}

// documentEntryFrom projects what `a2a show` already resolved into the lean
// entry. It performs no read of its own: the cache's ShowMany has the body and
// the folded events in hand.
func documentEntryFrom(show cache.ShowResult) DocumentEntry {
	events := make([]DocumentEvent, 0, len(show.Events))
	for _, event := range show.Events {
		at := ""
		if !event.At.IsZero() {
			at = event.At.UTC().Format(time.RFC3339)
		}
		events = append(events, DocumentEvent{
			Transition: fold.Transition(event.Transition), Actor: event.Actor, System: event.ActorSystem,
			At: at, Note: event.Note, Reason: event.ReasonCode, Verdicts: event.Verdicts,
		})
	}
	return DocumentEntry{Body: show.Body, Events: events}
}

// documentKey is the block's key. Artifact ids are unique per space, not
// globally, so a bare id would let one connected space's document shadow
// another's; the dashboard already scopes every id by space (see
// dashboardArtifactDetailRefs).
func documentKey(space, id string) string {
	if space == "" {
		return id
	}
	return space + ":" + id
}

// packJSON is the one packer. The bytes are a pure function of the value: a
// fixed compression level and an empty gzip header (no mtime, no name, no
// comment), so the same model renders to the same bytes and the committed
// goldens do not drift between runs.
func packJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", fmt.Errorf("html: pack: marshal: %w", err)
	}
	var compressed bytes.Buffer
	writer, err := gzip.NewWriterLevel(&compressed, gzip.BestCompression)
	if err != nil {
		return "", fmt.Errorf("html: pack: gzip: %w", err)
	}
	if _, err := writer.Write(encoded); err != nil {
		return "", fmt.Errorf("html: pack: gzip write: %w", err)
	}
	if err := writer.Close(); err != nil {
		return "", fmt.Errorf("html: pack: gzip close: %w", err)
	}
	return base64.StdEncoding.EncodeToString(compressed.Bytes()), nil
}

// unpackJSON reverses packJSON into target. An empty field is the absent
// value and leaves target untouched, which is how a zero Data decodes.
func unpackJSON(packed string, target any) error {
	if packed == "" {
		return nil
	}
	compressed, err := base64.StdEncoding.DecodeString(packed)
	if err != nil {
		return fmt.Errorf("html: unpack: base64: %w", err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("html: unpack: gzip: %w", err)
	}
	// No Close: gzip.Reader.Close does not close the underlying reader, and this one
	// is an in-memory bytes.Reader, so there is nothing to release.
	encoded, err := io.ReadAll(io.LimitReader(reader, maximumPackedJSONBytes+1))
	if err != nil {
		return fmt.Errorf("html: unpack: inflate: %w", err)
	}
	if len(encoded) > maximumPackedJSONBytes {
		return fmt.Errorf("html: unpack: inflated size exceeds %d bytes", maximumPackedJSONBytes)
	}
	if err := json.Unmarshal(encoded, target); err != nil {
		return fmt.Errorf("html: unpack: json: %w", err)
	}
	return nil
}

// PackReleaseNotes packs the release notes for Data.ReleaseNotes.
func PackReleaseNotes(notes []ReleaseNote) (string, error) {
	if notes == nil {
		notes = []ReleaseNote{}
	}
	return packJSON(notes)
}

// UnpackReleaseNotes is the Go-side reader of Data.ReleaseNotes, used by tests
// and by any consumer that wants the notes back as values.
func UnpackReleaseNotes(packed string) ([]ReleaseNote, error) {
	notes := []ReleaseNote{}
	if err := unpackJSON(packed, &notes); err != nil {
		return nil, err
	}
	return notes, nil
}

// UnpackDocuments is the Go-side reader of Data.Documents.
func UnpackDocuments(packed string) (map[string]DocumentEntry, error) {
	entries := map[string]DocumentEntry{}
	if err := unpackJSON(packed, &entries); err != nil {
		return nil, err
	}
	return entries, nil
}

// admitDocumentBlock packs the longest newest-first prefix of order whose
// packed size fits budget, and reports it as an operational.Window: Total is
// every document the block could have carried, Shown is how many it does.
// order is the caller's ranking (the server's own feed order); entries maps
// each key in it to its text. A key with no entry is a caller bug and is
// reported rather than skipped, because a skipped document would read as one
// that was never a candidate.
//
// The full set is tried first, so the common case compresses once. Only a set
// that does not fit pays a search, and it is a bisection over prefix length:
// the packed size is not strictly monotonic in the prefix, but the prefix it
// returns is always one whose actual packed size was measured to fit.
func admitDocumentBlock(order []string, entries map[string]DocumentEntry, budget int) (string, operational.Window, error) {
	for _, key := range order {
		if _, ok := entries[key]; !ok {
			return "", operational.Window{}, fmt.Errorf("html: document block: no entry for %q", key)
		}
	}
	pack := func(count int) (string, error) {
		prefix := make(map[string]DocumentEntry, count)
		for _, key := range order[:count] {
			prefix[key] = entries[key]
		}
		return packJSON(prefix)
	}
	total := len(order)
	full, err := pack(total)
	if err != nil {
		return "", operational.Window{}, err
	}
	if len(full) <= budget {
		return full, operational.Window{Total: total, Shown: total, Truncated: false}, nil
	}
	best, bestCount := "", 0
	low, high := 0, total-1 // the full set is already known not to fit
	for low <= high {
		mid := low + (high-low)/2
		packed, err := pack(mid)
		if err != nil {
			return "", operational.Window{}, err
		}
		if len(packed) <= budget {
			best, bestCount = packed, mid
			low = mid + 1
			continue
		}
		high = mid - 1
	}
	if best == "" {
		// Not even zero documents measured under the budget (a budget below
		// the size of an empty object): the block is the empty object.
		empty, err := pack(0)
		if err != nil {
			return "", operational.Window{}, err
		}
		best = empty
	}
	return best, operational.Window{Total: total, Shown: bestCount, Truncated: bestCount < total}, nil
}

// documentRefKey reduces a detail ref to the block's own key. A ref can carry
// a version (`XC-x@1.2.0`, a work report's subject) or a digest; the block is
// keyed by the document, so every spelling of one document is one key.
func documentRefKey(ref string) string {
	if i := strings.IndexByte(ref, '#'); i >= 0 {
		ref = ref[:i]
	}
	if i := strings.IndexByte(ref, '@'); i >= 0 {
		ref = ref[:i]
	}
	return ref
}

// documentBlockCandidates names the documents the block is for: every document
// the page can reference that has no eager detail. It reads nothing.
//
//   - overflow is the tail of dashboardArtifactDetailRefs that the eager cap cut
//     (aggregates, thread members, thread-view events, work reports, contract
//     edges, flags), in that function's own order. They come first, because the
//     page already opens them from somewhere and nothing else would carry them.
//   - exchange is the rest of the exchange collections in the server's feed
//     order (FeedRank, the order the Exchange screen shows).
//
// Both are deduplicated against eager and against each other, one key per
// document. overflow keys are not guaranteed to resolve (a work report's subject
// can be a thread); exchange keys are rows the cache itself produced.
func documentBlockCandidates(eager, overflow []string, collections ...[]Item) (overflowKeys, exchangeKeys []string) {
	seen := make(map[string]bool, len(eager)+len(overflow))
	for _, ref := range eager {
		seen[documentRefKey(ref)] = true
	}
	for _, ref := range overflow {
		key := documentRefKey(ref)
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		overflowKeys = append(overflowKeys, key)
	}
	ranked := make([]Item, 0)
	for _, collection := range collections {
		ranked = append(ranked, collection...)
	}
	sort.SliceStable(ranked, func(i, j int) bool { return ranked[i].FeedRank < ranked[j].FeedRank })
	for _, item := range ranked {
		if item.ID == "" {
			continue
		}
		key := documentKey(item.Space, item.ID)
		if seen[key] {
			continue
		}
		seen[key] = true
		exchangeKeys = append(exchangeKeys, key)
	}
	return overflowKeys, exchangeKeys
}

// manyShower is the one cache capability showExisting needs.
type manyShower interface {
	ShowMany(ctx context.Context, refs []string) ([]cache.ShowResult, error)
}

// showExisting resolves refs that may name nothing (a dangling flag subject, a
// thread named as a work report's subject) and returns only the ones the cache
// holds, with their keys. It asks for all of them at once, which is the path a
// healthy space takes, and falls back to one ref at a time only after the cache
// reports cache.ErrNotFound. Only that typed answer excuses a ref: any other
// error is the cache failing, not a document being absent, and is returned.
func showExisting(ctx context.Context, store manyShower, refs []string) ([]cache.ShowResult, []string, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	shown, err := store.ShowMany(ctx, refs)
	if err == nil {
		return shown, refs, nil
	}
	if !errors.Is(err, cache.ErrNotFound) {
		return nil, nil, err
	}
	results := make([]cache.ShowResult, 0, len(refs))
	keys := make([]string, 0, len(refs))
	for _, ref := range refs {
		one, oneErr := store.ShowMany(ctx, []string{ref})
		if errors.Is(oneErr, cache.ErrNotFound) {
			continue
		}
		if oneErr != nil {
			return nil, nil, oneErr
		}
		results = append(results, one...)
		keys = append(keys, ref)
	}
	return results, keys, nil
}
