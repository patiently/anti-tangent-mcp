# anti-tangent-mcp

An advisory MCP server that fights agent drift. Implementing subagents call three lifecycle tools — `validate_task_spec`, `check_progress`, `validate_completion` — and a reviewer LLM (Anthropic, OpenAI, or Google) returns structured findings against the task's acceptance criteria.

The reviewer is intentionally a different model than the implementer, so reviews are not blind to the implementer's blind spots.

## Install

```bash
go install github.com/patiently/anti-tangent-mcp/cmd/anti-tangent-mcp@latest
```

Or grab a pre-built binary from the [releases page](https://github.com/patiently/anti-tangent-mcp/releases). Or pull the container image:

```bash
docker pull ghcr.io/patiently/anti-tangent-mcp:latest
```

### One-shot install via paste-in prompt

If your host is Claude Code or opencode, you can paste the matching prompt below into a fresh session and the agent will fetch the latest release binary, register the MCP, and set up the protocol so it loads **on demand** (Claude Code installs the `anti-tangent-protocol` plugin; opencode wires a slim pointer). Only `core.md` plus the part matching the agent's role loads — not on every call, and only when a task carries a Goal/Acceptance-criteria header, or a controller has just finished a multi-task plan run and needs to call `plan_run_report`. The prompts resolve "latest" from the GitHub API, so they don't need to be edited each release.

These prompts target Linux and macOS. Windows users should follow the manual install above and adapt the steps to their host's MCP config format.

Pick the host you use:

#### Claude Code

````text
Install the latest anti-tangent-mcp release on this Linux/macOS machine and
wire it into Claude Code. Do all of the following, reporting progress after
each step and stopping on any error. NEVER echo the value of any API key in
your reports — redact to `***` whenever a step would otherwise print one.

1. Detect this machine's OS and arch (`uname -s`, `uname -m`). Map to one of
   Linux_x86_64, Linux_arm64, Darwin_x86_64, Darwin_arm64. If the host is
   Windows, stop and tell me to use the manual install instead.
2. Look up the latest release tag from
   https://api.github.com/repos/patiently/anti-tangent-mcp/releases/latest
   (`tag_name` is shaped like `v0.5.0`; strip the leading `v` to get VERSION).
3. Download `anti-tangent-mcp_${VERSION}_${OS}_${ARCH}.tar.gz` from the release
   assets and extract the `anti-tangent-mcp` binary to
   `~/.local/bin/anti-tangent-mcp`. `mkdir -p ~/.local/bin` first; `chmod +x`
   after extraction. Run `~/.local/bin/anti-tangent-mcp --version` and confirm
   it prints VERSION.
4. If `~/.local/bin` is not on my PATH, tell me the one-line export to add to
   my shell profile (do not edit my dotfiles yourself). Continue with the
   absolute path regardless.
5. Register the MCP server at user scope so it applies across all projects:
       claude mcp add anti-tangent ~/.local/bin/anti-tangent-mcp -s user
   Verify with `claude mcp list`.
6. The server needs at least one reviewer key. Ask me which of
   ANTHROPIC_API_KEY / OPENAI_API_KEY / GOOGLE_API_KEY to use. If I want
   Claude Code to inherit it from my shell env, leave the registration as-is
   and remind me to export the variable from my shell profile. Otherwise
   re-register with `-e KEY=VALUE` so the key lives in Claude Code's MCP
   config instead of my shell env. Do not print the value back in any
   subsequent report.
7. Install the anti-tangent-protocol plugin — it carries the drift-protection
   protocol as an on-demand skill. Its one-line description is the only
   always-loaded footprint; only `core.md` plus the part matching the agent's
   role loads, and only when a task has a Goal/Acceptance-criteria header or a
   controller has just finished a plan run. This replaces the old always-inlined
   INTEGRATION.md import (do NOT write INTEGRATION.md into ~/.claude/):
       claude plugin marketplace add patiently/anti-tangent-mcp
       claude plugin install anti-tangent-protocol@anti-tangent-mcp
   Verify with `claude plugin list`. Migration (if I previously installed the
   old way): so the protocol is not double-loaded alongside the plugin, delete
   the old `@`-import of `anti-tangent.md` from `~/.claude/CLAUDE.md` (the line
   under `## Active integrations`, and the heading if it is now empty), and
   delete the `~/.claude/anti-tangent.md` mirror file.
8. Optional: install the bm-scribe companion plugin (available since
   anti-tangent-mcp v0.7.1). It wraps the standard `basic-memory` MCP tools with
   skills that enforce the v0.7.0 project-knowledge layout and the BM v0.21.1
   three-step permalink-canonicalization pattern. Ask me whether to enable it.
   If yes (the marketplace was already added in step 7):
       claude plugin install bm-scribe@anti-tangent-mcp
   Verify with `claude plugin list`. Tell me to set `BM_SCRIBE_PROJECT` (and
   optionally `BM_SCRIBE_USERNAME`) in my shell env before using any of the
   `bm-scribe:*` skills. Skip this step if I say no — the MCP install from
   steps 1-7 is complete and useful without the bm-scribe plugin.

Report: installed version, binary path, `claude mcp list` output (with any
key values redacted), and `claude plugin list` output.
````

#### opencode

````text
Install the latest anti-tangent-mcp release on this Linux/macOS machine and
wire it into opencode. Do all of the following, reporting progress after each
step and stopping on any error. NEVER echo the value of any API key in your
reports — redact to `***` whenever a step would otherwise print one.

1. Detect OS+arch (`uname -s`, `uname -m`). Map to one of Linux_x86_64,
   Linux_arm64, Darwin_x86_64, Darwin_arm64. If the host is Windows, stop
   and tell me to use the manual install instead.
2. Look up the latest release tag from
   https://api.github.com/repos/patiently/anti-tangent-mcp/releases/latest;
   strip the leading `v` from `tag_name` to get VERSION.
3. Download `anti-tangent-mcp_${VERSION}_${OS}_${ARCH}.tar.gz`, extract
   `anti-tangent-mcp` to `~/.local/bin/anti-tangent-mcp` (`mkdir -p
   ~/.local/bin` first, `chmod +x` after), and verify
   `~/.local/bin/anti-tangent-mcp --version` prints VERSION.
4. opencode requires an ABSOLUTE path in MCP `command` and does NOT
   auto-inherit shell env into MCP servers. It does, however, support
   `{env:NAME}` substitution at config-load time (and `{file:path}` for keys
   stored in a separate file). Ask me:
   (a) which of ANTHROPIC_API_KEY / OPENAI_API_KEY / GOOGLE_API_KEY to use,
   AND
   (b) how to wire the value, defaulting to env substitution:
       - `{env:NAME}` (default, recommended): the key stays in my shell
         profile and the JSON only references it by name. Remind me to
         export the variable.
       - `{file:/abs/path}`: the key lives in a separate file. Ask for the
         path and confirm it's outside the opencode config dir if I want it
         git-ignored.
       - Literal value: only if I explicitly opt in. Hold the value in
         memory; never echo it back.
5. `mkdir -p ~/.config/opencode`, then open `~/.config/opencode/opencode.json`.
   If it doesn't exist, create it as
   `{ "$schema": "https://opencode.ai/config.json" }`. Then add or merge an
   `mcp.anti-tangent` entry, preserving any other MCP servers already
   configured. Use the absolute resolved binary path (no `~`) and the chosen
   substitution form for the API key (env substitution shown — replace the
   value with `{file:/abs/path}` or a literal if I picked one of those):
       {
         "mcp": {
           "anti-tangent": {
             "type": "local",
             "command": ["/abs/path/to/anti-tangent-mcp"],
             "environment": {
               "<PROVIDER>_API_KEY": "{env:<PROVIDER>_API_KEY}"
             }
           }
         }
       }
6. Download the protocol for the installed version — the router plus all
   seven role-scoped parts — into a single local directory. An agent reads
   the router, then only the part its role needs. All of it is loaded ON
   DEMAND — none of it is added to `instructions`:
       mkdir -p ~/.config/opencode/anti-tangent-protocol
       BASE=https://raw.githubusercontent.com/patiently/anti-tangent-mcp/v${VERSION}
       curl -fsSL $BASE/INTEGRATION.md \
         -o ~/.config/opencode/anti-tangent-protocol/anti-tangent.md
       for p in core authoring implementer controller outcome cycle project-knowledge; do
         curl -fsSL $BASE/docs/protocol/$p.md \
           -o ~/.config/opencode/anti-tangent-protocol/$p.md
       done
   (overwrite existing files if present.) Then rewrite the router's links so
   they resolve locally: in
   `~/.config/opencode/anti-tangent-protocol/anti-tangent.md`, replace every
   occurrence of `docs/protocol/` with the absolute path to the directory
   you just created, including the trailing slash — e.g.
   `/home/you/.config/opencode/anti-tangent-protocol/` (substitute your
   actual home directory; do not leave `~` unexpanded). Confirm by opening
   the router and checking one link points at a file that exists.
7. opencode has no skill mechanism, so wire only a SLIM POINTER into
   `instructions` (not the full file). Download the pointer template:
       https://raw.githubusercontent.com/patiently/anti-tangent-mcp/v${VERSION}/examples/anti-tangent-pointer.md
   to `~/.config/opencode/anti-tangent-pointer.md`, then replace the token
   `__ANTI_TANGENT_DOC_PATH__` in it with the absolute path to the
   `anti-tangent.md` you downloaded in step 6. Add ONLY the pointer's absolute
   path to opencode's top-level `instructions` array in the same
   `opencode.json` you edited in step 5:
       {
         "instructions": ["/abs/path/to/.config/opencode/anti-tangent-pointer.md"]
       }
   If an `instructions` array is already present, append the pointer path only
   if not already listed. Do NOT add `anti-tangent.md` itself to `instructions`
   — it must stay on-demand. Then verify the substitution actually took before
   continuing: `grep -c __ANTI_TANGENT_DOC_PATH__
   ~/.config/opencode/anti-tangent-pointer.md` must print `0`, and the
   substituted path (the `anti-tangent.md` from step 6) must exist (`test -f`).
   Report both. Migration: if the `instructions` array already lists
   `anti-tangent.md` (the full file, from a prior old-flow install), remove THAT
   entry — the file stays on disk for on-demand reads; only the pointer belongs
   in `instructions`.
8. Tell me to restart opencode so the new MCP entry and `instructions` are
   loaded.

Report: installed version, binary path, and the final `opencode.json` with
every `*_API_KEY` value redacted to `***` before printing.
````

## Configure

Set at least one provider key. The defaults route every hook through Anthropic; override per hook with env vars.

```dotenv
ANTHROPIC_API_KEY=sk-ant-...
OPENAI_API_KEY=sk-...
GOOGLE_API_KEY=...

# Optional per-hook model defaults:
ANTI_TANGENT_PRE_MODEL=anthropic:claude-sonnet-4-6
ANTI_TANGENT_MID_MODEL=anthropic:claude-haiku-4-5-20251001
ANTI_TANGENT_POST_MODEL=anthropic:claude-opus-4-7
ANTI_TANGENT_PLAN_MODEL=anthropic:claude-sonnet-4-6   # validate_plan; defaults to ANTI_TANGENT_PRE_MODEL

# Optional tunables:
ANTI_TANGENT_SESSION_TTL=4h
ANTI_TANGENT_MAX_PAYLOAD_BYTES=204800
ANTI_TANGENT_REQUEST_TIMEOUT=180s
ANTI_TANGENT_LOG_LEVEL=info

# validate_plan file-path input (design 2026-08-31)
# ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES=1048576 # optional override; unset falls back to max(1048576, ANTI_TANGENT_MAX_PAYLOAD_BYTES) — raising the shared cap above raises this too; setting this always wins, even below the shared cap
ANTI_TANGENT_PLAN_ROOTS=                      # OS path-list separator (":" on Unix, ";" on Windows) list of absolute roots; empty = unrestricted
ANTI_TANGENT_SECRET_GATE=on                   # on | names | off — refuse files that look like secrets on every path input (names: by file name only)
ANTI_TANGENT_FILE_DENY_EXTRA=                 # OS path-list separated filepath.Match globs added to the secret gate's name rules; * does not cross /, so deny each depth with its own glob

# validate_plan context_paths attachments (design 2026-09-01)
ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES=131072    # per-file cap for context_paths attachments; oversized files are refused, never truncated
ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES=524288 # cap for the attached set as a whole
# The two are related: a per-file cap above the whole-set cap can never be reached. Setting
# ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES explicitly above ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES
# is a startup error (the raise would achieve nothing); lowering only the payload cap below the
# 131072 default clamps the untouched per-file default down to it, and the server still boots.
# context_paths also caps at 50 files total — fixed, not env-configurable
ANTI_TANGENT_TEST_EVIDENCE_MAX_BYTES=262144   # cap for a test_evidence_path file; the whole file goes to the reviewer vendor on every call

# Output budgets + chunking (v0.1.4+):
ANTI_TANGENT_PER_TASK_MAX_TOKENS=8192    # output cap for the per-task hooks (validate_task_spec / check_progress / validate_completion); default 8192; a truncated per-task review retries once at ANTI_TANGENT_MAX_TOKENS_CEILING when the caller passed no max_tokens_override AND this budget is below the ceiling — set it to the ceiling and there is nothing left to raise, so no retry happens
ANTI_TANGENT_PLAN_MAX_TOKENS=4096        # output cap per reviewer call in validate_plan (single-call and per-chunk); raise if plan validation returns a truncation finding
ANTI_TANGENT_PLAN_TASKS_PER_CHUNK=8      # plans above this task count are reviewed via the chunked path; also the per-chunk size
ANTI_TANGENT_MAX_TOKENS_CEILING=16384    # cap on per-call max_tokens_override; over-ceiling values are clamped and emit a minor clamp finding (v0.3.0+)

# Project knowledge (v0.6.0+ optional integration):
ANTI_TANGENT_KB_STORE=                   # empty (default; bm_commands omitted) or "basic-memory" (only accepted non-empty value); gates bm_commands emission on prime/extract
ANTI_TANGENT_PRIME_MODEL=                # prime_project_knowledge; falls back to ANTI_TANGENT_PLAN_MODEL → ANTI_TANGENT_PRE_MODEL when unset
ANTI_TANGENT_EXTRACT_MODEL=              # extract_project_knowledge; falls back to ANTI_TANGENT_PLAN_MODEL → ANTI_TANGENT_PRE_MODEL when unset
ANTI_TANGENT_PRIME_MAX_TOKENS=4096       # output cap for prime_project_knowledge; raise if a prime call returns a truncation finding
ANTI_TANGENT_EXTRACT_MAX_TOKENS=8192     # output cap for extract_project_knowledge; raise if an extract call returns a truncation finding

# --- I/O delegation (bulk_read / code_write) ---
# bulk_read sends every path's full contents, and code_write sends reference_path's full
# contents, to whichever provider ANTI_TANGENT_WORKER_MODEL names below — see "The 10 tools".
ANTI_TANGENT_WORKER_MODEL=               # optional override; defaults to ANTI_TANGENT_MID_MODEL. Used by bulk_read (q→a translation) and code_write (spec→code generation)
ANTI_TANGENT_WORKER_MAX_TOKENS=4096      # output cap for worker calls; clamped by ANTI_TANGENT_MAX_TOKENS_CEILING

# --- Plugin hooks (anti-tangent-shunt PreToolUse filter) ---
# NOTE: ANTI_TANGENT_SHUNT_MIN_LINES is read by the Claude Code plugin hooks ONLY, never by the server itself.
ANTI_TANGENT_SHUNT_MIN_LINES=350         # threshold file line count; Reads exceeding this are delegated to bulk_read

# --- Plugin hooks (anti-tangent-guard comment scan) ---
# NOTE: ANTI_TANGENT_TICKET_PATTERN is read by the Claude Code plugin hooks ONLY, never by the server itself.
ANTI_TANGENT_TICKET_PATTERN=             # optional regex for your tracker's key shape, e.g. ABC-\d+; no default, so tracker keys go undetected until you set it

# --- Plugin hooks (anti-tangent-guard edit gate and stop check; read by the hooks ONLY) ---
ANTI_TANGENT_EDIT_GATE=off               # off | subagents | all: refuse project edits until the session's own validate_task_spec; also turns on the stop check
# ANTI_TANGENT_EDIT_GATE_EXEMPT=docs/**/*.md  # leave unset for this default; colon-separated globs relative to cwd; set but empty = nothing exempt
ANTI_TANGENT_STOP_GUARD=1                # 0 turns off the stop check alone

# --- Plugin hooks (anti-tangent-guard ship gate; read by the hook ONLY) ---
ANTI_TANGENT_TEXT_MATCH_GUARD=1          # 0 turns off the refusal of git push / gh pr create while a text_matching finding has no human override

# --- Opt-in statistics (off unless ANTI_TANGENT_STATS_DIR is set) ---
# Output directory; enables the subsystem. Files in ANTI_TANGENT_STATS_DIR:
#   events.jsonl          — per-call counts (server-written)
#   rollup.json           — aggregate stats (server-written; machine-readable)
#   summary.md            — latest LLM narrative (server-written)
#   summaries.jsonl       — narrative history (server-written)
#   state.json            — cadence + salt (server-written)
#   codescene-events.jsonl — one CodeScene Code Health record per run reported
#                            to validate_completion (server-written); aggregated
#                            into rollup.json's `codescene` block
#   plan-runs.jsonl        — one row per completed task plus one header line
#                            per run validate_plan mints (no task title), plus
#                            a session-title line per task run without a plan
#                            (keyed by run hash, pruned by written_at),
#                            server-written, ONLY when ANTI_TANGENT_PLAN_LEDGER=1
#                            is also set; the one file in this list that
#                            carries task titles
ANTI_TANGENT_STATS_DIR=
ANTI_TANGENT_STATS_MODEL=            # summarizer model; defaults to ANTI_TANGENT_MID_MODEL
ANTI_TANGENT_STATS_SUMMARY_INTERVAL=24h
ANTI_TANGENT_STATS_SUMMARY_THRESHOLD=50
ANTI_TANGENT_STATS_RETENTION_DAYS=30
ANTI_TANGENT_STATS_MAX_TOKENS=2048   # clamped by ANTI_TANGENT_MAX_TOKENS_CEILING

# CodeScene adoption check. "" (default) = off; "required" makes a
# validate_completion call with no `codescene` argument emit a finding.
ANTI_TANGENT_CODESCENE=
# Persist plan-run rows to plan-runs.jsonl (needs ANTI_TANGENT_STATS_DIR).
# NOTE: unlike other stats files, this one contains task titles.
ANTI_TANGENT_PLAN_LEDGER=0
# Minimum runs a cohort and its baseline each need before scorecard.json's
# regression field can report anything but insufficient_data.
ANTI_TANGENT_SCORECARD_MIN_RUNS=10
```

#### Scorecard

With `ANTI_TANGENT_STATS_DIR` set, the server also writes three content-free files:

- `runs.jsonl`: one line per plan-run task change, carrying the task's verdicts, severity counts and its call log: the latest 32 anti-tangent calls made for the task, each with the model that answered it, plus `calls_dropped` counting any older calls the cap evicted, `categories` (findings per category, summed over the task's `validate_completion` calls), `lines_added` / `lines_removed` (the size of the most recent diff a call sent) and `over_building_ruled` (how many of those calls had an `over_building` finding settled by an answer or a ruling instead of a fix); and a header per run with the configured model per role.
- `outcomes.jsonl`: one line per `record_review_outcome` call.
- `scorecard.json`: escape rate (tasks anti-tangent passed that the independent review found a critical or major problem in), unconfirmed-flag rate, waive rate and cost, by review-model cohort and by anti-tangent tool × model, each rate with its n and 90% interval. `correctness_escape_rate` narrows the escape rate to `correctness` problems; `correctness_flag_recall` is, of the tasks with such a problem, the share where anti-tangent raised a `correctness` finding on any completion call (matched by task, so an upper bound); `lines_added_p50` is the median diff size. Model ids are compared lower-cased and without a trailing date stamp (`-YYYYMMDD` or `-YYYY-MM-DD`). Read `correctness_flag_recall` from `cohorts`, which are keyed by server version: `by_review_model` also counts tasks from versions that could not raise a `correctness` finding. `regression` compares a cohort with the most recent earlier cohort of the same review and implementer models (any earlier cohort when there is none), and stays `insufficient_data` until both have `ANTI_TANGENT_SCORECARD_MIN_RUNS` runs (default 10).

