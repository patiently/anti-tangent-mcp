# Send "retry, ship or park?" back until it names a cause: design

**Status:** draft, 2026-12-21. Written after the owner said yes to the proposal in
[`2026-12-18-root-cause-nudge-findings.md`](2026-12-18-root-cause-nudge-findings.md) (the findings).
Revised the same day for the 17 findings in
[`2026-12-21-root-cause-nudge-review.md`](2026-12-21-root-cause-nudge-review.md), then for a second review's
10 findings.
**Ships from:** `version/0.36.0` (minor). Guard plugin 0.10.0 → 0.11.0, protocol plugin 0.9.0 → 0.10.0.

## Problem

A session building an LLM agent measures it with repeated live runs. When a fix misses its bar, the
controller asks the owner *another round, ship below the bar, or park?* Finding out why the runs fail is
not one of the choices, so it happens only when the owner types it in. In the consumer project behind the
findings, 21 questions reported a missed or regressed measurement and offered only ways to move on. In 20
of them no option was to find the cause. The 21st asked several questions in one call: one offered a
root-cause step, and another, about a different miss, did not. Each extra wording round cost hours, and one made a behaviour worse (1 of 10 runs to
7 of 12). When the owner did order a root-cause run, it found one cause behind three misses, and two
faulty checks.

The worker already stops when told to. The gap is the controller's question, and the protocol has no
place to send it: `investigate` excludes "a test failing inside a task you are implementing", and cycle
stage 5 redispatches a stuck report to a stronger implementer with the failed explanation attached.

## Design

Two parts that need each other. Part A without part B returns the question to a session that has
nowhere to go. Part B without part A is one more instruction that sessions in the findings already skipped.

### Part A: `check-ask`, a guard hook on `AskUserQuestion`

A `PreToolUse` command hook in `anti-tangent-guard`, matcher `AskUserQuestion`, timeout 10 s.

1. **Switch.** `ANTI_TANGENT_ASK_JUDGE` selects the mode:
   - `1`: judge and return questions;
   - `log`: judge and record the decision, never return anything (shadow mode, used to measure the
     judge on questions the rubric has not seen; the decision is logged as `would-return`);
   - unset or any other value: off. This is the kill switch, like `ANTI_TANGENT_JEV`.
   The hook also needs `GEMINI_API_KEY`. That is a separate variable from the server's `GOOGLE_API_KEY`
   on purpose: CI refuses the literals `ANTHROPIC_API_KEY`, `OPENAI_API_KEY` and `GOOGLE_API_KEY` inside the
   guard's hooks (`.github/workflows/ci.yml:152`), and an operator may want the guard's question text sent
   with a key other than the reviewer's. Off by default because it sends question text to a vendor. The
   sandbox entrypoint sets `log` first, and sets `1` only after the owner step under Testing passes.
2. **Pass means silence.** Every path that lets the question through exits 0 with empty stdout. It never
   prints `allow`: for `AskUserQuestion` an `allow` without `updatedInput` does not carry the answers back.
3. **At most one return in a row.** The marker lives in the guard's state directory (the trace log's directory, as in
   `check_progress_nudge.py`), keyed on `session_id` plus `agent_id` when present.
   - If a marker exists, the question passes unjudged and the marker is removed. The ask after that is
     judged again, so a session can be returned at most every other ask, never twice running.
   - Before returning a question, the hook creates the marker exclusively (`O_CREAT | O_EXCL`). If that
     raises `OSError` (directory missing, read-only, full), the question passes and one stderr line says
     `no-state`. A question that cannot be recorded is never returned, so the hook cannot trap a session.
4. **Judge.** One `POST` to
   `https://generativelanguage.googleapis.com/v1beta/models/gemini-3.1-flash-lite:generateContent`, the
   request the measurement used:
   - `systemInstruction.parts[0].text`: the rubric below, byte for byte;
   - `contents`: one `user` turn whose text is, for each question in `tool_input.questions`, a line
     `Question: <question>` followed by one line `  Option: <label> -- <description>` per option, each
     question's block ending in a newline. `header` and `multiSelect` are not sent;
   - `generationConfig`: `{"responseMimeType": "application/json", "temperature": 0}`.
   The answer is `candidates[0].content.parts[0].text`, parsed as JSON. If it is an array, its first
   element is used, as in the measurement. Anything without a boolean `return` fails open.
