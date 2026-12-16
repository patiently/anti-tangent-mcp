# No matching on free-form text in agent code, without a human override — design

**Status:** approved in brainstorming 2026-12-16.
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
     model wrote.
   - When `agent_code` is absent, `pre.tmpl` asks the reviewer to judge from the spec whether it
     should be set. If so, the reviewer raises `category: other`,
     `criterion: agent_code_undeclared`, `severity: major`. The implementer stops before editing,
     and the controller redispatches with the flag.
2. **Up-front rule.** When `agent_code` is true, `validate_task_spec`'s `implementation_guidance`
   gains a short rule:
   - never match on free-form text from a person or a model;
   - use structured model output instead;
   - a matcher that truly must exist needs a human override, so stop and ask before building it.
3. **Detection (`check_progress` and `validate_completion`).**
   - When `agent_code` is true, `mid.tmpl` and `post.tmpl` include a "Matching on free-form text"
     section.
   - It uses the match definition from the existing boundary rules, moved into one shared template
     block: a comparison, search, tokenisation, or length or shape test whose operand is reply or
     user text, whatever API performs it.
   - The operand must be free-form natural language from a person or a model. Structured fields are
     out of scope, and so is an enum or other structured value a model returned.
   - Only lines the diff adds are judged. With no diff there are no findings.
   - Each instance is reported as `category: text_matching` (a new category),
     `severity: critical`, with
     `criterion: text_matching:<repo-relative path>:<enclosing function or variable>`.
     - `evidence` gives the file and line.
     - `suggestion` gives the model-side alternative. It may note that a case looks like a
       regulated keyword (an SMS opt-out, for example), but there are no built-in exceptions.
4. **Instance ids.**
   - Finding ids are fingerprints of category and criterion (`internal/verdict/identity.go`), and
     the criterion names the instance.
   - One matcher therefore keeps one base id across `check_progress` and `validate_completion`. A
     matcher in another function or file gets a different id.
   - Two matchers in the same function share an id.
   - If the server receives a `text_matching` finding whose criterion lacks the
     `text_matching:<path>:<symbol>` shape, it keeps the finding as critical (it still needs an
     override) and appends one minor server finding, `category: other`,
     `criterion: criterion_malformed`.
5. **Not waivable.**
   - `controller_rulings` never waive a `text_matching` finding. A ruling naming one waives nothing
     for it, and adds one minor server finding, `category: other`,
     `criterion: ruling_not_applicable`.
   - Rulings on every other finding work as today.
   - Both `check_progress` and `validate_completion` envelopes gain `human_override_required`: the
     ids of the open `text_matching` findings.
   - While any id is listed, the verdict is fail, and `next_action` says to fix the matcher, or to
     stop and report the ids for a human override.
6. **Enforcement (`anti-tangent-guard`).** A new `PreToolUse` hook on `Bash`, `check-ship`, with
   its body in `check_ship.py`.
   - **Gated commands.** Commands are split on `;`, `&&`, `||` and `|`, and each part is tokenised
     with `shlex`. A part is gated when it is a `git` invocation whose subcommand is `push` (after
     options such as `-C <dir>`), or `gh pr create`.
   - **Open ids.** For each `session_id` in the main session transcript and its `subagents/`
     transcripts, the hook takes the latest `check_progress` or `validate_completion` result. An id
     that result lists in `human_override_required` is open.
   - **Overrides.** An override is a user turn in the main session transcript, not tool output and
     not model text, matching `allow text-matching <id>: <reason>` with a non-empty reason. It must
     be posted after the id first appeared in any review result. It covers that id's base form (no
     `-n` suffix) and every suffix of it.
   - **Decision.** When every open id has an override, the command is allowed, with one trace line
     per override used. That trace is the audit record. Otherwise it exits 2 and refuses, listing
     each id without an override, its evidence, and the exact line to type.
   - **Kill switch.** `ANTI_TANGENT_TEXT_MATCH_GUARD=0` turns it off.
   - **Failure.** An unreadable or unparseable transcript allows the command, with a trace line,
     like the other guard hooks.
