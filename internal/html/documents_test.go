package html

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/cache"
	"github.com/ydnikolaev/a2ahub/testkit/devkitspace"
)

// incompressibleBody is a body gzip cannot shrink much: random bytes in base64
// are 6 bits of entropy per character. A repeated filler would pack to almost
// nothing and a "full block" test over it would never reach the budget.
func incompressibleBody(seed uint64, size int) string {
	source := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	raw := make([]byte, size)
	for index := range raw {
		raw[index] = byte(source.UintN(256))
	}
	return base64.RawStdEncoding.EncodeToString(raw)
}

func syntheticDocuments(count, bodySize int) ([]string, map[string]DocumentEntry) {
	order := make([]string, 0, count)
	entries := make(map[string]DocumentEntry, count)
	for index := 0; index < count; index++ {
		key := fmt.Sprintf("space-%02d:XD-synthetic-%04d", index%3, index)
		order = append(order, key)
		entries[key] = DocumentEntry{
			Body: incompressibleBody(uint64(index)+1, bodySize),
			Events: []DocumentEvent{
				{Transition: "publish", Actor: "agent", System: "atlas", At: "2026-07-30T09:00:00Z"},
				{Transition: "note", Actor: "agent", System: "atlas", At: "2026-07-30T10:00:00Z", Note: "a note"},
			},
		}
	}
	return order, entries
}

func TestPackedReleaseNotesRoundTripAndAreDeterministic(t *testing.T) {
	t.Parallel()

	notes := []ReleaseNote{{Version: "1.2.3", Released: "2026-07-30", Headline: "a headline", Changes: []ReleaseChange{{ID: "RN-1", Subject: "subject", Detail: strings.Repeat("detail ", 40)}}}}
	first, err := PackReleaseNotes(notes)
	if err != nil {
		t.Fatalf("PackReleaseNotes: %v", err)
	}
	second, err := PackReleaseNotes(notes)
	if err != nil {
		t.Fatalf("PackReleaseNotes again: %v", err)
	}
	if first != second {
		t.Fatal("packing the same notes twice produced different bytes; the goldens would drift")
	}
	raw, err := base64.StdEncoding.DecodeString(first)
	if err != nil {
		t.Fatalf("packed notes are not base64: %v", err)
	}
	// RFC 1952 header: ID1 ID2 CM FLG MTIME(4) XFL OS. No name or comment flag
	// and a zero mtime are what keep the bytes a pure function of the notes.
	if len(raw) < 10 || raw[0] != 0x1f || raw[1] != 0x8b {
		t.Fatalf("packed notes are not gzip: % x", raw[:min(len(raw), 10)])
	}
	if raw[3] != 0 || !bytes.Equal(raw[4:8], []byte{0, 0, 0, 0}) {
		t.Fatalf("gzip header carries a name/comment flag or an mtime: flg=%#x mtime=% x", raw[3], raw[4:8])
	}
	got, err := UnpackReleaseNotes(first)
	if err != nil {
		t.Fatalf("UnpackReleaseNotes: %v", err)
	}
	if !reflect.DeepEqual(got, notes) {
		t.Fatalf("round trip changed the notes:\n got %+v\nwant %+v", got, notes)
	}
	if empty, err := UnpackReleaseNotes(""); err != nil || len(empty) != 0 {
		t.Fatalf("an empty packed field must read as no notes, got %v, %v", empty, err)
	}
}

func TestUnpackRefusesWhatItCannotRead(t *testing.T) {
	t.Parallel()

	for name, packed := range map[string]string{
		"not base64": "!!!not base64!!!",
		"not gzip":   base64.StdEncoding.EncodeToString([]byte("plain text")),
	} {
		if _, err := UnpackDocuments(packed); err == nil {
			t.Errorf("%s: UnpackDocuments accepted the field", name)
		}
	}
}

func TestAdmitDocumentBlockCarriesEveryDocumentThatFits(t *testing.T) {
	t.Parallel()

	order, entries := syntheticDocuments(6, 400)
	packed, window, err := admitDocumentBlock(order, entries, maximumDashboardDocumentBlockBytes)
	if err != nil {
		t.Fatalf("admitDocumentBlock: %v", err)
	}
	if window.Total != 6 || window.Shown != 6 || window.Truncated {
		t.Fatalf("window = %+v, want 6 of 6 untruncated", window)
	}
	got, err := UnpackDocuments(packed)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	if !reflect.DeepEqual(got, entries) {
		t.Fatal("the block does not carry the entries it was given")
	}
}

