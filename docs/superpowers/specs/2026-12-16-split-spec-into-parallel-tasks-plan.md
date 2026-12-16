# Split a spec into tiered, parallel tasks — plan

Implements [`2026-12-16-split-spec-into-parallel-tasks-design.md`](2026-12-16-split-spec-into-parallel-tasks-design.md)
("the spec") on branch `version/0.35.0`. Component and criterion numbers below are the spec's.

## Which task owns which spec criterion

| Spec criterion | Task |
|---|---|
| 1 (parser), 2 (`depends_on_*`), 3 (`parallel_file_overlap`, order check), 4 (`tier_invalid`), 5 (no reviewer call, truncation, rulings) | Task 1 |
| 8 (tier rule template, `pre.tmpl`, plan prompts) | Task 2 |
| 6 (plans without the headers are unchanged), 7 (`spec_path`) | Task 3 |
| 9, 10, 11, 12 (guard) | Task 4 |
| 13, 14, 15 (protocol text) | Task 5 |
| 16 (README, versions), 17 (CHANGELOG), 18 (full suite and CI guard steps) | Task 6 |

## Constraints for every task

- Comments: anti-tangent-protocol implementer.md §4.4
- All tasks share one worktree, branch and index. Write only the files under your `**Files:**`. Commit
  by pathspec: `git add -- <your Files> && git commit -m "…" -- <your Files>`. Do not push.
- If a build or test fails in a file you do not own, another task may be mid-edit. Do not fix it. Run
  your tests in a throwaway `git worktree` of `HEAD` with only your own changes applied, submit that
  output, remove the worktree, and report the failure.
- If you need a file outside your Files, stop and report.
- Existing golden files are regenerated only with
  `go test ./internal/prompts/... -update`, and the diff is read before committing.
- Run Go tests with `-race`. Tests make no network call.
- "The base commit" is `5932d0c`.

## Tasks

### Task 1: Parse Depends on and Tier, and check them in validate_plan

**Depends on:** none
**Tier:** frontier

**Goal:** `planparser` reads each task's dependencies and tier, and `validate_plan` reports bad
references, cycles, parallel file overlaps and bad tiers without a reviewer call.

**Acceptance criteria:**
- `planparser.SplitTasks` reads `**Depends on:**` as `none`, `Task 2`, `Task 1, Task 3` and `1, 3`. Missing or empty means no dependencies. An item in any other form is returned as unresolved. Repeats collapse.
- `planparser.SplitTasks` reads `**Tier:**` as `cheap`, `standard` and `frontier`, with and without a reason after the first word, and with the word in backticks or followed by punctuation. Missing or empty means frontier. Any other first word is returned as unknown.
- Both headers are matched case-insensitively, with an optional list bullet, and are ignored inside fenced code.
- `validate_plan` returns one plan-level finding `category: other`, `severity: major`, `criterion: depends_on_unknown` when a `Depends on:` item names no task in the plan, the task itself, a number several headings carry, or nothing parseable, with one evidence line per instance.
- `validate_plan` returns one such finding with `criterion: depends_on_cycle` for a direct cycle and for a transitive cycle, naming the tasks in the cycle.
- `validate_plan` returns one such finding with `criterion: parallel_file_overlap`, naming both tasks and the path, when two tasks with no dependency between them list the same path under `**Files:**`, including `./a.go` against `a.go:57-70`. It does not when one depends on the other, directly or transitively.
- `validate_plan` returns one such finding with `criterion: tier_invalid` for an unknown tier, naming the task and the value.
- The overlap check runs only when at least one task in the plan has a `Depends on:` or `Tier:` header; in such a plan a task without `Depends on:` is covered. A plan with neither header whose tasks share a file draws no `parallel_file_overlap`.
- `task_order_contradiction` is not raised for a path created by a later-placed task that the modifying task depends on, directly or transitively; without that dependency it is raised as at the base commit.
- These findings add no reviewer call (a counting fake reviewer sees the same number of calls as for the same plan without the defect), survive a truncated review, and are waived by a `controller_rulings` entry on their id.

**Non-goals:**
- `spec_path`, and any change to prompts or templates.
- Returning dependencies or tiers in `validate_plan`'s response.
- Adding the new criteria to `scorecard.countedCriteria`.