`scorecard.json` also carries `revisit` and `revisit_coverage`. `revisit` lists the signals that fired: a cohort's test-value, test-volume, test-adequacy or unconfirmed-flag rate drifting between a recent 14-day window and the retained tasks before it, or a model first seen within the window. Each drift signal names its cohort, with an optional `source` for `unconfirmed_flags_drift`. `revisit_coverage` lists the comparisons the sample gate refused, so a quiet `revisit` is not read as an all-clear. A drift signal fires when the recent and baseline rates' 90% Wilson intervals do not overlap, and each side needs at least `ANTI_TANGENT_SCORECARD_MIN_RUNS` eligible tasks from two or more runs. Drift signals need baseline data older than the 14-day window, so an `ANTI_TANGENT_STATS_RETENTION_DAYS` of 14 or less disables them; new-model signals still fire. Each model's first-seen time is kept in `first-seen.json` in the stats directory, written apart from `state.json` so the two cannot overwrite each other, and only while holding an OS file lock on `first-seen.json.lock`, an empty file that stays in the stats directory, so processes sharing the directory keep each other's entries. A write that cannot take the lock within a second is skipped until the next scorecard write. The lead line `Cycle review due:` is the first line of `summary.md`, so it appears only once a summary is written.

With `ANTI_TANGENT_PLAN_LEDGER=1`, each session run's title is also recorded in the plan ledger and shown on `/ui/runs`. Without that flag, session runs have no title.

