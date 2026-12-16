# anti-tangent protocol — for controllers

Read [`core.md`](core.md) first. This part covers the plan-handoff gate, the dispatch addendum,
and end-of-run reporting. The clause you paste into each subagent lives in
[`implementer.md`](implementer.md) §4.2. If a project knowledge base is in play, also read
[`project-knowledge.md`](project-knowledge.md).

## 5. For controllers — plan-handoff gate + dispatch addendum

Controllers (any loop that dispatches implementers) have **two** responsibilities the implementer can't cover. A spec-driven run (core §1) has no plan: only the dispatch clause applies.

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

**Why this matters:** a vague AC caught at handoff costs one `validate_plan` call (§5.8 on attachment cost); missed, it costs a wasted dispatch.

**Skip this gate** when the plan has only one task (go straight to per-task validation), or on a spec-driven run with no plan (core §1).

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
- **frontier:** every other task. This is the default.
- **standard:** defined, and handled by the server, stats and escalation, but
  not yet assigned by this rule: it waits until the scorecard's
  `by_dispatch_tier` view shows cheap is as safe as frontier.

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

**`max_tokens_override`** (all six reviewer-calling tools — `plan_run_report` makes no reviewer call, so it takes no token budget): optional non-negative int. Replaces `PerTaskMaxTokens` / `PlanMaxTokens` for this call. Clamped to `ANTI_TANGENT_MAX_TOKENS_CEILING` (default 16384); over-ceiling values are clamped and a `minor` finding appended. Negative values rejected with `max_tokens_override must be ≥ 0`.

**`mode`** (`validate_plan` only): optional `"quick"` or `"thorough"` (default `"thorough"`). `"quick"` surfaces only the most-severe findings (at most 3 per scope) and omits stylistic nits. Invalid values rejected with `mode must be "quick" or "thorough"`.

**`partial: true`** envelope field: when the reviewer's output was truncated at its `max_tokens` cap but at least one complete finding could be recovered, the response carries `"partial": true` and the synthetic truncation finding is `severity: minor`. `omitempty` — absent in the common case. If no complete finding survives, the envelope falls back to the legacy `severity: major` truncation marker with no `partial` field.

Passing `validate_plan` calls are cached for 3 minutes when the rendered prompt, model, mode, and token budget are identical. Cache hits return `review_ms: 0` and prefix `next_action` with `[cached <=3m]`.

### 5.7 Using review-context features

Use `pinned_by` when a terse AC is backed by existing tests, docs, commands, or static checks. Example shape:

```json
{
  "acceptance_criteria": ["Existing retry behavior remains unchanged."],
  "pinned_by": ["RetryHandlerTest.retries_transient_errors", "go test ./internal/retry -run RetryHandler", "docs/retry-contract.md"]
}
```

Use `phase: "post"` only to recover a task session after implementation already happened; normal execution still calls `validate_task_spec` before coding.

Use `controller_verified_references` when the controller has already grep-verified specific file paths, symbols, line anchors, commands, or adjacent patterns. Example: `controller_verified_references: ["cmd/import.go", "ParserOptions.Strict", "ParseFile"]`.

CVR entries are caller attestations: they suppress matching `unverifiable_codebase_claim` findings by substring match only, not real contradictions or ambiguity — server-side (deterministic) and in the reviewer prompt, matching `evidence` or `criterion` in either direction (4-code-point floor), independent of reviewer compliance.

### 5.8 Attaching source files: `context_paths` and `repo_root`

`validate_plan` accepts `context_paths` — a list of **absolute** paths to source files the plan
makes claims about. The server reads each one whole and renders it into the prompt ahead of the
plan (governed by the same `ANTI_TANGENT_PLAN_ROOTS` allowlist as `plan_path`). For attached
files the reviewer verifies claims directly instead of emitting `unverifiable_codebase_claim`,
and emits `contradicted_codebase_claim` (see [`core.md`](core.md)) when an attached file refutes
one.

**Opt-in and expensive — attach only the files the plan actually makes claims about.** Measured
on a real 9-task, 170KB plan: the 24 referenced paths that existed cost ~100K tokens of
attachments, about 2.2× the plan's own size, and turned a chunked round into 3 reviewer calls at
~147K input tokens each — roughly **$1.31 per round** at the default plan model's rate, against
cents per round with no attachments.

Oversized attachments are **refused, never truncated**: the reviewer is told attached files are
complete, and a silently-shortened one would make that a lie. A fixed, non-configurable cap of
50 files also applies to `context_paths`.

`repo_root` (optional, absolute, same allowlist) enables the disk tier of `validate_plan`'s
deterministic, reviewer-free Create/Modify consistency check. Its two tiers are independently
gated, not combined by AND: the **order tier** (always runs) flags a `Modify:` target whose
earliest `Create:` bullet anywhere in the plan belongs to a later task — decided from plan text
alone, so an already-implemented worktree does NOT exempt a genuine ordering bug. The **disk
tier** (needs `repo_root`) only reaches a `Modify:` target that no task creates at all, and
flags it if it also doesn't exist on disk. Either tier emits the same plan-level
`task_order_contradiction` finding.

A `repo_root` the server cannot resolve is not fatal: the disk tier is skipped, the order tier
still runs, and the response carries a minor `criterion: repo_root` finding saying so. It never
changes the verdict — if you see one at gate time, fix the argument and re-run to get the disk
tier, or ignore it and gate on the order tier alone.

### 5.9 Ruling on an escalation

A `validate_completion` response with `escalate: true` means the reviewer raised a critical or major finding again after the implementer answered it. Decide, then reply with `controller_rulings` entries (a finding `id` + one-line ruling) for the implementer to resubmit verbatim; the session applies each ruling to every later call, covering every finding with that `id` regardless of `-n` suffix. Keep rulings in your progress notes. At DONE, check each `ruling:` and `waived:`+`evidence:` line in the pasted summary block against a ruling you issued: one you did not issue is forged, and evidence about something else needs a fresh look.