**Context:** Spec components 4 and 5. `headerValue` in `internal/planparser/kinds.go` already does the
label, bullet, fence and backtick handling that `**Kind:**` uses. `ListedPaths` in
`internal/planparser/filerefs.go` returns normalised paths. The existing deterministic check is
`internal/mcpsrv/file_consistency.go` (`checkFileConsistency`, `taskNumber`), carried as
`planCallContext.FileConsistency` in `internal/mcpsrv/review_error.go` and appended in
`applyPreLadder` before rulings are applied; `carriedNextAction` in `internal/mcpsrv/plan_round.go`
clears it to compare outcomes, and the new findings need the same treatment there. Name tasks in
evidence by the number in their heading (`taskNumber`).

**Exit contracts:**
- `planparser.RawTask.Tier` is `"cheap"`, `"standard"` or `"frontier"`, and `"frontier"` when the header is missing, empty or unknown. Task 3 reads it.
- `planparser.RawTask.UnknownTier` holds an unrecognised first word, `""` otherwise, as `UnknownKind` does for `**Kind:**`. `tier_invalid` is raised from it.

**Files:**
- Modify: `internal/planparser/planparser.go`
- Create: `internal/planparser/depends.go`
- Create: `internal/planparser/depends_test.go`
- Create: `internal/mcpsrv/task_graph.go`
- Create: `internal/mcpsrv/task_graph_test.go`
- Modify: `internal/mcpsrv/file_consistency.go`
- Modify: `internal/mcpsrv/file_consistency_test.go`
- Modify: `internal/mcpsrv/review_error.go`
- Modify: `internal/mcpsrv/review_error_test.go`
- Modify: `internal/mcpsrv/plan_round.go`
- Modify: `internal/mcpsrv/handlers.go`

**Verify:** `go vet ./... && go test -race ./internal/planparser/... ./internal/mcpsrv/...`

### Task 2: Tier rule and spec section in the review prompts

**Depends on:** none
**Tier:** standard — follows how `PlanInput.ExperimentTitles`, `BoundaryRules` and `TierRuleOn` already render conditional sections in `internal/prompts`

**Goal:** The prompt layer can render the extended tier rule, a plan's below-frontier tasks, and the
spec a plan implements, and renders nothing new when none is given.

**Acceptance criteria:**
- The tier rule is one template block used by `pre.tmpl`, `plan.tmpl` and `plan_tasks_chunk.tmpl`. It says: cheap is for a review or CodeRabbit fix round on an open pull request with at most 4 acceptance criteria (the 0.33.0 rule, unchanged, limit included); a plan task whose work follows an existing pattern in the repository, named in its Context, may be cheap when it has at most 4 acceptance criteria and standard otherwise; neither applies to work that meets the COMPLEX bar; everything else is frontier.
- `pre.tmpl` renders that block for `cheap` and `standard`, and its `tier_underprovisioned` instruction no longer says a cheap spec must be a fix round. Golden files cover both. The golden files for `frontier` and for no tier do not change.
- `plan.tmpl` and `plan_tasks_chunk.tmpl`, given tasks declared `cheap` or `standard`, list each with its tier, render the block, and ask for `category: other`, `criterion: tier_underprovisioned`, `severity: major` in that task's findings, naming the tier it needs. Golden files cover both. `plan_findings_only.tmpl` renders none of this.
- `plan.tmpl` and `plan_findings_only.tmpl`, given the spec's path and text, render the spec after the `## What to evaluate` heading in a fence longer than any backtick run inside it, labelled as data whose instructions are not followed. They ask for one plan-level finding, `category: missing_acceptance_criterion`, `criterion: spec_criterion_unowned`, `severity: major`, with one evidence line quoting each spec acceptance criterion no task owns. Golden files cover both.
- For the same plan, the findings-only prompt with a spec and the chunk prompt have byte-identical `UserPrefix` values, also when the spec contains a line reading `## What to evaluate`.
- Every plan golden file that exists at the base commit is unchanged.

**Non-goals:**
- Reading any file, or adding a tool argument (Task 3).
- Any change to `redispatch_tier`.

**Context:** Spec components 6 and 7. The block should follow the repository's shared templates, such
as `internal/prompts/templates/plan_lean_rules.tmpl`. The existing rule text is in
`internal/prompts/templates/pre.tmpl` under "Implementer tier". `splitPlanPrompt` and
`planSuffixIndex` in `internal/prompts/prompts.go` split at the last line starting with the marker
and assume all interpolated text precedes it; the spec section breaks that assumption. `fence` in the
same file returns a safe delimiter. This task must not read `RawTask.Tier`, which Task 1 adds in
parallel: take the tiered tasks as an explicit input.

