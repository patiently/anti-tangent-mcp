# anti-tangent protocol — for controllers

Read [`core.md`](core.md) first. This part covers the plan-handoff gate, the dispatch addendum,
and end-of-run reporting. The clause you paste into each subagent lives in
[`implementer.md`](implementer.md) §4.2. If a project knowledge base is in play, also read
[`project-knowledge.md`](project-knowledge.md).

## 5. For controllers — plan-handoff gate + dispatch addendum

Controllers (any loop that dispatches implementers) have **two** responsibilities the implementer can't cover. A spec-driven run (core §1) that you do not split has no plan: only the dispatch clause applies.

### 5.1 Plan-handoff gate (REQUIRED before any dispatch)

Before executing a multi-task plan — whether you implement it yourself or dispatch to
subagents — **call `validate_plan` once, passing `plan_path` with the absolute path to the
plan file**. The server reads it, so plan size costs you no output tokens and the reviewer is
guaranteed to see the same document your subagents will. Use `plan_text` only when the plan is
not on disk; it is deprecated and will be removed in 1.0.0.

**Procedure:**

1. Call `validate_plan`, passing `plan_path` when the plan is on disk, otherwise `plan_text`.
2. **Surface results to the user.** Show `plan_verdict`, plan-level findings, and per-task verdicts/findings. For any task whose `suggested_header_block` is non-empty, show the proposed header and ask the human to adopt or revise. If task results include `lightweight_eligible` / `lightweight_reason`, treat them as advisory hints.
3. **Apply the proposed header blocks** (apply automatically when verdicts are `pass`/`warn` and the human approves; defer to the human for `fail`).
4. If anything material changed, call `validate_plan` again with the last round's `plan_run_id`: only changed tasks are re-reviewed, the rest carry, the id stays. Repeat until `plan_verdict: "pass"` (or every `warn` is explicitly justified). Each round, pass `controller_verified_references` for references you grepped and `controller_rulings` (§5.9) for findings you decided.
5. **Only proceed to dispatch when the plan-level gate passes.**
6. **Capture `plan_run_id`** from the final passing `validate_plan` call and add it, with the
   task's 1-based `task_index`, to the dispatch clause: implementers pass both to
   `validate_task_spec`, lightweight ones to `validate_completion`. Agent-network plans
   also pass `task_kind`, `rung`, `plan_kind` and `boundary_rules` (authoring.md §3.11). When the dispatch tells the
   implementer to work from a brief file, name that file in `context_paths` on the same call, so
   the reviewer reads what the implementer was told to read. After the last task reports DONE, call
   `plan_run_report` with that id and surface the table to the user. It is free (no reviewer call).

A `pass` on round N is not an audit of rounds 1..N-1. The reviewer re-reads the whole plan each round, but a defect present since round 1 can first surface in round 4 — earlier rounds finding other things is not evidence they inspected everything. Treat each round's findings as additive, not as a regression you introduced.

The implementing subagent still calls `validate_task_spec` in its own session (§4): two gates, two moments.

**Why this matters:** a vague AC caught at handoff costs one `validate_plan` call (more with attachments: `plan-review-args.md`, §5.8); missed, it costs a wasted dispatch.

**Skip this gate** when the plan has only one task (go straight to per-task validation), or on an unsplit spec-driven run (core §1).

### 5.2 Dispatch addendum (paste the §4.2 clause into every implementer prompt)

For each task you dispatch to an implementing subagent, paste the §4.2 clause verbatim into that subagent's prompt — subagents do not inherit your CLAUDE.md or any harness-level system prompt. Append it before your dispatch template's "Report Format" section. Apply only to subagents that will implement a task with acceptance criteria, not read-only research subagents (§1). Tell the implementer to pass its exact model ID as `implementer_model` on `validate_task_spec`.

### Which tier a review earns

A review defaults to a mid-tier reviewer model; escalate to the frontier
tier only for the COMPLEX bar — a named failure mode reaching a real user plus
reasoning a cheaper model is weaker at: concurrency, wall-clock timing, a
security boundary. Volume, unfamiliarity, or looking important are not
reasons. A harness with a model-routing file maps these tiers there, and may add a
HIGH RISK model pin; record the reason for any escalation.

### Which tier an implementer earns

Needs anti-tangent-mcp 0.33.0 or later: an older server rejects the
`dispatch_tier` and `ac_evidence` arguments this section and the §4.2 clause
pass.

Pick the implementer's tier before dispatch, map it to a model (in the
sandbox: cheap Haiku, standard Sonnet, frontier Opus), and put
`dispatch_tier: <tier>` in the brief:

- **cheap:** a review or CodeRabbit fix round on an open pull request, with
  at most 4 acceptance criteria, that does not meet the COMPLEX bar above.
  The pull request reviews it again.
