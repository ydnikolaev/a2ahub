package html

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/ydnikolaev/a2ahub/internal/localserver"
)

func TestLargestAdmittedDashboardFixtureBudget(t *testing.T) {
	t.Parallel()

	assertLargestAdmittedDashboardFits(t, 0)
}

// Skill docs grow with the product, and the DOCS global is part of every
// shell. The block's budget is computed from the page it joins, so growth in
// the docs shrinks the block instead of pushing the shell over the ceiling the
// local server refuses. With a hand-set block budget this case is red.
func TestLargestAdmittedDashboardFitsAfterSkillDocGrowth(t *testing.T) {
	t.Parallel()

	assertLargestAdmittedDashboardFits(t, 96<<10)
}

// The ceilings this package mirrors (it may not import the transport) are the
// server's own values.
func TestShellCeilingsMirrorTheLocalServer(t *testing.T) {
	t.Parallel()

	if shellCeilingBytes != localserver.DefaultMaxShellBytes || dataCeilingBytes != localserver.DefaultMaxDashboardBytes {
		t.Fatalf("mirrored ceilings drifted: shell %d vs %d, data %d vs %d",
			shellCeilingBytes, localserver.DefaultMaxShellBytes, dataCeilingBytes, localserver.DefaultMaxDashboardBytes)
	}
}

// documentBlockBudget never exceeds the block's cap and never goes negative,
// whatever the rest of the page weighs.
func TestDocumentBlockBudgetBounds(t *testing.T) {
	t.Parallel()

	rest := largestAdmittedDashboardFixture(t)
	for name, fixed := range map[string]int{
		"empty shell":    0,
		"over the limit": shellCeilingBytes,
		"beyond":         shellCeilingBytes * 2,
	} {
		budget, err := documentBlockBudget(rest, fixed)
		if err != nil {
			t.Fatalf("%s: documentBlockBudget: %v", name, err)
		}
		if budget < 0 || budget > maximumDashboardDocumentBlockBytes {
			t.Fatalf("%s: budget=%d is outside [0, %d]", name, budget, maximumDashboardDocumentBlockBytes)
		}
	}
	if budget, _ := documentBlockBudget(rest, shellCeilingBytes); budget != 0 {
		t.Fatalf("a shell with no room left must admit no document, got budget=%d", budget)
	}
}

// assertLargestAdmittedDashboardFits renders the largest admitted dashboard
// into a shell whose DOCS global carries growth more bytes than the embedded
// skill docs, and proves a full, truncated document block still fits both
// ceilings.
func assertLargestAdmittedDashboardFits(t *testing.T, growth int) {
	t.Helper()

	docs, err := Docs()
	if err != nil {
		t.Fatalf("Docs: %v", err)
	}
	if growth > 0 {
		docs = append(docs, DocSection{ID: "growth", Group: "growth", Title: "growth", Source: "growth", HTML: strings.Repeat("x", growth)})
	}
	fixed, err := shellFixedBytes(DefaultTemplate(), docs)
	if err != nil {
		t.Fatalf("shellFixedBytes: %v", err)
	}
	data := largestAdmittedDashboardFixtureFor(t, fixed)
	budget, err := documentBlockBudget(data, fixed)
	if err != nil {
		t.Fatalf("documentBlockBudget: %v", err)
	}
	compact, err := CanonicalViewModelJSON(data)
	if err != nil {
		t.Fatalf("CanonicalViewModelJSON: %v", err)
	}
	shell, err := Render(DefaultTemplate(), data, docs)
	if err != nil {
		t.Fatalf("Render: %v", err)
	}
	// Guard the fixture itself: a block that is not full proves nothing about
	// the ceilings, an untruncated one is not the shape being budgeted, and a
	// budget the rest of the page squeezed to a sliver would pass vacuously.
	if window := data.Windows.Documents; !window.Truncated || window.Shown <= 0 || window.Shown >= window.Total ||
		budget < maximumDashboardDocumentBlockBytes/2 || len(data.Documents) < budget*9/10 || len(data.Documents) > budget {
		t.Fatalf("the fixture's document block is not a full, truncated block: window=%+v bytes=%d budget=%d cap=%d",
			window, len(data.Documents), budget, maximumDashboardDocumentBlockBytes)
	}
	if err := dashboardBudgetError("compact DATA", len(compact), localserver.DefaultMaxDashboardBytes, data); err != nil {
		t.Fatal(err)
	}
	if err := dashboardBudgetError("rendered shell", len(shell), localserver.DefaultMaxShellBytes, data); err != nil {
		t.Fatal(err)
	}
	t.Logf("largest_admitted_dashboard doc_growth=%d document_block=%d document_budget=%d document_window=%+v release_notes_packed=%d",
		growth, len(data.Documents), budget, data.Windows.Documents, len(data.ReleaseNotes))
	t.Logf("largest_admitted_dashboard compact_data=%d data_limit=%d data_headroom=%d rendered_shell=%d shell_limit=%d shell_headroom=%d",
		len(compact), localserver.DefaultMaxDashboardBytes, localserver.DefaultMaxDashboardBytes-len(compact),
		len(shell), localserver.DefaultMaxShellBytes, localserver.DefaultMaxShellBytes-len(shell))
}