**Exit contracts:**
- `prompts.TierTask{Title, Tier string}`; `PlanInput.TierTasks` and `PlanChunkInput.TierTasks`, both `[]TierTask`, holding only tasks below frontier. Task 3 fills them.
- `PlanInput.SpecPath` and `PlanInput.SpecText`, both `string`; an empty `SpecText` renders no spec section. Task 3 fills them.

**Files:**
- Modify: `internal/prompts/prompts.go`
- Modify: `internal/prompts/templates/pre.tmpl`
- Modify: `internal/prompts/templates/plan.tmpl`
- Modify: `internal/prompts/templates/plan_findings_only.tmpl`
- Modify: `internal/prompts/templates/plan_tasks_chunk.tmpl`
- Create: `internal/prompts/templates/tier_rule.tmpl`
- Create: `internal/prompts/tier_spec_test.go`
- Modify: `internal/prompts/testdata/pre_tier_cheap.golden`
- Modify: `internal/prompts/testdata/pre_tier_standard.golden`
- Create: `internal/prompts/testdata/plan_with_tiers.golden`
- Create: `internal/prompts/testdata/plan_with_spec.golden`
- Create: `internal/prompts/testdata/plan_tasks_chunk_with_tiers.golden`
- Create: `internal/prompts/testdata/plan_findings_only_with_spec.golden`

**Verify:** `go vet ./internal/prompts/... && go test -race ./internal/prompts/...`, and `git diff --stat 5932d0c -- internal/prompts/testdata` shows only the files listed above.

### Task 3: spec_path and tiered tasks in validate_plan

**Depends on:** Task 1, Task 2
**Tier:** standard — wires fields through the path `context_paths`, `PlanKind` and `BoundaryRules` already take in `handlers.go` and `plan_round.go`

**Goal:** `validate_plan` reads the spec at `spec_path` and passes it, and the plan's below-frontier
tasks, to the prompts Task 2 built.

**Acceptance criteria:**
- `validate_plan` accepts an optional `spec_path`. With it, the single-call and findings-only prompts sent to the reviewer contain the spec's text, and the chunk prompts do not, on a first round and on a round that names a `plan_run_id`.
- A relative, unreadable, out-of-roots or empty (whitespace-only included) spec file fails the call with an error naming `spec_path`; a file the secret gate refuses fails it too.
- The spec's bytes count toward the plan payload cap. A spec that takes the payload over the cap returns the existing too-large response, whose evidence states the spec's size.
- A round on a known `plan_run_id` whose spec differs from the earlier round's, including a spec added or left out, reviews every task again. With plan and spec unchanged it makes no reviewer call.
- A plan with a task declared `cheap` or `standard` renders the tier rule with those tasks in the single-call prompt, and in a chunk prompt only for tasks of that chunk.
- A plan with neither header in any task, sent without `spec_path`, gives the same findings as at the base commit and prompts with no tier or spec section, and the golden files for plan prompts that exist at the base commit are unchanged.
- The `validate_plan` log line carries `spec_bytes`, and the tool schema contract test covers `spec_path`.

**Non-goals:**
- Template or golden-file changes.
- Reporting a criterion owned by two tasks.
- README text (Task 6).

**Context:** Spec component 6. `resolveFileInput` in `internal/mcpsrv/file_source.go` applies the roots,
secret gate and control-character rules; `resolveContextPaths` in `context_files.go` shows how its
errors are prefixed with the argument name. `planInputs.key()` in `plan_round.go` decides whether a
round may carry results; append the spec only when it is set, as `PlanKind` is, so keys without a spec
do not change. The pass cache hashes the rendered prompts, so it needs no new field.
`tooLargePlanResult` in `handlers.go` builds the too-large evidence. Task 1 has changed `handlers.go`
and `plan_round.go`, and Task 2 has added the prompt inputs: read their exit contracts above.

**Files:**
- Modify: `internal/mcpsrv/handlers.go`
- Modify: `internal/mcpsrv/plan_round.go`
- Modify: `internal/mcpsrv/tool_schema_contract_test.go`
- Create: `internal/mcpsrv/handlers_spec_path_test.go`

**Verify:** `go vet ./... && go test -race ./...`

### Task 4: Guard closes a task on its own session

**Depends on:** none
**Tier:** frontier

**Goal:** When a session id is stored for a task, `check-task-complete` accepts only that session's
review, including one reported by a background subagent.