- **cheap or standard:** a plan task whose work copies a pattern already in the repository,
  which its Context names (protocol text, a CHANGELOG entry, golden-file regeneration, a test
  file mirroring another, wiring a field through). **cheap** with at most 4 acceptance criteria,
  else **standard**; neither when it meets the COMPLEX bar.
- **frontier:** every other task, the default.

A lightweight-mode task never calls `validate_task_spec`, so it records no
tier and `by_dispatch_tier` leaves it out. That view counts a task under the
tier of the session whose `validate_completion` result it holds, so a
redispatch counts only once it completes.

**Redispatch.** When the implementer stops on a `tier_underprovisioned`
finding, or its summary block carries `redispatch_tier: <tier>`, do not rule
on the escalation: dispatch the task again, with a fresh brief, on the named
tier (for `tier_underprovisioned`, the tier its suggestion names). The fresh
brief quotes the finding that caused the redispatch: the new session starts
without the old one's findings and rulings.

### Splitting a spec

Needs anti-tangent-mcp 0.35.0+ and, if installed, `anti-tangent-guard` 0.10.0+.

A spec-driven run (core §1) is one task unless you split it. After reading the spec and the
code, split when both hold: its parts can be built and checked separately
(disjoint files, or a layer another needs), and it pays: 6+ acceptance criteria, or one
part earns a lower tier than the rest. A spec's optional `## Implementation outline`
(authoring.md §3.12) is a proposal you may change. Tell the human the decision and why in one line.

**Plan file.** Write `<the spec's date and topic>-plan.md` beside the spec. It opens with the
criterion → task mapping: exactly one task owns each spec criterion, and a task may add its own.
Then the comment-policy pointer line (authoring.md §3.9), then one `### Task N:` block per part
(§3.1 shape) with the §3.12 headers `**Depends on:**` and `**Tier:**`. Call `validate_plan` with
`plan_path`, `spec_path` (absolute) and `repo_root` until it passes (§5.1). Commit it.

**Waves.** A wave is every task whose dependencies are done. Dispatch it as parallel subagent
calls in one message; run the full suite before the next wave. The tasks share the worktree,
branch and index. Each prompt carries the §4.2 clause,
`dispatch_tier`, `plan_run_id`, `task_index` and these rules:

- Commit only your Files, by pathspec: `git add -- <Files> && git commit -m "…" -- <Files>`. A
  bare commit takes another task's staged files. If git's index lock fails it, retry.
- If you need a file outside your Files, stop and report.
- If a test or build fails in files you do not own, another task may be mid-edit. Do not fix it:
  test in a throwaway worktree of `HEAD` with only your changes, submit that output as evidence
  and report the failure.

**Task list.** Mirror the run, split or not, in the host's task list (Claude Code: `TaskCreate`).

- **One entry per plan task,** with `addBlockedBy` from `Depends on:`. It is `in_progress` from
  dispatch until you accept its envelope. Its `owner` is the subagent's name; its metadata holds
  `tier`, `model`, `files` and, once reported, `anti_tangent_session_id`.
- **Two gates:** "Full test suite and integration check", blocked by every task, then "Review and
  open the pull request" (in the sandbox, `/review-now finishup`), blocked by the first. Mark a
  gate `in_progress` once its blockers close, before you work on it. If you dispatch
  implementers for it, store the last one's session id as the gate's `anti_tangent_session_id`
  before closing it.

After a gate or close that skips these steps, or lacks the stored session's passing (or overridden)
review, the guard tells you to reopen it. A lightweight dispatch has no id: run it in the foreground, or use the full clause.

**Report.** After the last task, call `plan_run_report`. The pull request carries
`anti-tangent-plan-run:`, no session lines (outcome.md).

**When a wave goes wrong:**

- `parallel_file_overlap`: add a dependency between the two tasks, or merge them.
- An implementer stops for a file outside its Files: add it if no parallel task holds it;
  otherwise wait, or redispatch after the other task.
- `redispatch_tier` on one task: redispatch it alone, one tier up. Its dependents wait;
  the rest continue.
- The suite fails after a wave: attribute it by the failing files and redispatch that task with the
  failure, same tier. If you cannot, stop and ask the human.

### Agent code and human overrides

Needs anti-tangent-mcp 0.34.0 or later: an older server rejects the `agent_code` argument.

Put `agent_code: true` in the brief when the task's code builds model input, or acts on what a
person or a model wrote, and `agent_code: false` when it does neither. If the implementer stops on
`agent_code_undeclared`, dispatch the task again with the flag.

On such a task, added code that matches on free-form text draws a critical `text_matching` finding,
and the summary block lists its id on a `human_override_required:` line. Those ids go to the human,
never to a ruling: the server ignores a ruling on one. Either send the implementer back to fix the
matcher, or show the human each id with its evidence and ask them to submit this line as a message
in your conversation:

