# Completion guard (optional, `anti-tangent-guard` plugin)

The `anti-tangent-guard` plugin turns the DONE-gate (§5.3 of
[`controller.md`](../protocol/controller.md)) into an automated
check instead of a prompt-only convention. It installs one `PostToolUse`
hook on `TaskUpdate`: whenever a protocol task's status flips to `completed`, the hook
scans the transcript window for that task for a pass signal — either a
direct `mcp__anti-tangent__validate_completion` call, or a pasted
`summary_block` tagged `tool: validate_completion`. **This is why
implementers must paste the block verbatim (§4.2 step 3 of [`implementer.md`](../protocol/implementer.md)): when
the gate ran in a subagent's own session, the pasted block is the only proof
the gate ran that the hook accepts.** On `verdict: fail` the hook also reads
the subagents' transcripts, beside the main one, for that review and the
human's overrides of its findings.

`PostToolUse` fires after the status change has already landed, so the hook
cannot prevent the close — this is post-close detection plus a mandated
recovery flow. It blocks (`exit 2`,
returning the reason to the model as something it must address before its
next action) in five cases:

1. No pass signal is present anywhere in the window of a protocol task.
2. The most recent signal carries `verdict: fail`.
3. The evidence that call submitted adds comment lines carrying change history
   (a scan of added lines against a small pattern set; see the
   `anti-tangent-guard` README's "Comment-hygiene scan at close" for what it
   catches and misses).
4. The last `validate_completion` ran with no task session, and nothing shows a
   lightweight dispatch.
5. The task's metadata holds an `anti_tangent_session_id`, and the window shows
   no signal from that session.

All five name the same recovery: reopen with `status=in_progress`, address what
the message asks for — the findings, the flagged comment, the missing session —
re-run `validate_completion`, then re-close. The fifth has a shorter one for a
redispatched task, whose stored id is out of date: close it again with the
corrected id in `metadata`, without reopening it.

A `verdict: fail` whose only critical or major findings are `text_matching` ones
the human overrode is let through, for a task with a stored id too when the
failing review is that session's own. If the task was reopened,
`validate_completion` has to run again before the re-close, and its `fail` is
then accepted; a review called before the reopen is not, even when its result
came back later.

**Store the session id when tasks run in parallel.** Write the implementer's
`session_id` to the task's metadata as `anti_tangent_session_id`, in the closing
`TaskUpdate` or an earlier one. Only that session's reviews then count for the
task, so another task's passing report cannot close it, and the hook also accepts
the envelope from a background subagent's report (a task notification), which it
does not read otherwise. A later value replaces the stored one and `null` clears
it. The guard README's "Window scoping" has the details.

That scan is narrower than the comment policy it enforces (§4.4 of
[`implementer.md`](../protocol/implementer.md)): a small fixed pattern set covering full-line, trailing,
one-line `/* … */` comments, and starred block interiors — an unstarred
block interior is a known miss. It reads a submitted diff, or for a
completion carrying `final_files`, the lines git reports as added — so
work already committed before the close is not scanned at all. Prose
narration ("previously", "no longer", "this replaced") is left to the
reviewer rather than the scanner, since it can't be pattern-matched
without false positives. A clean hook run is not proof the comment policy
was followed.

`ANTI_TANGENT_COMPLETION_GUARD=0` turns off the completion gate only (the
stored-id block included),
`ANTI_TANGENT_COMMENT_GUARD=0` turns off comment scanning, and (guard 0.5.0+)
`ANTI_TANGENT_SESSION_GUARD=0` turns off the session rules; setting all three
is what disables the hook outright, before it reads anything. It also fails open on its own errors (missing
transcript, absent `jq`/`python3`, malformed input): it never blocks a close
because the hook itself broke. Requires a
server ≥ 0.18.0 — an older server never emits the `tool:` tag the guard keys
on, so every close backed only by a pasted block (no direct tool call in the
window) blocks with the no-signal message even when the gate genuinely ran.
Like the shunt hooks, this is an installable plugin, not server behavior —
the server stays advisory (root `CLAUDE.md`, "What This Repo Is Not");
enforcement is opt-in at the harness layer.

**The same plugin also installs a `PreToolUse` hook on `Edit`/`Write`.**
Unlike the completion guard above, this one can genuinely prevent a write: it
refuses (`exit 2`) an `Edit` or `Write` that adds a comment carrying change
history, before the write ever lands — an implementing subagent whose edit is
refused this way should rewrite the flagged comment and retry, the same
recovery `implementer.md` §4.4 describes. It fires per tool call regardless of session, so it
needs no controller-side transcript visibility to reach a subagent's own
writes. Kill switch: `ANTI_TANGENT_COMMENT_GUARD=0` — separate
from `ANTI_TANGENT_COMPLETION_GUARD` above, and it also disables the
completion guard's own close-time comment scan. See the guard plugin's
README for what the write-time scanner can and cannot see.

**It also installs a `PreToolUse` hook on `Bash`, `check-ship`.** It refuses
`git push` and `gh pr create` while a `text_matching` finding of an
`agent_code` task is open and the human has not submitted
`allow text-matching <id>: <reason>` in the main session. Requires a server
≥ 0.34.0; with an older one nothing is ever open. A failure of the hook itself
(no `python3`, an unreadable transcript, a malformed payload) allows the command. Kill switch:
`ANTI_TANGENT_TEXT_MATCH_GUARD=0`, which turns off this hook alone. What it
cannot see is listed under "Ship gate" in the guard plugin's README.