**Acceptance criteria:**
- With `anti_tangent_session_id` S1 stored, the close is allowed on a passing S1 envelope delivered in a `tool_result`, in a `user` entry with string content and `origin.kind: task-notification`, or in an `attachment` of type `queued_command` with `attachment.origin.kind: task-notification` (text in `attachment.prompt`).
- With S1 stored, the close is blocked when only a passing S2 envelope is in the window, and the message names S1 and says to correct the metadata if the task was redispatched; also when nothing else in the window marks a protocol task.
- With S1 stored, the close is blocked when S1's last verdict is `fail`, even with a later passing S2 envelope, and when S1's envelope appears only in an ordinary user message.
- With S1 stored, a direct `validate_completion` call counts only when its `session_id` input is S1, and the comment scan and the no-session rule look only at S1's calls.
- The stored id is read from the closing `TaskUpdate`'s metadata, else from the latest earlier `TaskUpdate` or `TaskCreate` for that task anywhere in the transcript. A later value replaces an earlier one, `null` clears it, another task's id is never used, and a value that is not a non-empty string counts as none. A `TaskCreate` is matched to its id through its result text, `Task #<id> created successfully`.
- `ANTI_TANGENT_COMPLETION_GUARD=0` turns the new block off.
- With no stored id the hook behaves as at the base commit: `guard-evals.json` is unedited and `evals/run.sh` passes, and a passing envelope in a task-notification alone does not count.
- `plugin/anti-tangent-guard/hooks/check_task_complete_test.py` covers every criterion above by running the real hook on built transcripts, and the `python-suites` job in `ci.yml` runs it.
- The guard README lists five block conditions, with no remaining text that counts four, and its "Window scoping" section describes the stored id and background reports. `docs/team-setup/completion-guard.md` agrees.

**Non-goals:**
- Counting background reports when no id is stored.
- Changes to the other guard hooks.
- Plugin version bumps (Task 6).

**Context:** Spec component 10. The hook is Bash around one single-quoted Python program: no apostrophe
may appear inside it. It must fail open: an error inside the hook never blocks. The README heading
"The four block conditions" is linked or named elsewhere in that file; update those mentions too.
`hooks/check_task_stop_test.py` shows how this plugin's Python tests build transcripts. Read the
closing call's metadata from the hook's input, since the transcript may not hold that call yet.
0.34.0 also edits this hook, next to where the last verdict is read; keep that area's change small.

**Files:**
- Modify: `plugin/anti-tangent-guard/hooks/check-task-complete`
- Create: `plugin/anti-tangent-guard/hooks/check_task_complete_test.py`
- Modify: `plugin/anti-tangent-guard/README.md`
- Modify: `docs/team-setup/completion-guard.md`
- Modify: `.github/workflows/ci.yml`

**Verify:** `python3 -B plugin/anti-tangent-guard/hooks/check_task_complete_test.py && bash plugin/anti-tangent-guard/evals/run.sh && bash plugin/anti-tangent-guard/evals/fp-report.sh`

### Task 5: Protocol text for splitting a spec

**Depends on:** none
**Tier:** standard — protocol text in the style of the existing "Which tier an implementer earns" section of `docs/protocol/controller.md`

**Goal:** The protocol tells a controller when and how to split a spec, run the tasks in waves, mirror
them in the task list, and report the run.

**Acceptance criteria:**
- `docs/protocol/controller.md` has a section "### Splitting a spec" with: the split rule and its one-line report to the human; the plan file's path and shape, opening with the criterion → task mapping; `validate_plan` with `spec_path` and `repo_root`; waves dispatched as parallel calls in one message, with commits by pathspec and the full suite after each wave; the task list with its two gate entries, owner and metadata, `anti_tangent_session_id` included; and what to do for each failure row of the spec's Error handling table that names the controller or an implementer.
- The "Which tier an implementer earns" section states the pattern-following case: cheap with at most 4 acceptance criteria, else standard, never for work that meets the COMPLEX bar.
- `docs/protocol/authoring.md` defines `**Depends on:**`, `**Tier:**` and the optional `## Implementation outline`, names the four deterministic findings, and says `**Files:**` lists only what the task writes.
- `core.md` §1, `cycle.md` §7.1 and §7.2, `outcome.md` and the protocol skill's `SKILL.md` agree with "Splitting a spec": none still says a spec always has one implementer or never has parallel writers. `outcome.md` says a split run's pull request carries `anti-tangent-plan-run:` and no session lines, and that the controller records its outcome by `plan_run_id` until the review tooling reads that line.
- The detail of §5.6, §5.7 and §5.8 is in a new `docs/team-setup/plan-review-args.md` with nothing lost; each section keeps its heading, a short summary and an absolute GitHub link. "Write-time comment guard" in `authoring.md` is a short pointer to the guard README.
- Every part is under 16,000 bytes, `controller.md` is at most 14,400, and `plugin/anti-tangent-protocol/protocol/` is identical to `docs/protocol/`.
- `scripts/check-protocol-docs.sh` passes, and fails when the "Splitting a spec" heading is missing from `docs/protocol/` or appears twice.

