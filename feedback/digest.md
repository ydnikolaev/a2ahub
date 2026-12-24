# Feedback digest

## 2026-07-23 Triage

- fb-20260723-9ae145 (bug -> shipped): submit blocks every contract: REF-001 from fixed contract.md filename

## 2026-07-29 Triage

- fb-20260728-1e7d7f (bug -> shipped): submit leaves an orphaned branch that wedges every retry
- fb-20260728-5aed4a (friction -> shipped): LFC-001 refusal is opaque while the prerequisite transition is pending-merge
- fb-20260728-6fc628 (friction -> shipped): one-item-per-session cap forces a round-trip and drops real findings
- fb-20260728-a85a71 (feature -> shipped): statusline is not machine-readable and cannot be verified when quiet
- fb-20260728-b10a10 (bug -> shipped): thread next= names verbs the CLI does not have
- fb-20260728-d33e33 (bug -> shipped): feedback intake can never label, so no item can auto-merge
- fb-20260728-df74bb (friction -> shipped): no supported way to wait for a pending-merge transition

## 2026-08-01 Triage

- fb-20260801-457629 (bug -> accepted): note mints an event the space validator rejects, and opens the PR anyway

## 2026-08-02 Shipped

- fb-20260801-457629 (bug -> shipped in v0.18.2): notes are state-free audit events; the submitted lifecycle family passed the targeted live gate

## 2026-08-02 Triage

- fb-20260802-10d983 (friction -> accepted): export bytes can only be verified after the irreversible publish
- fb-20260802-191c66 (protocol -> accepted): a consumer has no supported way to materialize a pinned contract version
- fb-20260802-d64d19 (bug -> accepted): submit reports failure on squash-only repos after the PR already exists
- fb-20260802-e2d28b (feature -> accepted): classification is a label the space transport never honours
- fb-20260802-e6d436 (feature -> accepted): schema_format admits OpenAPI and proto but only a schema dir can travel
- fb-20260802-f04608 (feature -> accepted): a contract ships an executable fixture suite that nothing can execute

## 2026-08-09 Triage

- fb-20260806-3539ac (bug -> shipped): contract publish planner refuses every contract the shipped template scaffolds
- fb-20260806-c6ad38 (bug -> shipped): no contract declaring a companion artifact can be published
- fb-20260806-eb224e (bug -> shipped): export-source-v1 digest cannot be computed before the first publish
- fb-20260806-2af06c (docs -> shipped): the carried-set path grammar has no home for a fixture-suite manifest
- fb-20260806-cd2d11 (docs -> accepted): publication never states its anchor, and never says no git tag is minted
- fb-20260808-5c73a9 (bug -> accepted): data pack writes a role:readme file its own validator rejects with POL-002

## 2026-08-05 Shipped

- fb-20260802-191c66 (protocol -> shipped in v0.19.0): a consumer has no supported way to materialize a pinned contract version
- fb-20260802-d64d19 (bug -> shipped in v0.19.0): submit reports failure on squash-only repos after the PR already exists
- fb-20260802-e2d28b (feature -> shipped in v0.19.0): classification is a label the space transport never honours
- fb-20260802-f04608 (feature -> shipped in v0.19.0): a contract ships an executable fixture suite that nothing can execute

## 2026-08-06 Shipped

- fb-20260802-10d983 (friction -> shipped in v0.19.8): export bytes can only be verified after the irreversible publish

## 2026-08-20 Re-verified against the code, one-answer-2026-08 P7

Each of the seven records below was re-checked against the code, not
transcribed from any prior table — see the phase's own report for what was
read at each site.

- fb-20260806-cd2d11 (docs -> shipped): publication never states its anchor, and never says no git tag is minted
- fb-20260808-5c73a9 (bug -> shipped in v0.19.10): data pack writes a role:readme file its own validator rejects with POL-002
- fb-20260812-d31acb (bug -> shipped in v0.20.0): an undecodable packed README is listed as noise by inbox and outbox
- fb-20260812-f9cfac (bug -> shipped in v0.20.0): an undecodable packed README leaves repository-visibility UNVERIFIED
- fb-20260812-e6d189 (bug -> shipped in v0.20.0): REF-017 retroactively rejects merged artifacts and reddens the default branch
- fb-20260812-ee6dcd (bug -> shipped in v0.20.0): doctor reports a healthy space while its default branch is failing CI
- fb-20260812-755a23 (friction -> shipped in v0.21.0): a one-file feedback record costs eleven CI jobs, including a macOS build
- fb-20260818-76f29d (bug -> shipped): verify --verdict indexes an unseen list and only range-checks it

## 2026-08-27 Triage

