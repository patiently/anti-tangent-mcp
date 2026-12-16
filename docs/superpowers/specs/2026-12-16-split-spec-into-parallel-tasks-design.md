# Split a spec into tiered, parallel tasks — design

**Status:** approved in brainstorming 2026-12-16; corrected the same day after a review against the
code.
**Ships from:** `version/0.35.0` (minor).
**Base commit:** `5932d0c` (v0.33.0). "Unchanged" below means unchanged from that commit.
**Built in parallel:** `version/0.34.0` (text-matching guard) edits some of the same files; see
"Relation to 0.34.0".

## Problem

Every spec runs as one implementer, nearly always on Opus. To get the work split into tasks that run
in parallel on cheaper models, Patrick has to ask for it by hand before implementation starts.
Nothing shows what is running or how the pieces depend on each other: the UI lists running
subagents only.

The pieces for a multi-task run already exist: `validate_plan`, `plan_run_id`, `task_index`,
`plan_run_report`. The sandbox protocol says "one implementer subagent per spec" and skips
`validate_plan`, so they go unused.

From the 2026-12-10 baseline:

- About 89% of tasks run on Opus.
- Each extra task costs about 60 seconds of review plus a handoff, so splitting small work loses.
- Specs with 3–4 criteria have a median of 16–31 added lines; specs with 7–8 criteria, 180–190.

Two facts in the code stand in the way of parallel tasks:

- **The guard cannot tell parallel tasks apart.** `check-task-complete` gives a task everything after
  its `in_progress` as its window. With two tasks in progress, B's passing envelope closes A.
- **The guard cannot see a background implementer's report.** It reads envelopes from `tool_result`
  blocks only. Claude Code delivers a background subagent's report as a `<task-notification>` user
  message or a `queued_command` attachment, so a correctly finished parallel task reads as one that
  never validated.

## Design

### Components

1. **Implementation outline (spec, optional).** A spec may carry `## Implementation outline` just
   before Goal / Acceptance criteria. It lists the parts, their order, and the acceptance criteria
   each part owns. It is a proposal: the controller may change it after reading the code.
   `authoring.md` defines it.
2. **Split decision (controller).** `controller.md` gets a "Splitting a spec" section. At the start
   of implementation, after reading the code, the controller splits only when both hold:
   - **The work has parts that can be built and checked separately:** disjoint files, or a layer
     another part depends on.
   - **The spec pays for it:** it has 6 or more acceptance criteria, or one part qualifies for a
     lower tier than the rest.

   Otherwise the spec is one task, as today. Either way the controller tells the human the decision
   and the reason in one line.
3. **Plan file (when split).** `docs/superpowers/specs/<the spec's date and topic>-plan.md`, beside
   the spec. It holds:
   - first, the criterion → task mapping;
   - the comment-policy pointer line `validate_plan` already requires (`authoring.md` §3.9);
   - one `### Task N:` block per part in the §3.1 shape (Goal, Acceptance criteria, Non-goals,
     Context, Files), plus the two headers below.

   ```markdown
   **Depends on:** Task 1, Task 3
   **Tier:** standard — follows the pattern in `hooks/check_task_stop_test.py`
   ```

   Every spec criterion is owned by exactly one task. A task may add criteria of its own; none of the
   spec's may be dropped. `**Depends on:**` is `none` or a list of tasks. `**Tier:**` is `cheap`,
   `standard` or `frontier`, with a reason when below frontier.
4. **Plan parser (`internal/planparser`).** `RawTask` gains the two headers. Both are read like
   `**Kind:**`: case-insensitive label, optional list bullet, first match outside fenced code.
   - **`**Depends on:**`** is `none`, or a comma-separated list whose items are `Task N` or a bare
     `N`. An item in any other form is kept as an unresolved reference. Repeats collapse.
   - **`**Tier:**`**'s first word** is the tier, after removing backticks and trailing punctuation;
     the rest of the line is the reason. Any other first word is kept as an unknown tier.
   - An absent or empty `**Depends on:**` means no dependencies. An absent or empty `**Tier:**`
     means frontier.