func TestDashboardBudgetDiagnostic(t *testing.T) {
	t.Parallel()

	data := largestAdmittedDashboardFixture(t)
	compact, err := CanonicalViewModelJSON(data)
	if err != nil {
		t.Fatalf("CanonicalViewModelJSON: %v", err)
	}
	top, nested := dashboardByteContributions(data)
	if len(top) == 0 || len(nested) == 0 {
		t.Fatalf("budget diagnostic inventories are empty: top=%d nested=%d", len(top), len(nested))
	}
	diagnostic := dashboardBudgetError("compact DATA", len(compact), len(compact)-1, data)
	if diagnostic == nil {
		t.Fatal("one-byte-lower budget unexpectedly passed; diagnostic has no tooth")
	}
	message := diagnostic.Error()
	for _, want := range []string{
		fmt.Sprintf("measured=%d", len(compact)), fmt.Sprintf("ceiling=%d", len(compact)-1),
		"top-level contributors:", top[0].name, "nested-thread contributors:", nested[0].name,
	} {
		if !strings.Contains(message, want) {
			t.Fatalf("budget diagnostic does not name %q:\n%s", want, message)
		}
	}
}

func largestAdmittedDashboardFixture(t *testing.T) Data {
	t.Helper()

	fixed, err := embeddedShellFixedBytes()
	if err != nil {
		t.Fatalf("embeddedShellFixedBytes: %v", err)
	}
	return largestAdmittedDashboardFixtureFor(t, fixed)
}

