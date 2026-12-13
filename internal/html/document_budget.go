package html

import (
	"fmt"
	"sync"

	"github.com/ydnikolaev/a2ahub/internal/cache"
)

// The document block is admitted into a page whose size the local server
// bounds twice: the canonical view model (DATA) and the whole rendered shell.
// The shell is the template, the DOCS global (the embedded skill docs as
// HTML), and DATA. Only DATA varies per space, so what the block may take is
// what the shell ceiling leaves after the other two and after every other
// field of DATA. A hand constant cannot say that: it passed with 67 bytes of
// room until a make-goal rename in the skill docs, and any later doc edit, a
// toolchain's gzip output or a heavier space would have broken it again. So
// the block's budget is computed from the page it joins, and the constant
// below is only its upper bound (specs/04-dashboard-complete.md §11).
const (
	// shellCeilingBytes and dataCeilingBytes mirror localserver's
	// DefaultMaxShellBytes and DefaultMaxDashboardBytes. This package cannot
	// import the transport (core packages never import internal/localserver);
	// shell_budget_test.go fails when a mirror drifts from the server's value.
	shellCeilingBytes = 4 << 20
	dataCeilingBytes  = 2 << 20

	// documentBlockReserveBytes covers what DATA gains after the rest is
	// measured: the block's window digits and a --focus record.
	documentBlockReserveBytes = 4 << 10
)

// shellFixedBytes is what a rendered shell weighs before DATA: the template
// outside its DATA region plus the DOCS global. It is measured by rendering
// with an empty DATA, so it follows the real splice and never a formula.
func shellFixedBytes(tmpl []byte, docs []DocSection) (int, error) {
	shell, err := renderEncoded(tmpl, nil, docs)
	if err != nil {
		return 0, fmt.Errorf("html: measure shell: %w", err)
	}
	return len(shell), nil
}

// embeddedShellFixedBytes is shellFixedBytes of the template and docs every
// production render uses. Both are embedded, so it is measured once.
var embeddedShellFixedBytes = sync.OnceValues(func() (int, error) {
	docs, err := Docs()
	if err != nil {
		return 0, fmt.Errorf("html: load dashboard docs: %w", err)
	}
	return shellFixedBytes(DefaultTemplate(), docs)
})

// admitAssembledDocuments sets d's document block from the documents the
// cache resolved (shown[i] is refs[i]), within the budget the rest of d leaves.
func admitAssembledDocuments(d *Data, refs []string, shown []cache.ShowResult) error {
	shellFixed, err := embeddedShellFixedBytes()
	if err != nil {
		return err
	}
	budget, err := documentBlockBudget(*d, shellFixed)
	if err != nil {
		return fmt.Errorf("html: document block budget: %w", err)
	}
	entries := make(map[string]DocumentEntry, len(refs))
	for index, show := range shown {
		entries[refs[index]] = documentEntryFrom(show)
	}
	d.Documents, d.Windows.Documents, err = admitDocumentBlock(refs, entries, budget)
	if err != nil {
		return fmt.Errorf("html: document block: %w", err)
	}
	return nil
}

// documentBlockBudget is the base64 byte budget the document block gets in
// the page `rest` describes: the lowest of the block's own cap and the room
// the shell and DATA ceilings leave after rest, never negative. rest is every
// other field of DATA, final; its Documents and Windows.Documents are
// ignored, so the same rest always yields the same budget.
func documentBlockBudget(rest Data, shellFixed int) (int, error) {
	rest.Documents, rest.Windows.Documents = "", Data{}.Windows.Documents
	encoded, err := CanonicalViewModelJSON(rest)
	if err != nil {
		return 0, err
	}
	room := min(shellCeilingBytes-shellFixed, dataCeilingBytes) - len(encoded) - documentBlockReserveBytes
	return max(0, min(room, maximumDashboardDocumentBlockBytes)), nil
}
