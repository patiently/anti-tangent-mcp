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
     criterion, shaped `{criterion, evidence, provable_by_diff}`.
     - `criterion` is the criterion verbatim.
     - `evidence` names what completion will accept, for example "a test that fails when X breaks,
       with its run output in `test_evidence`".
     - `provable_by_diff` is `false` when no diff or test output can show the criterion. Each such
       criterion also draws a minor `ambiguous_spec` finding that suggests moving it to
       Verification, or names the command output that would prove it (for example
       `git log -1 --format=%B`).
   - The spec review moves from the shared `internal/verdict/schema.json` to a new
     `internal/verdict/pre_schema.json`: the same required fields plus an optional `evidence_plan`
     array. `check_progress` and `validate_completion` keep `schema.json`.
   - The server stores the plan on the session (`Session.EvidencePlan`) and returns it in a new
     envelope field, `evidence_plan`. Like `implementation_guidance`, the field is not part of the
     summary block.
2. **`ac_evidence` (`validate_completion`).**
   - A new optional argument: a list of `{criterion, where}`. `where` points at the evidence, for
     example "`TestFoo` in the diff at `pkg/x_test.go`; its run is in `test_evidence`".
   - It is caller-attested and capped like the other list arguments: at most 50 entries, each
     field at most 500 characters, no control characters.
3. **Binding rule (`post.tmpl`).** A new "Evidence plan (binding)" section renders the session's
   plan, with each criterion's `ac_evidence` pointer beside it.
   - When the kind of evidence the plan names for a criterion is present, and its pointer (if
     given) resolves to it, the reviewer must not raise `insufficient_evidence` for that criterion.
   - The reviewer may still raise `correctness`, `test_adequacy`, `missing_acceptance_criterion`
     or any other category for it.
   - A pointer that does not resolve draws a major `insufficient_evidence` that quotes the pointer.
4. **Tier.**
   - A new optional argument on `validate_task_spec`, `dispatch_tier`, takes `cheap`, `standard`
     or `frontier`. It is stored on the session (`Session.DispatchTier`).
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
   - The stop prefix replaces the existing escalation prefix for that response. With tier
     `frontier`, or no tier, escalation behaves as it does today.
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
   - Both parts stay under 16,000 bytes, and `plugin/anti-tangent-protocol/protocol/` is resynced.
6. **Stats.**
   - `dispatch_tier` is recorded on `validate_task_spec` and `validate_completion` stats events and
     on the run row.
   - The `validate_task_spec` event also records `evidence_plan_entries` and
     `not_provable_by_diff`.
   - All three are omitted when empty.
   - `tier_underprovisioned` and `ac_evidence_unmatched` join the counted criteria.

### Data flow

1. The controller applies the tier rule, dispatches the implementer on that tier's model, and puts
   `dispatch_tier` in the brief.
2. `validate_task_spec(…, dispatch_tier)`:
   1. renders `pre.tmpl`, with the tier section only for `cheap` and `standard`;
   2. calls the reviewer with `pre_schema.json`;
   3. parses `findings` and `evidence_plan`;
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
| Reviewer omits `evidence_plan` or sends it malformed | The response still parses and invalid entries are dropped. With no plan, the binding section is not rendered. No finding; stats show `evidence_plan_entries: 0`. |
| A plan entry's `criterion` matches no acceptance criterion (trimmed, exact) | The entry is dropped. |
| Plan entry text longer than 500 characters | Truncated to 500 characters. |
| `dispatch_tier` not one of `cheap`, `standard`, `frontier` | The call is rejected with a validation error, as an invalid `task_kind` is. |
| `dispatch_tier` absent | No tier section, no `tier_underprovisioned`, today's escalation. |
| `ac_evidence` over its caps or carrying control characters | The call is rejected, using the existing list-argument validator. |
| `ac_evidence` entry naming no acceptance criterion | Left out of the prompt. One aggregated minor finding per call (`category: other`, `criterion: ac_evidence_unmatched`) lists them. It is appended after `FinalizeVerdict`, so it cannot trigger `noise_cluster`. |
| Plan present, no `ac_evidence` | The binding still applies. The reviewer checks the plan's evidence kinds against what was submitted. |
| Lightweight completion (no session) | No plan and no tier. Pointers are shown as unbound hints. |
| Controller ruling on a finding | Unchanged. A ruling waives as today; the plan does not override it. |
| `validate_task_spec` called again | A new session with its own plan and tier. |
| Truncated spec review | No session is created (as today), so nothing is stored. |

Every new argument and envelope field is optional, so older callers and older protocol text keep
working.

### Staged default

The tier rule starts with frontier as the default. Only fix rounds move to cheap, because the pull
request reviews them again. The default moves from frontier to standard in a later, explicit
change, once the scorecard shows at least 30 recorded outcomes in both the cheap and the frontier
cohorts, and cheap's major-escape rate is no higher than frontier's.

### Testing

All tests run under `go test -race ./...` without network access.

- **Golden files:**
  - `pre.tmpl`: without `dispatch_tier`; with `cheap`; with `frontier` (no tier section).
  - `post.tmpl`: with a plan and `ac_evidence`; with a plan and no pointers; with neither
    (byte-identical to the current output).
- **Schema:** `pre_schema.json` accepts responses with and without `evidence_plan`, and the schema
  invariants test covers it.