// largestAdmittedDashboardFixtureFor is the largest admitted dashboard whose
// document block is budgeted for a shell carrying shellFixed bytes besides
// DATA: the real one, or one grown by skill-doc edits that have not happened
// yet.
func largestAdmittedDashboardFixtureFor(t *testing.T, shellFixed int) Data {
	t.Helper()

	data, err := DemoData()
	if err != nil {
		t.Fatalf("DemoData: %v", err)
	}
	// The document block is admitted last, below, because its budget is what
	// every other field of the page leaves. DemoData's own block is replaced.
	data.Documents, data.Windows.Documents = "", Data{}.Windows.Documents
	admit := func(name string, source any, maximum int) any {
		t.Helper()
		value := reflect.ValueOf(source)
		if value.Kind() != reflect.Slice || value.Len() == 0 {
			t.Fatalf("DemoData has no real fixture rows for %s", name)
		}
		repeated := reflect.MakeSlice(value.Type(), maximum, maximum)
		for index := 0; index < maximum; index++ {
			repeated.Index(index).Set(value.Index(index % value.Len()))
		}
		return repeated.Interface()
	}

	fullInbox := admit("inbox", data.Inbox, maximumDashboardInboxItems).([]Item)
	data.Inbox, data.Windows.Inbox = admitPrefix(fullInbox, maximumDashboardInboxItems)
	fullOutbox := admit("outbox", data.Outbox, maximumDashboardOutboxItems).([]Item)
	data.Outbox, data.Windows.Outbox = admitPrefix(fullOutbox, maximumDashboardOutboxItems)
	fullArchive := admit("archive", data.Archive, maximumDashboardArchiveItems).([]Item)
	data.Archive, data.Windows.Archive = admitPrefix(fullArchive, maximumDashboardArchiveItems)
	fullContractEdges := admit("contract edges", data.ContractEdges, maximumDashboardContractEdges).([]ContractEdge)
	data.ContractEdges, data.Windows.ContractEdges = admitPrefix(fullContractEdges, maximumDashboardContractEdges)
	fullExchangeEdges := admit("exchange edges", data.ExchangeEdges, maximumDashboardExchangeEdges).([]ExchangeEdge)
	data.ExchangeEdges, data.Windows.ExchangeEdges = admitPrefix(fullExchangeEdges, maximumDashboardExchangeEdges)
	fullFlags := admit("flags", data.Flags, maximumDashboardFlags).([]Flag)
	data.Flags, data.Windows.Flags = admitPrefix(fullFlags, maximumDashboardFlags)
	fullWorkReports := admit("work reports", data.WorkReports, maximumDashboardWorkReports).([]WorkReport)
	data.WorkReports, data.Windows.WorkReports = admitPrefix(fullWorkReports, maximumDashboardWorkReports)
	fullDetails := admit("artifact details", data.ArtifactDetails, maximumDashboardArtifactDetails).([]ArtifactDetail)
	data.ArtifactDetails, data.Windows.ArtifactDetails = admitPrefix(fullDetails, maximumDashboardArtifactDetails)

	data.Aggregates.NeedYou.Items, data.Aggregates.NeedYou.Window = admitPrefix(admit("NeedYou", data.Inbox, maximumDashboardAggregateItems).([]Item), maximumDashboardAggregateItems)
	data.Aggregates.NoHumanMove.Items, data.Aggregates.NoHumanMove.Window = admitPrefix(admit("NoHumanMove", data.Inbox, maximumDashboardAggregateItems).([]Item), maximumDashboardAggregateItems)
	data.Aggregates.YouAwait.Items, data.Aggregates.YouAwait.Window = admitPrefix(admit("YouAwait", data.Outbox, maximumDashboardAggregateItems).([]Item), maximumDashboardAggregateItems)
	data.Aggregates.LinesOffCurrent.Items, data.Aggregates.LinesOffCurrent.Window = admitPrefix(admit("LinesOffCurrent", data.ContractEdges, maximumDashboardAggregateContractEdges).([]ContractEdge), maximumDashboardAggregateContractEdges)
	data.Aggregates.LinesOffCurrent.Complete = true
	data.Aggregates.LinesOffCurrent.Degradations = []DependencyDegradation{}

	artifactSeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []ThreadViewArtifact { return view.Artifacts })
	transcriptSeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []ThreadTranscriptRow { return view.Transcript })
	openItemSeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []ThreadOpenItem { return view.OpenItems })
	viewFlagSeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []ThreadViewFlag { return view.Flags })
	unresolvedSeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []ThreadUnresolvedRef { return view.Unresolved })
	deliverySeed := firstNonEmpty(data.ThreadViews, func(view ThreadView) []Delivery { return view.Deliveries })
	memberSeed := firstNonEmpty(data.Threads, func(thread Thread) []ThreadMember { return thread.Members })
	linkSeed := firstNonEmpty(data.Threads, func(thread Thread) []DocLink { return thread.Links })

	threadSource := admit("threads", data.Threads, maximumDashboardThreads).([]Thread)
	viewSource := admit("thread views", data.ThreadViews, maximumDashboardThreads).([]ThreadView)
	for index := range threadSource {
		threadID := fmt.Sprintf("thread:budget-%02d", index)
		spaceID := fmt.Sprintf("budget-space-%02d", index)
		threadSource[index].ID, threadSource[index].Space = threadID, spaceID
		viewSource[index].Thread, viewSource[index].Space = threadID, spaceID
		threadSource[index].Members, threadSource[index].Windows.Members = admitPrefix(admit("thread members", memberSeed, maximumDashboardThreadArtifacts).([]ThreadMember), maximumDashboardThreadArtifacts)
		threadSource[index].Links, threadSource[index].Windows.Links = admitPrefix(admit("thread links", linkSeed, maximumDashboardThreadLinks).([]DocLink), maximumDashboardThreadLinks)
		viewSource[index].Artifacts, viewSource[index].Windows.Artifacts = admitPrefix(admit("thread artifacts", artifactSeed, maximumDashboardThreadArtifacts).([]ThreadViewArtifact), maximumDashboardThreadArtifacts)
		viewSource[index].Transcript, viewSource[index].Windows.Transcript = admitPrefix(admit("thread transcript", transcriptSeed, maximumDashboardThreadTranscriptRows).([]ThreadTranscriptRow), maximumDashboardThreadTranscriptRows)
		viewSource[index].OpenItems, viewSource[index].Windows.OpenItems = admitPrefix(admit("thread open items", openItemSeed, maximumDashboardThreadOpenItems).([]ThreadOpenItem), maximumDashboardThreadOpenItems)
		viewSource[index].Flags, viewSource[index].Windows.Flags = admitPrefix(admit("thread flags", viewFlagSeed, maximumDashboardThreadFlags).([]ThreadViewFlag), maximumDashboardThreadFlags)
		viewSource[index].Unresolved, viewSource[index].Windows.Unresolved = admitPrefix(admit("thread unresolved", unresolvedSeed, maximumDashboardThreadUnresolved).([]ThreadUnresolvedRef), maximumDashboardThreadUnresolved)
		viewSource[index].Deliveries, viewSource[index].Windows.Deliveries = admitPrefix(admit("thread deliveries", deliverySeed, maximumDashboardThreadDeliveries).([]Delivery), maximumDashboardThreadDeliveries)
	}
	data.Threads, data.ThreadViews, data.Windows.Threads, err = admitThreadPairs(threadSource, viewSource, maximumDashboardThreads)
	if err != nil {
		t.Fatalf("admitThreadPairs: %v", err)
	}

	// The document block at the budget the rest of the page leaves. The bodies
	// are random, so gzip cannot shrink them: a repeated filler would pack to
	// almost nothing and the "full block" this fixture exists to carry would
	// never be reached. The candidates outnumber what fits, so the block is
	// also the TRUNCATED shape the page must report as N of M.
	budget, err := documentBlockBudget(data, shellFixed)
	if err != nil {
		t.Fatalf("documentBlockBudget: %v", err)
	}
	order, entries := syntheticDocuments(1000, 1024)
	data.Documents, data.Windows.Documents, err = admitDocumentBlock(order, entries, budget)
	if err != nil {
		t.Fatalf("admitDocumentBlock: %v", err)
	}
	return data
}