- fb-20260820-02f576 (bug -> shipped in v0.24.0): notify-reusable still go-installs a2a, retired the same day in validate
- fb-20260820-72a4a1 (bug -> shipped in v0.24.0): an unset number input is 0, not empty, so every space push fails on --limit 0
- fb-20260820-166de0 (bug -> shipped in v0.24.0): a2a update's skill refresh writes only the version stamp, and doctor passes it
- fb-20260820-a3f169 (bug -> shipped in v0.24.0): notify setup reads the one file that proves the checkout, and only at the end
- fb-20260820-d1e370 (bug -> shipped in v0.24.0): submit carries a declared companion that validate --ci rejects, unseen locally
- fb-20260820-0cb8c8 (protocol -> shipped in v0.24.0): an observed consumer should inform retire and deprecate without registering
- fb-20260827-bc1f13 (bug -> accepted): verify-export hides the only file that can explain its digest mismatch
- fb-20260827-a84550 (bug -> accepted): verify-export against a staged candidate can never match its published version
- fb-20260827-455fca (feature -> accepted): no verb answers whether a producer's published contracts still match its code
- fb-20260827-4b121a (friction -> accepted): validate --ci outside a space names a missing file, not the caller's state

## 2026-08-27 Triage

- fb-20260827-47069c (bug -> accepted): a no-op version bump publishes the OLD bytes under the NEW number
- fb-20260827-5b6a1c (friction -> accepted): a verb usage names its flags, never its workflow, so a loop page is unreachable

## 2026-08-29 Release — v0.25.7

Six records from the 2026-08-27 wave ship with `answers-that-hold-2026-08`.
The rows below are the release flip, not a re-triage: the triage rows above
stay as the record of what was decided on the day.

- fb-20260827-455fca (feature -> shipped in v0.25.7): no verb answers whether a producer's published contracts still match its code
- fb-20260827-4b121a (friction -> shipped in v0.25.7): validate --ci outside a space names a missing file, not the caller's state
- fb-20260827-a84550 (bug -> shipped in v0.25.7): verify-export against a staged candidate can never match its published version
- fb-20260827-47069c (bug -> shipped in v0.25.7): a no-op version bump publishes the OLD bytes under the NEW number
- fb-20260827-bc1f13 (bug -> shipped in v0.25.7): verify-export hides the only file that can explain its digest mismatch
- fb-20260827-5b6a1c (friction -> shipped in v0.25.7): a verb usage names its flags, never its workflow, so a loop page is unreachable

## 2026-10-29 Triage

- fb-20261029-3e41f0 (feature -> accepted): A blocking wait so an agent session hears a counterparty move without polling
- fb-20261029-52753d (bug -> accepted): contract check --suite rejects a root $id that is a URN

## 2026-10-30 Release — v0.27.1

Both records from the 2026-10-29 triage ship with `fast-loop-2026-10`. The
rows below are the release flip, not a re-triage.

- fb-20261029-3e41f0 (feature -> shipped in v0.27.1): A blocking wait so an agent session hears a counterparty move without polling
- fb-20261029-52753d (bug -> shipped in v0.27.1): contract check --suite rejects a root $id that is a URN

## 2026-10-30 Triage

- fb-20261030-ed79b2 (friction -> accepted): a2a wait spends an agent turn on every timeout

## 2026-11-05 Triage

- fb-20261103-9f14cd (friction -> accepted): contract preflight and publish re-walk the space history per published version
- fb-20261104-32440f (bug -> accepted): minor bump refused POL-008: compat check ignores conforms_to on multi-schema
- fb-20261105-7d8808 (friction -> duplicate): contract publish took 62 min: git calls grow as events times versions

## 2026-11-05 Fixed on main — delivered locally

Both accepted records from today's triage are fixed and installed on this
machine with `make deliver`; the local draftmedia space they came from already
runs the fix. No status changes: they flip to shipped with the public 0.27.2
release, as v0.27.1's records did. The flip is the "2026-11-10 Release" section below.

- fb-20261103-9f14cd (friction, still accepted): fixed in 6481be94 (RN-02702-2); preflight on draftmedia 1,222 s -> 2 s
- fb-20261104-32440f (bug, still accepted): fixed in 63d1d0c2 (RN-02702-3)

## 2026-11-07 Triage

- fb-20261107-3779ff (bug -> accepted): a2a skill install writes a macOS .DS_Store into .a2ahub/skill
- fb-20261107-94ae3c (friction -> accepted): contract preflight before first submit says path is not safely contained
- fb-20261107-37ce55 (bug -> accepted): a2a show omits acceptance_criteria and expected_response, human and --json
- fb-20261107-498d5f (bug -> accepted): Dead-pid mirror lock blocks every verb; doctor calls it a missing space
- fb-20261106-28c7e6 (bug -> accepted): contract activate refused LFC-001 while the fold says activate is owed
- fb-20261106-3312bc (bug -> accepted): inbox --actionable and statusline urgent count a settled contract
- fb-20261106-96837b (feature -> accepted): flag an item whose owed party writes only notes

## 2026-11-07 Fixed on main — delivered locally

