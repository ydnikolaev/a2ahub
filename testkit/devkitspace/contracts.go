package devkitspace

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"time"

	"github.com/ydnikolaev/a2ahub/internal/artifact"
	"github.com/ydnikolaev/a2ahub/internal/contract"
)

// contractPackageFiles is what a published version carries besides its
// descriptor: one schema, a valid and an invalid fixture, and the errors file,
// the smallest set the descriptor's artifact list declares.
func contractPackageFiles(id string, number int) []file {
	root := contractRoot(id)
	return []file{
		{root + "/schema/order.schema.json", fmt.Sprintf("{\"title\": \"%s revision %d\"}\n", id, number)},
		{root + "/fixtures/valid/order.json", "{}\n"},
		{root + "/fixtures/invalid/order.json", "null\n"},
		{root + "/artifacts/errors.yaml", "errors: []\n"},
	}
}

// contractRoot is the directory a contract lives in: <system>/provides/<slug>,
// where id is XC-<system>-<slug>.
func contractRoot(id string) string {
	var system, slug string
	rest := id[len("XC-"):]
	for i := range rest {
		if rest[i] == '-' {
			system, slug = rest[:i], rest[i+1:]
			break
		}
	}
	return system + "/provides/" + slug
}

func contractDescriptor(id, from, to, ver string) string {
	return fmt.Sprintf(`---
schema: envelope/v2
id: %s
type: contract
title: Contract %s
space: %s
from: %s
to: [%s]
actor: {kind: agent, name: bot, model: fixture}
created: 2026-08-03T09:00:00Z
category: api
priority: p2
blocking: false
classification: internal
version: %q
schema_format: json-schema-2020-12
compat_policy: default
thread: thread:%s-20260803-c5h9
artifacts:
  - path: schema/order.schema.json
    role: schema
    normative: true
    media_type: application/schema+json
  - path: fixtures/valid/order.json
    role: valid-fixture
    normative: true
    media_type: application/json
    conforms_to: schema/order.schema.json
  - path: fixtures/invalid/order.json
    role: invalid-fixture
    normative: true
    media_type: application/json
    conforms_to: schema/order.schema.json
  - path: artifacts/errors.yaml
    role: errors
    normative: true
    media_type: application/yaml
---
contract %s
`, id, id, SpaceID, from, to, ver, from, id)
}

// hex64 is a stable 64-hex token for the fields of a publication intent that
// the history reader checks for shape only.
func hex64(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// contracts appends the publications of o.Contracts versioned contracts, each
// published o.ContractVersions times, round-robin so versions of different
// contracts interleave the way they do in a live history. Every publish is one
// commit adding the descriptor, the package and an event/v2 publish event, the
// shape `a2a contract publish` writes, and the carried set's digest is the one
// the canonical validator recomputes. It draws from the generator's PRNG only
// when contracts are requested, so a space without them is byte-identical to
// one generated before the option existed.
func (g *generator) contracts() ([]string, error) {
	o := g.opts
	if o.Contracts == 0 {
		return nil, nil
	}
	ids := make([]string, o.Contracts)
	for i := range ids {
		from := g.systems[i%len(g.systems)]
		ids[i] = fmt.Sprintf("XC-%s-svc%02d", from, i)
	}
	for number := 0; number < o.ContractVersions; number++ {
		ver := fmt.Sprintf("1.%d.0", number)
		for i, id := range ids {
			from := g.systems[i%len(g.systems)]
			to := g.systems[(i+1)%len(g.systems)]
			g.clock = g.clock.Add(time.Duration(30+g.rng.Intn(3000)) * time.Second)
			at := g.clock
			descriptor := contractDescriptor(id, from, to, ver)
			files := contractPackageFiles(id, number)
			parsed, err := contract.ParseDescriptor([]byte(descriptor))
			if err != nil {
				return nil, fmt.Errorf("parse descriptor %s %s: %w", id, ver, err)
			}
			candidates := make([]contract.CandidateFile, 0, len(files))
			prefix := contractRoot(id) + "/"
			for _, f := range files {
				candidates = append(candidates, contract.CandidateFile{Path: f.path[len(prefix):], Kind: contract.CandidateRegular, Raw: []byte(f.content)})
			}
			set, issues := contract.BuildCarriedSet(contract.ProfileContractSetV2, []byte(descriptor), parsed, candidates)
			if len(issues) != 0 {
				return nil, fmt.Errorf("carried set %s %s: %v", id, ver, issues)
			}
			ulid, err := artifact.MintULIDAt(at, g.rng)
			if err != nil {
				return nil, err
			}
			event := fmt.Sprintf("schema: event/v2\nevent: %s\nspace: %s\nsubject: %s\ntransition: publish\nactor: {kind: agent, name: bot, system: %s}\nat: %s\n"+
				"version: %q\ndigest: %s\ndigest_profile: contract-set-v2\npublication:\n  intent_key: op-v1-%s\n  candidate_intent_digest: sha256:%s\n  version_selector: explicit:%s\n  operation_key: op-v1-%s\n",
				ulid, SpaceID, id, from, at.UTC().Format(time.RFC3339), ver, set.AggregateDigest,
				hex64(id, ver, "intent"), hex64(id, ver, "candidate"), ver, hex64(id, ver, "operation"))
			g.events++
			batch := append([]file{{prefix + "contract.md", descriptor}}, files...)
			batch = append(batch, file{fmt.Sprintf("%s/events/%s/%s.yaml", from, at.UTC().Format("2006"), ulid), event})
			sort.Slice(batch, func(a, b int) bool { return batch[a].path < batch[b].path })
			g.main = g.commit("refs/heads/main", g.main, 0, fmt.Sprintf("a2a(contract-publish): %s %s", id, ver), "a2a-"+from, at, batch)
			g.published++
		}
	}
	return ids, nil
}