The gnome-topbar daemon renders these at `/ui/runs`.

### Picking a reviewer model

The reviewer LLM should not be the same model as the implementer. Same model + same training data ≈ same blind spots, which defeats the point.

| If your implementer is… | Set `ANTI_TANGENT_*_MODEL` to… |
|---|---|
| Anthropic Claude (Sonnet/Opus) | `openai:gpt-5` and/or `google:gemini-3.1-pro-preview` |
| OpenAI GPT-5 family | `anthropic:claude-sonnet-4-6` and/or `google:gemini-3.1-pro-preview` |
| Google Gemini | `anthropic:claude-sonnet-4-6` and/or `openai:gpt-5` |

The mid-hook (`check_progress`) is called more often — a fast/cheap tier there is fine. The plan-level hook (`validate_plan`) reasons over the whole plan in one shot — give it a strong tier. `ANTI_TANGENT_PLAN_MODEL` falls back to `ANTI_TANGENT_PRE_MODEL` if unset.

### Smoke test

Launch your MCP host with debug logging on and confirm all ten tools — `validate_plan`, `validate_task_spec`, `check_progress`, `validate_completion`, `prime_project_knowledge`, `extract_project_knowledge`, `plan_run_report`, `record_review_outcome`, `bulk_read`, `code_write` — appear in the discovered tool catalog. Server-side configuration errors print to stderr at startup.

### Large plans (chunking)

`validate_plan` automatically chunks plans with more than `ANTI_TANGENT_PLAN_TASKS_PER_CHUNK` tasks (default 8). Internally the server makes one Pass-1 reviewer call for cross-cutting `plan_findings` plus `ceil(n/N)` per-task chunks, each carrying the full plan as context. The merged `PlanResult` is identical in shape to the single-call path — callers see no difference. Operators with very dense per-task content (long `**Goal:**` / `**Acceptance criteria:**` blocks) can lower `ANTI_TANGENT_PLAN_TASKS_PER_CHUNK` to reduce per-chunk output size, or raise `ANTI_TANGENT_PLAN_MAX_TOKENS` if their reviewer model supports it. Worst-case wall-clock for a 25-task plan is ~5 sequential calls.

### Per-call tool args (v0.3.0+)

All six tools accept an optional `max_tokens_override` non-negative int — replaces the configured default (`PerTaskMaxTokens`, `PlanMaxTokens`, `PrimeMaxTokens`, or `ExtractMaxTokens`) for this call only. Zero or unset uses the configured default; positive values up to `ANTI_TANGENT_MAX_TOKENS_CEILING` are used directly; over-ceiling values are clamped to the ceiling and emit a `minor` clamp finding. Negative values are rejected at the handler boundary with `max_tokens_override must be ≥ 0`. Use when you know one specific call needs a larger reviewer budget without changing global config.

`validate_plan` additionally accepts an optional `mode` arg of `"quick"` or `"thorough"` (default `"thorough"`). `"quick"` instructs the reviewer to surface only the most-severe findings (at most 3 per scope) — useful for small ASAP plans where you don't want round-after-round of stylistic refinement.

`validate_plan` scales its default output budget by task count when no `max_tokens_override` is supplied. If reviewer output still truncates before any usable analysis, the response is a `warn` with a `major` truncation finding and retry guidance naming `max_tokens_override`, `ANTI_TANGENT_PLAN_MAX_TOKENS`, and `ANTI_TANGENT_MAX_TOKENS_CEILING`.

Task-level `unverifiable_codebase_claim` findings leave the findings and are returned in the response's `codebase_reference_checklist` field, one entry per affected task (v0.27.0+; earlier versions appended them as one plan-level finding). The checklist is a list of references to pre-flight, not a finding: it does not count toward the verdict or toward `noise_cluster`, and no ruling is needed for it. If those claims are all the reviewer raised, `plan_verdict` is `pass` and `plan_quality` lands at `actionable` (or stays at `rigorous` when the reviewer already emitted that); callers should still pre-flight the references before dispatch. A path a task lists in its own `**Files:**` section is not a claim: a claim whose evidence names only such paths, and nothing beyond the words for touching a file, is left off the checklist. One that also names a symbol, another path or a convention stays on it.

**Rounds (v0.27.0+).** `validate_plan` accepts `plan_run_id`, the id an earlier round returned. A task is unchanged when its heading and body are byte-identical to the earlier round's; unchanged tasks keep their results and are not sent to the reviewer. That holds only for a task the earlier round stored a result for: a round after a truncated one, or on a run with no stored review, reviews such tasks again. The plan-level pass runs again only when the plan text or another input of the round, such as the spec, changed, and is shown the earlier plan-level findings so it drops what the edit resolved and keeps the id of what still holds. `controller_rulings` and `controller_verified_references` are applied to carried results as well, so adding a ruling costs no reviewer call. Changing `project_knowledge`, `mode`, the model, the spec or the attached files reviews every task again under the same id. An unknown or expired id names no run, so the call is treated as one that passed none: it gets a full review under a new run, or is answered from the three-minute pass cache, and either way carries a minor `plan_run_id` finding naming the run the response belongs to. Omit the argument to review the whole plan, unless the pass cache holds an identical passing result from the last three minutes. Callers that pass no id, or one that names no live run, keep the three-minute pass cache.

As of v0.4.0, `validate_plan` task results may include `lightweight_eligible` and `lightweight_reason`. These are advisory controller hints for trivial mechanical tasks that may use the lightweight protocol; they do not change the server-side lifecycle hooks.

**Agent-network mode (v0.28.0+).** A plan that declares `**Plan kind:** agent-network` above its first task, and tasks that declare `**Kind:** experiment` and `**Rung:** <rung>`, are reviewed for work that belongs to the model rather than to code: a criterion demanding that model behaviour hold in every run, an experiment without a measured keep-or-revert protocol, and a fix on the wrong rung of the fix ladder. `validate_plan` accepts `boundary_rules` (at most 20 entries of at most 1000 characters): your project's rules for what code may do with reply and user text, which the reviewer checks every task against, reporting a breach as `boundary_violation`. Each task result carries the server-set `task_kind`, `rung` and `plan_kind`, and an experiment is never `lightweight_eligible`. The plan run stores the kinds and the rules, so the per-task calls attached to it review in the same mode. Format and worked example: [`docs/protocol/authoring.md`](docs/protocol/authoring.md) §3.11.

**Splitting a spec (v0.35.0+).** `validate_plan` accepts `spec_path`, the absolute path of the spec the plan implements, which the server reads (under `ANTI_TANGENT_PLAN_ROOTS` when set; a relative, unreadable, out-of-roots or empty file fails the call). The single-call and plan-level prompts carry the spec's text and raise a major `spec_criterion_unowned` for a spec criterion no task owns; the per-task chunk prompts do not carry it. The spec's bytes count toward `ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES`, and a changed spec reviews every task again on a round that passes `plan_run_id`. Two optional task headers let a controller run tasks in parallel waves: `**Depends on:**` (`none`, or `Task 1, Task 3`) and `**Tier:**` (`cheap`, `standard` or `frontier`, then a reason below frontier); format in [`docs/protocol/authoring.md`](docs/protocol/authoring.md) §3.12 and the controller's side in `controller.md` "Splitting a spec". When any task has either header (an empty one counts), the server checks them with no reviewer call and reports each problem as a major `other` finding keyed by its criterion: `depends_on_unknown` (a dependency naming no task in the plan), `depends_on_cycle`, `parallel_file_overlap` (two tasks with no dependency path between them list the same file under `**Files:**`) and `tier_invalid` (a `**Tier:**` value that does not start with cheap, standard or frontier). A finding's id ignores its evidence, so a ruling on one also waives later instances of the same criterion in that run: re-read the evidence each round. A plan with neither header is not checked, and `task_order_contradiction` is no longer raised when the modifying task depends on a later-placed task that creates the path. The reviewer's tier rule lets a task that follows a repository pattern named in its Context run below frontier: `cheap` with at most 4 acceptance criteria, else `standard`, never for work that meets the COMPLEX bar.