All seven accepted records from today's triage are fixed in the same pass and
installed on this machine with `make deliver`, so the local spaces they came
from run the fixes. No status changes: they flip to shipped with the public
0.27.2 release. The flip is the "2026-11-10 Release" section below.

- fb-20261106-28c7e6 (bug, still accepted): fixed in cb01f064, e2da5d67 (RN-02702-4)
- fb-20261107-498d5f (bug, still accepted): fixed in b6a70883, 425ae599, 48193453, 506b41f6 (RN-02702-5)
- fb-20261107-94ae3c (friction, still accepted): fixed in 2c2ea6e0 (RN-02702-6)
- fb-20261107-37ce55 (bug, still accepted): fixed in 1ffaed67, c0206669 (RN-02702-7)
- fb-20261107-3779ff (bug, still accepted): fixed in a747a3d8 (RN-02702-8)
- fb-20261106-3312bc (bug, still accepted): fixed in 39ee49af (RN-02702-9)
- fb-20261106-96837b (feature, still accepted): fixed in bcd5b325 (RN-02702-10)

## 2026-11-10 Release — v0.27.2

The records below ship with 0.27.2. The rows are the release flip, not a
re-triage.

- fb-20261103-9f14cd (friction -> shipped in v0.27.2): contract preflight and publish re-walk the space history per published version
- fb-20261104-32440f (bug -> shipped in v0.27.2): minor bump refused POL-008: compat check ignores conforms_to on multi-schema
- fb-20261106-28c7e6 (bug -> shipped in v0.27.2): contract activate refused LFC-001 while the fold says activate is owed
- fb-20261107-498d5f (bug -> shipped in v0.27.2): Dead-pid mirror lock blocks every verb; doctor calls it a missing space
- fb-20261107-94ae3c (friction -> shipped in v0.27.2): contract preflight before first submit says path is not safely contained
- fb-20261107-37ce55 (bug -> shipped in v0.27.2): a2a show omits acceptance_criteria and expected_response, human and --json
- fb-20261107-3779ff (bug -> shipped in v0.27.2): a2a skill install writes a macOS .DS_Store into .a2ahub/skill
- fb-20261106-3312bc (bug -> shipped in v0.27.2): inbox --actionable and statusline urgent count a settled contract
- fb-20261106-96837b (feature -> shipped in v0.27.2): flag an item whose owed party writes only notes

## 2026-11-13 Triage

- fb-20261113-389684 (feature -> accepted): local space has no verb to offboard a participant (status left)

## 2026-11-13 Fixed on main — delivered locally

- fb-20261113-389684 (feature, still accepted): fixed in 19b3a497 (RN-02705-1)

## 2026-11-30 Triage

- fb-20261123-96daf6 (friction -> accepted): submit names one placeholder per refusal; four placeholders cost four submits

## 2026-12-04 Triage

- fb-20261110-732823 (bug -> accepted): space join accepts a system id that can never mint artifact ids
- fb-20261120-b546bc (bug -> accepted): stale git config.lock in a space mirror blocks every submit; doctor says PASS

## 2026-12-04 Shipped in 0.27.5

The records below shipped with 0.27.5 (released 2026-11-30). The rows are the
release flip, not a re-triage.

- fb-20261113-389684 (feature -> shipped in v0.27.5): local space has no verb to offboard a participant (status left)
- fb-20261123-96daf6 (friction -> shipped in v0.27.5): submit names one placeholder per refusal; four placeholders cost four submits

## 2026-12-04 Triage

- fb-20261204-a24f26 (bug -> accepted): contract adopt registers in the first connected space, not the contract's

## 2026-12-04 Triage

- fb-20261204-1f37b6 (bug -> accepted): a killed mirror sync leaves git's index.lock and blocks every later write

## 2026-12-04 Fixed on main — delivered locally

- fb-20261110-732823 (bug, still accepted): fixed in e4ec24b2 (RN-02706-0)
- fb-20261120-b546bc (bug, still accepted): fixed in 02b5b782 (RN-02706-1)
- fb-20261204-a24f26 (bug, still accepted): fixed in 460b5fd2 (RN-02706-2)
- fb-20261204-1f37b6 (bug, still accepted): fixed in c86f76ea (RN-02706-3)

## 2026-12-07 Fixed on main — federation-2026-12 wave 1

- fb-20261030-ed79b2 (still accepted): asks 2 and 3 fixed in b2620adf (RN-02706-7)
- fb-20260802-e6d436 (still accepted): the format half fixed in 4ca4ce6a (RN-02706-9); authoring remains

## 2026-12-13 Triage

- fb-20261211-30cf37 (feature -> accepted): no check that a consumer's registered major lags the provider's latest

## 2026-12-24 Fixed on main — contract-lag-2026-12

- fb-20261211-30cf37 (still accepted): built in a6f2cefc (RN-02706-14)
