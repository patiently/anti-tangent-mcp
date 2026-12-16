# Per-call arguments, review context and attachments for `validate_plan`

This is the detail behind sections 5.6, 5.7 and 5.8 of the anti-tangent protocol's controller
part (`docs/protocol/controller.md`). Those sections keep their headings and a summary; the full
text lives here.

## 5.6 Per-call tool args and partial-response handling

**`max_tokens_override`** (all six reviewer-calling tools — `plan_run_report` makes no reviewer call, so it takes no token budget): optional non-negative int. Replaces `PerTaskMaxTokens` / `PlanMaxTokens` for this call. Clamped to `ANTI_TANGENT_MAX_TOKENS_CEILING` (default 16384); over-ceiling values are clamped and a `minor` finding appended. Negative values rejected with `max_tokens_override must be ≥ 0`.

**`mode`** (`validate_plan` only): optional `"quick"` or `"thorough"` (default `"thorough"`). `"quick"` surfaces only the most-severe findings (at most 3 per scope) and omits stylistic nits. Invalid values rejected with `mode must be "quick" or "thorough"`.

**`partial: true`** envelope field: when the reviewer's output was truncated at its `max_tokens` cap but at least one complete finding could be recovered, the response carries `"partial": true` and the synthetic truncation finding is `severity: minor`. `omitempty` — absent in the common case. If no complete finding survives, the envelope falls back to the legacy `severity: major` truncation marker with no `partial` field.

**Rulings and repeated findings.** A finding's id depends on its scope, category and criterion, not on its evidence. A `controller_rulings` entry on one `parallel_file_overlap`, for example, also waives every later overlap in that plan run, so re-read the evidence each round.

Passing `validate_plan` calls are cached for 3 minutes when the rendered prompt, model, mode, and token budget are identical. Cache hits return `review_ms: 0` and prefix `next_action` with `[cached <=3m]`.

## 5.7 Using review-context features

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

## 5.8 Attaching source files: `context_paths` and `repo_root`

`validate_plan` accepts `context_paths` — a list of **absolute** paths to source files the plan
makes claims about. The server reads each one whole and renders it into the prompt ahead of the
plan (governed by the same `ANTI_TANGENT_PLAN_ROOTS` allowlist as `plan_path`). For attached
files the reviewer verifies claims directly instead of emitting `unverifiable_codebase_claim`,
and emits `contradicted_codebase_claim` (see [`core.md`](../protocol/core.md)) when an attached file refutes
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
earliest `Create:` bullet anywhere in the plan belongs to a later task, unless the modifying task
depends, directly or transitively, on a task that creates it — decided from plan text
alone, so an already-implemented worktree does NOT exempt a genuine ordering bug. The **disk
tier** (needs `repo_root`) only reaches a `Modify:` target that no task creates at all, and
flags it if it also doesn't exist on disk. Either tier emits the same plan-level
`task_order_contradiction` finding.

A `repo_root` the server cannot resolve is not fatal: the disk tier is skipped, the order tier
still runs, and the response carries a minor `criterion: repo_root` finding saying so. It never
changes the verdict — if you see one at gate time, fix the argument and re-run to get the disk
tier, or ignore it and gate on the order tier alone.
