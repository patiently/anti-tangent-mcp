# Pushing a session to the root cause: findings and proposal

**Status:** investigation, 2026-12-18. Nothing is built or approved. Read against v0.35.0.
**Source:** session transcripts, ruling log and investigation reports of a consumer project that builds an
LLM agent and grades it with live eval runs. Names are left out. Counts marked "keyword" come from a text
match, not from reading every case.

## 1. Answer

anti-tangent can help, and the place to act is not the worker. The worker stopped when told to. The failure was
one step later: the controller turned "bar missed" into a question with the choices *another round / ship
below the bar / park*. "Find out why" was not a choice, so it happened only when the owner typed it in.

## 2. What the transcripts show

1. **The stop rule reached the worker, and the worker stopped.** `debugging.tmpl` says to stop after two
   attempts that leave the same failure. The worker on the worst task had that text. Its brief allowed
   three wording rounds, so it used three, then reported "stopping to ask, not complete".
2. **The controller's questions left out diagnosis.** 25 questions to the owner (keyword; 21 after a hand check, 2026-12-21) reported a missed or disputed
   eval score and offered retry, ship, ticket or park (keyword). One offered a root-cause run, and that was
   after the owner had ordered one on another task 20 minutes earlier. Four times a fourth wording round was
   approved from such a question.
3. **An extra round did harm.** On the worst task, round four took one unwanted behaviour from 1 of 10 runs to
   7 of 12 (p = 0.03). It had deleted the clause that worked.
4. **A written "find the root cause" instruction was not enough.** The project's own prompt-editing skill says
   to capture a trace first, and lists an extra guard rule "just to be safe" as a mistake. The round-four order
   told the worker to read that skill, and then listed the wording edits to make.
5. **anti-tangent saw none of the rounds.** All four ran between one `check_progress` and the final
   `validate_completion`. Round four was ordered by a message to the running worker, so no new spec was
   validated.
6. **The agent-network features were barely used.** Of 120 `validate_task_spec` calls, 4 declared
   `task_kind: experiment`, all for one task, and none sent `boundary_rules`. No plan was validated.
   `agent_code` was unused too, but the installed server was 0.32.0 and that argument needs 0.34.0.

## 3. Gaps in anti-tangent

| Gap | Where |
|---|---|
| The `investigate` skill excludes this case: "Not for a test failing inside a task you are implementing" | `plugin/anti-tangent-protocol/skills/investigate/SKILL.md` |
| A stuck report is redispatched "with the report verbatim as Context", using a stronger model or more effort. That hands the next worker the failed explanation. Finding the cause is not mentioned | `docs/protocol/cycle.md` §7.1, stage 5 |
| "A different failure is progress, not a third attempt". With pass rates, each round fails a little differently, so the limit need never trigger | `internal/prompts/templates/debugging.tmpl` |
| The fix ladder checks only code gates: "Only `commitment` is checked". A task that goes straight to prompt wording is not reported | `internal/prompts/templates/agent_network.tmpl` |

## 4. What the successful investigation did

- It ran on a different, stronger model in a fresh context. The transcripts confirm the model override took
  effect. They do not show whether the model or the brief made the difference.
- Its brief gave the raw evidence and labelled the implementer's reading "claims to check". It banned edits.
- It asked what the model was actually sent at the failing step, how failing runs differed from passing ones,
  a count per cause, and a competing explanation for each.

It found that three misses shared one cause: a rule that lived in an instruction file the failing turns had not
loaded. Runs with the file loaded were right 26 of 26 times, runs without it 12 of 22. Two other suspected
misses were faulty checks, and two were noise.

**The result is mixed so far.** In the first n=10 run after the fixes, 5 of 9 scenarios met the 9/10 bar. The
target of the main fix scored 9/10, but the other four scored 6 to 8. That run included an unrelated edit
since removed; the rerun had not finished when this was written.

## 5. Proposal

### Step 1: a guard hook on the question

A hook in `anti-tangent-guard` that runs before `AskUserQuestion`. When a question reports a failed measurement
and offers to retry, ship, guard or park, it must either state a cause with evidence (a count, a file and line,
a transcript) or offer an investigation. If it does neither, the hook returns it once with that instruction.
The second ask always goes through, so the hook cannot trap a session.

- **Judge with a model, not with patterns.** A question is free text; phrase lists are the wrong tool for it.
- **Test it before it ships.** The 25 questions are a ready positive set, after a hand check of the labels; the
  same sessions' other questions are the negatives. Suggested bar: catch 8 of 10 undiagnosed questions and
  return at most 1 in 20 ordinary ones.
- **What it misses:** a round the controller approves without asking, and a wrong framing nobody questions.

### Step 2: give the controller somewhere to go

- Widen `investigate` to "a measured behaviour missed its bar after two rounds". Use the read-only brief from
  section 4. Required output: each failing case labelled with its cause, how many cases each hypothesis
  explains, one further "why" until the answer is a fact in code, config or data, and fix options with what each
  removes. "Not a problem" is a valid result.
- Cycle stage 5: a stuck report on a measured behaviour goes to `investigate`, not to a stronger implementer.
- Debugging rule: for a pass rate, a change that misses the bar is an attempt whichever cases fail, and a
  neighbour that gets worse counts too.

Without step 1 this is one more instruction that can be skipped (finding 4). Without step 2 the hook has nowhere
to send the session.

### Step 3, later: let the server see the rounds

Report each round to `check_progress` as counts. After two rounds under the bar with no cause evidence, the
server answers "diagnose first". Extend the fix ladder so a `prompt` task shows that the rule was in the prompt at
the failing step. This is the larger change and works only when a session declares such work, which they rarely do
today. Decide after step 1 has run for a while.

## 6. Considered and not recommended

- **Do nothing.** It works while the owner pushes; 20 of the 21 hand-checked questions show it does not happen otherwise.
- **Only strengthen the debugging text.** The worker already followed it.
- **Send every eval failure to the strongest model.** Costly, and some failures are noise or faulty checks.
- **A hard block.** Accepting a known limit is sometimes right.

## 7. Open points

- How the model-judged hook is run. The Claude Code hooks reference lists `AskUserQuestion` as a `PreToolUse`
  matcher and supports prompt hooks there, but documents no per-question state for them. Returning a question
  only once needs state, so the likely shape is a command hook that records what it returned and calls a
  model itself, as the semantic comment tier does. Not tried yet. Matching `SendMessage`, which could catch a
  round ordered without a question, is not documented.
- Which vendor sees the question text: settled 2026-12-21, no vendor ruled out. The judge was tested on
  191 of the project's questions; results and the design are in `2026-12-21-root-cause-nudge-design.md`.
  Hand-checked labels give 21 questions that should be returned, not the 25 the keyword count found.
- The consumer sandbox ran server 0.32.0, guard 0.8.1 and protocol 0.6.0. New work reaches it only when those
  pins move.