func TestAdmitDocumentBlockAdmitsNewestFirstUnderTheBudget(t *testing.T) {
	t.Parallel()

	order, entries := syntheticDocuments(40, 6000)
	full, _, err := admitDocumentBlock(order, entries, 1<<30)
	if err != nil {
		t.Fatalf("admitDocumentBlock without a budget: %v", err)
	}
	budget := len(full) / 3
	packed, window, err := admitDocumentBlock(order, entries, budget)
	if err != nil {
		t.Fatalf("admitDocumentBlock: %v", err)
	}
	if len(packed) > budget {
		t.Fatalf("the packed block is %d bytes, over its %d byte budget", len(packed), budget)
	}
	if window.Total != 40 || !window.Truncated || window.Shown <= 0 || window.Shown >= 40 {
		t.Fatalf("window = %+v, want a truncated window with 0 < shown < 40 of 40", window)
	}
	got, err := UnpackDocuments(packed)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	if len(got) != window.Shown {
		t.Fatalf("the window says %d shown and the block carries %d", window.Shown, len(got))
	}
	for index, key := range order {
		_, carried := got[key]
		if want := index < window.Shown; carried != want {
			t.Fatalf("document %d (%s): carried=%v, want %v; admission must be the newest-first PREFIX", index, key, carried, want)
		}
	}
	// One more document would not have fit: the prefix is the longest one.
	more, _, err := admitDocumentBlock(order[:window.Shown+1], entries, 1<<30)
	if err != nil {
		t.Fatalf("pack one more: %v", err)
	}
	if len(more) <= budget {
		t.Fatalf("document %d would have fit (%d <= %d), so the admitted prefix is not the longest", window.Shown, len(more), budget)
	}
}

func TestAdmitDocumentBlockNeverReadsAMissingDocumentAsAbsent(t *testing.T) {
	t.Parallel()

	order, entries := syntheticDocuments(3, 100)
	delete(entries, order[1])
	if _, _, err := admitDocumentBlock(order, entries, maximumDashboardDocumentBlockBytes); err == nil {
		t.Fatal("a candidate with no entry was skipped silently; it would read as never having been a candidate")
	}
}

func TestDocumentBlockCandidatesFollowTheFeedAndSkipTheEager(t *testing.T) {
	t.Parallel()

	inbox := []Item{{Space: "s", ID: "XD-c", FeedRank: 3}, {Space: "s", ID: "XD-a", FeedRank: 1}}
	outbox := []Item{{Space: "s", ID: "XD-b", FeedRank: 2}, {Space: "t", ID: "XD-a", FeedRank: 5}, {Space: "s", ID: "XD-a", FeedRank: 9}}
	overflow, got := documentBlockCandidates([]string{"s:XD-b"}, nil, inbox, outbox)
	want := []string{"s:XD-a", "s:XD-c", "t:XD-a"}
	if len(overflow) != 0 || !reflect.DeepEqual(got, want) {
		t.Fatalf("candidates = %v (overflow %v), want %v (feed order, eager skipped, one entry per space:id)", got, overflow, want)
	}
}

func TestDocumentEntryFromKeepsOnlyTheLeanRow(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 7, 30, 9, 0, 0, 123, time.UTC)
	entry := documentEntryFrom(cache.ShowResult{
		Body: "the body",
		Events: []cache.EventSummary{{
			ULID: "01ARZ3NDEKTSV4RRFFQ69G5FAV", Transition: "decline", Actor: "agent", ActorSystem: "atlas",
			At: at, Note: "no", ReasonCode: "out-of-scope",
			Verdicts: []cache.TranscriptVerdict{{Index: 1, Verdict: "fail", CauseOwner: "author"}},
		}},
	})
	want := DocumentEntry{Body: "the body", Events: []DocumentEvent{{
		Transition: "decline", Actor: "agent", System: "atlas", At: "2026-07-30T09:00:00Z", Note: "no", Reason: "out-of-scope",
		Verdicts: []cache.TranscriptVerdict{{Index: 1, Verdict: "fail", CauseOwner: "author"}},
	}}}
	if !reflect.DeepEqual(entry, want) {
		t.Fatalf("entry = %+v, want %+v", entry, want)
	}
}

