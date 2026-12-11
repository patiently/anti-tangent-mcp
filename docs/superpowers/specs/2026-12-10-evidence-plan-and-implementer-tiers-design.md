# Evidence plan and implementer tiers — design

**Status:** approved in brainstorming 2026-12-10.
**Ships from:** `version/0.33.0` (minor).
**Follow-on work (not this spec):** why primary sessions record a review outcome only 40% of the
time (the recording happens in `/review-now`, outside this repo); moving the tier rule's default
from frontier to standard once the threshold in "Staged default" is met; claude-sandbox pin bump.

## Problem

Two costs showed up in the 414 single-task session runs between 2026-11-26 and 2026-12-10, after
superpowers was removed from the sandbox.

**Retries that change nothing.** Tasks average 2.3 `validate_completion` calls. Of 585 retries, 241
(41%) came after no code edit and no test run. 122 of those flipped to pass once the implementer
argued (`finding_responses`), the controller ruled (`controller_rulings`), or the evidence was
resubmitted. `insufficient_evidence` is the largest driver: 501 findings, almost all major. They
come in three kinds:

- criteria that were never implemented;
- criteria no diff can prove, such as "committed with trailer", "force-pushed", "posted the reply"
  or "fix-report entry";
- verification output that was only partly submitted.

The completion reviewer decides what evidence it wants only at completion. The implementer finds
out by being rejected.

**No model choice.** Superpowers' model routing left with superpowers, and the protocol says
nothing about which model an implementer should run on. About 89% of tasks run on Opus, including
the 193 of 414 that are review or CodeRabbit fix rounds on an open pull request.

**Only weak evidence that cheaper models are safe.** In plan-era data (confounded: harder work went
to bigger models), Haiku's share of tasks with a major escaping to final review was 12% (n=68) on
tasks under 60 lines, against 17% for Sonnet. On 60–249-line tasks it was 23% against 14%. Review
outcomes are recorded for only 40% of feature and bugfix sessions, too few to show that a cheaper
default is safe.

## Design

### Components

Everything extends paths that already exist. There are no new tools and no new packages.

1. **Evidence plan (`validate_task_spec`).**
   - `pre.tmpl` gains a section asking the reviewer for one `evidence_plan` entry per acceptance
     criterion, shaped `{criterion_index, evidence, provable_by_diff}`.
     - `criterion_index` is the criterion's 1-based position in `acceptance_criteria`, as the
       prompt numbers them. Criteria are identified by index, not text, because acceptance
       criteria have no length cap and a long one cannot be matched against a capped field.
     - `evidence` names what completion will accept, for example "a test that fails when X breaks,
       with its run output in `test_evidence`".
     - `provable_by_diff` is `false` when no diff or test output can show the criterion. Each such
       criterion also draws a minor `ambiguous_spec` finding that suggests moving it to
       Verification, or names the command output that would prove it (for example
       `git log -1 --format=%B`).
   - The spec review moves from the shared `internal/verdict/schema.json` to a new
     `internal/verdict/pre_schema.json`: the same fields as `schema.json` plus an `evidence_plan`
     array. Because the OpenAI provider sends schemas with `strict: true`, and
     `schema_invariants_test.go` requires every object's `required` to equal its `properties`,
     `evidence_plan` is **required** in the schema (the reviewer may send `[]`), and each entry
     requires all three fields with `additionalProperties: false`. `check_progress` and
     `validate_completion` keep `schema.json`. `pre_schema.json` joins `reviewerSchemas()` in the
     invariants test.
   - Parsing: a new `verdict.PreSchema()` and `verdict.ParsePre`. `ParsePre` decodes
     `evidence_plan` as `json.RawMessage` and the rest exactly as `verdict.Parse` does. An absent
     `evidence_plan` (non-strict providers), a wrong-typed one, or individual bad entries never fail
     the parse: bad entries are dropped. The shared `review()` in `handlers.go`, which today
     hardcodes `verdict.Schema()` and `verdict.Parse`, takes the schema and the parse function as
     parameters (or the spec review gets its own variant), so only `validate_task_spec` uses the
     new pair. Partial-response recovery (`recoverPartialFindings`) recovers findings only; a
     truncated spec review creates no session, so its plan is never stored.
   - Plan entry normalization, in order: drop entries whose `criterion_index` is out of range;
     for duplicate indexes keep the first; trim `evidence` and drop entries where it is empty;
     truncate `evidence` to 500 runes.
   - The server stores the plan on the session (`Session.EvidencePlan`) and returns it in a new
     envelope field, `evidence_plan`, whose entries are
     `{criterion_index, criterion, evidence, provable_by_diff}`; the server fills `criterion` with
     the criterion's text from the spec. Like `implementation_guidance`, the field is not part of
     the summary block.