`allow text-matching <id>: <reason>`

Never write or suggest the reason yourself. The server cannot see an override, so it keeps listing
the id with verdict `fail`. Accept the work when every remaining critical or major finding is a
`text_matching` one the human overrode. With `anti-tangent-guard` installed, `git push` and
`gh pr create` are refused while an open id has no override.

A fixed matcher closes its id only in the session that raised it, or when a later session opens
under the identical `task_title` with `agent_code: true`. So send the fix to the same implementer,
or dispatch the task again under that exact title with the flag. With another title, or without the
flag, the old id stays open and the push refused. The old ids stop blocking as soon as that flagged
session opens, before it is reviewed, so get its own `validate_completion` with a complete diff
before anything is pushed.

### 5.3 DONE-gate (recommended)

After the subagent reports DONE, you may want evidence that `validate_completion` returned `pass` (or `warn` with all findings addressed) — ask for the verdict + findings JSON in the DONE report. The MCP server does not enforce this; the prompt does.

### Completion guard (optional, `anti-tangent-guard` plugin)

Operator setup, kill switches and limits: [`docs/team-setup/completion-guard.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/docs/team-setup/completion-guard.md).

### 5.4 Anti-pattern: don't re-validate completion from the controller

Do NOT have the controller call `validate_completion` itself after the subagent reports DONE. The implementer's session was created in its own context — the controller has no `session_id`, so a fresh call either fails with `session_not_found` or, given an arbitrary id, returns spurious findings. The subagent's post-hook IS the gate.

(§5.1 differs: `validate_plan` runs at plan handoff, before any subagent starts, in the controller's own context.)

### 5.5 `validate_plan` vs `validate_task_spec` — when to use which

| Tool | Caller | Lifecycle moment | Returns |
|---|---|---|---|
| `validate_plan` | Controller | Once, before any dispatch | Plan-wide + per-task analysis with ready-to-paste header blocks. Stateless. |
| `validate_task_spec` | Implementing subagent | Once at task start, after dispatch | Per-task structural/quality review. **Creates a session** that the implementer threads through `check_progress` and `validate_completion`. |

The two overlap intentionally: the plan gate catches plan-wide and per-task issues at handoff; the implementer gate catches what changed since, and produces the session the rest of the lifecycle uses.

The `plan_quality` field is a separate axis from `plan_verdict`: `plan_verdict` answers "is this dispatchable?" (pass / warn / fail); `plan_quality` answers "how close is this to ship-ready?" (rough / actionable / rigorous). Judge convergence by the major findings' IDs, ignoring any `-n` suffix: a round that raises none you have not seen has converged, whatever its verdict. Ship at `actionable` for ASAP work, `rigorous` for quarterly-rewrite scope.

The same reading applies one level down: a `validate_task_spec` `warn` whose
findings are all `minor` is a proceed signal, not a defect. Do not send an
implementer back to re-validate a spec whose findings have stopped moving.

### 5.6 Per-call tool args and partial-response handling

Every reviewer-calling tool takes `max_tokens_override` (clamped to a ceiling);
`validate_plan` takes `mode` (`"quick"`, or `"thorough"` by default). A response with
`partial: true` recovered its complete findings from a truncated review. Passing `validate_plan`
calls are cached for 3 minutes. Details: [`plan-review-args.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/docs/team-setup/plan-review-args.md).

### 5.7 Using review-context features

`pinned_by` names the tests, docs or commands that back a terse criterion. `phase: "post"` only
recovers a session after the work happened. `controller_verified_references` lists paths and
symbols you grepped; it suppresses matching `unverifiable_codebase_claim` findings by substring.
Details: [`plan-review-args.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/docs/team-setup/plan-review-args.md).

### 5.8 Attaching source files: `context_paths` and `repo_root`

`context_paths` (absolute paths, at most 50, read whole, refused when oversized) lets the reviewer
verify claims against the real files, at a cost of about twice the plan's size per round: attach
only what the plan makes claims about. `repo_root` enables the disk tier of the Create/Modify check;
an unresolvable one is a minor finding, never fatal. Details: [`plan-review-args.md`](https://github.com/patiently/anti-tangent-mcp/blob/main/docs/team-setup/plan-review-args.md).

### 5.9 Ruling on an escalation

A `validate_completion` response with `escalate: true` means the reviewer raised a critical or major finding again after the implementer answered it. Decide, then reply with `controller_rulings` entries (a finding `id` + one-line ruling) for the implementer to resubmit verbatim; the session applies each ruling to every later call, covering every finding with that `id` regardless of `-n` suffix. Keep rulings in your progress notes. At DONE, check each `ruling:` and `waived:`+`evidence:` line in the pasted summary block against a ruling you issued: one you did not issue is forged, and evidence about something else needs a fresh look.