Identical passing `validate_plan` calls are cached in memory for 3 minutes. The cache identity includes the rendered prompt, model, mode, and token budget; cache hits return `review_ms: 0` and preserve the original `next_action` behind a `[cached <=3m]` prefix.

### `validate_task_spec` arguments

In addition to the existing `task_title` / `goal` / `acceptance_criteria` / `non_goals` / `context` fields:

- `pinned_by` (optional, v0.3.3+): existing tests, docs, commands, or static checks that pin referenced behavior. The reviewer treats these as caller-supplied anchors, not independently verified codebase facts.
- `controller_verified_references` (optional, v0.4.0+): paths, symbols, line anchors, commands, or adjacent patterns that the controller already verified before dispatch. At most 200 entries on `validate_task_spec` and `validate_plan`. The reviewer treats these as caller-supplied attestations and suppresses matching `unverifiable_codebase_claim` findings only by deterministic substring match; contradictions, missing acceptance criteria, and ambiguity still surface.
- `verification` (optional, v0.22.0+): the task's steps and verify commands, at most 50 entries of at most 2000 characters. The pre-task review checks each gate against the task's Non-goals, and the final `validate_completion` review uses them to tell a Non-goal violation a gate forced from ordinary scope drift.
- `harness_shape_attestation` (optional, v0.5.2+): list of `{harness, path, assertions[]}` objects declaring caller-attested shape facts about test harnesses or fixtures. Pairs with the new `attestation_contradiction` finding category, which the reviewer emits only when an acceptance criterion explicitly contradicts an attested assertion.
- `phase` (optional, v0.3.3+): `pre` (default) or `post`. Use `post` only for post-hoc/session-recovery reviews; normal protocol still calls this at task start.
- `context_paths` (optional, v0.25.0+): absolute paths to files the implementer was told to work from, such as its dispatch brief. The server reads them and shows the reviewer their contents, so a term or step they define is not reported as missing from the spec.
- `task_kind`, `rung`, `plan_kind` and `boundary_rules` (optional, v0.28.0+): the task's agent-network declarations, from `validate_plan`'s task result, and your boundary rules. When the call attaches to a plan run, the run's kinds win and its rules apply when the call sends none. The session keeps them for `check_progress` and `validate_completion`.
- `dispatch_tier` (optional, v0.33.0+): `cheap`, `standard` or `frontier`, the tier the implementer was dispatched on, trimmed and lower-cased. A blank or whitespace-only value is treated as unset, not rejected: the session gets no tier, so no tier rule and no `redispatch_tier`. Any other value is rejected. Below frontier the reviewer is shown the tier rule and may raise a major `other` / `tier_underprovisioned` finding naming the tier the spec needs.
- `agent_code` (optional boolean, v0.34.0+): `true` when the task's code builds model input or acts on what a person or a model wrote, `false` when it does neither. With `true`, `check_progress` and `validate_completion` check the lines a diff adds for matching on free-form text (see [Matching on free-form text](#matching-on-free-form-text-v0340) below) and `implementation_guidance` states the rule. Left out, the reviewer raises a major `agent_code_undeclared` finding when the spec describes such code.

`validate_task_spec` takes `unverifiable_codebase_claim` findings out of `findings` and returns them in the envelope's `codebase_reference_checklist` field, one entry per claim (v0.27.0+; earlier versions returned them as one minor finding). The checklist does not count as a finding, as a minor on the verdict ladder, or toward `noise_cluster`; `events.jsonl` records its length as `checklist_items`.

`validate_task_spec` returns an `evidence_plan` (v0.33.0+): at most one `{criterion_index, criterion, evidence, provable_by_diff}` entry per acceptance criterion, saying what `validate_completion` will accept as evidence for it. The server drops reviewer entries that are malformed, out of range or duplicated, so the plan can be missing, empty or incomplete; a criterion with no entry is not bound, and none of these fails the call. `events.jsonl` records `dispatch_tier`, `evidence_plan_entries` and `not_provable_by_diff` for the call, each omitted when empty.

### `validate_completion` arguments

In addition to `final_files` / `final_diff` / `final_diff_path` and other documented fields:

- `task_kind`, `rung`, `plan_kind` and `boundary_rules` (optional, v0.28.0+, lightweight calls only): as for `validate_task_spec`. A lightweight experiment is rejected before review: experiments need a session. With boundary rules or on an experiment, a call that sends `final_files`, or records its change as kept, without a diff is rejected with `diff_required`.
- `ac_evidence` (optional, v0.33.0+): `{criterion_index, where}` pointers to the evidence for each acceptance criterion, at most 50, `where` at most 500 characters with no control, format or line-separator character (so a path holding an emoji joined by U+200D is rejected); a call that breaks a limit is rejected. `criterion_index` is the criterion's 1-based position in the acceptance criteria (the first criterion is 1), and 0 is rejected before review. A pointer whose `where` is blank is ignored, and when several pointers name the same criterion only the first with a nonblank `where` is kept: the others never reach the reviewer. With the session's evidence plan, the reviewer is instructed not to raise `insufficient_evidence` for a planned criterion with a pointer when every piece of its planned evidence is present and the pointer resolves to it (a pointer does not stand in for a missing piece), and to raise a major one for a planned criterion's pointer that does not resolve. The server keys that unresolved-pointer finding on its pointer, as criterion `ac_evidence <criterion_index>: <where> [<digest>]`, with `<digest>` the first 8 bytes of the SHA-256 of the exact `where` in hex, so pointers that differ only in case or spacing stay apart. Only a finding that names that acceptance criterion, and no other once case, spacing and closing punctuation are normalized, takes that criterion's pointer, so a ruling on the criterion's other evidence does not waive it and only the same pointer unresolved again counts as a repeat. A finding quotes a `where` only as a whole value, with no letter, digit, `.`, `/`, `\`, `-` or `_` directly before or after it, so a finding quoting `missing-a.txt` does not quote `a.txt`. An `insufficient_evidence` finding that quotes no pointer keeps its criterion, and its `same_as` naming a finding keyed on a pointer survives only when that key is the one the finding's own criterion's current pointer would get: a ruling on an earlier pointer does not waive a gap after the pointer changed or was withdrawn, while a `same_as` naming a finding with an ordinary criterion is left alone. Without a pointer the exemption holds only when every piece of evidence the entry plans is a test result and all of it is present: an entry that names any other kind of evidence (a diff, a doc or config change, command output), alone or beside a test, is not bound for a criterion given no pointer, and the reviewer judges `insufficient_evidence` for it as it would without the plan. A pointer for a criterion the plan does not cover is shown to the reviewer as caller-attested and binds nothing. With a session, a pointer whose `criterion_index` exceeds the number of acceptance criteria is left out of the prompt, and all such pointers together draw one minor `other` / `ac_evidence_unmatched` finding.
- `rate_digest` (optional, v0.28.0+): caller-supplied and unverified, like `codescene`: the eval run behind the change — `n`, `before_k`, `after_k`, `target_eval`, `interval_after`, `suite`, `kept` and `rigidity_delta`. The reviewer is shown it as unverified, checks it against an experiment's criteria, and `plan_run_report` shows it in a `Rate` column. A malformed digest is dropped with a minor finding, never refused.
- `test_evidence_path` (optional, v0.28.0+): absolute path to a file the server reads as `test_evidence`, such as an eval scoreboard; mutually exclusive with `test_evidence`. Under `ANTI_TANGENT_PLAN_ROOTS` when set and within `ANTI_TANGENT_TEST_EVIDENCE_MAX_BYTES`; it does not count toward the payload cap. `extract_project_knowledge` envelopes take it too.
- `context_paths` (optional, v0.25.0+): absolute paths to files the change does not touch, such as the package's existing helpers. The server reads them and shows the reviewer their contents, so the reviewer can report a helper the diff re-implements as an over-building `reuse:` instance — which needs a diff (`final_diff` or `final_diff_path`); with `final_files` alone the completion review makes no over-building finding. The reviewer is told they are never evidence for an acceptance criterion; the server cannot enforce what a model counts. Under `ANTI_TANGENT_PLAN_ROOTS` when it is set, at most 50 files, within `ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES` and `ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES`; they do not count toward the payload cap.
- **Secret gate** (v0.29.0+): every file the server reads for a tool — context_paths, final_files, final_diff_path, check_progress's diff_path, test_evidence_path, plan_path, spec_path, bulk_read and code_write reference paths — is refused before any bytes leave the host when its name looks like a secrets file (.env, .envrc, *.env, *.pem, id_rsa, .netrc, .aws/credentials, …) or its contents carry a private key (PEM or PGP) or a well-known token prefix. The same gate covers the repo_root hint reads, where a refused file is silently skipped. A refusal is a tool error naming the rule; the matched bytes are never echoed. ANTI_TANGENT_SECRET_GATE=names keeps only the name rules, off disables the gate. The key rules also match a key quoted as source string literals, behind a `#`, `//` or `>` prefix, and a base64-encoded private-key armour line at the start of a value (a Kubernetes Secret); a base64 certificate passes. It stops accidental attachments, not a caller that pastes a secret into a text field.

