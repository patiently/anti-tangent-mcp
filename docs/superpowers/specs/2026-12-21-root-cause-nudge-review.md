# Review of 2026-12-21-root-cause-nudge-design.md (Fable 5.2, read-only)

**Verdict:** the design works in outline: the matcher, the deny path, failing open and the once-per-stretch
rule all work. It should not ship as written. Two of the spec's statements are false, one path can trap a
session, and part B leaves the protocol text contradicting itself.

## Major

1. **Trap if the marker cannot be written** (design §A.2). If the state directory (default
   `/tmp/claude-hooks`, set by `ANTI_TANGENT_GUARD_TRACE_LOG`) cannot be written to, every ask is sent back.
   Fix: create the marker exclusively before refusing the question, and let the question through on
   `OSError`, as `check_progress_nudge.py:163-167` does. Add an acceptance criterion and a test.
2. **"Best measured catch rate" is false.** `gemini-3.1-pro-preview` caught 19 and flash-lite 17. Fix: say
   "fewest wrong returns and cheapest; second on catch rate to pro".
3. **The evidence is too thin to claim it meets the bar.**
   - 17 of 21 is 81% against an 80% bar, and the 95% lower bound is about 60%. The rubric was tuned on this
     same set, and its author settled the disputed labels.
   - The two labelling models are also scored as judges, so their rows measure themselves.
   - The 11 ambiguous questions are left out of the score, but the hook will judge questions like them.
   - Fix: say "consistent with the bar, not shown", name the labellers, report what the judge did with the
     11 ambiguous questions, and pin the temperature.
4. **Acceptance criterion 8 cannot be tested.** No minimum sample and no pass rule are given, and an
   implementer cannot read private transcripts. Fix: set a minimum (for example 10 positives and 100
   negatives), set a pass rule, and make it an owner step outside the acceptance criteria.
5. **The positive count contradicts itself.** "21 such questions, one offered a root-cause step" against 21
   labelled for return. The findings' §6 still says "24 of 25". Fix: make both documents agree.
6. **Part B leaves the protocol contradicting itself.**
   - `cycle.md` §7.5 (lines 66-92) restates the skill ("starts from a reported error") and is not listed for
     editing.
   - In `SKILL.md` the session finds the cause itself, but part B dispatches an investigator. Say which step
     changes.
   - The required criterion "a test reproduces the bug and fails before the fix" has no equivalent for a
     pass-rate miss. Fix: define one for a measured behaviour: rate, number of runs, bar.
   - `cycle.md:17` sends a second stuck report to the human. Say how that fits with "investigate first".
7. **A fixed URL does not keep the request where it belongs.** urllib honours `HTTPS_PROXY`. Fix:
   - use `ProxyHandler({})` and refuse redirects;
   - send the key in the `x-goog-api-key` header, never in the URL;
   - cap the response size;
   - extend criterion 3 to cover the proxy variables.

## Medium

8. **Key name.** The server reads `GOOGLE_API_KEY`, and CI fails if that literal appears in the guard's
   hooks. Keep `GEMINI_API_KEY` and say why.
9. **The list of files to update is incomplete.** Missing:
   - a named step for the new test in `ci.yml`;
   - the guard's `plugin.json` and `marketplace.json`;
   - "Six hooks" in the root `README.md:687` and in the guard README;
   - "blocks five ways" in `CLAUDE.md`;
   - the protocol plugin's description of `investigate`;
   - `implementation_guidance.golden`;
   - the anchor in `prompts_test.go:2734`.
10. **No kill switch is defined.** Say that leaving `ANTI_TANGENT_ASK_JUDGE` unset turns the hook off.
11. **The pass path must print nothing:** exit 0 with empty stdout, never `allow`, because `allow` with no
    `updatedInput` breaks `AskUserQuestion`. Add a test.
12. **The judge's `why` can quote the question,** and it goes into a log that is promised never to hold
    question text. Cap its length, strip newlines, or log only the decision.
13. **A socket timeout does not cover DNS lookup.** Run the call in a worker with a wall-clock deadline, as
    `jev_scan.py` does.
14. **The deny text names a skill from another plugin.** The guard can be installed without the protocol
    plugin. Word it as "if available".

## Minor

15. Key the marker on `session_id` plus `agent_id`.
16. After one return the next ask passes unjudged. Record this under "Not covered".
17. Keep the pass-rate rule short, and make it agree with "A different failure is progress".

## Confirmed

- Versions: guard 0.10.0, protocol 0.9.0, branch `version/0.36.0`.
- Protocol limits: `cycle.md` is 8,064 bytes, and the debugging template and its rule copy match.
- Hook behaviour, checked against the Claude Code docs:
  - `AskUserQuestion` can be matched in `PreToolUse`;
  - the deny reason reaches Claude;
  - a hook that times out does not block the call;
  - hooks fire in subagents;
  - `SendMessage` is not documented as a matcher.
- Not verified: the Gemini endpoint's behaviour, the latency, and the measured numbers.
- No consumer-project identifiers were found in either document.

## Second review (Fable 5.2, after the revision)

Verdict: not ready yet. Findings 1, 2, 4, 6 and 8 to 17 were resolved, and 3, 5 and 7 partly. All ten new
findings below are addressed in the spec.

- **N1 (major):** the measured runs were not the specified hook: a different rubric, no temperature,
  retries, a 180 s timeout, and no timing data. Fixed by rerunning as specified, three times: 18 of 21
  caught and 6 of 159 wrongly returned on every run, median 1.1 s, slowest 3.4 s.
- **N2 (major):** a fake transport cannot test the proxy, redirect, header or size-cap behaviour. Fixed:
  the HTTP function takes a URL parameter, and loopback-server tests cover these.
- **N3:** stage 5 gave no route for "faulty check", "noise" or "not a problem". Fixed: a faulty check gets
  a brief to fix the check, and the other two go to the human.
- **N4:** it was unclear who invokes `investigate`, and the hook's first miss fell outside its scope.
  Fixed: the scope covers a returned question, and the controller invokes it.
- **N5:** "return once, then always pass" was wrong. Fixed: at most one return in a row, and the third
  ask is judged again.
- **N6:** the sandbox would have started in mode `1` rather than `log`, the owner bar was 7 of 10 rather
  than 8, and log lines could not be matched to questions. Fixed.
- **N7:** the 21st positive question offered a root-cause step. Fixed: the problem text explains that it
  was a multi-question call.
- **N8:** the decision log's file was unspecified, and shadow mode had no distinct decision. Fixed: it
  writes to the existing trace log, and shadow mode logs `would-return`.
- **N9:** files still saying "reported error" were missing from the list, and so was the CI comment.
  Fixed.
- **N10:** a `SendMessage` matcher may work. Fixed: the spec now says "not tried".

## Third review (Fable 5.2, medium and above only)

Verdict: no major findings. The other fixes from the second review hold, the numbers match the data, and
the hook-behaviour claims match the Claude Code docs. Three medium gaps remained; all are fixed in the spec.

- **M1:** the judge request's shape (URL, system text, user-text format, temperature, response type,
  array answers) was not stated or pinned. A paraphrased rubric would have passed every criterion. Fixed:
  part A step 4 states the request, and criterion 11 plus a unit test check the captured body.
- **M2:** it was unclear whether a call logs while the switch is off. Fixed: nothing is logged when off,
  and both criterion 5 and the tests say so.
- **M3:** `INTEGRATION.md:15` and the protocol README's `cycle.md` row still said "investigating a
  reported error". Fixed: both are listed, with wording that fits `INTEGRATION.md`'s byte limit.
