package space

import (
	"context"

	"github.com/ydnikolaev/a2ahub/internal/contract"
	"gopkg.in/yaml.v3"
)

// ONE EVENT WALK PER RENDER, NOT ONE PER CONTRACT.
//
// Measured 2026-12-07 on the live space (federation-2026-12 spec 04 §11): the
// four versioned contracts of a dashboard render each ran the same whole-history
// `git log` and decoded the same 2,318 event blobs, only to keep the few whose
// subject they asked about. That was 18-25 of the render's 20-40 seconds. The
// walk and the decode do not depend on the contract, so a render that installed
// a memo (WithContractGitCache) does them once and answers every contract from
// a subject -> publish events index.
//
// WHY THIS FITS THE MEMO'S ALLOWLIST. The walk names a resolved 40-hex commit
// (`git log ... <anchor>`), and a commit's first-parent history cannot change
// while the commit exists. The key is therefore (repoDir, anchor), object
// addressed, and sharedContractPublishIndex refuses any anchor that is not
// exactly 40 hex digits: a branch name or HEAD reaching here takes the
// per-contract path, the same rule contractGitMemoizable applies to argv. The
// read limits (maxContractEventWalkBytes, contract.MaxFileBytes) are constants,
// which is why the key does not carry them the way contractGitMemoKeyFor does.
//
// WHAT IT NEVER DOES: remember a failure (a refusal and a transient error are
// spelled the same way, see put), store past the memo's budget, or answer with
// a shorter history. Past the budget the caller falls back to
// scanContractPublishEventsPerContract: correct, slower.

// contractPublishIndexBatch is how many event blobs are read and decoded before
// the raw bytes are dropped, so a history of thousands of events is never held
// in memory at once. A batch holds at most 32 blobs of contract.MaxFileBytes
// (8 MiB) each, and real events are a few hundred bytes; it is half of
// contractBatchWindow so a hostile history stays under 256 MiB in flight.
const contractPublishIndexBatch = contractBatchWindow / 2

// contractPublishEventFootprint is the retained size charged for one indexed
// event beyond its strings: the struct, its slice slot and map overhead.
const contractPublishEventFootprint = 192

// contractPublishIndex is every publish event of one history, by subject, each
// bucket in history order.
type contractPublishIndex struct {
	bySubject map[string][]contractPublishEvent
}

// eventsFor returns a copy of contractID's publish events, never nil, so that a
// caller cannot reach the shared bucket and an absent subject reads exactly as
// the per-contract scan reads it: an empty list.
func (i *contractPublishIndex) eventsFor(contractID string) []contractPublishEvent {
	bucket := i.bySubject[contractID]
	return append(make([]contractPublishEvent, 0, len(bucket)), bucket...)
}

func contractPublishEventSize(event contractPublishEvent) int64 {
	return int64(contractPublishEventFootprint + len(event.Commit) + len(event.Parent) + len(event.Version) +
		len(event.Entry.Mode) + len(event.Entry.Kind) + len(event.Entry.OID) + len(event.Entry.Path))
}

func (i *contractPublishIndex) size() int64 {
	var total int64
	for subject, bucket := range i.bySubject {
		total += int64(contractPublishEventFootprint + len(subject))
		for _, event := range bucket {
			total += contractPublishEventSize(event)
		}
	}
	return total
}

// sharedContractPublishIndex returns the render's index for (repoDir, anchor),
// building it on first use through reader. shared is false when this call is
// not eligible (no memo, an anchor that is not a resolved commit) or the index
// does not fit the memo's budget; the caller then runs the per-contract scan. A
// build failure is returned and NOT remembered: the next contract tries again,
// which is what it costs today.
func sharedContractPublishIndex(ctx context.Context, repoDir, anchor string, reader *contractGitBatchReader) (index *contractPublishIndex, shared bool, err error) {
	memo := contractGitMemoFrom(ctx)
	if memo == nil || len(anchor) != 40 || !startsWithObjectID(anchor) {
		return nil, false, nil
	}
	key := repoDir + "\x00" + anchor
	memo.publishIndexBuild.Lock()
	defer memo.publishIndexBuild.Unlock()
	memo.mu.Lock()
	held, ok := memo.publishIndexes[key]
	_, refused := memo.publishIndexRefused[key]
	memo.mu.Unlock()
	if ok {
		return held, true, nil
	}
	if refused {
		return nil, false, nil
	}
	built, err := buildContractPublishIndex(ctx, repoDir, anchor, reader)
	if err != nil {
		return nil, false, err
	}
	memo.mu.Lock()
	defer memo.mu.Unlock()
	if cost := built.size(); cost <= memo.remaining {
		memo.remaining -= cost
		if memo.publishIndexes == nil {
			memo.publishIndexes = map[string]*contractPublishIndex{}
		}
		memo.publishIndexes[key] = built
		return built, true, nil
	}
	// Over budget. The index just built is correct, but holding it would break
	// the render's ceiling, so it is used once and dropped, and the key is
	// marked so later contracts go straight to their own scan instead of
	// repeating a build that cannot be kept.
	if memo.publishIndexRefused == nil {
		memo.publishIndexRefused = map[string]struct{}{}
	}
	memo.publishIndexRefused[key] = struct{}{}
	return built, true, nil
}

// buildContractPublishIndex is scanContractPublishEventsPerContract for every
// subject at once: the same walk, the same blobs in the same order (so the
// first one that cannot be read is the same error), decoded once, with every
// publish event filed under its subject.
func buildContractPublishIndex(ctx context.Context, repoDir, anchor string, reader *contractGitBatchReader) (*contractPublishIndex, error) {
	commits, err := contractPublishEventWalk(ctx, repoDir, anchor)
	if err != nil {
		return nil, err
	}
	type pending struct {
		commit, parent string
		entry          contractGitTreeEntry
	}
	var queue []pending
	for _, commit := range commits {
		for _, entry := range commit.Events {
			queue = append(queue, pending{commit: commit.Commit, parent: commit.Parent, entry: entry})
		}
	}
	index := &contractPublishIndex{bySubject: map[string][]contractPublishEvent{}}
	for from := 0; from < len(queue); from += contractPublishIndexBatch {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		batch := queue[from:min(from+contractPublishIndexBatch, len(queue))]
		entries := make([]contractGitTreeEntry, len(batch))
		for i, item := range batch {
			entries[i] = item.entry
		}
		raws, err := reader.readBlobs(ctx, entries, contract.MaxFileBytes)
		if err != nil {
			// Returned as is, not wrapped: the first unreadable blob must read
			// exactly as it does in the per-contract scan.
			return nil, err
		}
		for i, raw := range raws {
			var event contractHistoricalEvent
			if yaml.Unmarshal(raw, &event) != nil || event.Transition != "publish" {
				continue
			}
			item := batch[i]
			index.bySubject[event.Subject] = append(index.bySubject[event.Subject], contractPublishEvent{
				Commit: item.commit, Parent: item.parent, Entry: item.entry, Version: event.Version,
			})
		}
	}
	return index, nil
}