The completion review walks every acceptance criterion and then reads the submitted change for defects of its own: a finding the evidence shows is reported as `correctness`, and a test that would not fail if the behaviour broke as `test_adequacy`. Either can be critical or major and so move the verdict. The reviewer sees only what the call submits, so a diff with little context limits what it can find.

### Lightweight protocol mode (v0.3.1+)

For trivial tasks (doc-only edits, mechanical relocations, dependency bumps), the full anti-tangent dispatch protocol is overhead-heavy. As of v0.3.1 the project ships a lightweight dispatch template at [`examples/lightweight-dispatch.md`](examples/lightweight-dispatch.md) that skips `validate_task_spec` and `check_progress`, keeping only `validate_completion` as a sanity gate. See [`docs/protocol/implementer.md`](docs/protocol/implementer.md)'s "Lightweight protocol mode" section for when to use it.

### Companion tool: CodeScene MCP

CodeScene is optional to adopt, but **once it is configured in your host, the companion calls are required** — see below. Anti-tangent's reviewer is intentionally text-only: it reasons over plan text and submitted evidence, not the codebase. That bounds what it can catch (see "Scope and limits" in [`docs/protocol/core.md`](docs/protocol/core.md)). For the codebase-grounded blind spot — Code Health regressions, complexity creep, low cohesion in actually-modified files — the companion is [CodeScene MCP](https://github.com/codescene-oss/codescene-mcp-server), open-sourced by CodeScene (https://codescene.com).

When CodeScene MCP is configured in your host alongside anti-tangent, these calls are **required** of dispatched implementers, and the DONE report must carry a one-line CodeScene status — the `analyze_change_set` delta, or that it was skipped and why. That line is how the controller sees the required check actually ran; a missing line reads as non-adoption:

- `pre_commit_code_health_safeguard` mid-task — deterministic Code Health check on uncommitted/staged files. Fast, cheap, and complementary to anti-tangent's `check_progress`.
- `analyze_change_set` before reporting DONE — full branch-vs-base Code Health analysis. Cite the delta (e.g. `CodeScene: Code Health 9.1 → 9.1, no regression`) and any findings in the DONE summary alongside anti-tangent's `summary_block`.

**In-band attribution (v0.15.0+).** Pass the `analyze_change_set` result to `validate_completion` as a structured `codescene` argument: `{ran, skip_reason, tool, quality_gate, files_analyzed, verdicts: {improved, degraded, stable}, trend, net_pp, category_counts}`, plus `skip_evidence` (v0.20.0+) and `base_ref`, the ref the analysis compared against, so `plan_run_report` counts a branch-versus-base result once. Anti-tangent attributes it to the task in `plan_run_report`, and from 0.27.0 the server also appends a content-free record of each reported run to `codescene-events.jsonl` (once per distinct result within a task session), which feeds the rollup's `codescene` block; in that record a `category_counts` key that is not a plain category name (one carrying a path, a digit or a colon, say) is counted as `other`. The `PostToolUse` hook that used to write that file is retired: if you registered `examples/hooks/codescene-log.sh`, remove the entry, or every run is counted twice — see [`docs/team-setup/codescene-stats.md`](docs/team-setup/codescene-stats.md). Since v0.22.0 the argument also accepts `analyze_change_set`'s raw JSON (`quality_gates`, `results[]`) and reduces it server-side, and unknown keys are ignored instead of rejecting the call. `pre_commit_code_health_safeguard` sees only uncommitted changes, so after a commit it reports zero files and is not a CodeScene run of the task.

**The `required` adoption check (v0.15.0+).** Set `ANTI_TANGENT_CODESCENE=required` to make the check observable server-side: a `validate_completion` call with no `codescene` argument emits a `major codescene_not_run` finding; `{"ran": false}` with no `skip_reason` also emits `codescene_not_run`; `{"ran": true, ...}` emits nothing from the adoption check. Left unset (the default), the adoption check never fires.

**The skip ladder (v0.20.0+).** `{"ran": false, "skip_reason": "…"}` with no `skip_evidence` emits a `major codescene_skipped`, graded exactly as silence is; adding `skip_evidence` with the failing tool's own error text lowers it to `minor`. On v0.15.0–v0.19.x a non-empty `skip_reason` on its own buys that `minor`, and `skip_evidence` is not read at all. From 0.27.0 a skip that carries `skip_evidence` is reported once per session: later `validate_completion` calls on that session return no `codescene_skipped` finding for it, while a skip without evidence, and a missing `codescene` argument, are returned on every call. A lightweight call has no session, so it is reported each time.

Independently of `ANTI_TANGENT_CODESCENE`, a submitted digest with `trend: "regression"` always surfaces as an advisory `minor` quality finding — surfaced deterministically server-side. No CodeScene finding alone reaches `fail`: the regression finding is pinned `minor` and a lone adoption `major` only lifts the verdict to `warn` — but that adoption `major` can be the second `major` (alongside a reviewer finding or the `test_evidence` check) that tips a verdict to `fail`.

The requirement is prompt-level: the pairing stays **advisory** on the anti-tangent side — a CodeScene finding feeds the same severity ladder as every other finding, with no CodeScene-specific override or separate fail path, and the calls are skipped silently when CodeScene MCP isn't configured. See [`docs/protocol/implementer.md`](docs/protocol/implementer.md)'s "CodeScene MCP companion" section for the dispatch-clause integration details.

### File-path inputs and the trust model

`validate_plan` accepts `plan_path` and `spec_path`, `check_progress` accepts `diff_path`, and
`validate_completion` accepts `final_diff_path` plus `final_files` entries with no `content`. The server reads those files itself, so a large plan or
diff costs the calling agent no output tokens. `validate_completion` also accepts `repo_root`: the
server reads the post-change version of each file the diff names beneath it, within the
`context_paths` byte caps, and sends the reviewer only the comment lines that still name a symbol
the diff removes. Every one of these reads, repo_root included, passes the secret gate (see
above); a refused repo_root file is silently skipped rather than failing the call.

This means the server reads files on your filesystem and sends their contents to the reviewer
provider. It is stdio-only — the host spawns it as a child process, so it shares your container,
mounts, and uid, and the calling agent already has unrestricted file read. The server therefore
acquires no capability the caller lacks. If you want it narrower anyway, set
`ANTI_TANGENT_PLAN_ROOTS` to a list of absolute directories, joined with the OS path-list
separator (`:` on Unix, `;` on Windows — i.e. `filepath.SplitList`'s convention, the same one
`PATH` uses); paths outside them are refused. Symlinks are resolved before the containment check,
both for the candidate path and for each configured root itself (so a symlinked root, e.g.
macOS's `/tmp` → `/private/tmp`, still matches legitimate paths beneath it), and the resolved path
is then opened without following a symlink at the final component (`O_NOFOLLOW`, on Unix targets;
plain open on Windows) as defense in depth against the path being swapped out from under the check.
This narrows the window but does not eliminate it, and it is defense in depth rather than the
primary guarantee either way: the trust model above already assumes the calling agent has its own
unrestricted filesystem access, so `ANTI_TANGENT_PLAN_ROOTS` is about narrowing what the server
reads on the caller's behalf, not sandboxing an untrusted caller. On Windows specifically, the
final-component symlink-swap window is not closed at all — Go's syscall package exposes no
`O_NOFOLLOW` equivalent there, so `ANTI_TANGENT_PLAN_ROOTS` on that platform is advisory against
caller mistakes rather than enforced against a race.

`ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES` defaults to `max(1048576, ANTI_TANGENT_MAX_PAYLOAD_BYTES)`,
computed once at startup after `ANTI_TANGENT_MAX_PAYLOAD_BYTES` is read — so raising the shared
cap above 1MB raises the plan cap along with it, and an operator who already runs with a higher
shared cap sees no regression on upgrade. Setting `ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES` itself
always wins over that default, even to a value lower than `ANTI_TANGENT_MAX_PAYLOAD_BYTES`.

The 1MB default for `ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES` is not itself a hard ceiling — the real
limit is whatever context window `ANTI_TANGENT_PLAN_MODEL` has, since the chunked `validate_plan` path
resends the full plan text on every Pass-1 and per-chunk reviewer call. `context_paths` sits on top
of that and is NOT covered by the plan cap: up to `ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES` (512KB by
default) of attachments is re-sent alongside the plan on every one of those calls, so size the
context window against plan bytes plus attachment bytes, not plan bytes alone. Both caps together
fit comfortably in the two Anthropic models this project defaults to (`claude-sonnet-4-6` and
`claude-opus-4-7`, both 1M-token context), but not in `claude-haiku-4-5-20251001` (200K context)
or in most of the allowlisted OpenAI/Google models — check that model's context window before pointing a fast/cheap
tier at plans anywhere near the 1MB cap, and prefer `claude-sonnet-4-6` / `claude-opus-4-7` for
those.

`spec_path`, `context_paths` and `repo_root` are governed by the same `ANTI_TANGENT_PLAN_ROOTS`
allowlist as `plan_path` — restricting one restricts all four.

A file whose resolved path contains a control or Unicode format character (an embedded newline, a
right-to-left override, a zero-width space, a soft hyphen) is **refused**, not attached: the path
is rendered into the reviewer's ground rules and into the summary block's `context:` list, both of
which a reader treats as server output. The error names the offending code point as `U+XXXX`;
rename the file, or drop it from `context_paths`.

**Attachments are almost never cached.** Only the Anthropic client sends an explicit cache
breakpoint, and only on the chunked path (plans above `ANTI_TANGENT_PLAN_TASKS_PER_CHUNK`
tasks, default 8) — `reviewPlanSingle` sets no `CachePrefix`,
and its parse-retry resends the whole rendered user message. So a single-call plan pays full
price for its attachments on every call, and so does every call when `ANTI_TANGENT_PLAN_MODEL`
names an OpenAI or Google model, since those clients have no prompt-cache support at all. Budget
for the attached set being re-sent in full on every reviewer call unless you are on a chunked
Anthropic round.

### Writes: `code_write` and `target_path`

The server also **writes** one kind of file: `code_write` with a `target_path`. The same argument holds — the calling agent already has `Write` and `Edit`, so the server acquires no capability the caller lacks — but `ANTI_TANGENT_PLAN_ROOTS` is now load-bearing for writes as well as reads. A write resolves the target's **parent** directory (the leaf may not exist yet, so it cannot be `EvalSymlinks`-resolved the way a read's full path can) and containment-checks that.

