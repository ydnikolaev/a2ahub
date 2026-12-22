// size: small
package space

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ydnikolaev/a2ahub/internal/host"
	"github.com/ydnikolaev/a2ahub/testkit/spacefixture"
)

// compositeOf joins n artifact ids the way every multi-id write does.
func compositeOf(n int) []string {
	ids := make([]string, n)
	for i := range n {
		ids[i] = fmt.Sprintf("XQ-axon-20260726-%04d", i)
	}
	return ids
}

// TestBranchNameIsBoundedForAWriteOverManyArtifacts: the last part of the name
// is one path component of a ref, and git adds `.lock` to it.
func TestBranchNameIsBoundedForAWriteOverManyArtifacts(t *testing.T) {
	t.Parallel()
	name := func(ids []string) string { return BranchName("axon", "supersede", strings.Join(ids, "+")) }

	// These ids are 21 bytes: 11 of them are the longest composite that fits.
	for _, n := range []int{1, 2, 11} {
		ids := compositeOf(n)
		if got, want := name(ids), "a2a/axon/supersede/"+strings.Join(ids, "+"); got != want {
			t.Errorf("%d ids: branch = %q, want the composite kept: open writes are found by it", n, got)
		}
	}

	for _, n := range []int{12, 200} {
		ids := compositeOf(n)
		got := name(ids)
		last := got[strings.LastIndex(got, "/")+1:]
		if len(last)+len(".lock") > 255 {
			t.Errorf("%d ids: last component is %d bytes, over what a file name holds", n, len(last))
		}
		if !validRecoveryBranch(got) {
			t.Errorf("%d ids: %q is not a legal branch", n, got)
		}
		if !strings.HasPrefix(last, ids[0]) || !strings.Contains(last, fmt.Sprintf("%d-ids", n)) || strings.Contains(last, "+") {
			t.Errorf("%d ids: last component = %q, want the first id, the count and no `+`", n, last)
		}
		reversed := slices.Clone(ids)
		slices.Reverse(reversed)
		if other := name(reversed); other != got {
			t.Errorf("%d ids: the same set in another order = %q, want %q", n, other, got)
		}
		changed := slices.Clone(ids)
		changed[n-1] = "XQ-axon-20260726-zzzz"
		if other := name(changed); other == got {
			t.Errorf("%d ids: a set differing in one id has the same branch %q", n, got)
		}
	}
}

// TestPullRequestTitleIsBoundedForAWriteOverManyArtifacts: a multi-id write
// titles its pull request with every id, and a host limits a title.
func TestPullRequestTitleIsBoundedForAWriteOverManyArtifacts(t *testing.T) {
	t.Parallel()
	fx := spacefixture.New(t, "axon")
	layout, err := NewLayout("axon")
	if err != nil {
		t.Fatal(err)
	}
	fake := host.NewFakeHost()
	funnel := NewWriteFunnel(fake, nil, testBuild("0.1.0"))
	req := newTestSubmitRequest(fx, "axon", layout)
	req.PRTitle = "a2a(batch): " + strings.Join(compositeOf(200), ", ")
	if _, err := funnel.Submit(context.Background(), req); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	title := fake.Opens[0].Title
	if utf8.RuneCountInString(title) > 256 || !strings.HasPrefix(title, "a2a(batch): XQ-axon-20260726-0000, ") {
		t.Errorf("title = %d runes, %.60q; want at most 256, starting as written", utf8.RuneCountInString(title), title)
	}
}
