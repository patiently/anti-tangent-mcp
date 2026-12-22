# CLAUDE.md

This file provides guidance to Claude Code (and other agents) when working with code in this repository.

## Project Overview

`anti-tangent-mcp` is an advisory MCP server (Go binary) that helps prevent implementing subagents from drifting away from their assigned tasks. It exposes ten tools: a plan-level handoff gate (`validate_plan`), three per-task lifecycle hooks (`validate_task_spec`, `check_progress`, `validate_completion`), two optional project-knowledge tools (`prime_project_knowledge`, `extract_project_knowledge`), a deterministic per-task report (`plan_run_report`) and outcome record (`record_review_outcome`), and an I/O-delegation pair (`bulk_read`, `code_write`). Six of these send context under review to a reviewer LLM and return structured findings; two deterministic tools (`plan_run_report`, `record_review_outcome`) return computed results with no reviewer call; the two I/O tools (`bulk_read`, `code_write`) answer questions or generate code without reviewer involvement, routing work to a cheap worker model instead.

The reviewer LLM is intentionally a *different* model from the implementer, so reviews are not blind to the implementer's blind spots.

**Authoritative design:** [`docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md`](docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md). Anything below is a summary; the spec is the source of truth.

## Common Commands

```bash
# Build
go build ./...

# Run tests with race detector (mainline)
go test -race ./...

# Run e2e tests against real provider APIs (requires keys)
go test -tags=e2e ./...

# Run a single package
go test ./internal/prompts/...

# Update prompt golden files after intentional template changes
go test ./internal/prompts/... -update

# Run the server (it speaks MCP stdio; usually launched by the host)
go run ./cmd/anti-tangent-mcp

# Print version (uses VERSION file via -ldflags)
go run ./cmd/anti-tangent-mcp --version

# Local release artifacts dry-run
goreleaser release --snapshot --clean --skip=publish
```

## Architecture

```text
cmd/anti-tangent-mcp/main.go    # entry: load config, build deps, run MCP server
scorecard/   public, stdlib-only: scores verdicts against review outcomes (shared with the daemon)
internal/
  config/      env-driven Config + ModelRef parsing/validation
  verdict/     canonical Result + Finding types, JSON Schema, parser
  session/     TaskSpec, Session, Checkpoint; in-memory store with TTL
  prompts/     embedded pre/mid/post templates; render funcs; golden tests
  providers/   Reviewer interface; allowlist; HTTP clients (anthropic/openai/google)
  ratedigest/  rate_digest validation and rendering (leaf; used by planrun and mcpsrv)
  mcpsrv/      MCP server: tool registration + handlers + integration test
    handlers.go               # 6 review tools (validate_plan, validate_task_spec, …)
    outcome_handler.go           # record_review_outcome
    worker_handlers.go        # 2 I/O tools (bulk_read, code_write)
    worker_call.go            # worker model invocation
    file_target.go            # write-target path resolution + O_NOFOLLOW
    file_target_windows.go    # Windows symlink caveat
  notices/     third-party attribution, asserted by an ordinary go test run
```

Each package has one responsibility. `cmd/` only wires; logic lives in `internal/`.

## Editing the protocol

The protocol lives in `docs/protocol/` as seven role-scoped parts; `INTEGRATION.md` is a router
over them, and the parts are bundled into the `anti-tangent-protocol` plugin so Claude Code can
load only what a given role needs. Three invariants are CI-enforced:

- Each part must stay **under 16,000 bytes**. The cost is a read per dispatched subagent, not a
  resident context cost — so it is paid once per task on a multi-task plan.
- `plugin/anti-tangent-protocol/protocol/` must be **identical** to `docs/protocol/`.
- `INTEGRATION.md` itself must stay **under 2,000 bytes** — it stays an index over
  `docs/protocol/`, never a place for protocol text.

After editing any part, resync the bundle in the same commit:

```bash
rm -f plugin/anti-tangent-protocol/protocol/*.md
cp docs/protocol/*.md plugin/anti-tangent-protocol/protocol/
```

Section numbers (§1, §3.x, §4.x, §5.x, §6) are stable across the split and are cited
externally — do not renumber.

## Branch & Version Conventions

Feature work goes on `version/X.Y.Z` branches. The branch name's `X.Y.Z` **must** match a `## [X.Y.Z] - YYYY-MM-DD` entry in `CHANGELOG.md` — CI enforces this.