**`overwrite: false`** (the default) creates the leaf directly with `O_CREAT|O_EXCL|O_NOFOLLOW`: it refuses outright if anything already exists there, and refuses a symlink at the leaf rather than following it. **`overwrite: true`** writes a temporary file in the target's own directory and renames it over the target (`os.CreateTemp` → write → `Sync` → close → `Rename`), so every failure before that rename leaves the target byte-identical to what it held before the call — the previous direct `O_TRUNC` open did not have this property: a failed write could leave the caller with an empty or half-written file and no way back. The rename carries the target's file mode across, but it **replaces the target's inode**: a hard link to `target_path` now points at the pre-write content rather than the new content, and ownership is not preserved across the rename (only the mode is). Anyone relying on a hard-linked `target_path` needs to know the link breaks on overwrite.

**`target_path` is refused outright on Windows** — this is a refusal, not merely a documented gap. The reason is the leaf: on Unix, `O_NOFOLLOW` / `os.Lstat` refuse a symlink planted at the target's final path component between the containment check and the write, however that symlink got there. Windows exposes no equivalent primitive through Go's `syscall` package, so a reparse point planted at the leaf would be a **static, non-race bypass** on that platform — not the narrow timing window the read path has (below) — and nothing in this repo builds or tests on Windows to validate a guard against it, so shipping one would put a security property's weight on code no test has ever run. `code_write` without `target_path` still generates the code and returns it as `code`, so the tool degrades gracefully rather than failing outright: omit `target_path` on Windows and write the file yourself.

This is a real asymmetry with the **read** path (`validate_plan`'s `plan_path`/`spec_path`/`context_paths`, `validate_completion`'s `final_diff_path`/`final_files`), not an oversight. A read's full path must already exist to be read, so `resolveFileInput` can `EvalSymlinks` it whole, containment-check the fully-resolved path, and then re-stat from the already-open handle — its Windows residual is a narrow TOCTOU race, not a standing bypass, which is why reads stay allowed on Windows (see "File-path inputs and the trust model" above) while writes are refused there.

Even on Unix, an **ancestor** directory (not the leaf) can be swapped for a symlink between the parent's `EvalSymlinks` and the write that follows it — the leaf guard above does not catch that, since `O_NOFOLLOW` / `os.Lstat` only ever inspect the path's final component. **Requirement: `ANTI_TANGENT_PLAN_ROOTS` must not contain a directory that is group- or world-writable by a user you do not trust.** A same-uid racer gains nothing from this window — same-uid is not a privilege boundary in POSIX, and such a process could write the file itself, or `ptrace` this one — but a **different-uid** racer who can write into a directory inside the configured roots gets a genuine escalation this code does not stop: winning the race redirects the write **outside** those roots, which writing the target directly cannot achieve. (The overwrite path is incidentally harder to exploit this way, since its rename source is a temp file inside the same resolved parent and the swap invalidates that source too, so it tends to fail closed rather than land outside — but that is a narrowing, not a guarantee, and the create path's `O_EXCL` bounds it separately, to creating a file where none exists rather than clobbering one. See `internal/mcpsrv/file_target.go`'s package comment for the full argument.)

## Use with Claude Code (`.mcp.json`)

```json
{
  "mcpServers": {
    "anti-tangent": {
      "command": "anti-tangent-mcp",
      "env": {
        "ANTHROPIC_API_KEY": "sk-ant-..."
      }
    }
  }
}
```

## Use with opencode (`~/.config/opencode/opencode.json`)

```json
{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "anti-tangent": {
      "type": "local",
      "command": ["/absolute/path/to/anti-tangent-mcp"],
      "environment": {
        "GOOGLE_API_KEY": "...",
        "ANTI_TANGENT_PRE_MODEL":  "google:gemini-3.1-pro-preview",
        "ANTI_TANGENT_MID_MODEL":  "google:gemini-3.1-flash-lite",
        "ANTI_TANGENT_POST_MODEL": "google:gemini-3.1-pro-preview",
        "ANTI_TANGENT_PLAN_MODEL": "google:gemini-3.1-pro-preview"
      }
    }
  }
}
```

opencode requires `command` as an array and uses `environment` (not `env`). The binary path must be absolute — `$PATH` is not consulted. Restart opencode after editing.

## Supported reviewer models

Set `ANTI_TANGENT_*_MODEL` (or pass `model` per call) using `provider:model-id`. The server validates against this allowlist at startup and rejects unknown IDs with a clear error.

| Provider | Model id | Tier |
|---|---|---|
| `anthropic` | `claude-opus-4-7` | heavy |
| `anthropic` | `claude-sonnet-4-6` | balanced |
| `anthropic` | `claude-haiku-4-5-20251001` | fast |
| `openai` | `gpt-5` | heavy |
| `openai` | `gpt-5-mini` | balanced |
| `openai` | `gpt-5-nano` | fast |
| `openai` | `gpt-5.5` | heavy (rolling snapshot) |
| `openai` | `gpt-5.5-2026-04-23` | heavy (pinned) |
| `openai` | `gpt-5.4-mini` | balanced (rolling snapshot) |
| `openai` | `gpt-5.4-mini-2026-03-17` | balanced (pinned) |
| `openai` | `gpt-5.6-sol` | heavy (preview) |
| `openai` | `gpt-5.6-terra` | balanced (preview) |
| `openai` | `gpt-5.6-luna` | fast (preview) |
| `google` | `gemini-3.1-pro-preview` | heavy |
| `google` | `gemini-3.1-flash-lite` | fast |
| `google` | `gemini-2.5-pro` | heavy |
| `google` | `gemini-2.5-flash` | fast |

The GPT-5.6 family (`gpt-5.6-sol` heavy, `gpt-5.6-terra` balanced, `gpt-5.6-luna` fast) is a **gated limited preview** at launch — API access is restricted to a small set of partner organizations pending broader rollout, so calls fail with an access error unless your key is enrolled. Smoke-test with a single `validate_task_spec` call before pointing a hook at it. OpenAI has not yet published dated snapshot ids for the 5.6 family; prefer a pinned snapshot (as with `gpt-5.5-2026-04-23`) once one exists rather than the rolling slug for a standing default.

Adding a new model is a one-line change in [`internal/providers/reviewer.go`](internal/providers/reviewer.go) — open a PR.

## The 10 tools

