# No matching on free-form text in agent code, without a human override — design

**Status:** approved in brainstorming 2026-12-16; revised the same day after a review against the
code, with five design changes Patrick approved. Amended during review: only a same-title session
opened with `agent_code: true` replaces an older one (Patrick's ruling).
**Ships from:** `version/0.34.0` (minor).

## Problem

When agents write code for LLM agents, they reach for word lists and regular expressions to catch
what a person or a model meant: `re.search(r"\b(not interested|stop|no thanks)\b", reply)`. People
phrase the same intent in countless ways, so the list never covers them. The right fix is
model-side: a structured output, a classifier call, or a prompt line.

anti-tangent can already detect this, but in practice it never does. The `boundary_rules` argument
makes the reviewer flag any comparison, search, tokenisation, or length or shape test on reply or
user text. Three things keep it from working:

- **It is opt-in, and nobody opts in.** Between 2026-11-26 and 2026-12-16 there were zero
  `boundary_violation` findings in 2,214 review calls. Single-task sessions never pass
  `boundary_rules`.
- **It is a major finding.** The implementer can argue it away, and a controller ruling can waive
  it. The controller is itself an agent, so no human ever approves.
- **It arrives at completion only.** A long-running implementer can build several commits on a
  matcher before hearing about it.

The MCP server must stay advisory (CLAUDE.md, "What This Repo Is Not"). Actually refusing work has
to happen in the `anti-tangent-guard` plugin.

## Design

### Components

1. **Declaration (`validate_task_spec`).**
   - A new optional boolean argument, `agent_code`, stored on the session (`Session.AgentCode`). The
     controller sets it when the task's code builds model input, or acts on what a person or a
     model wrote. Absent and `false` are different inputs, so the argument is a pointer.
   - When `agent_code` is absent, `pre.tmpl` asks the reviewer to judge from the spec whether it
     should be set. If so, the reviewer raises `category: other`,
     `criterion: agent_code_undeclared`, `severity: major`, and the server prefixes `next_action`
     with: stop before editing and report to the controller, who redispatches with the flag.
   - `agent_code` needs a session. Lightweight `validate_completion` calls have no such argument and
     are never checked; agent code is new logic, so it is never lightweight.
2. **Up-front rule.** When `agent_code` is true, `validate_task_spec`'s `implementation_guidance`
   gains a short rule:
   - never match on free-form text from a person or a model;
   - use structured model output instead;
   - a matcher that truly must exist needs a human override, so stop and ask before building it.
3. **Detection (`check_progress` and `validate_completion`).**
   - `check_progress` gains optional `diff` and `diff_path`, mutually exclusive. `diff_path` follows
     `final_diff_path`'s rules (absolute, under `ANTI_TANGENT_PLAN_ROOTS`, size-capped, empty file
     rejected), and the diff counts toward the payload cap. `changed_files` stays optional and
     unchanged. A diff that was sent renders in `mid.tmpl` whatever `agent_code` is.
   - When `agent_code` is true and the call carries a diff (`diff`/`diff_path`, or
     `final_diff`/`final_diff_path`), `mid.tmpl` and `post.tmpl` include a "Matching on free-form
     text" section.
   - It uses the match definition from the existing boundary rules (the "A match is any
     comparison…" paragraph of `agent_network.tmpl`), moved into one shared template block: a
     comparison, search, tokenisation, or length or shape test whose operand is reply or user text,
     whatever API performs it.
   - The operand must be free-form natural language from a person or a model. Structured fields are
     out of scope, and so is an enum or other structured value a model returned.
   - Only lines the diff adds are judged.
   - Each instance is reported as `category: text_matching` (a new category),
     `severity: critical`, with
     `criterion: text_matching:<repo-relative path>:<enclosing function or variable>`.
     - `evidence` gives the file and line.
     - `suggestion` gives the model-side alternative. It may note that a case looks like a
       regulated keyword (an SMS opt-out, for example), but there are no built-in exceptions.
   - The category enum is kept in lockstep across every schema in `internal/verdict/`, so any
     reviewer can emit the category. The server drops a `text_matching` finding wherever the section
     was not rendered: other tools, `agent_code` not true, or no diff. Where it was rendered, the
     server sets the severity to critical whatever the reviewer sent.
   - A line that breaks both a boundary rule and this rule draws both findings.
4. **Instance ids.**
   - Finding ids are fingerprints of category and criterion (`internal/verdict/identity.go`), and
     the criterion names the instance.
   - One matcher therefore keeps one base id across `check_progress` and `validate_completion`. A
     matcher in another function or file gets a different id. Case is not significant.
   - Two matchers in the same function share a base id.
   - If the server receives a `text_matching` finding whose criterion lacks the
     `text_matching:<path>:<symbol>` shape, it keeps the finding as critical (it still needs an
     override) and appends one minor server finding, `category: other`,
     `criterion: criterion_malformed`.
5. **The open set.** The session stores the base ids of its open `text_matching` findings.
   - `check_progress` only adds to the set.
   - A `validate_completion` that a reviewer answered in full (not truncated or partial) and that
     carried a diff replaces the set with the base ids that review raised.
   - Reviews on one session can overlap. A completion never closes an id that another review raised
     after that completion started.
   - A truncated or partial review adds what it raised and removes nothing. A completion with no
     diff, and any call rejected before review, changes nothing.
   - "Truncated" and "partial" are the server's existing signals: the review hit the reviewer's output
     cap (`Truncated`), or only some of its findings could be recovered (`Partial`). A review with
     neither is complete. Reviewer output that still does not parse after the retry fails the call with
     an error and changes nothing.
   - Every `check_progress` and `validate_completion` envelope of a session with `agent_code: true`,
     rejections included, carries `human_override_required`: the whole current set, sorted, and `[]`
     when it is empty. Every other envelope omits the key, including `session_not_found`, where
     there is no session to read.
   - While the set is non-empty, the verdict is fail, and `next_action` opens by naming the ids and
     saying to fix the matcher, or to stop and report the ids for a human override, and that a fixed
     matcher closes at the next `validate_completion` that carries the complete diff. This prefix
     takes precedence over the redispatch, escalation, resubmit and open-finding prefixes.
   - `summary_block` prints `human_override_required: <ids>` when the set is non-empty: the
     controller reads only the pasted block.
   - An override is not visible to the server. An overridden matcher stays in the set with verdict
     fail; the controller accepts the work when every remaining critical or major finding is an
     overridden `text_matching` one.
6. **Not waivable, and disputed on one ground only.**
   - `controller_rulings` never waive a `text_matching` finding, by its own id or through the
     reviewer's `same_as` naming another ruled finding. A ruling naming a `text_matching` id is
     not stored and not rendered into any prompt, and adds one minor server finding per call,
     `category: other`, `criterion: ruling_not_applicable`.
   - Rulings on every other finding work as today.
   - The new section tells the reviewer that an answer in `finding_responses` settles a
     `text_matching` finding only when it shows the operand is a structured value rather than
     free-form text; any other argument changes nothing.
   - A repeated `text_matching` finding never sets `escalate` or `redispatch_tier`, and its id is
     never in a `next_action` that offers a controller ruling.
7. **Enforcement (`anti-tangent-guard`).** A new `PreToolUse` hook on `Bash`, `check-ship`, with
   its body in `check_ship.py`.
   - **Gated commands.**
     - The command is tokenised with `shlex` before it is split, so a quoted `;` or `&&` is text.
       Parts are separated by the operator tokens `;`, `&`, `&&`, `||`, `|`, parentheses and
       newlines. Leading `VAR=value` words are skipped.
     - A part is gated when it is a `git` invocation whose subcommand is `push`, after global
       options and the values they take (`-C`, `-c`, `--git-dir`, `--work-tree`, `--namespace`), or
       `gh pr create`, with `gh`'s `-R`/`--repo` handled the same way.
     - A command `shlex` cannot tokenise is split without regard to quotes instead, so the gate errs
       toward checking. The command is refused only if an id is open.
   - **Review results.** The hook reads the main session transcript and its `subagents/`
     transcripts; inside a subagent, `transcript_path` is already the parent's. A result counts when
     it is the non-error `tool_result` of an assistant `tool_use` of an anti-tangent tool. When the
     inline content is a pointer to a persisted file, the record's top-level `toolUseResult` is
     read. A result or line that does not parse is skipped, as no information.
   - **Open ids.** An id is open once a `check_progress` or `validate_completion` result lists it
     under `human_override_required`. It closes when a review on the same `session_id`, called after
     that result returned, no longer lists it. A review called earlier may have run before the id was
     raised, so it closes nothing, however late its own result came back.
   - **Superseded sessions.** A session is ignored once a later successful `validate_task_spec` in
     the same transcripts, with the same `task_title` (trimmed) and `agent_code: true`, returned a different `session_id`.
     One without the flag is never checked for text matching, so it replaces nothing.
   - **Overrides.** An override is a message the human submitted in the main session transcript. It
     is one of these two records, and nothing else:
     - `type: "user"` with `origin.kind: "human"`, `promptSource` one of `typed`, `queued` or
       `suggestion_accepted`, and neither `isMeta`, `isCompactSummary` nor `isSidechain` set;
     - `type: "attachment"` whose `attachment` has `type: "queued_command"`,
       `commandMode: "prompt"` and `origin.kind: "human"`: a message typed while the agent was
       working.

     One whole line of the message, trimmed, must read `allow text-matching <id>: <reason>` with a
     non-empty reason. Its timestamp must be later than the first review result that listed the id.
     It covers that id's base form (no `-n` suffix) and every suffix of it.
   - **Order.** "Later" and "first" compare record `timestamp`s; line order means nothing across files.
     One call is later than another only when it was made after the other's result came back. An
     unknown time never closes an id, replaces a session or makes an override count.
   - **Decision.** When every open id has an override, the command is allowed, with one trace line
     per override used: the id and the reason, with control characters and the field separator
     removed and the reason cut to 200 characters. Otherwise it exits 2 and refuses, listing each id
     without an override, the evidence from the latest finding with that base id, and the exact line
     to type. The trace file rotates, so the transcript is the durable record.
   - **Kill switch.** `ANTI_TANGENT_TEXT_MATCH_GUARD=0` turns it off.
   - **Failure.** A missing or unreadable main transcript allows the command, with a trace line,
     like the other guard hooks. An unreadable `subagents/` file is skipped, with a trace line.
8. **Protocol and stats.**
   - **Protocol text:**
     - `controller.md`: when to set `agent_code`; that `human_override_required` ids go to the
       human and never to a ruling; how to relay them; when work with an overridden id is accepted;
       and the minimum server version, 0.34.0, since an older server rejects the argument.
     - `implementer.md` §4.2: pass `agent_code` from the brief; stop on `agent_code_undeclared`;
       on an `agent_code` task, send `check_progress` a diff and `validate_completion` a complete
       diff, not `final_files` alone; on `human_override_required`, fix the matcher or stop and
       report the ids with their evidence.
     - `implementer.md` has 132 bytes of headroom. Make room by condensing the `mktemp` and
       pathspec rationale in step 3 of the clause, moving the reasons to a page under
       `docs/team-setup/`; every instruction stays in the clause.
     - `scripts/check-protocol-docs.sh` requires `agent_code` and `human_override_required` in the
       §4.2 clause, as it does for the tier terms.
   - **Stats:** `validate_task_spec`, `check_progress` and `validate_completion` events carry
     `agent_code`, omitted unless true. `text_matching` is a counted category, and
     `agent_code_undeclared` a counted criterion.
   - The guard README documents the hook, its kill switch and its limits. The plugin manifests, the
     marketplace entry, `README.md` and CLAUDE.md's hook and kill-switch inventory are updated to
     match, with a minor version bump for `anti-tangent-guard` and `anti-tangent-protocol`.

### Data flow

1. The controller sets `agent_code: true` in the brief. If it forgets and the spec reads like agent
   code, `validate_task_spec` returns `agent_code_undeclared`, and the implementer stops before
   editing.
2. The implementer reads the up-front rule in `implementation_guidance` before its first edit.
3. If it writes a matcher anyway, the next `check_progress` that carries a diff (the guard asks for
   one `check_progress` call at ten edits) or the `validate_completion` raises `text_matching` with
   id, say, `f_ab12cd34`, listed in `human_override_required`.
4. The implementer either fixes it (the next complete `validate_completion` with a diff no longer
   raises the finding, so the id closes), or stops and reports it.
5. The controller relays the ids and their evidence to the human. The human types
   `allow text-matching f_ab12cd34: <reason>` in the controller's conversation. That can happen
   mid-task: the id stays the same through completion.
6. On `git push` or `gh pr create` (including the one `/review-now finishup` runs), `check-ship`
   allows the command only when every open id has an override.

### Error handling

| Situation | Behaviour |
|---|---|
| Ruling names a `text_matching` id | Waives nothing for it, is not stored or rendered; adds `ruling_not_applicable` (minor). |
| `agent_code` absent and not needed | No section, no finding; today's behaviour. |
| `agent_code` not a boolean | Call rejected with a validation error. |
| `diff` and `diff_path` both sent | Call rejected with a validation error. |
| No diff (only `changed_files` or `final_files`) | No new `text_matching` findings; ids already open stay open. |
| Truncated review, or a call rejected before review | Ids already open stay open, and are still listed. |
| Malformed `text_matching` criterion | Finding kept as critical; adds `criterion_malformed` (minor). |
| Reviewer names the same matcher differently on a later call | The id changes, so the push is refused and the human is asked again. It fails safe. |
| Task redispatched, or its session expired | The newer session with the same title replaces the old one when it was opened with `agent_code: true`. Until the new one is reviewed, the old ids do not block a push. Without the flag it replaces nothing, and the old ids stay open. |
| Override in model text, tool output, a message from another session or agent, a handover or SDK launch prompt, a compaction summary, or before the id existed | Does not count. |
| Override text the human submitted by accepting a suggested prompt | Counts; documented, since a model may have written the reason. |
| Override with an empty reason | Does not count. |
| Override for an id that is no longer open | Ignored. |
| Unreadable main transcript | Allowed, with a trace line. |
| Push the hook cannot see (a script, `bash -c`, another terminal or session), or a finding recorded in another top-level session (after `/clear`, for example) | Not gated; documented limit. |
| Completion diff that leaves the matcher's file out | Closes the id; documented limit. |
| Agent forges a user turn by editing its transcript file | Not defended; documented limit. |
| A Claude Code version that records human turns differently | Overrides stop counting, so the push is refused; documented, with the kill switch. |

### Testing

- **Golden files:**
  - `pre.tmpl`: `agent_code` absent, false and true; the `agent_code_undeclared` instruction appears
    only when the flag is absent.
  - `mid.tmpl` and `post.tmpl`: with `agent_code: true` and a diff, showing the shared match
    definition and the criterion format. Without `agent_code`, and for `mid.tmpl` without a diff,
    the output is byte-identical to `v0.33.0`'s for the same input.
- **Implementation guidance:** the rule is present only when `agent_code` is true.
- **Handlers** (fake reviewer): every handler behaviour in the acceptance criteria. A non-boolean
  `agent_code` is rejected by the SDK before the handler runs, so that test goes through the
  in-memory client.
- **Stats:** the new fields and counts.
- **Guard:** `plugin/anti-tangent-guard/hooks/check_ship_test.py`, run in CI as its own
  `python-suites` step beside the existing hook tests, with fixture transcripts covering every row
  of the acceptance criteria. Fixtures are synthetic and use the real record shapes.
- **Replay** (paid, optional, maintainer-run, not an acceptance criterion): about 10 private-repo
  diffs with matchers on user text, plus 10 structured-field controls, through
  `validate_completion` with `agent_code: true`. Bar: at least 8 of 10 flagged, at most 1 of 10
  controls flagged. The fixtures stay local.

### Measuring success

Two weeks after release; not acceptance criteria.

| Metric | Target |
|---|---|
| Agent-code tasks with `agent_code` set | ≥ 90% |
| `text_matching` findings fixed rather than overridden | majority |
| Pushes refused by `check-ship` | tracked |
| Overrides used, with reasons | tracked from the guard trace |

## Decisions

- **Detect with the reviewer, refuse at ship time.**
  - A stop gate was rejected: it would deadlock the implementer's ask for an override, unless it
    trusted a "stopping to ask" phrase the agent writes itself.
  - Write-time refusal was rejected: a model call per edit, judging a fragment without its context,
    and a regex hook would be the banned pattern itself.
  - Server-only was rejected: the server must stay advisory, so nothing would stop a push.
- **The caller declares agent code** (`agent_code`), backed by the reviewer's
  `agent_code_undeclared` check.
  - Server rules on paths or imports were rejected: they are a word list.
  - Always-on was set aside for precision.
- **The override is a message the human submits,** verified in the transcript.
  - A repo allowlist file was rejected: the agent can write it.
  - An environment variable was rejected: a session restart per override.
  - An accepted prompt suggestion counts: the human submitted it, and refusing it would look like a
    bug.
- **No built-in exceptions.** Regulated keywords also need the override, so every deliberate
  matcher has a human-approved record.
- **One id per matcher,** using `path:symbol` in the criterion, so an override covers exactly what
  the human approved, and a renamed instance asks again.
- **Early steering:** the up-front rule plus the mid-task check, so a matcher surfaces before
  commits pile up on it. `check_progress` takes a diff for this: judging whole files would flag
  matchers that predate the task.
- **The server keeps the open set.** "Open when the latest result lists it" was rejected: a later
  call about other files, a truncated review or a rejected call would close an id by accident.
- **A newer session with the same title and `agent_code: true` replaces the old one,** so the human is not asked to
  override a matcher from an abandoned attempt. The cost, accepted: the old ids stop blocking before
  the new session has been reviewed. Replacement by any same-title session was dropped in review: one
  opened without the flag is never checked, so it would clear the ids for good.
- **A dispute can only show the operand is structured.** No disputes at all was rejected: it would
  make the human override the reviewer's false positives too.

## Goal / Acceptance criteria

**Goal:** In tasks declared as agent code, code that matches on free-form text from a person or a
model is flagged at `check_progress` and `validate_completion` as a critical that no controller
ruling can waive. A guard hook refuses `git push` and `gh pr create` while such a finding is open
without an override the human submitted.

**Acceptance criteria:**

- `validate_task_spec` accepts an optional boolean `agent_code`, stores it on the session, and
  rejects a non-boolean value with a validation error.
- When `agent_code` is absent, `pre.tmpl` instructs the reviewer to raise `category: other`,
  `criterion: agent_code_undeclared`, `severity: major` for a spec whose code builds model input or
  acts on what a person or model wrote. When `agent_code` is true or false, the instruction is
  absent. Golden files cover absent, true and false. A response carrying that finding has a
  `next_action` that opens by saying to stop before editing and report to the controller.
- When `agent_code` is true, `implementation_guidance` contains the no-text-matching rule; when it
  is false or absent, it does not.
- The match definition used by `boundary_rules` lives in one shared template block, used by the
  boundary rules and the new section. Boundary-rules prompts are byte-identical to `v0.33.0`'s for
  the same input in the mid, post and plan templates, and in the pre template when `agent_code` is
  `false`.
- `check_progress` accepts an optional `diff` or `diff_path`, rejects both together, applies
  `final_diff_path`'s path rules to `diff_path`, counts the diff toward the payload cap, and renders
  it in the prompt.
- With `agent_code` true and a diff on the call, `mid.tmpl` and `post.tmpl` render a "Matching on
  free-form text" section that tells the reviewer to:
  - judge only lines the diff adds;
  - exclude structured fields and structured model output;
  - report each instance as `category: text_matching`, `severity: critical`,
    `criterion: text_matching:<repo-relative path>:<enclosing function or variable>`, with the
    model-side alternative in `suggestion`;
  - accept an answer to such a finding only when it shows the operand is a structured value.

  Without `agent_code`, and for `mid.tmpl` without a diff, both prompts are byte-identical to
  `v0.33.0`'s for the same input. Golden files cover both.
- A `text_matching` finding the reviewer returns is dropped when the section was not rendered
  (`agent_code` not true, no diff, or another tool), and otherwise set to critical whatever severity
  the reviewer gave it.
- The session keeps the base ids of open `text_matching` findings. `check_progress` only adds to
  them; a complete, non-partial `validate_completion` review with a diff replaces them; a truncated
  or partial review only adds; a completion with no diff and a call rejected before review change
  nothing.
- Every `check_progress` and `validate_completion` envelope of a live session with `agent_code` true
  lists those ids in `human_override_required`, `[]` when there are none, rejections included. Other
  envelopes omit the key. While the list is non-empty, the verdict is fail, `next_action` opens with
  the ids and says to fix, or stop and report for a human override, and `summary_block` carries a
  `human_override_required:` line.
- A `text_matching` finding with the same criterion has the same base id from `check_progress` and
  `validate_completion`; one with a different path or symbol has a different id.
- A `text_matching` finding whose criterion is not of the form `text_matching:<path>:<symbol>`
  stays critical, stays in `human_override_required`, and adds one minor `criterion_malformed`
  finding per call.
- A controller ruling naming a `text_matching` id waives nothing for it, is neither stored nor
  rendered into a later prompt, and adds one minor `ruling_not_applicable` finding. A ruling on
  another finding does not waive a `text_matching` finding whose `same_as` names it. Rulings on
  other findings still waive as before.
- A `text_matching` finding repeated after an answer sets neither `escalate` nor `redispatch_tier`.
- A call without a diff produces no `text_matching` finding.
- `validate_task_spec`, `check_progress` and `validate_completion` stats events carry `agent_code`,
  omitted unless true. `text_matching` is a counted category, and `agent_code_undeclared` a counted
  criterion.
- `plugin/anti-tangent-guard` registers a `PreToolUse` hook on `Bash` (`check-ship`), tested by
  `plugin/anti-tangent-guard/hooks/check_ship_test.py`, which CI runs. The test asserts:
  - **Refuse** `git push`, with the id, its evidence and the exact override line in the message,
    when an id is open and has no override.
  - **Allow, with a trace line** carrying the id and the reason, for
    `allow text-matching <id>: <reason>` posted after the id first appeared, as each accepted record
    shape: a user turn with `promptSource` `typed`, `queued` or `suggestion_accepted`, and a
    `queued_command` attachment.
  - **Refuse** when the override text appears only in an assistant message, a tool result, a message
    from another session or agent, an SDK launch prompt, a subagent transcript, an `isMeta` turn or
    a compaction summary, or before the id first appeared, or inside a longer line, or when the
    reason is empty.
  - **Allow** a repeat `<id>-2` under an override for `<id>`, and an override typed as `<id>-2` for
    `<id>`.
  - **Refuse** when another id is open, naming it.
  - **Allow** when a review for that session, called after the id was listed, has the key and no longer
    lists the id; **refuse** when that review was called before the id was listed.
  - **Refuse** when a later result for that session lacks the key.
  - **Refuse** when the id is open only in a `subagents/` transcript.
  - **Allow** when a later successful `validate_task_spec` with the same `task_title` and
    `agent_code: true` opened another session; **refuse** when its title differs, or when it left
    `agent_code` out or passed false.
  - **Refuse** when the result that lists the id is stored as a persisted-output pointer with the
    full text in `toolUseResult`.
  - **Gate** `git push`, `git -C d push`, `cd x && git push`, `A=b git push`, a `git push` on its
    own line, and `gh pr create`; **do not gate** `git pushx`, `echo git push`,
    `git commit -m "a; git push"`, `git log` and `gh pr view`.
  - **Allow, with a trace line,** for an unreadable main transcript.
  - **Allow** with `ANTI_TANGENT_TEXT_MATCH_GUARD=0`.
- `docs/protocol/controller.md` and `docs/protocol/implementer.md` §4.2 describe `agent_code`,
  `human_override_required` and the override line, and `scripts/check-protocol-docs.sh` checks the
  first two in the §4.2 clause. Every protocol part stays under 16,000 bytes, and
  `plugin/anti-tangent-protocol/protocol/` is identical to `docs/protocol/`.
- The guard README documents `check-ship`, `ANTI_TANGENT_TEXT_MATCH_GUARD` and the limits: unseen
  pushes, findings from another top-level session, an incomplete completion diff, the gap while a
  replacement session is unreviewed, accepted suggestions, reliance on Claude Code's transcript
  fields, and transcript tampering.
- The `anti-tangent-guard` and `anti-tangent-protocol` manifests and the marketplace entry carry
  matching bumped versions, and the guard's description, `README.md` and CLAUDE.md name the new hook
  and its kill switch.
- `CHANGELOG.md` has a `## [0.34.0]` entry.
- `go test -race ./...` passes, and the CI guard test steps pass.

**Non-goals:**

- A write-time hook on `Edit`/`Write`.
- Gating pushes made outside the agent's own Bash calls.
- Defending against transcript tampering.
- Built-in exceptions for regulated keywords.
- Changing what `boundary_rules` or `plan_kind: agent-network` do beyond sharing the match
  definition.
- Recording overrides anywhere but the guard trace and the transcript.
- `agent_code` on lightweight `validate_completion` calls.
- Changing `VERSION`: the release workflow bumps it.