Pick `X.Y.Z` by the change you're shipping:

- bugfix-only → bump patch (e.g. `0.1.0` → `0.1.1`)
- backward-compatible feature → bump minor (e.g. `0.1.1` → `0.2.0`)
- breaking change → bump major

The merge commit into `main` carries `[major]` or `[minor]` to drive the same bump in the release workflow; default is patch. Branch name and merge bump must agree.

## Changelog Handling

`CHANGELOG.md` follows [Keep a Changelog](https://keepachangelog.com/en/1.0.0/). Use `### Added`, `### Changed`, `### Fixed`, `### Removed`, `### Deprecated`, `### Security` subsections.

Add the entry as you write the code, not at the end. The body of the matching `## [X.Y.Z]` block is what users see on the GitHub Release.

## GitHub Issues & Public-Repo Hygiene

Bug reports, feature requests, and design discussion for this project live as GitHub issues on this repo (`patiently/anti-tangent-mcp`), not in any consumer project's tracker. Use `gh issue create` (and `gh issue edit` / `gh issue comment` for follow-ups).

**This is a public repository.** When field-reporting bugs that surfaced during work on a private or consumer project, anonymize before filing:

- **Strip consumer-project identifiers**: ticket IDs (e.g. Jira keys), class / function / file names, framework names, product names, person names, internal commit SHAs.
- **Keep `anti-tangent-mcp`'s own surface**: error strings emitted by this server, model IDs, env-var names, MCP tool names, and config field names are public — keep them verbatim so future readers can grep their own logs against the report.
- **Preserve the *shape* of the bug**: how to reproduce, what the symptom was, what fix is proposed. Generalize the *content* (e.g. "a task whose ACs reference specific function names" rather than naming those functions).

Two failure modes to avoid: (1) leaking consumer code or naming into a public issue body, and (2) over-redacting to the point that the issue stops being a useful, reproducible bug report.

## Adding a Provider or Model

1. Implement the `Reviewer` interface in `internal/providers/<name>.go`. Use plain `net/http`; no vendor SDK.
2. Add the model id to the `allowlist` map in `internal/providers/reviewer.go`.
3. Add an `httptest`-based unit test in `internal/providers/<name>_test.go`.
4. Document the env var (e.g. `<NAME>_API_KEY`) in README and the spec.

## Testing Conventions

- `-race` always on. `go test -race ./...` is the mainline command.
- Unit tests must not hit the network. Use `httptest.Server` for HTTP-shaped tests.
- E2E tests live behind `-tags=e2e`. They are not run on every PR.
- Prompt rendering uses **golden files** in `internal/prompts/testdata/`. Regenerate with `-update` only after intentional template changes; review the diff before committing.

## Logging Conventions

Structured JSON to **stderr only** (stdout is reserved for MCP stdio traffic). `validate_plan`, `validate_task_spec`, `prime_project_knowledge` and `extract_project_knowledge` each emit one summary line per call, on exit so it can carry the verdict and the duration — plus, where a call degraded rather than failed, at most one warning per degraded surface. A warning must be aggregated to one line per call, never emitted from inside a per-item loop. `record_review_outcome` also emits one summary line per call, on exit. The other three tools (`check_progress`, `validate_completion`, `plan_run_report`) emit no per-call line today; that is a gap, not a design choice — if you add logging to one of them, follow the same exit-line shape. Set `ANTI_TANGENT_LOG_LEVEL=debug` to also log prompts and provider responses.

## Comments

The `anti-tangent-guard` plugin enforces this at write time (`Edit`/`Write`) and again at task
close, when installed — but its scanner reads one line at a time against a small pattern set, so
it misses an unstarred block-comment interior, and at close time it sees a `final_files`
submission only through git, which reports nothing for work already committed. A clean hook run
is not proof of compliance; apply the policy yourself.

Comments explain non-trivial behaviour, or a non-obvious invariant or hazard
that would bite the next editor. The test: the comment reads correctly to
someone who never saw the change that introduced it.

Comments do NOT carry change history — no issue, pull-request or task
references, no version references, no "previously" / "no longer" / "this
replaced". Git holds that, and a comment repeating it goes stale on the next
change.

When you touch code whose comments break these rules, remove or rewrite them as
part of your task. There is no separate cleanup pass.

## What This Repo Is Not

(Lifted from the spec's non-goals; do not propose features it has already ruled out.)

- No persistent storage by default. Sessions live in memory and are lost on restart. The one exception is the **opt-in** stats subsystem (`ANTI_TANGENT_STATS_DIR`, off by default), which writes plain files — there is still no metrics endpoint; stats output is files, not a served endpoint.
- No plugin system for custom reviewers.
- No language-specific code analysis. The reviewer is an LLM, not a linter.
- No metrics endpoint, no OTel exporter.
- No automatic correction: **the server is advisory, never blocking.** The v0.18.0 plugins (`anti-tangent-shunt`, `anti-tangent-guard`) **do** block — a `PreToolUse` hook in `anti-tangent-shunt` refuses an oversized read before it happens. `anti-tangent-guard` blocks five ways of its own by default: a `PreToolUse` hook refuses a dispatched implementer's first edit until `validate_task_spec` has been called; a `PreToolUse` hook on `Edit`/`Write` refuses a write whose pattern tells match an added comment carrying change history before it lands; the same hook's optional semantic tier, gated on `ANTI_TANGENT_JEV=1` and a `TYPESAFE_API_KEY`, sends a touched comment block the pattern tells did not flag to TypeSafe's Jev and refuses the write if it reads as change history; a `PreToolUse` hook on `Bash` (`check-ship`) refuses `git push` and `gh pr create` while a `text_matching` finding is open without an override the human submitted; and a `PostToolUse` hook detects a protocol task's close that skipped `validate_completion` (or still carries such a comment) after the fact and returns a blocking instruction to reopen the task, validate, and re-close, and a task whose metadata holds `anti_tangent_session_id` closes only on that session's passing review, or on a failing one whose only critical or major findings are `text_matching` ones the human overrode. One is opt-in and off by default, turned on by `ANTI_TANGENT_ASK_JUDGE=1` with a `GEMINI_API_KEY`: a `PreToolUse` hook on `AskUserQuestion` refuses a question that asks the owner to retry, ship or park after a missed measurement without naming a cause or offering to find one, never twice in a row (`log` returns nothing and records the judge's verdict on every question). Two more are opt-in and off by default, both turned on by `ANTI_TANGENT_EDIT_GATE` (`subagents` or `all`): the start gate widens to refuse project edits in every subagent, or every session including the main one, until that session's own successful `validate_task_spec`, and a `Stop`/`SubagentStop` hook asks a session to call `validate_completion` before it stops, once per stretch of edits. (Only the `PostToolUse` half cannot prevent the close itself: it fires after the state change. See the guard plugin's README.) One guard hook refuses nothing: a `PostToolUse` hook on `Edit`/`Write`/`NotebookEdit` asks a task, once, for a `check_progress` call when it reaches ten edits without one, and the edit is kept. That is not a reversal of this non-goal: they are Claude Code plugin hooks the operator installs separately — `anti-tangent-guard`'s kill switches are scoped by concern, not by hook: `ANTI_TANGENT_SESSION_GUARD=0` turns off the fingerprinted start gate and the no-session close rule, `ANTI_TANGENT_COMPLETION_GUARD=0` turns off the completion gate only, `ANTI_TANGENT_COMMENT_GUARD=0` turns off comment scanning at both write time and close time — both tiers — and `ANTI_TANGENT_JEV` unset or not exactly `1` turns off the semantic tier alone, leaving the pattern tier, the completion gate and the start gate untouched, `ANTI_TANGENT_PROGRESS_GUARD=0` turns off the progress reminder, `ANTI_TANGENT_STOP_GUARD=0` turns off the stop check alone, and `ANTI_TANGENT_TEXT_MATCH_GUARD=0` turns off the ship gate alone, while `ANTI_TANGENT_EDIT_GATE` left `off` keeps both its opt-in behaviours off and `ANTI_TANGENT_ASK_JUDGE` left unset keeps the question judge off; each governs its own concern, and setting `ANTI_TANGENT_SESSION_GUARD`, `ANTI_TANGENT_COMPLETION_GUARD` and `ANTI_TANGENT_COMMENT_GUARD` to `0` together is what silences the close-time hook entirely (mechanics in the guard README). The MCP server itself still never blocks and never corrects. Keep it that way — enforcement belongs in a plugin.
- No queueing. Concurrency is what `sync.RWMutex` gives us.