- `validate_plan` — call once at plan-handoff time. Reviews an entire implementation plan and proposes ready-to-paste structured headers (Goal / AC / Non-goals / Context) for tasks that lack them. Returns per-task findings and mints a `plan_run_id`. Pass that id back as `plan_run_id` on the next round (v0.27.0+): the round keeps the id and, when no other input changed, sends the reviewer only the tasks whose text changed, carries the rest, and re-runs the plan-level pass only when the plan text changed; a changed input (the spec, project knowledge, mode, model, attached files) reviews every task again, and a round makes no reviewer call only when nothing changed and the earlier round stored every task's result; the response's `review_scope` says how many tasks were reviewed and how many carried. Accepts `plan_path` (v0.16.0+, preferred) with an absolute path, or `plan_text` (deprecated, removed in 1.0.0) — see "File-path inputs and the trust model" above. Also accepts `context_paths` (v0.17.0+, absolute paths to source files the plan makes claims about; opt-in and materially more expensive — see above) and `repo_root` (v0.17.0+, absolute) to enable the disk tier of a deterministic Create/Modify consistency check, and `spec_path` (v0.35.0+, absolute path to the spec the plan implements) to have it report a spec criterion no task owns.
- `validate_task_spec` — call once before coding. Returns findings on missing goals, weak acceptance criteria, unstated assumptions. Returns a `session_id` you thread through the next two calls. Accepts the controller's `plan_run_id` (optional, best-effort) to tie the task to its plan run. Pass `task_index`, the task's 1-based position in the plan, with it; without one the task is found by matching its title against the plan's headings, and validating the same task again updates its report row. A call that passes no `plan_run_id` is attached by title (v0.27.0+) when the server holds exactly one live plan run and the title matches exactly one of its headings; a minor `plan_run_id` finding names the run. Optional `implementer_model` (v0.31.0+) is the implementer's own model ID, at most 100 characters with no control character, used only to group statistics.
- `check_progress` — call at checkpoints during implementation. Catches scope drift, untouched ACs, unaddressed prior findings and, in the code written so far, correctness defects. Accepts the change so far as `diff` or `diff_path` (v0.34.0+, an absolute path; send one, not both), which an `agent_code` task needs for the text-matching check.
- `validate_completion` — call before claiming done. Walks every AC and non-goal explicitly. Accepts an optional structured `codescene` argument (see "Companion tool: CodeScene MCP" above). In lightweight mode (empty `session_id`) it also accepts `plan_run_id` with `task_index` or `task_title`, so the task is counted in `plan_run_report`. Accepts `controller_rulings` in lightweight mode too, bound to the task's plan-run row (a ruling applies only to a finding id that an earlier lightweight `validate_completion` on the same `plan_run_id` and task returned), and rejects a diff git could not have produced before the reviewer call. Optional `test_ledger` (v0.31.0+; `test`, `protects`, optional `failed_when`) lists each test beyond the first for a criterion, and `tests_declined` (`test`, `reason`) the tests considered and not written; at most 40 entries each. The summary block's `tests:` line compares the test declarations the diff adds with the acceptance-criterion count, and a task that adds more tests than criteria with no ledger draws a minor `test_ledger_absent`. Optional `ac_evidence` (v0.33.0+) points at each criterion's evidence. From v0.33.0 an escalation on a `cheap` or `standard` session whose repeated finding is about the code sets `redispatch_tier` to the next tier up, and `events.jsonl` records the session's `dispatch_tier`.
- `prime_project_knowledge` (v0.6.0+, optional) — stateless. Given a task spec and a Basic-Memory-style `kb_index`, returns prioritized note picks for the implementer to read before starting. Emits paste-ready `bm_commands` when `ANTI_TANGENT_KB_STORE=basic-memory`.
- `extract_project_knowledge` (v0.6.0+, optional) — stateless. Given one or more `validate_completion` envelopes, returns structured create/update/supersede proposals for the project knowledge base. Same env gate for `bm_commands`.
- `plan_run_report` (v0.15.0+) — deterministic, no reviewer call, no cost. Call once after the last task in a plan run reports DONE, passing the `plan_run_id` from `validate_plan`. Returns one row per plan task (a re-validated task keeps one row and counts its attempts; lightweight tasks are marked `(lite)`; tasks never dispatched are listed by heading), plus a paste-ready `summary_block`. The CodeScene total is the branch's net problem points: the latest result per base ref, not a sum over tasks. Its own `PlanRunReportResult` shape, not the shared envelope below.
- `record_review_outcome` — deterministic, no reviewer call. Call after the final whole-plan review (`source: "final_review"`) and optionally after a human PR review (`source: "review_now"`) with each finding's `task_index`, `severity` and `category`. Returns the tasks anti-tangent passed that the review found a critical or major problem in, and feeds `scorecard.json`. Optional `measurements` (v0.28.0+) store numbers measured per task, such as an eval's rate before and after, for comparing runs; the scorecard does not score them, and no tool displays them yet. For a single task run without `validate_plan` (v0.31.0+), pass the `validate_task_spec` `session_id` in place of `plan_run_id` (task index 1; a session that belongs to a plan run is rejected), and use `source: "finishup"` for an automated fix-to-convergence review. Requires `ANTI_TANGENT_STATS_DIR`.
- `bulk_read` (v0.18.0+) — answer a question about one or more source files without pulling them into your context. Passes absolute `paths` (up to 50) and a specific `question`. **The server reads the files server-side and sends their full contents to the configured worker provider (`ANTI_TANGENT_WORKER_MODEL`) to answer the question — that transmission is the tool's entire mechanism, not an incidental leak, but it does mean whatever is in those files leaves the machine.** Returns only the answer plus metadata (files read, bytes read, tokens used). Optional `model` (overrides `ANTI_TANGENT_WORKER_MODEL`) and `max_tokens_override` fields. If your intent is to then EDIT the code, follow the answer with a targeted Read of the region it names.
- `code_write` (v0.18.0+) — generate pattern-following boilerplate with a cheap worker model. Requires `spec` (the generation request) and `reference_path` (an absolute path; the server uses this file's conventions to constrain the generated code, and **its full contents are sent to the same worker provider** as `bulk_read`'s files). Optional `target_path` (absolute) to have the server write the file and return only a line count, so the generated code never enters your context. Optional `overwrite` bool (default false; existing files are refused unless true — see "Writes" below for what an `overwrite: true` write actually does and its Windows availability). Optional `model` and `max_tokens_override` fields. The parent directory of `target_path` must already exist — `code_write` never creates directories. Only for boilerplate that follows an existing pattern; do NOT use for logic requiring judgement.

The middle three (`validate_task_spec`, `check_progress`, `validate_completion`) return the same envelope; `validate_plan` returns a richer `PlanResult` with per-task analysis (see [`docs/protocol/controller.md`](docs/protocol/controller.md) §5.5):

```json
{
  "session_id": "uuid",
  "verdict": "pass",
  "findings": [
    {
      "severity": "major",
      "category": "missing_acceptance_criterion",
      "criterion": "<verbatim AC>",
      "evidence": "<code or spec text>",
      "suggestion": "<concrete next action>"
    }
  ],
  "next_action": "one sentence",
  "model_used": "anthropic:claude-sonnet-4-6",
  "review_ms": 2341,
  "session_expires_at": "2026-05-12T18:30:00Z",
  "session_ttl_remaining_seconds": 14399,
  "implementation_guidance": "## Build guidance (apply while implementing this task)\n…",
  "evidence_plan": [
    {"criterion_index": 1, "criterion": "<verbatim AC>", "evidence": "<what completion accepts>", "provable_by_diff": true}
  ],
  "redispatch_tier": "standard",
  "human_override_required": ["f_ab12cd34"],
  "lightweight": true
}
```

`session_expires_at` and `session_ttl_remaining_seconds` are included in stateful-hook responses (v0.2.0+). If a stateful hook returns a `category: other` finding with `criterion: reviewer_response`, the reviewer response was cut off at the token budget — raise `ANTI_TANGENT_PER_TASK_MAX_TOKENS` and retry.

`implementation_guidance` (v0.23.0+) is set only by `validate_task_spec`: the lean build ruleset the implementer applies, followed by the working practice (test-first, test value, debugging). `check_progress` holds the changed files to the lean ruleset, and `validate_completion` holds the diff to it as `quality` / `over_building` (always `minor`). From 0.27.0 an `over_building` finding raised on two consecutive `validate_completion` calls, with no `finding_responses` answer and no controller ruling, gains a `major` `unaddressed_finding` companion (`criterion: over_building`): cut the structure, or answer the finding with the reason it stays. Structure an acceptance criterion itself mandated is reported separately as `quality` / `over_building_mandated`, addressed to the plan author, and never draws the companion. The example above shows every field at once; `implementation_guidance` and `evidence_plan` appear only on `validate_task_spec` responses, `redispatch_tier` only on an escalating `validate_completion` (v0.33.0+), `human_override_required` only on the `check_progress` and `validate_completion` responses of an `agent_code` session (v0.34.0+), and `lightweight` only on empty-session `validate_completion` responses. `lightweight: true` (v0.23.0+) is set by a `validate_completion` that ran with an empty `session_id`; its `summary_block` carries a `mode: lightweight` line, so a controller can tell a call that had no acceptance criteria — reviewed or rejected before review — from a session-backed one.

`validate_completion` (v0.2.0+) accepts `final_diff` as an alternative or supplement to `final_files`. Pass a unified diff when the changed files are too large to inline. At least one of `final_files`, `final_diff`, or `test_evidence` must be non-empty — summary-only requests are rejected. Timeout errors (default 180s, configurable via `ANTI_TANGENT_REQUEST_TIMEOUT`) include the configured timeout value and the env-var name for self-diagnosis.

`validate_completion` (v0.16.0+) also accepts `final_diff_path` (an absolute path) instead of `final_diff`, and a `final_files` entry may omit `content` and set `path` (also an absolute path) instead — the server reads the file itself, so evidence costs no output tokens. Both paths must be absolute, which `resolveFileInput` enforces; a relative path is rejected. Truncation checks (`// snip`, a bare `...` line, `(truncated)`) run on the resolved content, so a path is not a way around the evidence-shape guard; oversized path evidence returns the same structured too-large envelope as oversized inline evidence.

### Matching on free-form text (v0.34.0+)

In an agent, deciding what a person or a model meant by matching on their words belongs to the model, not to a regex or a keyword list. On a session whose `validate_task_spec` passed `agent_code: true`, `check_progress` (with `diff` or `diff_path`) and `validate_completion` (with a diff) report each such matcher the diff adds as a critical `text_matching` finding with `criterion: text_matching:<path>:<symbol>`. Matching on structured values, an enum a model returned included, is not reported.

`human_override_required` lists the ids of the session's open findings, and is `[]` when there are none. While it lists any, the verdict is `fail`. An id closes when a full `validate_completion` review of a diff no longer raises it; a call with no diff, a truncated review or a rejected call closes nothing, and a review never closes an id that another review on the session raised after it started. `controller_rulings` do not apply to these ids, and they never set `escalate` or `redispatch_tier`.

Only a human overrides one, by submitting `allow text-matching <id>: <reason>` in the main Claude Code session. The server does not see that and keeps listing the id. The `anti-tangent-guard` plugin's `check-ship` hook reads it, and refuses `git push` and `gh pr create` while an open id has no override; a failure of the hook itself, such as a missing `python3`, allows the command. See its [README](plugin/anti-tangent-guard/README.md#ship-gate-pretooluse-hook). Without the plugin nothing is refused.

## Project knowledge (optional)