func firstNonEmpty[Container, Row any](containers []Container, rows func(Container) []Row) []Row {
	for _, container := range containers {
		if found := rows(container); len(found) > 0 {
			return found
		}
	}
	return nil
}

type byteContribution struct {
	name  string
	bytes int
}

func dashboardByteContributions(data Data) ([]byteContribution, []byteContribution) {
	value := reflect.ValueOf(data)
	typeOfData := value.Type()
	top := make([]byteContribution, 0, value.NumField())
	for index := 0; index < value.NumField(); index++ {
		name := strings.Split(typeOfData.Field(index).Tag.Get("json"), ",")[0]
		if name == "" || name == "-" {
			name = typeOfData.Field(index).Name
		}
		encoded, _ := json.Marshal(value.Field(index).Interface())
		top = append(top, byteContribution{name: name, bytes: len(encoded)})
	}
	nested := make([]byteContribution, 0, len(data.ThreadViews)*6)
	for _, view := range data.ThreadViews {
		prefix := fmt.Sprintf("threadViews[%s/%s].", view.Space, view.Thread)
		for _, component := range []struct {
			name  string
			value any
		}{
			{"artifacts", view.Artifacts}, {"transcript", view.Transcript}, {"open_items", view.OpenItems},
			{"flags", view.Flags}, {"unresolved", view.Unresolved}, {"deliveries", view.Deliveries},
		} {
			encoded, _ := json.Marshal(component.value)
			nested = append(nested, byteContribution{name: prefix + component.name, bytes: len(encoded)})
		}
	}
	order := func(rows []byteContribution) {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].bytes != rows[j].bytes {
				return rows[i].bytes > rows[j].bytes
			}
			return rows[i].name < rows[j].name
		})
	}
	order(top)
	order(nested)
	return top, nested
}

func dashboardBudgetError(label string, measured, ceiling int, data Data) error {
	if measured < ceiling {
		return nil
	}
	top, nested := dashboardByteContributions(data)
	var report strings.Builder
	fmt.Fprintf(&report, "%s measured=%d ceiling=%d headroom=%d\ntop-level contributors:", label, measured, ceiling, ceiling-measured)
	for _, contribution := range top {
		fmt.Fprintf(&report, "\n  %s=%d", contribution.name, contribution.bytes)
	}
	report.WriteString("\nnested-thread contributors:")
	for _, contribution := range nested {
		fmt.Fprintf(&report, "\n  %s=%d", contribution.name, contribution.bytes)
	}
	return fmt.Errorf("%s", report.String())
}