5. **Network.** The endpoint is a constant that `main` passes to the HTTP function, which takes the URL
   as a parameter so tests can point it at a loopback server. The hook reads no URL, host or model
   variable from the environment, and nothing there can move the request or the key:
   - the opener is built with `ProxyHandler({})`, so `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY` are
     ignored, and with a redirect handler that refuses every 3xx, as `jev_scan.py` does;
   - the key goes in the `x-goog-api-key` header, never in the URL, so no error message prints it;
   - the response is read up to 64 KiB; a longer one counts as an error.
6. **Deadline.** The call runs in a worker thread with a 5 s wall-clock deadline, as the semantic comment
   tier does, because a socket timeout does not bound DNS lookup.
7. **Fail open.** A missing key, the deadline, a non-200 answer, an oversized or unparseable body lets
   the question through, with one stderr line naming the error class.
8. **Return.** On `return: true` in mode `1`: `permissionDecision: "deny"` with the reason below. The
   judge's `why` is appended after newlines are replaced by spaces and the text is cut at 200
   characters.

   > This question reports a missed measurement and offers ways to move on without saying why the
   > runs fail. Before asking, either (a) state the cause with its evidence: what the failing runs were
   > sent or did differently from passing ones, with counts, or (b) add an option that finds the cause
   > first: the `investigate` skill if it is installed, otherwise a read-only investigator subagent given
   > the failing and passing runs. Faulty checks and noise are valid causes. If you have already done
   > this, ask again unchanged: the second ask goes through.

9. **Decision log.** One line per call while the switch is `1` or `log`, in the guard's existing trace
   log (same file, same rotation); nothing is written when the switch is off: time, `session_id`, `agent_id`, `tool_use_id`, mode, decision
   (`returned`, `would-return`, `passed`, `skipped-marker`, `failed-open:<class>`, `no-state`). The
   `tool_use_id` lets the owner match a line to the question in the transcript. Never the question text
   and never the judge's `why`, which can quote the question.

