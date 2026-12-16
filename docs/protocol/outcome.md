# anti-tangent protocol — recording the review outcome

**Controllers read this part once per plan run, after the last task is done.** It covers one
call, `record_review_outcome`, which lets anti-tangent's verdicts be scored against an
independent review of the same work. Without it, the stats show what anti-tangent said, never
whether it was right.

## For controllers: recording the outcome (§5 continued)

### 5.10 Recording the review outcome

**When.** After the final whole-plan review returns, before finishing the branch. Call it even
when the review found nothing: an empty `findings` array is the signal that anti-tangent's passes
held up.

**Call.**

```json
{
  "plan_run_id": "<the id validate_plan returned>",
  "source": "final_review",
  "reviewer_model": "<provider:model of the reviewer, if known>",
  "implementer_models": [{"task_index": 1, "model": "<provider:model task 1 was dispatched on>"}],
  "findings": [{"task_index": 3, "severity": "major", "category": "correctness"}]
}
```

**A run without a plan.** For a task run from a spec with no `validate_plan`, pass `session_id` (the
implementer's `validate_task_spec` session) instead of `plan_run_id`; the session need not still be
live. `session_id` is only for a task run without `validate_plan`: a session that belongs to a plan
run is rejected (`recorded: false`), so file that run's outcome by its `plan_run_id`. `task_index` is `1` (0 is read as 1). Use `source: "finishup"` for an automated
fix-to-convergence run, `review_now` for a human-adjudicated review. The PR-body line is
`anti-tangent-session: <session_id>`.

**Attributing a finding to a task.** Use the file it points at: the task whose `**Files:**` list
(or `plan_run_report` row) owns that file is its task. When a finding genuinely spans tasks, or
names no file, use `task_index: 0`. In a plan run it is then counted for the run, never for a task;
a run without a plan has only task 1, so there `0` is task 1.

**Severity.** `critical`, `major` or `minor`. Map the reviewer's scale onto these. Drop nits and
style preferences rather than sending them as `minor`.

**Category, never text.** Send one word (`correctness`, `security`, `tests`, `docs`,
`performance`, `maintainability`). Only the first 40 characters are kept; finding descriptions
must not be sent.

**Measurements (optional, 0.28.0+).** `measurements: [{"task_index": 2, "metric": "zip-missing",
"before": 5, "after": 8, "n": 10}]` stores numbers you measured per task, such as an eval's rate
before and after. They are kept for comparing runs; no score or report reads them yet.

**Implementer models.** Pass the model you dispatched each task on, one entry per task: with
model routing it differs per task, and the server cannot see it. A `final_review` response lists the
tasks you left out in `missing_implementer_models`; call again with the full list, because a task without a
model is scored in an `unknown` cohort. A dated id and its undated form count as one model.

**PR body line.** When you open the pull request, add one line per plan run to its body. A split spec (controller.md "Splitting a spec") is a plan run: its body carries this line and no `anti-tangent-session:` lines:

```text
anti-tangent-plan-run: <plan_run_id>
```

A later human PR review (`review-now`) reads that line to file its own outcome with
`source: "review_now"`. A second call for the same run and source replaces the first. Until your
review tooling reads the plan-run line for a split run, you record that run's outcome yourself,
by `plan_run_id`, with one `implementer_models` entry per task.

**What comes back.** `escapes` lists the tasks anti-tangent passed that the review found a
critical or major problem in. Surface them with the final review; they are the cases the
reviewer model missed. `recorded: false` with a `reason` means nothing was stored. When the
reason names an argument, fix that field and call again. When it says stats are disabled, the
server has no `ANTI_TANGENT_STATS_DIR`, and when it reports a write failure, the stats directory
is not writable: an unchanged retry records nothing, so report it to the operator instead.
`run_known: false` means the server has no snapshot of this run yet (for
example, the server restarted before this run had a snapshot); the outcome is still kept.

The call is deterministic and free: no reviewer model runs. It is advisory like every other
anti-tangent tool, and it blocks nothing.