5. **Deterministic plan findings (`validate_plan`).** Computed by the server with no reviewer call,
   beside the Create/Modify check (`file_consistency.go`), and joined to the result at the same point,
   so a truncated review keeps them and a `controller_rulings` entry can waive them. Each is one
   plan-level finding per call (`category: other`, `severity: major`) whose `evidence` has one line
   per instance, naming tasks by the numbers in their headings.

   | `criterion` | Raised when |
   |---|---|
   | `depends_on_unknown` | a `Depends on:` item is not `Task N` or `N`, names the task itself, names no task in the plan, or names a number that several headings carry |
   | `depends_on_cycle` | two or more tasks depend on each other, directly or transitively; the line names the tasks in the cycle |
   | `parallel_file_overlap` | two tasks list the same path under `**Files:**` and neither depends on the other, directly or transitively |
   | `tier_invalid` | a `Tier:` value's first word is not `cheap`, `standard` or `frontier` |

   - **Paths** come from `planparser.ListedPaths`, which reads every labelled bullet, so `./a.go`,
     `a.go:57-70` and `a.go` are one path. Paths that parser skips (patterns, and a bare name after a
     path with a directory) are not compared.
   - **When the checks run.** The overlap check applies only to a plan in which at least one task has
     a `Depends on:` or `Tier:` header. In such a plan a task without `Depends on:` depends on
     nothing, so the check covers it. A plan with neither header anywhere never promised that its
     tasks run in parallel, and its findings do not change.
   - A reference already reported as unknown adds no dependency.
   - **Order check.** A task may depend on one that appears later in the file. The existing
     `task_order_contradiction` check compares file order, so it must not fire when the modifying task
     depends, directly or transitively, on the task that creates the path.
6. **`spec_path` (`validate_plan`).** A new optional argument, the absolute path of the spec the plan
   implements.
   - The server reads it by `plan_path`'s rules: `ANTI_TANGENT_PLAN_ROOTS`, the secret gate, control
     characters. Its size counts toward the plan payload cap with the plan and `project_knowledge`.
     A path that cannot be read, and a file with no text, fail the call with an error naming
     `spec_path`. A spec that breaks the cap returns the existing too-large response,
     with the spec's size among the parts it lists.
   - The spec is rendered only in the prompts that make plan-level findings (`plan.tmpl` and
     `plan_findings_only.tmpl`), in a fence longer than any backtick run inside it and labelled as
     data. It comes after the `## What to evaluate` heading, so the prefix shared with the chunk
     prompts does not change. `splitPlanPrompt` splits at the last line that starts with that heading,
     so a spec containing such a line must not move the split.
   - When any acceptance criterion of the spec has no owning task, the prompt asks for one
     plan-level finding: `category: missing_acceptance_criterion`,
     `criterion: spec_criterion_unowned`, `severity: major`, with one `evidence` line quoting each
     unowned criterion. One finding, because an id comes from category and criterion: separate ones
     would share an id, and quick mode caps plan-level findings at three.
   - A round on a known `plan_run_id` whose spec content differs from the earlier round's, including
     a spec added or left out, reviews the whole plan again.
   - The call's log line gains `spec_bytes`.