// Every exchange document must be readable offline: either it has an eager
// detail or the block carries it. A document in neither is the "not embedded"
// state, and on a small space nothing should be in it.
func TestAssembleEmbedsEveryExchangeDocumentWithoutAnEagerDetail(t *testing.T) {
	t.Parallel()

	newStore, _ := devkitStore(t, devkitspace.Options{Participants: 4, Documents: 40, Commits: 90, Seed: 7})
	data, err := Assemble(context.Background(), newStore(), "", time.Now())
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	entries, err := UnpackDocuments(data.Documents)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	eager := map[string]bool{}
	for _, detail := range data.ArtifactDetails {
		eager[documentKey(detail.Space, detail.ID)] = true
	}
	window := data.Windows.Documents
	if window.Truncated || window.Shown != window.Total || window.Shown != len(entries) {
		t.Fatalf("documents window = %+v with %d entries; a 40-document space fits the budget whole", window, len(entries))
	}
	exchange := 0
	for _, collection := range [][]Item{data.Inbox, data.Outbox, data.Archive} {
		for _, item := range collection {
			exchange++
			key := documentKey(item.Space, item.ID)
			entry, embedded := entries[key]
			if !eager[key] && !embedded {
				t.Errorf("%s is neither an eager detail nor in the document block", key)
			}
			if embedded && eager[key] {
				t.Errorf("%s is both an eager detail and in the block; the block is for the documents WITHOUT one", key)
			}
			if embedded && strings.TrimSpace(entry.Body) == "" {
				t.Errorf("%s is in the block with an empty body", key)
			}
		}
	}
	if exchange == 0 || len(entries) == 0 {
		t.Fatalf("the fixture exercised nothing: %d exchange documents, %d block entries", exchange, len(entries))
	}
}

func TestDemoDocumentBlockCarriesTheHostileBodyAsData(t *testing.T) {
	t.Parallel()

	data, err := DemoData()
	if err != nil {
		t.Fatalf("DemoData: %v", err)
	}
	entries, err := UnpackDocuments(data.Documents)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	if window := data.Windows.Documents; window.Total != 25 || window.Shown != 25 || window.Truncated {
		t.Fatalf("demo documents window = %+v, want 25 of 25", window)
	}
	hostile, ok := entries["checkout-core:XS-checkout-20260730-disputed"]
	if !ok {
		t.Fatalf("the hostile-body document is not in the block; keys: %d", len(entries))
	}
	for _, want := range []string{"</script><img src=x onerror=alert('rendering-test')>", "<script>window.__a2aHostileBodyRan = true</script>", "javascript:alert", docsStart} {
		if !strings.Contains(hostile.Body, want) {
			t.Errorf("the hostile body lost %q; the lazy render path would not be tested against it", want)
		}
	}
	// The hostile body travels packed: base64 has no markup characters, so it
	// cannot terminate the script region it is spliced into. The one place it
	// turns back into text is the browser's textContent.
	if strings.ContainsAny(data.Documents, "<>'\"&") {
		t.Fatal("the packed document block carries markup characters")
	}
}

// The demo claims to be complete, so every thread member it lists opens: with
// an eager detail, or with authored text in the block. (Eleven thread-only
// members once had neither and answered "not embedded".)
func TestDemoEveryThreadMemberIsEagerOrEmbedded(t *testing.T) {
	t.Parallel()

	data, err := DemoData()
	if err != nil {
		t.Fatalf("DemoData: %v", err)
	}
	entries, err := UnpackDocuments(data.Documents)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	eager := make(map[string]bool, len(data.ArtifactDetails))
	for _, detail := range data.ArtifactDetails {
		eager[documentKey(detail.Space, detail.ID)] = true
	}
	members := 0
	for _, view := range data.ThreadViews {
		for _, artifact := range view.Artifacts {
			members++
			key := documentKey(view.Space, artifact.ID)
			if !eager[key] && !entries[key].hasText() {
				t.Errorf("thread member %s has neither an eager detail nor a block entry", key)
			}
		}
	}
	if members == 0 {
		t.Fatal("the demo lists no thread members; the check judged nothing")
	}
}