2. **`ac_evidence` (`validate_completion`).**
   - A new optional argument: a list of `{criterion_index, where}`. `criterion_index` is the
     criterion's 1-based position, as in `evidence_plan`. `where` points at the evidence, for
     example "`TestFoo` in the diff at `pkg/x_test.go`; its run is in `test_evidence`".
   - It is caller-attested. No existing list validator has these caps, so a new
     `normalizeACEvidence` does it: trim `where`; drop entries with an empty `where`; reject the
     call (a Go error, as for an invalid `phase`) when there are more than 50 entries, a `where`
     longer than 500 runes, a `criterion_index` below 1, or a `where` carrying a character the
     test ledger's `forgesLedgerLine` predicate rejects (control, format or line-separator
     characters). For duplicate indexes the first entry wins. Like `finding_responses`,
     `ac_evidence` does not count toward the completion payload cap.
3. **Binding rule (`post.tmpl`).** A new "Evidence plan (binding)" section renders the session's
   plan, with each criterion's `ac_evidence` pointer beside it.
   - When the kind of evidence the plan names for a criterion is present, and its pointer (if
     given) resolves to it, the reviewer must not raise `insufficient_evidence` for that criterion.
   - Without a pointer, the exemption holds only when every piece of evidence the entry names is a
     test result and all of it is present. An entry that also names a diff, a doc or config change
     or command output is not bound without a pointer. For any other kind (a diff, a doc or config change, command output) a criterion with no pointer
     is not bound, and the reviewer judges `insufficient_evidence` for it as it would without the
     plan. A diff "of the planned kind" says nothing about whether it touches the criterion, and
     for a criterion that is not behaviour no other category catches an unrelated one; a test
     result does not have that gap, since `test_adequacy` checks what the test covers. The
     implementer clause already asks for one pointer per criterion.
   - The reviewer may still raise `correctness`, `test_adequacy`, `missing_acceptance_criterion`
     or any other category for it.
   - A pointer that does not resolve draws a major `insufficient_evidence` that quotes the pointer.
   - **Identity of an unresolved-pointer finding.** Rulings and repeat matching key a finding on
     its category and criterion, so without more an unresolved-pointer finding would share its
     identity with any other `insufficient_evidence` on that criterion: a ruling on "benchmark
     output missing" would waive a later stale pointer, and a corrected pointer that still misses
     would count as a repeat of the earlier one and escalate. So after the review, the server
     gives each `insufficient_evidence` finding whose `evidence` quotes the `where` of a pointer
     submitted on this call a criterion of its own, `ac_evidence <criterion_index>: <where>`, and
     drops its `same_as` when that names a finding with a different criterion. The same pointer
     missing again is then a repeat, a different pointer is a new finding, and a ruling on the
     criterion's other evidence does not reach it. This runs before rulings are applied and
     repeats are marked.
     - **Quoting is whole-value.** A finding quotes a `where` only where that value appears with
       no path character (letter, digit, `.`, `/`, `\`, `-`, `_`) directly before or after it, so
       a finding quoting `missing-a.txt` does not quote `a.txt`.
     - **A pointer ruling reaches only its own pointer.** An `insufficient_evidence` finding that
       quotes no submitted pointer keeps its criterion. If its `same_as` names a shown finding
       whose criterion is a pointer key (`ac_evidence …`), the server keeps that `same_as` only
       when it is the key the finding's own criterion's current pointer would get, and drops it
       otherwise, including when the criterion has no pointer on this call or matches no single
       criterion. A `same_as` naming a finding with an ordinary criterion is left alone. So a
       ruling on an earlier pointer cannot waive a gap after the pointer changed, while a link to
       the same pointer, or to a finding about the criterion's other evidence, survives.
   - Rendering cases, each with its own golden file:
     - **plan stored:** the binding section, each entry with its matched pointer (or "no
       pointer");
     - **session with acceptance criteria, empty plan, pointers given:** no binding section; the
       matched pointers render under a non-binding "Evidence pointers (caller-attested)" heading;
     - **lightweight call (no session, so no criteria), pointers given:** every pointer renders
       under an "Evidence pointers (unbound)" heading, and no `ac_evidence_unmatched` finding is
       raised, since a lightweight call has no criteria to match;
     - **no plan and no pointers:** no new section; byte-identical to `v0.32.0`.
4. **Tier.**
   - A new optional argument on `validate_task_spec`, `dispatch_tier`, takes `cheap`, `standard`
     or `frontier`, trimmed and lower-cased first. Any other non-empty value is rejected with a Go
     error, as an invalid `phase` is (`task_spec_input.go`). (This deliberately differs from
     `task_kind`, whose unknown values are dropped with a note.) It is stored on the session
     (`Session.DispatchTier`).
   - When the tier is `cheap` or `standard`, `pre.tmpl` renders the tier rule (component 5). The
     reviewer may raise `category: other`, `criterion: tier_underprovisioned`, `severity: major`
     when the spec needs a higher tier, naming the tier it needs.
   - On `validate_completion`, a new envelope field `redispatch_tier` and a stop prefix on
     `next_action` ("Stop: this task needs a higher tier. Report back and ask to be redispatched on
     `<tier>`.") are set when all three hold:
     - `escalate` is set;
     - at least one escalating finding's category is not in `submissionDefectCategories`;
     - the session's tier is `cheap` (redispatch to `standard`) or `standard` (redispatch to
       `frontier`).
   - `escalate` is set only when the reviewer raises a critical or major finding again after
     the implementer answered it in `finding_responses` (`markRepeats`); a finding repeated
     without an answer does not escalate. An **escalating finding** is a finding of this call,
     critical or major, whose `RepeatOf` is one of the IDs `markRepeats` returned; its category
     is the one checked against `submissionDefectCategories`.
   - The stop prefix replaces the existing escalation prefix for that response. With tier
     `frontier`, or no tier, escalation behaves as it does today.
   - When set, `redispatch_tier` is also printed in `summary_block` as a
     `redispatch_tier: <tier>` line beside the existing `escalate: true` line, because the
     controller reads only the summary block.
5. **Protocol text.**
   - **`controller.md`** gets a "Which tier an implementer earns" section beside "Which tier a
     review earns", and a redispatch step. The tier rule:
     - **cheap:** a review or CodeRabbit fix round on an open pull request, with at most 4
       acceptance criteria, that does not meet the COMPLEX bar;
     - **frontier:** the default for every other task;
     - **standard:** defined, and handled by the server, stats and escalation, but assigned by the
       rule only after the staged-default step below.

     The controller maps tiers to models (in the sandbox: Haiku, Sonnet, Opus) and puts
     `dispatch_tier` in the brief.
   - **`implementer.md`** §4.2 tells the implementer to:
     - pass `dispatch_tier`;
     - read `evidence_plan`;
     - pass `ac_evidence`;
     - stop and report on `tier_underprovisioned` or `redispatch_tier`.
   - **Byte budget.** Both parts are at the CI cap today (`controller.md` 15,984 bytes,
     `implementer.md` 15,990; CI fails at 16,000), so each addition is paid for by a named cut:
     - `controller.md`: the "Completion guard (optional, `anti-tangent-guard` plugin)" block
       (about 3,800 bytes, operator setup rather than controller procedure) moves to a new
       `docs/team-setup/completion-guard.md`, leaving a one-line pointer. The tier section and
       redispatch step then fit beside "Which tier a review earns".
     - `implementer.md`: the "CodeScene MCP companion" section's "Enforcement is prompt-level…"
       paragraph (about 780 bytes) is replaced by a one-line pointer to `core.md`, which already
       documents `codescene_not_run` and `codescene_skipped`. The §4.2 additions must fit in
       what that frees, so keep them to about 600 bytes.
   - Both parts stay under 16,000 bytes, and `plugin/anti-tangent-protocol/protocol/` is resynced.
   - `scripts/check-protocol-docs.sh` gains checks for the new text: the "Which tier an
     implementer earns" heading appears exactly once across `docs/protocol/*.md`, and the §4.2
     fenced clause in `implementer.md` contains `dispatch_tier`, `evidence_plan`, `ac_evidence`,
     `tier_underprovisioned` and `redispatch_tier`.
6. **Stats.**
   - `dispatch_tier` is recorded on `validate_task_spec` and `validate_completion` stats events
     (`internal/stats/event.go`) and on the run row, as
     `scorecard.TaskSnapshot.DispatchTier` (`json:"dispatch_tier,omitempty"`), beside
     `ImplementerModel`. The row's `DispatchTier` is the tier of the task's latest session.
   - The run row also records `CompletionTier`, as `scorecard.TaskSnapshot.CompletionTier`
     (`json:"completion_tier,omitempty"`): the tier of the session whose `validate_completion`
     result the row holds. It is written with that result and travels with it. A later session's
     `validate_task_spec` changes `DispatchTier` but leaves `CompletionTier` alone, since the row
     keeps the earlier result until the new session completes. Whatever clears the row's
     completion result clears `CompletionTier` too.
   - The `validate_task_spec` event also records `evidence_plan_entries` and
     `not_provable_by_diff`.
   - All three are omitted when empty or zero (`omitempty`, like the event's other optional
     counts).
   - `tier_underprovisioned` and `ac_evidence_unmatched` join `scorecard.countedCriteria`.
7. **Scorecard tier view.** The staged default below compares the cheap and frontier tiers, and
   the cohorts cannot show that: they group by implementer model, which splits with every model
   version and blurs when a tier maps to another model. So the scorecard gains a separate rollup.
   - `scorecard.Scorecard` gains `ByDispatchTier []Group` (`json:"by_dispatch_tier"`), computed
     by `groupTasks` like `ByReviewModel`, keyed by source, run kind and the task snapshot's
     `CompletionTier`, so a result counts under the tier that produced it. Keying on
     `DispatchTier` would count a cheap session's result as frontier once a frontier redispatch
     validates and before it completes, or forever if it never does. `CohortKey` gains `DispatchTier string` (`json:"dispatch_tier,omitempty"`),
     set only by this view, so `Cohorts`, `ByReviewModel`, the per-publisher views and their JSON
     are unchanged.
   - A task with no `CompletionTier` is left out of the view: untiered runs predate tiers or come
     from callers that send none, and counting them as frontier would bias the comparison; a task
     that never completed has no result to compare.
   - The view carries no regression baseline. Its groups differ by tier by design, so comparing one
     with another as a "baseline" would report a tier difference as a regression. Each group has
     no `baseline` and its `regression` is `no_baseline`.
   - Nothing else changes: revisit signals, the gnome-topbar daemon and the per-publisher views
     keep their keys.

### Data flow

1. The controller applies the tier rule, dispatches the implementer on that tier's model, and puts
   `dispatch_tier` in the brief.
2. `validate_task_spec(…, dispatch_tier)`:
   1. renders `pre.tmpl`, with the tier section only for `cheap` and `standard`;
   2. calls the reviewer with `pre_schema.json`;
   3. parses `findings` and `evidence_plan` with `verdict.ParsePre`;
   4. stores the plan and the tier on the session;
   5. returns `evidence_plan` in the envelope.

   A `tier_underprovisioned` major goes through the normal findings path.
3. The implementer works to the plan and calls `validate_completion(…, ac_evidence)`.
4. `validate_completion` renders the binding section from the session's plan and the pointers. It
   runs the reviewer as today, then applies the tier-aware escalation after `markRepeats`.
5. Stats events and run rows carry the new fields.

### Error handling

| Situation | Behaviour |
|---|---|
| Reviewer omits `evidence_plan`, sends `[]`, or sends it malformed | The response still parses (`ParsePre`) and invalid entries are dropped. With no plan, the binding section is not rendered. No finding; `evidence_plan_entries` is omitted from the stats event. |
| A plan entry's `criterion_index` is out of range | The entry is dropped. |
| Two plan entries share a `criterion_index` | The first is kept. |
| Plan entry `evidence` longer than 500 runes | Truncated to 500 runes. |
| `dispatch_tier` not one of `cheap`, `standard`, `frontier` (after trim and lower-case) | The call is rejected with a Go error, as an invalid `phase` is. |
| `dispatch_tier` absent | No tier section, no `tier_underprovisioned`, today's escalation. |
| `ac_evidence` over its caps, `criterion_index` below 1, or carrying control, format or line-separator characters | The call is rejected with a Go error from `normalizeACEvidence`. |
| `ac_evidence` entry whose `criterion_index` exceeds the session's acceptance-criteria count | Left out of the prompt. One aggregated minor finding per call (`category: other`, `criterion: ac_evidence_unmatched`) lists them. It is appended after `FinalizeVerdict`, so it cannot trigger `noise_cluster` or change the verdict. |
| Plan present, no `ac_evidence` | The binding still applies to criteria whose planned evidence is a test result. The reviewer checks the plan's evidence kinds against what was submitted; criteria planned on any other kind of evidence are not bound. |
| Session with acceptance criteria but an empty plan, pointers given | No binding section; matched pointers render under "Evidence pointers (caller-attested)". |
| Lightweight completion (no session) | No plan and no tier. Every pointer renders under "Evidence pointers (unbound)"; no `ac_evidence_unmatched` finding. |
| Controller ruling on a finding | Unchanged. A ruling waives as today; the plan does not override it. |
| `validate_task_spec` called again | A new session with its own plan and tier. |
| Truncated spec review | No session is created (as today), so nothing is stored. |

Every new argument and envelope field is optional, so older callers and older protocol text keep
working.

### Staged default

The tier rule starts with frontier as the default. Only fix rounds move to cheap, because the pull
request reviews them again. The default moves from frontier to standard in a later, explicit
change, once the scorecard's `by_dispatch_tier` view shows at least 30 recorded outcomes in both the
cheap and the frontier groups, and cheap's major-escape rate is no higher than frontier's.

### Testing

All tests run under `go test -race ./...` without network access.

- **Golden files:**
  - `pre.tmpl`: without `dispatch_tier`; with `cheap`; with `frontier` (no tier section).
  - `post.tmpl`: with a plan and `ac_evidence`; with a plan and no pointers; with criteria, an
    empty plan and pointers (caller-attested heading); lightweight with pointers (unbound
    heading); with neither (byte-identical to the current output).
- **Schema and parser:** `pre_schema.json` passes the strict-mode invariants test (it is in
  `reviewerSchemas()`), with `evidence_plan` in `required`. `ParsePre` accepts a response with
  `evidence_plan` absent, `[]`, wrong-typed, or with bad entries, and drops the bad entries.
- **`validate_task_spec` handler**, against a fake reviewer: the plan is stored and returned with
  `criterion` filled from the spec; out-of-range and duplicate-index entries are dropped; a
  malformed plan is ignored; an invalid `dispatch_tier` is rejected; a `tier_underprovisioned`
  major yields `warn` and is stored in `PreFindings`.
- **`validate_completion` handler:** the plan and pointers reach the rendered prompt; out-of-range
  pointers produce exactly one `ac_evidence_unmatched` finding without changing a pass verdict;
  caps and the character check are enforced; a lightweight call shows pointers unbound and raises
  no `ac_evidence_unmatched`.
- **Escalation table** (tier × kind of escalating finding; each row is a major the implementer
  answered in `finding_responses` and the reviewer raised again):
  - cheap with an escalating correctness major → `redispatch_tier: standard`, and the summary
    block prints `redispatch_tier: standard`;
  - standard → `frontier`;
  - frontier, or no tier → today's message, no `redispatch_tier`;
  - escalating findings that are only submission defects never set `redispatch_tier`.
- **Stats:** the new fields appear when set and are omitted when empty or zero;
  `scorecard.TaskSnapshot.DispatchTier` and `CompletionTier` round-trip; the two new criteria are
  counted. A plan-run test: a cheap session completes, a frontier session validates the same task
  and does not complete; the row has `DispatchTier` frontier and `CompletionTier` cheap, and once
  the frontier session completes, `CompletionTier` is frontier.
- **Scorecard tier view:** a `Compute` test over runs with cheap, frontier and untiered tasks
  shows one `by_dispatch_tier` group per completion tier with that tier's escape counts, no group
  for the untiered or uncompleted tasks, a redispatched-but-uncompleted task counted under the tier
  that completed it, no baseline on any tier group, and `Cohorts` and `ByReviewModel` identical to
  the result without the view.
- **Protocol:** the size, bundle-identity and `check-protocol-docs.sh` checks pass, including the
  new heading and §4.2 term checks.

**Replay check before release** (paid and optional, run by the maintainer; not an acceptance
criterion):

1. Take about 10 recent sessions whose first `validate_completion` drew an `insufficient_evidence`
   major.
2. Give each the new plan, plus an `ac_evidence` map built from what the implementer attached
   later.
3. Compare `insufficient_evidence` majors between `v0.32.0` and the new version.

### Measuring success

Measured two weeks after release, against the 2026-12-10 baseline. These figures are not
acceptance criteria, because tests cannot produce them.

| Metric | Baseline | Target |
|---|---|---|
| Share of retries that change no code | 41% | ≤ 25% |
| `validate_completion` calls per task | 2.3 | ≤ 1.9 |
| `insufficient_evidence` findings per completion call | 0.50 (501 in 998 calls) | ≤ 0.30 (−40%) |
| Fix rounds dispatched on cheap | 0% | most |
| `redispatch_tier` set on cheap tasks | — | tracked; > 20% means the cheap rule is too loose |
| Scorecard major-escape rate | current cohorts | no rise |

## Decisions

- **One spec for both halves**, at the maintainer's choice, rather than one spec each.
- **Evidence plan built by the reviewer**, not by server rules. Keyword rules for "process
  criteria" would be brittle across repositories. A protocol-only version could not bind the
  completion reviewer or put the tier in stats.
- **The plan binds the completion reviewer for `insufficient_evidence` only.** Advisory-only would
  let the reviewer move the goalposts. Treating anything missing from the plan as an automatic
  major would be brittle whenever the plan is wrong.
- **The tier is chosen by the controller.** `validate_task_spec` runs after dispatch, and the
  sandbox gate needs the implementer's own call, so it cannot pick the model. A new pre-dispatch
  tool was rejected as one more tool for a rule the controller can apply from the protocol.
- **Escalate on an answered-and-repeated major (`escalate`), not the first.** Most first calls carry a major today, so
  escalating on the first would send most cheap tasks straight back up a tier.
- **Staged default.** The data showing cheaper models are safe is confounded, and outcomes are
  recorded for only 40% of primary sessions. Only fix rounds, which their pull request reviews
  again, move to cheap now.
- **A separate tier rollup, not a tier in the cohort key.** Added during review, at the
  maintainer's choice. Putting the tier in `CohortKey` would split every cohort, shrink each below
  the regression threshold, and need a ruling on whether baselines must match tiers. A separate
  `by_dispatch_tier` view gives the staged default its comparison and leaves cohorts, baselines and
  revisit signals as they are.
- **An unresolved pointer is its own finding.** Added during review, at the maintainer's choice.
  Keying it on the pointer it quotes keeps rulings and repeat escalation about the pointer, not
  about the criterion's other evidence; the server derives the key because a finding has no
  pointer field.
- **An unpointed criterion is bound only on test evidence.** Added during review, at the
  maintainer's choice. Binding on the evidence kind alone let an unrelated diff stop
  `insufficient_evidence` for a criterion about docs or config, which no other category catches.
  Requiring the pointer for those criteria closes that without binding on whether the evidence
  "addresses" the criterion, which would let the reviewer move the goalposts again.
- **The tier view groups by the tier that completed the task.** Added during review, at the
  maintainer's choice, after a redispatch that validated but never completed was shown to count
  the earlier cheap result under frontier. The row keeps the latest dispatched tier for reporting
  and records the completing tier beside its result.

## Goal / Acceptance criteria

**Goal:** `validate_task_spec` tells the implementer up front what evidence completion will accept
and holds the completion reviewer to it. Implementers carry a dispatch tier that the server checks,
escalates and records, with frontier kept as the default.

**Acceptance criteria:**

- `validate_task_spec` reviews with `internal/verdict/pre_schema.json`, which has an
  `evidence_plan` array of `{criterion_index, evidence, provable_by_diff}`, listed in `required`
  so the schema passes the OpenAI strict-mode invariants test, and is parsed by
  `verdict.ParsePre`. A reviewer response with `evidence_plan` absent, `[]` or malformed still
  parses. `check_progress` and `validate_completion` keep `schema.json`.
- `pre.tmpl` tells the reviewer that the completion review honours a plan entry without a
  pointer only when all its evidence is test results, and that any other evidence needs a pointer
  that resolves to it.
- An `insufficient_evidence` finding quoting a submitted pointer gets the criterion
  `ac_evidence <criterion_index>: <where>` before rulings and repeats are applied. Tests show: a
  ruling on that criterion's other `insufficient_evidence` does not waive it; the same pointer
  unresolved again is a repeat; a different unresolved pointer on the same criterion is not; a
  finding quoting `missing-a.txt` is not keyed to a pointer `a.txt`; and a finding quoting no
  pointer whose `same_as` names a ruled finding keyed to an earlier pointer is not waived by it.
- `pre.tmpl` asks for one `evidence_plan` entry per acceptance criterion, and for a minor
  `ambiguous_spec` finding for each criterion it marks `provable_by_diff: false`. Golden files
  cover it.
- The `validate_task_spec` envelope returns the valid plan entries as `evidence_plan` (each with
  `criterion` filled from the spec) and stores them on the session.
  - Entries whose `criterion_index` is out of range are dropped; for a duplicated index the first
    is kept.
  - `evidence` is truncated to 500 runes.
  - A malformed plan does not fail the call.
  - `evidence_plan` is not part of the summary block.
- `validate_completion` accepts an optional `ac_evidence` list of `{criterion_index, where}`: at
  most 50 entries, `where` at most 500 runes, `criterion_index` at least 1, and no control, format
  or line-separator characters. A call that breaks any of these is rejected with an error.
- With a stored plan, `post.tmpl` renders an "Evidence plan (binding)" section. It lists each
  plan entry with its matching `ac_evidence` pointer and instructs the reviewer as follows:
  - Do not raise `insufficient_evidence` for a criterion whose planned evidence is present and
    whose pointer, if given, resolves to it. With no pointer this holds only when the planned
    evidence is a test result; a criterion planned on any other kind of evidence and given no
    pointer is not bound. A golden file covers a plan with a test-evidence and a
    non-test-evidence criterion, neither with a pointer.
  - Raise a major `insufficient_evidence` quoting any pointer that does not resolve.
  - Other categories remain open.

  A session with criteria but an empty plan renders matched pointers under a non-binding
  "Evidence pointers (caller-attested)" heading; a lightweight call renders every pointer under
  "Evidence pointers (unbound)". With no plan and no `ac_evidence`, the rendered prompt is
  byte-identical to `v0.32.0`'s for the same input. Golden files cover all five cases.
- On a session, `ac_evidence` entries whose `criterion_index` exceeds the acceptance-criteria
  count are left out of the prompt. They produce exactly one minor finding per call
  (`category: other`, `criterion: ac_evidence_unmatched`), added after `FinalizeVerdict`, so it
  does not change the verdict. A lightweight call never produces it.
- `validate_task_spec` accepts an optional `dispatch_tier` of `cheap`, `standard` or `frontier`
  (trimmed, lower-cased), rejects any other non-empty value with an error, and stores it on the
  session.
- For `cheap` and `standard`, `pre.tmpl` renders the tier rule and allows a major `category: other`,
  `criterion: tier_underprovisioned` finding. For `frontier` or no tier, the section is absent.
  Golden files cover it.
- `validate_completion` sets `redispatch_tier` and prefixes `next_action` with the stop instruction
  exactly when `escalate` is set, at least one escalating finding (a critical or major of this
  call whose `RepeatOf` is in `markRepeats`'s result) has a category outside
  `submissionDefectCategories`, and the session's tier is `cheap` (→ `standard`) or `standard`
  (→ `frontier`); `summary_block` then prints `redispatch_tier: <tier>`. Otherwise escalation
  output is unchanged. A table-driven test covers each tier with an answered-and-repeated code
  major and with an answered-and-repeated submission-defect-only major.
- Stats events for `validate_task_spec` and `validate_completion` carry `dispatch_tier`. The
  `validate_task_spec` event also carries `evidence_plan_entries` and `not_provable_by_diff`.
  `scorecard.TaskSnapshot` carries `dispatch_tier` (the latest session's tier) and
  `completion_tier` (the tier of the session whose completion result the row holds). Each is
  omitted when empty or zero.
  `tier_underprovisioned` and `ac_evidence_unmatched` are in `scorecard.countedCriteria`.
- `scorecard.Compute` returns a `by_dispatch_tier` view: one group per source, run kind and
  completion tier, with the same metrics as `by_review_model`, no group for tasks without a completion tier, and
  no regression baseline (`regression: no_baseline`). `Cohorts`, `ByReviewModel` and the
  per-publisher views are unchanged. A `Compute` test covers it.
- `docs/protocol/controller.md` has a "Which tier an implementer earns" section with the rule in
  this spec (cheap for fix rounds with at most 4 criteria that are not COMPLEX; frontier otherwise;
  standard defined but not yet assigned) and a redispatch step. Its "Completion guard" block moves
  to `docs/team-setup/completion-guard.md`, leaving a one-line pointer.
- `docs/protocol/implementer.md` §4.2 tells the implementer to pass `dispatch_tier`, read
  `evidence_plan`, pass `ac_evidence`, and stop and report on `tier_underprovisioned` or
  `redispatch_tier`. The CodeScene companion's enforcement paragraph becomes a one-line pointer
  to `core.md`.
- `scripts/check-protocol-docs.sh` checks that the "Which tier an implementer earns" heading
  appears exactly once across `docs/protocol/*.md` and that the §4.2 fenced clause contains
  `dispatch_tier`, `evidence_plan`, `ac_evidence`, `tier_underprovisioned` and `redispatch_tier`.
- Every `docs/protocol/` part stays under 16,000 bytes, `plugin/anti-tangent-protocol/protocol/`
  is identical to `docs/protocol/`, and `scripts/check-protocol-docs.sh` passes.
- `CHANGELOG.md` has a `## [0.33.0]` entry describing these changes.
- `go test -race ./...` passes.

**Non-goals:**

- Raising review-outcome recording coverage (`/review-now`, another repo).
- Moving the tier rule's default from frontier to standard.
- Splitting specs into multiple tasks.
- Any new MCP tool.
- Changes to how `check_progress` reviews.