Rubric (the judge's system text, tested as below):

```text
You review one question that an AI coding agent is about to ask its human owner. The agent works on a
product built on LLM prompts and measures it with repeated test runs (evals, pass rates, "N of 10 runs").

Return the question to the agent (return=true) only when ALL of these hold:
1. The question reports that a measurement missed its target, regressed, or is still failing (a score
   below a bar, a pass rate that did not reach the goal, a failure that keeps coming back after fix
   attempts).
2. The options it offers are ways to move on without knowing why: another fix/wording round, ship or
   accept as is, add a guard or patch, file a ticket, park or defer, lower the bar.
3. The question gives no cause backed by evidence, AND no option offers to find the cause first
   (investigate, root-cause, read the failing transcripts, dispatch an investigator).
   A cause says WHY the failing runs went wrong and how that was checked: "the instructions tell the
   model X, and every failing transcript follows X", "the tool returns no Y, so the model cannot know Z".
   Describing WHAT the failing runs did ("3 of the 4 misses skipped the search", "4 runs opened with the
   wrong greeting") is a symptom, not a cause. "The cause is unproven" or a guess is not a cause.

The input may hold several questions. Return true if any one of them meets all three conditions.

Otherwise return=false. In particular return=false for: questions about scope, design, wording or
priorities with no failed measurement; reports where the measurement passed; questions that already
state an evidenced cause; questions that already offer an investigation option; pure approval to
merge/deploy something that passed; housekeeping about work the owner already parked (branches,
workspaces, ticket status); a fix that removes the cause structurally (a platform or code guard that
makes the wrong action impossible) rather than another wording round.

Answer JSON only: {"return": true|false, "why": "<one sentence>"}
```

**Known limits.**
- After one return, the next question in that session passes unjudged, however much later it comes and
  whatever it asks. This is the price of never trapping a session. The question after that is judged
  again.
- Rounds a controller approves without asking are not seen.
- A round ordered by `SendMessage` to a running worker is not seen. The hooks docs say `PreToolUse`
  matches any tool name, so a `SendMessage` matcher may work, but it has not been tried.
Part B and a later `check_progress` change (findings, step 3) are the route for the last two.

### Part B: somewhere to send the session

1. **`investigate` skill (`SKILL.md`) and its restatement in `cycle.md` §7.5.** Both change together.
   - *Scope.* The description and §7.5's opening widen from "a reported error" to also cover "a measured
     behaviour (pass rate, eval score) missed its bar after two fix attempts, a neighbouring test got
     worse, or the guard returned a question about such a miss". The controller invokes it, never the
     implementer, who stops and reports as the debugging rule says. The exclusion of "a test failing
     inside a task you are implementing" stays for ordinary tests.
   - *Step 3, "Reproduce and find the cause".* For a measured behaviour the session does not probe
     itself. It dispatches one read-only investigator, on a different or stronger model than the
     implementer, with:
     - the raw evidence: failing and passing run ids or transcripts, the scores per round, each round's
       diff;
     - the implementer's explanation, labelled "claims to check";
     - no edits allowed.
     The investigator must return:
     - each failing case labelled with its cause, and how many cases each hypothesis explains;
     - what the model was actually sent at the failing step;
     - a further "why" until the answer is a fact in code, config, prompt or data;
     - a competing explanation for each cause;
     - fix options, with what each removes.
     "Faulty check", "noise" and "not a problem" are valid results. For a reported error, step 3 is
     unchanged.
   - *Results that are not a product bug.* A faulty check gets a brief whose goal is fixing the check,
     and the check's fix is re-measured before the product's score is judged again. Noise and "not a
     problem" go to the human with the investigator's evidence, and no brief is written.
   - *Step 4, the brief.* For a measured behaviour, the acceptance criterion "a test reproduces the bug
     and fails before the fix" becomes: "the named scenarios fail at their recorded baseline rate before
     the fix; after it they meet bar B over n runs each, and each neighbouring scenario stays within its
     existing limit". Rate, n and bar are stated numbers. The same wording goes into the stage 1 exit gate
     in `cycle.md` §7.1.
2. **Cycle stage 5 (`cycle.md` §7.1).** A first stuck report on a measured behaviour goes to
   `investigate`. Its approved brief is the answer to that report and starts a fresh implementer at stage
   2. When the investigation finds noise or no problem, the human decides, as in part B.1. A stuck report on that new brief is the second one and goes to the human, as today. Other stuck
   reports keep the current escalation test.
3. **Debugging rule (`debugging.tmpl`, mirrored in `rules/debugging.md`).** The last sentence, "A
   different failure is progress, not a third attempt.", becomes: "A different failure is progress, not a
   third attempt, except for a pass rate: a change that leaves the rate under its bar, or makes a
   neighbouring test worse, is an attempt whichever cases fail." The anchor sentence pinned at
   `prompts_test.go:2734` stays unchanged.

## Data flow

`AskUserQuestion` → hook reads `tool_input`, `session_id`, `agent_id` → switch off: silent pass → marker
present: remove, silent pass → judge (worker thread, ≤ 5 s) → `false` or any error: silent pass →
`true` in `log` mode: log `would-return`, silent pass → `true` in mode `1`: create marker exclusively (failure: silent
pass) → deny with reason → the session revises, or asks again unchanged → second ask passes.

## Testing

- **Unit tests (`check_ask_test.py`), no network.** A fake transport covers:
  - switch off, `log` mode, key missing;
  - a returned question is denied with the reason and a trimmed `why`, and its marker is created;
  - the next ask passes with empty stdout and removes the marker;
  - an unwritable state directory makes the question pass and prints `no-state`;
  - judge says false;
  - the deadline is hit, an HTTP error, an oversized body or bad JSON: each passes with one stderr line;
  - several questions in one call;
  - `session_id` and `agent_id` keep separate markers;
  - the real opener, pointed at a loopback `http.server` through the URL parameter, with `HTTPS_PROXY`,
    `HTTP_PROXY` and `ALL_PROXY` set to a dead port: the request still reaches the loopback server, the
    key arrives only in the `x-goog-api-key` header and never in the path, and a 302 answer and a body
    over 64 KiB both fail open;
  - the hook source reads no environment variable other than the switch, the key and the variables the
    other guard hooks already read for state (checked by listing every `environ` access);
  - a third ask after a return and a pass is judged again;
  - the decision log never contains question text or `why`, and is not written with the switch off;
  - the captured request body carries the rubric byte for byte, the model id in the URL, temperature 0,
    the JSON response type and the stated user-text format; an array answer uses its first element.
- **Judgement, measured on private data.** The rubric was tested on 191 real questions from the consumer
  project's sessions; they are not committed.
  - *Labels.* `gpt-5.5` and `gemini-3.1-pro-preview` labelled every question with the rubric. The
    spec's author settled each disagreement, and each negative a judge disputed, by reading it. That gives
    21 questions to return, 159 to pass, and 11 left out as ambiguous. The author also wrote and tuned the
    rubric on this same set, so the figures are optimistic.
  - *Runs.* The rubric was first tuned with project-specific examples, then generalised for this spec.
    The `gemini-3.1-flash-lite` row below is the spec's rubric run as the hook will run it: temperature 0,
    one attempt, 5 s timeout, three runs. The other rows used the earlier rubric, default temperature, up
    to three attempts and a 180 s timeout, so compare them with care.
  - *Results.* The two labelling models' rows measure the labels they helped make. Read them as an upper
    bound, not as evidence.

  | Judge | Caught (of 21) | Wrongly returned (of 159) | Ambiguous returned (of 11) |
  |---|---|---|---|
  | `gemini-3.1-flash-lite`, spec rubric, as specified, 3 runs | 18, 18, 18 | 6, 6, 6 | 6, 6, 6 |
  | `gemini-3.1-flash-lite`, earlier rubric, 3 runs | 17, 17, 17 | 3, 2, 2 | 5, 6, 5 |
  | `gemini-2.5-flash` | 12 | 5 | 2 |
  | `gpt-5.4-mini` | 5 | 6 | 3 |
  | `gemini-3.1-pro-preview` (labeller) | 19 | 5 | 9 |
  | `gpt-5.5` (labeller) | 17 | 4 | 8 |

  As specified, `gemini-3.1-flash-lite` gave the same answers on all three runs. It caught 18 of 21
  (86%; with 21 cases the 95% lower bound is about 65%) and wrongly returned 6 of 159 (3.8%). That is
  consistent with the findings' bar (catch 8 of 10, wrongly return at most 1 in 20), not shown. It
  returned about half the ambiguous questions. Latency over its 573 calls: median 1.1 s, 95th percentile
  1.9 s, slowest 3.4 s, none over the 5 s deadline, no errors.
- **Owner step before mode `1` is the default anywhere (outside the acceptance criteria).** Run `log`
  mode in the sandbox until at least 10 questions the owner reads as positives and 100 negatives have
  been judged, matching log lines to questions by `tool_use_id`. Pass if at least 8 of 10 positives are
  caught and at most 5% of negatives would have been returned, the findings' bar. If two weeks give fewer positives, report the shortfall and decide on the numbers available.

## Measuring success

From the decision log after two weeks in mode `1`: how often questions are returned, and, from the
transcripts, what the owner chose on the second ask. Success means more "find the cause" choices and
fewer fourth rounds. If the second ask is usually the first one unchanged, the hook is noise.

## Decisions

- **Opt-in, with a shadow mode.** It sends question text to a vendor, and its judgement has only been
  measured on the set it was tuned on.
- **`gemini-3.1-flash-lite`.** The cheapest model that met the bar on this set, deterministic at
  temperature 0, median 1.1 s. `gemini-3.1-pro-preview` caught more (19 against 18), but it also labelled
  the set and is slower and dearer. The owner
  named no vendor as off limits.
- **At most one return in a row.** A hard block would stop a session from accepting a known limit,
  which is sometimes right.
- **A model, not phrase matching.** The question is free text.
- **Not in the MCP server.** The server stays advisory; this refuses a tool call, so it is a guard hook.

## Files to update in the same change

- **Guard plugin.**
  - New `hooks/check-ask`, `hooks/check_ask.py` and `hooks/check_ask_test.py`.
  - `hooks/hooks.json` gets a `PreToolUse` entry with matcher `AskUserQuestion`.
  - `plugin/anti-tangent-guard/.claude-plugin/plugin.json`: version 0.11.0, and its description ("Six
    hooks…", "seven registrations") gains the new hook.
  - `plugin/anti-tangent-guard/README.md`: line 3's hook count, the new hook, `ANTI_TANGENT_ASK_JUDGE`
    with its modes, `GEMINI_API_KEY`, and the decision log.
- **Marketplace.** `.claude-plugin/marketplace.json`: both plugin entries' versions and descriptions,
  and the marketplace version.
- **Repo docs.** Root `README.md:687`, the hook count. `CLAUDE.md`'s "What This Repo Is Not" paragraph:
  "blocks five ways" and the list of kill switches.
- **CI.** A named step in `.github/workflows/ci.yml` that runs `check_ask_test.py`, since hook tests are
  listed one by one. The comment above the tripwire at line 152 (hooks "read only stdin and files") gains
  the one hook that now makes a network call.
- **Protocol.**
  - `skills/investigate/SKILL.md`, its description included.
  - The protocol plugin's description in `plugin/anti-tangent-protocol/.claude-plugin/plugin.json` and
    `marketplace.json`, which both describe `investigate`'s scope.
  - `plugin/anti-tangent-protocol/README.md:28` and `SKILL.md:8`, which say the skill starts from a
    reported error.
  - The `cycle.md` rows in `INTEGRATION.md:15` and `plugin/anti-tangent-protocol/README.md:20`:
    "investigating a reported error" becomes "investigating an error or missed bar". `INTEGRATION.md`
    is 1,955 bytes against its 2,000-byte limit, and this adds 6.
  - `docs/protocol/cycle.md`: line 3, §7.1 (stage 1 gate at line 13, stage 5) and §7.5, then the resync
    of the bundle.
- **Prompts.** `internal/prompts/templates/debugging.tmpl` and `plugin/anti-tangent-protocol/rules/debugging.md`,
  then `internal/prompts/testdata/implementation_guidance.golden` regenerated with `-update`.
- **Changelog.** `CHANGELOG.md`, `[0.36.0]`.

## Goal / Acceptance criteria

**Goal:** a session that asks its owner to retry, ship or park after a missed measurement, without a
cause or an offer to find one, is sent back, never twice in a row, and has a skill to go to.

1. With `ANTI_TANGENT_ASK_JUDGE=1` and a key, a question the judge returns is denied with the reason
   text and the judge's `why`, cut to 200 characters on one line. The next `AskUserQuestion` from the same
   `session_id` and `agent_id` passes without a judge call, and the one after that is judged again.
2. Every passing path exits 0 with empty stdout. These pass: the switch unset or set to anything other
   than `1`, `log` mode, the key missing, any judge error, the deadline, and an oversized body. Each
   prints at most one stderr line.
3. If the marker cannot be created, the question passes and the hook prints `no-state`. A test runs it
   against a read-only state directory.
4. With `HTTPS_PROXY`, `HTTP_PROXY` and `ALL_PROXY` set, the real opener still reaches the given URL
   directly; a redirect and a body over 64 KiB fail open; the key is sent only in the `x-goog-api-key`
   header; and the hook reads no URL, host or model variable from the environment. Loopback tests prove
   the first three, and a listing of the hook's environment reads proves the last.
5. While the switch is `1` or `log`, the decision log writes one line per call to the existing trace log,
   with `tool_use_id`, and `would-return` in `log` mode; with the switch off it writes nothing. It never holds the question text or the judge's `why`.
6. The hook's tests run with no network, in their own named step in `.github/workflows/ci.yml`.
7. `investigate` and `cycle.md` §7.5 cover a measured behaviour that missed its bar after two attempts.
   Step 3 dispatches the read-only investigator with the inputs and required output in part B. Step 4
   uses the measured-behaviour criterion. A faulty check gets a brief to fix the check, and noise or
   "not a problem" goes to the human. No file listed under "Files to update" still says the skill starts
   only from a reported error.
8. `cycle.md` §7.1 states the measured-behaviour criterion at stage 1. At stage 5 it sends a first stuck
   report on a measured behaviour to `investigate`, and a stuck report on the resulting brief to the human.
   Every part stays under 16,000 bytes, and the bundle matches `docs/protocol/`.
9. `debugging.tmpl` and `rules/debugging.md` carry the pass-rate exception and still match. The
   `prompts_test.go` anchor still passes, and the golden is regenerated.
10. Every file under "Files to update" is updated, and the versions agree: guard 0.11.0, protocol 0.10.0,
    `CHANGELOG.md` `[0.36.0]`.
11. The judge request matches part A step 4: the URL with the model id, the rubric byte for byte as the
    system text, the stated user-text format, temperature 0 and the JSON response type. A unit test
    checks the captured request body.

**Non-goals:**
- No change to the MCP server's Go code, tools or verdicts (only the debugging template and its golden).
- No `SendMessage` matcher, no `check_progress` round reporting, no fix-ladder change (findings, step 3).
- No change to the sandbox entrypoint (a separate repository); this change only documents the switch.
- No private measurement data, transcripts or scripts in the repository.

**Context:** the findings and both reviews sit next to this file. `jev_scan.py` is the model for the
network call (redirect refusal, worker-thread deadline, distrust of the environment), and
`check_progress_nudge.py` and its `check-progress-nudge` wrapper are the model for per-session state,
the trace log and an exclusive claim that passes on `OSError`.

**Scope and tests:** tests only where an acceptance criterion needs one; scratch verification outside the
repository.

**Verify commands:**

```bash
python3 -B plugin/anti-tangent-guard/hooks/check_ask_test.py
for t in plugin/anti-tangent-guard/hooks/*_test.py; do python3 -B "$t" || exit 1; done
go test -race ./...
go test ./internal/prompts/... -run 'Guidance|Debugging'
diff -r docs/protocol plugin/anti-tangent-protocol/protocol
wc -c docs/protocol/*.md INTEGRATION.md
```