- **`validate_task_spec` handler**, against a fake reviewer: the plan is stored and returned;
  unknown-criterion entries are dropped; a malformed plan is ignored; an invalid `dispatch_tier` is
  rejected; a `tier_underprovisioned` major fails the verdict.
- **`validate_completion` handler:** the plan and pointers reach the rendered prompt; unmatched
  pointers produce exactly one `ac_evidence_unmatched` finding without changing a pass verdict;
  caps are enforced; a lightweight call shows pointers unbound.
- **Escalation table** (tier × kind of repeat):
  - cheap with a repeated correctness major → `redispatch_tier: standard`;
  - standard → `frontier`;
  - frontier, or no tier → today's message;
  - a repeat that is only a submission defect never sets `redispatch_tier`.
- **Stats:** the new fields appear when set and are omitted when empty.
- **Protocol:** the size and bundle-identity CI checks pass.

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
- **Escalate on a repeated major, not the first.** Most first calls carry a major today, so
  escalating on the first would send most cheap tasks straight back up a tier.
- **Staged default.** The data showing cheaper models are safe is confounded, and outcomes are
  recorded for only 40% of primary sessions. Only fix rounds, which their pull request reviews
  again, move to cheap now.

## Goal / Acceptance criteria

**Goal:** `validate_task_spec` tells the implementer up front what evidence completion will accept
and holds the completion reviewer to it. Implementers carry a dispatch tier that the server checks,
escalates and records, with frontier kept as the default.

**Acceptance criteria:**

- `validate_task_spec` reviews with `internal/verdict/pre_schema.json`, which allows an optional
  `evidence_plan` array of `{criterion, evidence, provable_by_diff}`. A reviewer response without
  `evidence_plan` still parses.
- `pre.tmpl` asks for one `evidence_plan` entry per acceptance criterion, and for a minor
  `ambiguous_spec` finding for each criterion it marks `provable_by_diff: false`. Golden files
  cover it.
- The `validate_task_spec` envelope returns the valid plan entries as `evidence_plan` and stores
  them on the session.
  - Entries whose `criterion` matches no acceptance criterion (trimmed, exact) are dropped.
  - Entry text is truncated to 500 characters.
  - A malformed plan does not fail the call.
  - `evidence_plan` is not part of the summary block.
- `validate_completion` accepts an optional `ac_evidence` list of `{criterion, where}`: at most 50
  entries, each field at most 500 characters, no control characters. A call over a cap, or
  carrying a control character, is rejected.
- With a stored plan, `post.tmpl` renders an "Evidence plan (binding)" section. It lists each
  plan entry with its matching `ac_evidence` pointer and instructs the reviewer as follows:
  - Do not raise `insufficient_evidence` for a criterion whose planned evidence is present.
  - Raise a major `insufficient_evidence` quoting any pointer that does not resolve.
  - Other categories remain open.

  With no plan and no `ac_evidence`, the rendered prompt is byte-identical to `v0.32.0`'s for the
  same input. Golden files cover all three cases.
- `ac_evidence` entries naming no acceptance criterion are left out of the prompt. They produce
  exactly one minor finding per call (`category: other`, `criterion: ac_evidence_unmatched`), added
  after `FinalizeVerdict`, so it does not change the verdict.
- `validate_task_spec` accepts an optional `dispatch_tier` of `cheap`, `standard` or `frontier`,
  rejects any other value with a validation error, and stores it on the session.
- For `cheap` and `standard`, `pre.tmpl` renders the tier rule and allows a major `category: other`,
  `criterion: tier_underprovisioned` finding. For `frontier` or no tier, the section is absent.
  Golden files cover it.
- `validate_completion` sets `redispatch_tier` and prefixes `next_action` with the stop instruction
  exactly when `escalate` is set, at least one escalating finding's category is outside
  `submissionDefectCategories`, and the session's tier is `cheap` (→ `standard`) or `standard`
  (→ `frontier`). Otherwise escalation output is unchanged. A table-driven test covers each tier
  with a code repeat and with a submission-defect-only repeat.
- Stats events for `validate_task_spec` and `validate_completion` carry `dispatch_tier`. The
  `validate_task_spec` event also carries `evidence_plan_entries` and `not_provable_by_diff`. The
  run row carries `dispatch_tier`. Each is omitted when empty. `tier_underprovisioned` and
  `ac_evidence_unmatched` are counted criteria.
- `docs/protocol/controller.md` has a "Which tier an implementer earns" section with the rule in
  this spec (cheap for fix rounds with at most 4 criteria that are not COMPLEX; frontier otherwise;
  standard defined but not yet assigned) and a redispatch step.
- `docs/protocol/implementer.md` §4.2 tells the implementer to pass `dispatch_tier`, read
  `evidence_plan`, pass `ac_evidence`, and stop and report on `tier_underprovisioned` or
  `redispatch_tier`.
- Every `docs/protocol/` part stays under 16,000 bytes, and `plugin/anti-tangent-protocol/protocol/`
  is identical to `docs/protocol/`.
- `CHANGELOG.md` has a `## [0.33.0]` entry describing these changes.
- `go test -race ./...` passes.

**Non-goals:**

- Raising review-outcome recording coverage (`/review-now`, another repo).
- Moving the tier rule's default from frontier to standard.
- Splitting specs into multiple tasks.
- Any new MCP tool.
- Changes to how `check_progress` reviews.