On epic-scale projects with multiple agents and authors, implementers drift away from decisions already taken and modules already shaped. v0.6.0 adds an optional knowledge-base loop alongside the review loop: `prime_project_knowledge` recommends notes to attach before a task starts, `extract_project_knowledge` proposes new notes from a completion envelope, and `validate_task_spec` / `validate_plan` accept an optional `project_knowledge` string the reviewer treats as authoritative grounding (same posture as `pinned_by`). The knowledge itself lives in [Basic Memory](https://github.com/basicmachines-co/basic-memory) (recommended) or any markdown-backed store — anti-tangent never reads or writes that store directly.

**The eight note types, and when each became available.** `extract_project_knowledge` proposes only the types the server it runs on knows about, so a taxonomy read against an older server promises types that server will never propose. What each type is for is in [`docs/protocol/project-knowledge.md`](docs/protocol/project-knowledge.md#eight-note-types-in-three-groups).

| Type | Layer | Since |
|---|---|---|
| `decision` | durable | v0.6.0+ |
| `module` | durable | v0.6.0+ |
| `feature` | durable | v0.6.0+ |
| `glossary` | durable | v0.6.0+ |
| `epic` | operational | v0.6.0+ |
| `story` | operational | v0.7.0+ |
| `gotcha` | lessons-learned | v0.8.0+ |
| `howto` | durable | v0.9.0+ |

- Design: [`docs/superpowers/specs/2026-05-18-project-knowledge-design.md`](docs/superpowers/specs/2026-05-18-project-knowledge-design.md)
- Integration playbook: [`docs/protocol/project-knowledge.md`, "Project knowledge (optional)"](docs/protocol/project-knowledge.md#project-knowledge-optional)
- Shared-VM or Docker-container setup: [`docs/team-setup/basic-memory-shared-vm.md`](docs/team-setup/basic-memory-shared-vm.md)
- Note templates: [`examples/project-knowledge/`](examples/project-knowledge/)

## Companion: bm-scribe plugin (v0.7.1+)

`bm-scribe` is a Claude Code plugin co-located in this repo at [`plugin/bm-scribe/`](plugin/bm-scribe/). It wraps the standard `basic-memory` MCP tools with fourteen narrowly-scoped skills that enforce the v0.7.0 project-knowledge layout and the BM v0.21.1 three-step permalink-canonicalization pattern automatically — so calling agents don't rediscover step 3 (`edit_note(find_replace)` against the YAML `permalink:` line) empirically.

**Install (Claude Code only — opencode does not load Claude Code plugins):**

```bash
claude plugin marketplace add patiently/anti-tangent-mcp
claude plugin install bm-scribe@anti-tangent-mcp
```

Verify with `claude plugin list`. The plugin exposes fourteen skills under the `bm-scribe:` namespace — eight project-knowledge creators (`create-epic`, `create-story`, `create-decision`, `create-module`, `create-feature`, `create-glossary`, `create-gotcha`, `create-howto`) plus six personal-namespace verbs (`add-todo`, `list-todos`, `tick-todo`, `add-note`, `fetch-note`, `list-notes`).

Two environment variables: `BM_SCRIBE_PROJECT` (BM project slug to write to) and `BM_SCRIBE_USERNAME` (handle for the personal namespace, defaults to `$USER`). The plugin asks for these at first use if unset.

For ephemeral testing without persistent install:

```bash
claude --plugin-dir /path/to/anti-tangent-mcp/plugin/bm-scribe
```

References:

- Plugin README: [`plugin/bm-scribe/README.md`](plugin/bm-scribe/README.md)
- Design spec: [`docs/superpowers/specs/2026-05-21-bm-scribe-design.md`](docs/superpowers/specs/2026-05-21-bm-scribe-design.md)
- The load-bearing BM v0.21.1 contract: [`plugin/bm-scribe/docs/three-step-pattern.md`](plugin/bm-scribe/docs/three-step-pattern.md)
- Personal-namespace conventions: [`docs/team-setup/project-knowledge-conventions.md`](docs/team-setup/project-knowledge-conventions.md) § 9

bm-scribe is **advisory wrapper** over Basic Memory — it doesn't replace the `basic-memory` MCP server. Configure the BM server separately (see Basic Memory's own docs).

## Integration

For wiring this MCP into your LLM-driven implementation workflow (superpowers, hone-ai, vanilla Claude Code, or any harness with MCP support), see [`INTEGRATION.md`](INTEGRATION.md).

For Claude Code, the recommended install packages this playbook as the
`anti-tangent-protocol` plugin, which reads `docs/protocol/core.md` plus the
part matching the agent's role on demand — when a task carries a
Goal/Acceptance-criteria header, or when a controller has just finished a
multi-task plan run and needs `plan_run_report` (see the one-shot install
above). opencode
loads the on-demand document via the slim pointer
(`examples/anti-tangent-pointer.md`).

## Plugins (v0.18.0+)

Two Claude Code plugins extend the MCP server with installable hook enforcement:

### anti-tangent-shunt

Routes I/O-heavy implementer work to a cheap worker model, keeping the implementer's context small and token-efficient. This plugin provides PreToolUse hooks that intercept oversized Read and Bash calls, redirecting them to anti-tangent-mcp's `bulk_read` tool. The server reads the files server-side and delegates the question to a cheap worker model, returning only the answer.

**Install:**

```bash
claude plugin marketplace add patiently/anti-tangent-mcp
claude plugin install anti-tangent-shunt@anti-tangent-mcp
```

See [`plugin/anti-tangent-shunt/README.md`](plugin/anti-tangent-shunt/README.md) for configuration and more.

### anti-tangent-guard

Seven hooks that enforce anti-tangent-mcp's conventions. Five are on by default: four block and the fifth asks. The sixth, the opt-in stop check, also blocks, and the same switch widens the start gate into an opt-in edit gate. The seventh, the opt-in question judge, sends back a question once.

A `PostToolUse` hook on `TaskUpdate` enforces the `validate_completion` gate at task close: when a protocol task (one whose window shows a `validate_task_spec` call, a protocol dispatch or a lightweight marker) is marked completed without running `validate_completion`, or the evidence it was validated against adds comments carrying change history, the guard returns a blocking instruction to reopen, fix, and re-close. A task whose metadata holds `anti_tangent_session_id` closes only on that session's passing review, or on a failing one whose only critical or major findings are `text_matching` ones the human overrode. It detects rather than prevents — `PostToolUse` fires after the state change, so it cannot stop the close itself.

A `PreToolUse` hook on `Edit`/`Write` refuses a write that adds such a comment, before it lands. **Installing this plugin means some of your edits will be rejected until the comment is rewritten.**

A second `PreToolUse` hook, on `Edit`/`Write`/`NotebookEdit`, refuses a dispatched implementer's first edit until `validate_task_spec` has been called, and the close-time hook blocks a full-protocol close whose `validate_completion` ran with no task session (an empty `session_id` is reviewed against a spec with no acceptance criteria). The dispatch prompt's heading is the fingerprint: `## Drift-protection protocol (anti-tangent-mcp)` gates the session, `Drift-protection protocol (lightweight)` exempts it.

A `PostToolUse` hook on `Edit`/`Write`/`NotebookEdit` asks a task for a `check_progress` call, once, when it has made ten edits since `validate_task_spec` without one (`ANTI_TANGENT_PROGRESS_EDITS` changes the ten). It refuses nothing: the edit is kept and the message goes to the model. It is silent when the session has no `validate_task_spec` call, and after `validate_completion`.

A `PreToolUse` hook on `Bash` (`check-ship`) refuses `git push` and `gh pr create` while a `text_matching` finding of an `agent_code` task is open and the human has not submitted `allow text-matching <id>: <reason>` in the main session. It sees only the agent's own `Bash` commands, not a push from a script or another terminal.

**Opt-in, off by default:** with `ANTI_TANGENT_ASK_JUDGE=1` and a `GEMINI_API_KEY`, a `PreToolUse` hook on `AskUserQuestion` (`check-ask`) sends back, once, a question that asks the owner to retry, ship or park after a missed measurement without naming a cause or offering to find one; asking again unchanged goes through. A `gemini-3.1-flash-lite` judge decides, so turning it on sends the question text and each option's label and description to Google. `ANTI_TANGENT_ASK_JUDGE=log` returns nothing and records the judge's verdict on every question, including the repeat that mode `1` would let through unjudged.

**Opt-in, off by default:** `ANTI_TANGENT_EDIT_GATE=subagents` or `all` refuses edits to project files in every subagent, or every session including the main one, until that session has made its own successful `validate_task_spec` call. Paths outside the project root (`CLAUDE_PROJECT_DIR`, else the session's `cwd`) and those matching `ANTI_TANGENT_EDIT_GATE_EXEMPT` (default `docs/**/*.md`) are not gated. The same switch turns on a `Stop`/`SubagentStop` check that asks a session to call `validate_completion` before it stops, once per stretch of edits, so a mid-task pause does not spend the ask. This is for a spec-driven workflow with no plan and no task list. It is a drift guard, not an adversarial control: writes through `Bash` bypass it. To turn it down for one repository, set the variable in that repository's `.claude/settings.local.json` `env` block; it applies from the next session and wins over the launch environment. That same file is a bypass: an agent that writes `off` there disarms the gate for every later session in that repository.

Kill switches: `ANTI_TANGENT_SESSION_GUARD=0` turns off the fingerprinted start gate and the no-session close rule; `ANTI_TANGENT_COMPLETION_GUARD=0` turns off the completion gate only; `ANTI_TANGENT_COMMENT_GUARD=0` turns off comment scanning at both write time and close time; setting all three is what silences the close-time hook entirely; `ANTI_TANGENT_PROGRESS_GUARD=0` turns off the progress reminder; `ANTI_TANGENT_STOP_GUARD=0` turns off the stop check alone; `ANTI_TANGENT_TEXT_MATCH_GUARD=0` turns off the ship gate alone. `ANTI_TANGENT_EDIT_GATE` is independent of all of them.

**Install:**

```bash
claude plugin marketplace add patiently/anti-tangent-mcp
claude plugin install anti-tangent-guard@anti-tangent-mcp
```

See [`plugin/anti-tangent-guard/README.md`](plugin/anti-tangent-guard/README.md) for details.

## Acknowledgements

The hooks in the anti-tangent-shunt plugin are adapted from Spotify's
[shunt](https://github.com/spotify/portal-ai-plugins/tree/main/plugins/shunt)
plugin (Apache-2.0), described by Dimitri Mazmanov in
["Portal by Spotify cut my Claude Code token usage by 90%"](https://engineering.atspotify.com/2026/9/portal-by-spotify-cut-my-claude-code-token-usage-by-90)
(Spotify Engineering, September 2026). Their hook-gated routing, the 350-line
threshold and the explicit non-delegation list are carried over; the
Portal/AiKA transport is replaced by anti-tangent's own provider layer. See
[`THIRD_PARTY_NOTICES.md`](THIRD_PARTY_NOTICES.md).

## Design

Authoritative design: [`docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md`](docs/superpowers/specs/2026-05-07-anti-tangent-mcp-design.md).

## License

MIT — see [`LICENSE`](LICENSE) for full text.