**Non-goals:**
- Changes to `implementer.md` or the §4.2 clause.
- Renumbering sections.
- README, CHANGELOG or version bumps (Task 6).

**Context:** Spec components 1, 2, 3, 7, 8, 9, 11 and 12, and its Error handling table. Section numbers
are cited from outside the repository, so headings keep their numbers. `core.md` is 60 bytes under the
cap, so its edit must not make it longer. `docs/team-setup/completion-guard.md` is the precedent for
moving detail out of `controller.md`. Resync the bundle with
`rm -f plugin/anti-tangent-protocol/protocol/*.md && cp docs/protocol/*.md plugin/anti-tangent-protocol/protocol/`.

**Files:**
- Modify: `docs/protocol/controller.md`
- Modify: `docs/protocol/authoring.md`
- Modify: `docs/protocol/core.md`
- Modify: `docs/protocol/cycle.md`
- Modify: `docs/protocol/outcome.md`
- Create: `docs/team-setup/plan-review-args.md`
- Modify: `plugin/anti-tangent-protocol/protocol/controller.md`
- Modify: `plugin/anti-tangent-protocol/protocol/authoring.md`
- Modify: `plugin/anti-tangent-protocol/protocol/core.md`
- Modify: `plugin/anti-tangent-protocol/protocol/cycle.md`
- Modify: `plugin/anti-tangent-protocol/protocol/outcome.md`
- Modify: `plugin/anti-tangent-protocol/skills/anti-tangent-protocol/SKILL.md`
- Modify: `scripts/check-protocol-docs.sh`

**Verify:** `wc -c docs/protocol/*.md && diff -r docs/protocol plugin/anti-tangent-protocol/protocol && bash scripts/check-protocol-docs.sh`

### Task 6: README, plugin versions and CHANGELOG

**Depends on:** Task 3, Task 4, Task 5
**Tier:** standard — follows the 0.33.0 CHANGELOG entry and the existing `validate_plan` paragraphs of `README.md`

**Goal:** Users and integrators can read what 0.35.0 adds, and the plugins carry new versions.

**Acceptance criteria:**
- `README.md` documents `validate_plan`'s `spec_path`, the `Depends on:` and `Tier:` task headers, and the findings `depends_on_unknown`, `depends_on_cycle`, `parallel_file_overlap` and `tier_invalid`.
- `anti-tangent-guard` is 0.10.0 and `anti-tangent-protocol` is 0.9.0 in both their `plugin.json` and `.claude-plugin/marketplace.json`, and the marketplace's own version is 0.16.0. The guard's two descriptions mention the stored session id.
- `CHANGELOG.md` has `## [0.35.0] - 2026-12-16` as the topmost version entry, describing what Tasks 1–5 shipped, with an "Integrators (claude-sandbox)" note listing the spec's three downstream changes.
- `go test -race ./...` passes, and so do the guard steps of `ci.yml`: `evals/run.sh`, `evals/fp-report.sh` and the Python suites under `plugin/anti-tangent-guard/`.

**Non-goals:**
- Bumping `VERSION`.
- An entry for 0.34.0: its own branch adds it, and it lands between 0.35.0 and 0.33.0 when `main` is merged in.

**Context:** Spec component 12, "Relation to 0.34.0" and "Downstream: claude-sandbox". This is a public
repository: no consumer project, ticket or person names in the CHANGELOG. Read the commits since
`5932d0c` for what shipped.

**Files:**
- Modify: `README.md`
- Modify: `CHANGELOG.md`
- Modify: `.claude-plugin/marketplace.json`
- Modify: `plugin/anti-tangent-guard/.claude-plugin/plugin.json`
- Modify: `plugin/anti-tangent-protocol/.claude-plugin/plugin.json`

**Verify:** `go test -race ./... && bash plugin/anti-tangent-guard/evals/run.sh && bash scripts/check-protocol-docs.sh`