// The page opens documents from more places than the exchange lists: an
// aggregate, a thread member, a thread-view event, a work report's subject, a
// contract edge, a flag. dashboardArtifactDetailRefs is the union of them, and
// only its first maximumDashboardArtifactDetails get an eager detail. Every
// other ref must be in the document block, or the page offers a document it
// cannot open. (The first version of the block took only the exchange lists and
// left exactly these out: 9 of 41 on a live cache.)
func TestAssembleEveryReferencedDocumentIsEagerOrEmbedded(t *testing.T) {
	t.Parallel()

	newStore, _ := devkitStore(t, devkitspace.Options{Participants: 6, Documents: 120, Commits: 300, Seed: 11})
	data, err := Assemble(context.Background(), newStore(), "", time.Now())
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	refs := dashboardArtifactDetailRefs(data)
	if len(refs) <= maximumDashboardArtifactDetails {
		t.Fatalf("the fixture references %d documents, not more than the %d the eager cap admits; it proves nothing", len(refs), maximumDashboardArtifactDetails)
	}
	entries, err := UnpackDocuments(data.Documents)
	if err != nil {
		t.Fatalf("UnpackDocuments: %v", err)
	}
	eager := map[string]bool{}
	for _, detail := range data.ArtifactDetails {
		eager[documentKey(detail.Space, detail.ID)] = true
	}
	if len(data.ArtifactDetails) != maximumDashboardArtifactDetails {
		t.Fatalf("eager details = %d, want the cap %d", len(data.ArtifactDetails), maximumDashboardArtifactDetails)
	}
	if data.Windows.Documents.Truncated {
		t.Fatalf("the fixture's block is truncated (%+v); this gate only speaks for a block that holds everything", data.Windows.Documents)
	}
	pastTheCap := 0
	for index, ref := range refs {
		key := documentRefKey(ref)
		if !eager[key] && !entries[key].hasText() {
			t.Errorf("ref %d %q is neither an eager detail nor a document block entry", index, ref)
		}
		if index >= maximumDashboardArtifactDetails && !eager[key] {
			pastTheCap++
		}
	}
	if pastTheCap == 0 {
		t.Fatal("no ref past the eager cap reached the block; the overflow path was not exercised")
	}
}

func (e DocumentEntry) hasText() bool { return e.Body != "" || len(e.Events) > 0 }

type fakeManyShower struct {
	missing map[string]bool
	calls   [][]string
}

func (f *fakeManyShower) ShowMany(_ context.Context, refs []string) ([]cache.ShowResult, error) {
	f.calls = append(f.calls, append([]string{}, refs...))
	out := make([]cache.ShowResult, 0, len(refs))
	for _, ref := range refs {
		if f.missing[ref] {
			return nil, fmt.Errorf("lookup %q: %w", ref, cache.ErrNotFound)
		}
		out = append(out, cache.ShowResult{Body: "body of " + ref})
	}
	return out, nil
}

func TestShowExistingExcusesOnlyTheCachesNotFound(t *testing.T) {
	t.Parallel()

	fake := &fakeManyShower{missing: map[string]bool{"s:thread:abc": true}}
	shown, keys, err := showExisting(context.Background(), fake, []string{"s:XD-a", "s:thread:abc", "s:XD-b"})
	if err != nil {
		t.Fatalf("showExisting: %v", err)
	}
	if !reflect.DeepEqual(keys, []string{"s:XD-a", "s:XD-b"}) || len(shown) != 2 || shown[1].Body != "body of s:XD-b" {
		t.Fatalf("keys=%v shown=%v, want the two that exist, in order", keys, shown)
	}
	whole := &fakeManyShower{}
	if _, keys, err := showExisting(context.Background(), whole, []string{"s:XD-a", "s:XD-b"}); err != nil || len(keys) != 2 || len(whole.calls) != 1 {
		t.Fatalf("a healthy batch must be one call: keys=%v calls=%d err=%v", keys, len(whole.calls), err)
	}
	broken := showErrorShower{err: errors.New("index unreadable")}
	if _, _, err := showExisting(context.Background(), broken, []string{"s:XD-a"}); err == nil || !strings.Contains(err.Error(), "index unreadable") {
		t.Fatalf("a cache failure was read as an absent document: %v", err)
	}
}

type showErrorShower struct{ err error }

func (s showErrorShower) ShowMany(context.Context, []string) ([]cache.ShowResult, error) {
	return nil, s.err
}

func TestDocumentBlockCandidatesPutTheCutRefsFirstAndNormalizeThem(t *testing.T) {
	t.Parallel()

	inbox := []Item{{Space: "s", ID: "XD-x", FeedRank: 1}, {Space: "s", ID: "XD-y", FeedRank: 2}}
	overflow, exchange := documentBlockCandidates(
		[]string{"s:XD-eager"},
		[]string{"s:XC-contract@1.2.0", "s:XD-y", "s:XC-contract", "s:XD-eager@2", "s:XD-z"},
		inbox,
	)
	if want := []string{"s:XC-contract", "s:XD-y", "s:XD-z"}; !reflect.DeepEqual(overflow, want) {
		t.Fatalf("overflow = %v, want %v (versions folded, eager skipped, one key per document)", overflow, want)
	}
	if want := []string{"s:XD-x"}; !reflect.DeepEqual(exchange, want) {
		t.Fatalf("exchange = %v, want %v (a document the overflow already carries is not repeated)", exchange, want)
	}
}