7. **Protocol and stats.**
   - **Protocol text:**
     - `controller.md`: when to set `agent_code`; that `human_override_required` ids go to the
       human and never to a ruling; how to relay them.
     - `implementer.md` §4.2: on `human_override_required`, fix the matcher or stop and report the
       ids with their evidence.
   - **Stats:** events carry `agent_code`. `text_matching` is a counted category, and
     `agent_code_undeclared` a counted criterion.
   - The guard README documents the hook, its kill switch and its limits.

### Data flow

1. The controller sets `agent_code: true` in the brief. If it forgets and the spec reads like agent
   code, `validate_task_spec` returns `agent_code_undeclared`, and the implementer stops before
   editing.
2. The implementer reads the up-front rule in `implementation_guidance` before its first edit.
3. If it writes a matcher anyway, the next `check_progress` (prompted by the guard's progress hook
   every 10 edits) or the `validate_completion` raises `text_matching` with id, say, `f_ab12`,
   listed in `human_override_required`.
4. The implementer either fixes it (a later review no longer raises the finding, so the id closes),
   or stops and reports it.
5. The controller relays the ids and their evidence to the human. The human types
   `allow text-matching f_ab12: <reason>` in the controller's conversation. That can happen
   mid-task: the id stays the same through completion.
6. On `git push` or `gh pr create` (including the one `/review-now finishup` runs), `check-ship`
   allows the command only when every open id has an override.

### Error handling

| Situation | Behaviour |
|---|---|
| Ruling names a `text_matching` id | Waives nothing for it; adds `ruling_not_applicable` (minor). |
| `agent_code` absent and not needed | No section, no finding; today's behaviour. |
| `agent_code` not a boolean | Call rejected with a validation error. |
| No diff (only `final_files`) | No `text_matching` findings. |
| Malformed `text_matching` criterion | Finding kept as critical; adds `criterion_malformed` (minor). |
| Reviewer names the same matcher differently on a later call | The id changes, so the push is refused and the human is asked again. It fails safe. |
| Override in model text, tool output, `SendMessage` content, a handover prompt, or before the id existed | Does not count. |
| Override with an empty reason | Does not count. |
| Override for an id that is no longer open | Ignored. |
| Unreadable transcript | Allowed, with a trace line. |
| Push the hook cannot see (a script, another terminal or session) | Not gated; documented limit. |
| Agent forges a user turn by editing its transcript file | Not defended; documented limit. |

### Testing

- **Golden files:**
  - `pre.tmpl`: with and without `agent_code`; the `agent_code_undeclared` instruction appears only
    when the flag is absent.
  - `mid.tmpl` and `post.tmpl`: with `agent_code: true`, showing the shared match definition and
    the criterion format. Without it, the output is byte-identical to `v0.33.0`'s for the same
    input.
- **Implementation guidance:** the rule is present only when `agent_code` is true.
- **Handlers** (fake reviewer):
  - `text_matching` findings from `check_progress` and `validate_completion` land in
    `human_override_required` with verdict fail;
  - the same criterion gives the same base id from both tools, and a different symbol a different
    id;
  - malformed criterion;
  - rulings on `text_matching` waive nothing, while rulings on other findings still waive;
  - a non-boolean `agent_code` is rejected;
  - a diff-less call gives no findings.
- **Stats:** the new fields and counts.
- **Guard:** `plugin/anti-tangent-guard/hooks/check_ship_test.py`, run in CI beside the existing
  hook tests, with fixture transcripts covering every row of the acceptance criteria.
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
- **The override is a message the human types,** verified in the transcript.
  - A repo allowlist file was rejected: the agent can write it.
  - An environment variable was rejected: a session restart per override.
- **No built-in exceptions.** Regulated keywords also need the override, so every deliberate
  matcher has a human-approved record.
- **One id per matcher,** using `path:symbol` in the criterion, so an override covers exactly what
  the human approved, and a renamed instance asks again.
- **Early steering:** the up-front rule plus the mid-task check, so a matcher surfaces before
  commits pile up on it.

## Goal / Acceptance criteria

**Goal:** In tasks declared as agent code, code that matches on free-form text from a person or a
model is flagged at `check_progress` and `validate_completion` as a critical that no controller
ruling can waive. A guard hook refuses `git push` and `gh pr create` while such a finding is open
without an override the human typed.

**Acceptance criteria:**