7. **Tier rule.** The rule gains one below-frontier case: a plan task whose work follows an existing
   pattern in the repository, which its Context names. Examples: docs and protocol text, a CHANGELOG
   entry, golden-file regeneration, a test file mirroring another, wiring a field through.
   - Such a task may be **cheap** when it is small (at most 4 acceptance criteria), else
     **standard**, unless it meets the COMPLEX bar.
   - Review and CodeRabbit fix rounds stay cheap as today. Everything else stays frontier.
   - `controller.md` states the rule for people. The reviewer's copy moves to one shared template
     block used by `pre.tmpl` and the plan prompts. `pre.tmpl` must carry the new case: its current
     text tells the reviewer that cheap is for fix rounds only, so every cheap plan task would draw
     `tier_underprovisioned` and its implementer would stop.
   - In `plan.tmpl` and `plan_tasks_chunk.tmpl`, when a task under review declares `cheap` or
     `standard`, the prompt lists those tasks with their tiers and the rule. The reviewer may raise
     `tier_underprovisioned` on one (`category: other`, `severity: major`, in that task's findings),
     naming the tier it needs.
   - `redispatch_tier` stays the safety net and does not change.
8. **Dispatch in waves (controller).** A wave is every task whose dependencies are done.
   - The controller dispatches a wave as parallel `Agent` calls in one message. Each prompt carries
     the full §4.2 clause, `dispatch_tier`, `plan_run_id`, `task_index` and "commit only your Files".
   - All tasks share the spec's worktree, branch and index. Each commits only its own Files, by
     pathspec: `git add -- <its Files> && git commit -m "…" -- <its Files>`. The pathspec on the
     commit matters: a bare `git commit` would also take whatever another task has staged.
   - `**Files:**` lists only what the task writes, whatever the bullet's label, because every listed
     path counts as an overlap.
   - The full test suite runs after each wave, before the next.
9. **Task list.** The controller mirrors the run in the host's task list:
   - one entry per plan task, with `addBlockedBy` from `Depends on:`;
   - a gate entry "Full test suite and integration check", blocked by every task;
   - a gate entry "`/review-now finishup`", blocked by the first gate.

   An unsplit spec gets the same list with one task. A task entry is `in_progress` from dispatch
   until the controller accepts its envelope. Its `owner` is the subagent's name; its metadata holds
   `tier`, `model`, `files` and, once reported, `anti_tangent_session_id`.
10. **Guard (`check-task-complete`).** When a session id is stored for the closing task, only that
    session's signals count.
    - **The stored id** is metadata `anti_tangent_session_id` on the closing `TaskUpdate`. If that
      call carries none, it is the latest value set by an earlier `TaskCreate` or `TaskUpdate` for
      that task id anywhere in the transcript; a `null` there clears it. A `TaskCreate` is matched to
      its task id through its result, `Task #<id> created successfully`. A value that is not a
      non-empty string counts as none.
    - **With an id,** within the window the hook uses today:
      - a pass signal counts only when its `session_id:` (for a direct call, its input) equals the
        id, and the last such signal gives the verdict;
      - an envelope also counts when it arrives in a background subagent's report: a `user` entry
        with string content and `origin.kind: task-notification`, or an `attachment` of type
        `queued_command` with `attachment.origin.kind: task-notification`, whose text is
        `attachment.prompt`. The same text in an ordinary message does not count;
      - the comment scan and the no-session rule look only at that session's calls;
      - with no matching signal, the close is blocked, and the message names the expected id and says
        to correct the metadata if the task was redispatched. This is a fifth block condition. It
        applies whether or not the window shows a protocol task: a stored id says a review is owed.
    - **Without an id,** the hook behaves exactly as today, background reports included.
    - `ANTI_TANGENT_COMPLETION_GUARD=0` turns the new block off with the rest of the completion gate.
11. **Report and outcome (controller).** `plan_run_report` runs at the end. A split run's pull
    request body carries the existing `anti-tangent-plan-run: <plan_run_id>` line and no
    `anti-tangent-session:` lines. `/review-now` reads one session line and gives every finding to
    task 1, so until it reads the plan-run line the controller records a split run's outcome itself,
    by `plan_run_id`, with one `implementer_models` entry per task. The server needs no change:
    `record_review_outcome` already accepts both.
12. **Protocol text.**
    - **`controller.md`** gets the split rule, the plan file's shape, waves, the task list, the tier
      extension, and what to do when a wave goes wrong. To make room, the detail of §5.6, §5.7 and
      §5.8 moves to a new `docs/team-setup/plan-review-args.md`. Each section keeps its heading, a
      short summary and a link, an absolute GitHub URL because the plugin bundles only
      `docs/protocol/`.
    - **`authoring.md`** gets `Depends on:`, `Tier:` and the Implementation outline. To make room,
      the detail of "Write-time comment guard" is cut to a pointer to the guard's README, which
      already covers it.
    - **`cycle.md`** §7.1 (stages 2 and 3) and §7.2 stop saying that a spec never has parallel
      writers; they point to "Splitting a spec".
    - **`core.md`** §1's "Two workflows" says a spec-driven run may be split into a plan run. The file
      is 60 bytes under the cap, so the edit must not make it longer.
    - **`outcome.md`** says which line a split run's pull request carries and who records it.
    - The protocol skill's `SKILL.md` stops describing a spec-driven run as always one implementer
      with no plan.
    - `scripts/check-protocol-docs.sh` checks that the heading "Splitting a spec" appears exactly
      once across the parts.

### Relation to 0.34.0

0.34.0 merges first: the release workflow takes the next minor from `VERSION`, so 0.35.0 cannot be
released before it. This branch then merges `main` and resolves the overlap. Both versions edit
`controller.md`, `core.md`, `check-task-complete`, the guard README, `handlers.go`, `prompts.go`,
`pre.tmpl` and its golden files, `ci.yml`, `check-protocol-docs.sh`, the plugin manifests,
`marketplace.json`, `README.md` and `CHANGELOG.md`.

- 0.34.0 adds 1,514 bytes to `controller.md`, so this branch keeps that file at or under 14,400 bytes
  before the merge, which leaves it under 16,000 after.
- Versions are chosen to sit above 0.34.0's: `anti-tangent-guard` 0.10.0, `anti-tangent-protocol`
  0.9.0, marketplace 0.16.0.
- 0.34.0 reads the session id of the last qualifying envelope to look up human overrides. With a
  stored id, that envelope is already the matching one, so the two rules combine without a change.

### Data flow

1. The controller reads the spec, its outline if there is one, and the code. It decides whether to
   split and says why.
2. If it splits, it writes the plan file and calls `validate_plan` with `plan_path`, `spec_path` and
   `repo_root` until it passes, then commits the plan.
3. It creates the task list entries.
4. It dispatches wave 1 in one message and marks those entries `in_progress` with an owner.
5. Each implementer runs `validate_task_spec` → `check_progress` → `validate_completion`, commits
   only its Files, and reports the envelope.
6. The controller checks the envelope, writes `anti_tangent_session_id` to the entry's metadata, and
   marks it `completed`. The guard checks the close against that id.
7. After each wave the full test suite runs, then the next wave starts.
8. The integration entry: the suite, and the combined diff against the spec's criteria.
9. `plan_run_report`, then `/review-now finishup`, which opens the pull request with the
   `anti-tangent-plan-run:` line.

### Error handling

| Situation | Behaviour |
|---|---|
| `parallel_file_overlap` | Add a dependency between the two tasks, or merge them. |
| An implementer needs a file outside its Files | It stops and reports. The controller extends its Files if no parallel task holds that file; otherwise it waits, or redispatches after the other task. |
| A test or build fails in files the implementer does not own | Another task may be mid-edit, so it does not fix them. It runs its tests in a throwaway worktree of `HEAD` with only its own changes applied, submits that output as test evidence, and reports the failure. |
| Concurrent commits | Each commits by pathspec. Git's index lock makes one fail; that one retries. |
| `redispatch_tier` on one task | Redispatch that task alone, one tier up. Its dependents stay blocked; the rest of the wave continues. |
| The suite fails after a wave | Attribute the failure by the failing task's files and redispatch that task with it, at the same tier. If it cannot be attributed, stop and ask the human. |
| A spec criterion no task owns | `validate_plan` flags it. Assign it before dispatch. |
| `Depends on:` missing on a task | No dependencies; the overlap check still applies when the plan uses either header. |
| `Tier:` missing on a task | Frontier. |
| `spec_path` unreadable, refused or empty | The call fails with an error naming `spec_path`. |
| Unsplit spec | One task, no plan file, no `validate_plan`. The task list has that task and the two gates. |
| Guard: no stored id | Today's window rule. |
| Guard: an id with no matching signal | Block, naming the expected id. |

### Testing

Go tests run under `go test -race ./...` with no network access.

- **Parser:** every `Depends on:` and `Tier:` form in component 4, including missing, empty, fenced
  and unresolvable values.
- **Deterministic findings,** against a fake reviewer that counts its calls: each row of the
  component 5 table, the cases that must not fire, and a truncated review that keeps them.
- **Golden files:** plan prompts with `spec_path` and with tiered tasks; `pre.tmpl` with `cheap` and
  `standard`. Every existing plan golden file, and every `pre.tmpl` golden file without a tier below
  frontier, stays byte-identical.
- **Guard:** a new `plugin/anti-tangent-guard/hooks/check_task_complete_test.py`, run by CI, drives
  the real hook with built transcripts. Nothing like it exists today: the hook is covered by
  `evals/run.sh`, whose cases must pass unedited.
- **Protocol:** the size, bundle and `check-protocol-docs.sh` checks.

### Downstream: claude-sandbox

Not built in this repository. When the sandbox moves to this version:

1. **`/review-now`** (`claude-commands/review-now.md` §6e and its ledger module) records by the
   `anti-tangent-plan-run:` line. It gives each finding to the task whose `**Files:**` lists the
   finding's file, falling back to the lowest task index.
2. **`claude-commands/brainstorm.md`** writes the optional Implementation outline and drops "One
   subagent builds the whole spec; do not split it per step".
3. **The managed CLAUDE.md block in `sandbox-entrypoint.sh`** points at "Splitting a spec" instead of
   saying "one implementer subagent per spec" and telling controllers to skip `validate_plan`.

### Measuring success

Measured two weeks after release. These are not acceptance criteria, because tests cannot produce
them.

- Most specs with 6 or more criteria are split.
- Split specs use fewer tokens and less time from dispatch to pull request than single-implementer
  runs of similar size.
- Some split tasks run below frontier, and at most 20% of split tasks are escalated.
- The scorecard's major-escape rate by tier does not rise.
- Nobody has to ask for a split by hand.

## Decisions

- **Split only when it pays.** Always splitting loses on small specs, where each task's review and
  handoff cost more than the work. Splitting only on request is today's problem.
- **The spec proposes, the controller settles.** A controller-only split wastes what brainstorming
  learned. A spec-only split is made before anyone has read the code closely enough.
- **Disjoint files in one worktree.** A worktree per task needs merge machinery. Running tasks one
  after another gives up the time saved.
- **The task list holds the plan tasks and two gates.** Tasks alone hide the steps where integration
  fails. An entry per criterion is noise.
- **Lower tiers for work that follows a pattern.** The 0.33.0 rule would put every split task on
  frontier. A free choice has no data behind it.
- **Protocol, server and guard together.** Protocol alone leaves the guard's cross-task hole. A
  `split_spec` tool would contradict "the controller settles" and add a reviewer call.
- **The overlap check needs one of the new headers.** Without that condition, every existing
  sequential plan that edits one file twice would draw a new major.
- **Background reports count only with a stored id.** The id is what makes that text attributable to
  a task. Accepting reports without one would widen today's rule and let any report close any task.

## Implementation outline

A proposal; the controller settles it after reading the code.

1. Plan parser, deterministic findings, `spec_path`, the tier rule and the plan prompts.
2. Guard hook, its test and CI step.
3. Protocol text and bundle.
4. README, plugin versions and CHANGELOG, after 1–3.

## Goal / Acceptance criteria

**Goal:** A controller can split a spec into tiered tasks with declared dependencies, have
`validate_plan` check that split, run independent tasks in parallel, and close each one only on its
own session's passing review.

**Acceptance criteria:**

1. `planparser.SplitTasks` returns each task's dependencies and tier.
   - `Depends on:` is read as `none`, `Task 2`, `Task 1, Task 3` and `1, 3`; missing or empty means
     no dependencies; an item in any other form is returned as unresolved.
   - `Tier:` is read as each of `cheap`, `standard` and `frontier`, with and without a reason;
     missing or empty means frontier; any other first word is returned as unknown.
   - Headers inside fenced code are ignored.
2. `validate_plan` returns the plan-level major `depends_on_unknown` for an item that names no task in
   the plan, the task itself, a number several headings carry, or nothing parseable; and
   `depends_on_cycle` for a direct and for a transitive cycle.
3. `validate_plan` returns the plan-level major `parallel_file_overlap`, naming both tasks and the
   path, when two tasks without a dependency between them list the same path, including as `./a.go`
   against `a.go:57-70`. It does not when one depends on the other, directly or transitively. No
   `task_order_contradiction` is raised for a path created by a later-placed task that the modifying
   task depends on, directly or transitively.
4. `validate_plan` returns the plan-level major `tier_invalid` for an unknown tier, naming the task
   and the value.
5. The findings in criteria 2–4 add no reviewer call (a counting fake reviewer sees the same number of
   calls as for the same plan without the defect), survive a truncated review, and are waived by a
   `controller_rulings` entry on their id.
6. A plan with neither header in any task, sent without `spec_path`, gives the same findings and
   byte-identical prompts as `5932d0c`: the existing plan golden files do not change, and a plan whose
   tasks share a file draws no `parallel_file_overlap`.
7. `validate_plan` accepts `spec_path`.
   - With it, the single-call and findings-only prompts contain the spec and the
     `spec_criterion_unowned` instruction, and the chunk prompts do not. Golden files cover both, and
     the prefix shared by the findings-only and chunk prompts stays byte-identical, also for a spec
     with a line reading `## What to evaluate`.
   - A relative, unreadable, out-of-roots or empty `spec_path` fails the call with an error naming
     `spec_path`. A spec that takes the payload over the plan cap returns the too-large response, which states the spec's size.
   - A round on a known `plan_run_id` with a changed spec reviews every task again; with an unchanged
     plan and spec it makes no reviewer call.
8. The tier rule shown to reviewers is one shared template block that includes the pattern-following
   case. `pre.tmpl` renders it for `cheap` and `standard`; the single-call and chunk plan prompts
   render it, with the tasks and their tiers, only when a task under review declares `cheap` or
   `standard`, and ask for `tier_underprovisioned` in that task's findings. Golden files cover each,
   and `pre.tmpl` without a tier, or with `frontier`, is unchanged.
9. With `anti_tangent_session_id` S1 stored for a task, `check-task-complete`:
   - allows the close on a passing S1 envelope, delivered as a `tool_result`, as a `user`
     task-notification, or as a `queued_command` task-notification;
   - blocks when only a passing S2 envelope is in the window, and the message names S1, including for a
     task with no other sign of being a protocol task;
   - blocks when S1's last verdict is `fail`, even with a later passing S2 envelope;
   - blocks when S1's envelope appears only in an ordinary user message.
10. The stored id is read from the closing `TaskUpdate`, else from the latest earlier `TaskUpdate` or
    `TaskCreate` for that task. A later value replaces an earlier one, `null` clears it, and another
    task's id is never used.
11. With no stored id, `check-task-complete` behaves as at `5932d0c`: every existing case in
    `guard-evals.json` passes unedited, and a passing envelope in a task-notification alone does not
    count.
12. `check_task_complete_test.py` covers criteria 9–11 and CI runs it. The guard README lists five
    block conditions, with no remaining text that counts four, and its "Window scoping" describes the
    stored id and background reports.
13. `controller.md` has a "Splitting a spec" section with the split rule, the plan file's shape,
    waves, the task list and the wave-failure rules, and its tier section has the pattern-following
    case. `core.md` §1, `cycle.md`, `outcome.md` and `SKILL.md` agree with it, and the dispatch text
    commits by pathspec.
14. `authoring.md` defines `Depends on:`, `Tier:` and the Implementation outline, and says `**Files:**`
    lists only what the task writes.
15. Every protocol part is under 16,000 bytes and `controller.md` is at most 14,400
    until 0.34.0 is merged in;
    `plugin/anti-tangent-protocol/protocol/` is identical to `docs/protocol/`;
    `scripts/check-protocol-docs.sh` passes and fails when the "Splitting a spec" heading is missing
    or duplicated. `docs/team-setup/plan-review-args.md` holds the detail moved out of §5.6–§5.8.
16. `README.md` documents `spec_path`, the two task headers and the four findings. The guard and
    protocol manifests and their marketplace entries carry matching versions, 0.10.0 and 0.9.0, and
    the marketplace is 0.16.0.
17. `CHANGELOG.md` has a `## [0.35.0]` entry with an "Integrators (claude-sandbox)" note listing the
    three downstream changes.
18. `go test -race ./...` and the guard steps of `ci.yml` pass.

**Non-goals:**

- A worktree per task, or merge machinery.
- A server tool that writes the breakdown.
- Changing the tier rule's default from frontier.
- Task-list entries per acceptance criterion.
- Returning the parsed dependencies or tiers in `validate_plan`'s response.
- The claude-sandbox changes.
- Changing `VERSION`: the release workflow bumps it.