- `validate_task_spec` accepts an optional boolean `agent_code`, stores it on the session, and
  rejects a non-boolean value with a validation error.
- When `agent_code` is absent, `pre.tmpl` instructs the reviewer to raise `category: other`,
  `criterion: agent_code_undeclared`, `severity: major` for a spec whose code builds model input or
  acts on what a person or model wrote. When `agent_code` is present, the instruction is absent.
  Golden files cover both.
- When `agent_code` is true, `implementation_guidance` contains the no-text-matching rule; when it
  is false or absent, it does not.
- The match definition used by `boundary_rules` lives in one shared template block, used by the
  boundary rules and the new section. Rendered boundary-rules prompts are byte-identical to
  `v0.33.0`'s for the same input.
- With `agent_code` true, `mid.tmpl` and `post.tmpl` render a "Matching on free-form text" section
  that tells the reviewer to:
  - judge only lines the diff adds;
  - exclude structured fields and structured model output;
  - report each instance as `category: text_matching`, `severity: critical`,
    `criterion: text_matching:<repo-relative path>:<enclosing function or variable>`, with the
    model-side alternative in `suggestion`.

  Without `agent_code`, both prompts are byte-identical to `v0.33.0`'s for the same input. Golden
  files cover both.
- `check_progress` and `validate_completion` envelopes list the base ids of open `text_matching`
  findings in `human_override_required`. While it is non-empty, the verdict is fail and
  `next_action` says to fix, or stop and report for a human override.
- A `text_matching` finding with the same criterion has the same base id from `check_progress` and
  `validate_completion`; one with a different path or symbol has a different id.
- A `text_matching` finding whose criterion is not of the form `text_matching:<path>:<symbol>`
  stays critical, stays in `human_override_required`, and adds one minor `criterion_malformed`
  finding per call.
- A controller ruling naming a `text_matching` id waives nothing for it and adds one minor
  `ruling_not_applicable` finding. Rulings on other findings still waive as before.
- A call without a diff produces no `text_matching` finding.
- Stats events carry `agent_code`. `text_matching` is a counted category, and
  `agent_code_undeclared` a counted criterion.
- `plugin/anti-tangent-guard` registers a `PreToolUse` hook on `Bash` (`check-ship`), tested by
  `plugin/anti-tangent-guard/hooks/check_ship_test.py`, which CI runs. The test asserts:
  - **Refuse** `git push`, with the id and the exact override line in the message, when an id is
    open and has no override.
  - **Allow, with a trace line,** for a real user turn
    `allow text-matching <id>: <reason>` posted after the id first appeared.
  - **Refuse** when the override text appears only in an assistant message, a tool result,
    `SendMessage` content, or before the id first appeared, or when the reason is empty.
  - **Allow** a repeat `<id>-2` under an override for `<id>`.
  - **Refuse** when another id is open, naming it.
  - **Allow** when the latest review result for that session no longer lists the id.
  - **Refuse** when the id is open only in a `subagents/` transcript.
  - **Gate** `git push`, `git -C d push`, `cd x && git push` and `gh pr create`; **do not gate**
    `git pushx`, `echo git push`, `git log` and `gh pr view`.
  - **Allow, with a trace line,** for an unreadable transcript.
  - **Allow** with `ANTI_TANGENT_TEXT_MATCH_GUARD=0`.
- `docs/protocol/controller.md` and `docs/protocol/implementer.md` §4.2 describe `agent_code`,
  `human_override_required` and the override line. Every protocol part stays under 16,000 bytes,
  and `plugin/anti-tangent-protocol/protocol/` is identical to `docs/protocol/`.
- The guard README documents `check-ship`, `ANTI_TANGENT_TEXT_MATCH_GUARD` and the limits: unseen
  pushes, and transcript tampering.
- `CHANGELOG.md` has a `## [0.34.0]` entry.
- `go test -race ./...` passes, and the CI guard test steps pass.

**Non-goals:**

- A write-time hook on `Edit`/`Write`.
- Gating pushes made outside the agent's own Bash calls.
- Defending against transcript tampering.
- Built-in exceptions for regulated keywords.
- Changing what `boundary_rules` or `plan_kind: agent-network` do beyond sharing the match
  definition.
- Recording overrides anywhere but the guard trace.
