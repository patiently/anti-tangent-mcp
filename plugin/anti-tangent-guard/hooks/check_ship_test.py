import json
import os
import signal
import subprocess
import tempfile
import time
import unittest

from check_ship import is_gated

HOOKS = os.path.dirname(os.path.abspath(__file__))
PREFIX = "mcp__anti-tangent__"
ID = "f_ab12cd34"
OTHER = "f_99887766"
OVERRIDE = "allow text-matching %s: SMS opt-out is a carrier rule" % ID


def hook_env(log, **extra):
    """The environment a hook runs in: the caller's, without its guard settings
    and plugin root, so a switch exported in the shell decides no test."""
    kept = {k: v for k, v in os.environ.items() if not k.startswith("ANTI_TANGENT_") and k != "CLAUDE_PLUGIN_ROOT"}
    return {**kept, "ANTI_TANGENT_GUARD_TRACE_LOG": log, **extra}


def at(minute):
    return "2030-01-01T10:%02d:00.000Z" % minute


def review(minute, ids, session="s1", tool="check_progress", findings=None, drop_key=False, persisted=False, error=False,
           verdict=None, called=None):
    """One anti-tangent review: the assistant's call and its result, at the
    same minute unless called gives the call's own."""
    envelope = {"tool": tool, "session_id": session, "verdict": verdict or ("fail" if ids else "pass"),
                "findings": findings if findings is not None else
                [{"id": i, "category": "text_matching", "evidence": "bot/reply.py:3 matches " + i} for i in ids or []]}
    if not drop_key:
        envelope["human_override_required"] = ids
    return call(minute, tool, {"session_id": session}, envelope, persisted, error, called)


def spec(minute, session, title="Route the reply", error=False, called=None, **given):
    return call(minute, "validate_task_spec", {"task_title": title, "goal": "g", **given},
                {"tool": "validate_task_spec", "session_id": session, "verdict": "pass", "findings": []}, False, error, called)


def call(minute, tool, given, envelope, persisted=False, error=False, called=None):
    call_id = "toolu_%s_%d_%s" % (tool, minute, envelope["session_id"])
    text = json.dumps(envelope, indent=2)
    inline = "<persisted-output>\nOutput too large (60KB). Full output saved to: /x/y.txt\n</persisted-output>" if persisted else text
    return [
        {"type": "assistant", "timestamp": at(minute if called is None else called), "message": {"role": "assistant", "content": [
            {"type": "tool_use", "id": call_id, "name": PREFIX + tool, "input": given}]}},
        {"type": "user", "timestamp": at(minute), "toolUseResult": text, "message": {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": call_id, "content": inline, **({"is_error": True} if error else {})}]}},
    ]


def untimed(records, end):
    """The records of one call without the time of its "call" or "result"."""
    del records[("call", "result").index(end)]["timestamp"]
    return records


def human(minute, text, source="typed", **extra):
    return [{"type": "user", "timestamp": at(minute), "isSidechain": False, "origin": {"kind": "human"},
             "promptSource": source, "message": {"role": "user", "content": text}, **extra}]


def queued(minute, text, mode="prompt", kind="human"):
    return [{"type": "attachment", "timestamp": at(minute), "isSidechain": False, "attachment": {
        "type": "queued_command", "prompt": text, "commandMode": mode, "origin": {"kind": kind}}}]


def report(minute, text):
    """A main-session tool result that is not an anti-tangent one: a subagent's
    report, with the summary block it pasted."""
    return [{"type": "user", "timestamp": at(minute), "message": {"role": "user", "content": [
        {"type": "tool_result", "tool_use_id": "agent1", "content": text}]}}]


GATED = (
    "git push", "git push origin HEAD --force-with-lease", "git -C d push", "git -c a=b --git-dir x push",
    "cd x && git push", "A=b git push", "make test\ngit push", "(git push)", "true|git push", "git add . ;git push",
    "git \\\n  push", "if ! git push; then exit 1; fi", "/usr/bin/git push",
    "gh pr create", "gh -R o/r pr create --title 'a; b'", "gh pr --repo o/r create",
    "git push>log", "git push>>log 2>&1", "git push<in", "gh pr create>out",
    # The subcommand split by a line continuation, quotes or a backslash.
    "git pu\\\nsh", 'git "pu"sh', "git p''ush", "git pu\\sh", "git pu\\\\\nsh", "gh pr cr'eat'e",
    # shlex cannot tokenise the open quote.
    "git push 'x",
    # A comment ends at its line, whatever it holds.
    "make test # quick\ngit push", "make test # it's\ngit push", "make test # a \\\ngit push", "git push # don't wait",
    # A # that starts no comment.
    "echo a#b; git push", "echo '# a'; git push", 'echo "a # b"; git push', "echo \\# a; git push", "echo a\\ #b; git push",
    "echo a\\\n#b; git push", "echo ${#x}; git push", "echo ${x/ #/}; git push", "echo $'a\\' # '; git push",
    'echo "$(echo "a # b")"; git push', "echo `true # x`; git push", "echo $(date)#b; git push", "cat <<E\n # $(git push)\nE",
)
NOT_GATED = (
    "git pushx", "echo git push", 'git commit -m "a; git push"', "git commit -m 'x\ngit push'",
    "git log", "git -C push log", "git stash push", "gh pr view", "gh issue create", "gh pr list --search create", "",
    "# git push", "git status # next step; git push", "make;# then (git push)", "ls # it's; git push\nls",
    'echo "$x $(date)" ${y} # && git push',
)


class GatedCommandTest(unittest.TestCase):
    def test_gated(self):
        for command in GATED:
            with self.subTest(command):
                self.assertTrue(is_gated(command))

    def test_not_gated(self):
        for command in NOT_GATED:
            with self.subTest(command):
                self.assertFalse(is_gated(command))


class CheckShipTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.main = os.path.join(self.tmp.name, "main.jsonl")
        self.log = os.path.join(self.tmp.name, "guard.log")

    def write(self, path, *groups):
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("not json\n" + "".join(json.dumps(e) + "\n" for group in groups for e in group))

    def run_hook(self, *groups, subagent=None, command="git push", **env):
        if groups or subagent:
            self.write(self.main, *groups)
        if subagent:
            self.write(os.path.join(self.tmp.name, "main", "subagents", "agent-a1.jsonl"), *subagent)
        payload = {"hook_event_name": "PreToolUse", "tool_name": "Bash", "session_id": "main", "transcript_path": self.main,
                   "tool_input": {"command": command}}
        return subprocess.run([os.path.join(HOOKS, "check-ship")], input=json.dumps(payload), capture_output=True, text=True,
                              env=hook_env(self.log, **env), check=False)

    def trace(self):
        if not os.path.exists(self.log):
            return ""
        with open(self.log, encoding="utf-8") as fh:
            return fh.read()

    def assert_refused(self, result, finding=ID):
        self.assertEqual(result.returncode, 2, result.stderr)
        self.assertIn("allow text-matching %s: <reason>" % finding, result.stderr)

    def assert_allowed(self, result):
        self.assertEqual((result.returncode, result.stderr), (0, ""))

    def test_open_id_refuses_with_its_evidence(self):
        result = self.run_hook(review(1, [ID]))
        self.assert_refused(result)
        self.assertIn("bot/reply.py:3 matches " + ID, result.stderr)
        self.assertIn("block | " + ID, self.trace())

    def test_evidence_comes_from_the_latest_finding_with_the_id(self):
        result = self.run_hook(
            review(1, [ID], findings=[{"id": ID, "evidence": "old line"}]),
            review(2, [ID], findings=[{"id": ID + "-2", "evidence": "new\nline"}]),
            review(3, [ID], findings=[]))
        self.assertIn(ID + ": new line", result.stderr)
        self.assertNotIn("old line", result.stderr)

    def test_each_human_record_overrides(self):
        for name, record in {
            "typed": human(2, "ok then\n  " + OVERRIDE + "  \nthanks"),
            "queued": human(2, OVERRIDE, source="queued"),
            "suggestion_accepted": human(2, OVERRIDE, source="suggestion_accepted"),
            "list content": human(2, [{"type": "text", "text": OVERRIDE}]),
            "queued_command": queued(2, OVERRIDE),
        }.items():
            with self.subTest(name):
                if os.path.exists(self.log):
                    os.remove(self.log)
                self.assert_allowed(self.run_hook(review(1, [ID]), record))
                self.assertIn("override | %s SMS opt-out is a carrier rule\n" % ID, self.trace())

    def test_other_records_do_not_override(self):
        assistant = [{"type": "assistant", "timestamp": at(2), "message": {"role": "assistant", "content": [{"type": "text", "text": OVERRIDE}]}}]
        tool_result = [{"type": "user", "timestamp": at(2), "toolUseResult": OVERRIDE, "message": {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": "t", "content": OVERRIDE}]}}]
        no_origin = [{"type": "user", "timestamp": at(2), "message": {"role": "user", "content": OVERRIDE}}]
        for name, record in {
            "assistant message": assistant,
            "tool result": tool_result,
            "another session": human(2, OVERRIDE, source="system", origin={"kind": "peer"}),
            "another agent": human(2, OVERRIDE, origin={"kind": "coordinator"}),
            "queued notification": queued(2, OVERRIDE, mode="task-notification", kind="task-notification"),
            "queued in another mode": queued(2, OVERRIDE, mode="bash"),
            "queued by a peer": queued(2, OVERRIDE, kind="peer"),
            "SDK launch prompt": human(2, OVERRIDE, source="sdk"),
            "launch prompt without origin": no_origin,
            "isMeta": human(2, OVERRIDE, isMeta=True),
            "compaction summary": human(2, OVERRIDE, isCompactSummary=True),
            "sidechain": human(2, OVERRIDE, isSidechain=True),
            "before the id appeared": human(0, OVERRIDE),
            "at the moment it appeared": human(1, OVERRIDE),
            "inside a longer line": human(2, "please " + OVERRIDE),
            "empty reason": human(2, "allow text-matching %s:   " % ID),
            "reason of control characters": human(2, "allow text-matching %s: \u0007​" % ID),
        }.items():
            with self.subTest(name):
                self.assert_refused(self.run_hook(review(1, [ID]), record))

    def test_subagent_transcript_cannot_override(self):
        self.assert_refused(self.run_hook(subagent=[review(1, [ID]), human(2, OVERRIDE), queued(2, OVERRIDE)]))

    def test_suffix_is_ignored_both_ways(self):
        self.assert_allowed(self.run_hook(review(1, [ID + "-2"]), human(2, OVERRIDE)))
        self.assert_allowed(self.run_hook(review(1, [ID]), human(2, OVERRIDE.replace(ID, ID + "-2"))))

    def test_another_open_id_refuses_and_is_named(self):
        result = self.run_hook(review(1, [OTHER, ID]), human(2, OVERRIDE))
        self.assert_refused(result, OTHER)
        self.assertNotIn(ID, result.stderr)

    def test_latest_result_with_the_key_decides(self):
        # Written out of order: timestamps decide, not lines.
        self.assert_allowed(self.run_hook(review(3, [], tool="validate_completion"), review(1, [ID])))
        self.assertIn("pass | none-open", self.trace())
        self.assert_refused(self.run_hook(review(1, [ID]), review(2, None, drop_key=True)))
        self.assert_refused(self.run_hook(review(1, [ID]), review(2, [], error=True)))

    def test_tied_reviews_keep_every_id_either_lists(self):
        opened, clean = review(1, [ID]), review(1, [], tool="validate_completion")
        self.assert_refused(self.run_hook(opened, subagent=[clean]))
        self.assert_refused(self.run_hook(clean, subagent=[opened]))
        self.assert_allowed(self.run_hook(opened, review(2, [], tool="validate_completion"), subagent=[clean]))

    def test_a_review_called_before_the_id_was_listed_does_not_close_it(self):
        opened = review(3, [ID], called=2)
        slow = review(4, [], tool="validate_completion", called=1)
        after = review(6, [], tool="validate_completion", called=5)
        for name, main, subagent in (("id in the main file", opened, slow), ("id in the subagent's file", slow, opened)):
            with self.subTest(name):
                self.assert_refused(self.run_hook(main, subagent=[subagent]))
                self.assert_allowed(self.run_hook(main, human(5, OVERRIDE), subagent=[subagent]))
                self.assert_allowed(self.run_hook(main, after, subagent=[subagent]))

    def test_a_review_whose_call_has_no_time_closes_nothing(self):
        clean = untimed(review(2, [], tool="validate_completion"), "call")
        self.assert_refused(self.run_hook(review(1, [ID]), clean))

    def test_a_listing_without_a_time_puts_no_override_after_it(self):
        listing = untimed(review(4, [ID]), "result")
        for minute in (2, 6):
            with self.subTest(minute):
                self.assert_refused(self.run_hook(listing, human(minute, OVERRIDE)))
        self.assert_refused(self.run_hook(listing, human(2, OVERRIDE), review(5, [ID])))
        self.assert_allowed(self.run_hook(listing, review(5, [ID]), human(6, OVERRIDE)))

    def test_a_listing_without_a_time_is_not_closed_by_a_review(self):
        clean = review(3, [], tool="validate_completion", called=2)
        self.assert_refused(self.run_hook(clean, untimed(review(4, [ID]), "result")))

    def test_a_clean_session_does_not_close_anothers_id(self):
        self.assert_refused(self.run_hook(review(1, [ID]), review(2, [], session="s2")))

    def test_override_after_a_later_relisting_is_not_needed(self):
        self.assert_allowed(self.run_hook(review(1, [ID]), human(2, OVERRIDE), review(3, [ID], tool="validate_completion")))

    def test_id_open_only_in_a_subagent(self):
        self.assert_refused(self.run_hook(subagent=[review(1, [ID])]))
        self.assert_allowed(self.run_hook(human(2, OVERRIDE), subagent=[review(1, [ID])]))

    def test_superseded_session(self):
        def after(*later):
            return self.run_hook(spec(1, "s1", agent_code=True), review(2, [ID]), *later)
        self.assert_allowed(after(spec(3, "s2", title=" Route the reply ", agent_code=True)))
        for name, later in {
            "another title": spec(3, "s2", title="Another task", agent_code=True),
            "a failed call": spec(3, "s2", error=True, agent_code=True),
            "an earlier session": spec(0, "s0", agent_code=True),
            "agent_code absent": spec(3, "s2"),
            "agent_code false": spec(3, "s2", agent_code=False),
            "a call that overlapped the first": spec(3, "s2", agent_code=True, called=0),
            "a call without a time": untimed(spec(3, "s2", agent_code=True), "call"),
            "a result without a time": untimed(spec(3, "s2", agent_code=True), "result"),
        }.items():
            with self.subTest(name):
                self.assert_refused(after(later))

    def test_persisted_result_is_read_from_the_record(self):
        self.assert_refused(self.run_hook(review(1, [ID], persisted=True)))

    def test_pasted_envelope_is_not_a_result(self):
        pasted = [{"type": "user", "timestamp": at(1), "message": {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": "bash1", "content": json.dumps({"session_id": "s1", "human_override_required": [ID]})}]}}]
        self.assert_allowed(self.run_hook(pasted))

    def test_trace_line_is_one_clean_field(self):
        reason = "a|b c\u001b[31m" + "x" * 300
        self.assert_allowed(self.run_hook(review(1, [ID]), human(2, "allow text-matching %s: %s" % (ID, reason))))
        recorded = self.trace().splitlines()[-1].split(" | ")[-1]
        self.assertEqual(recorded, ID + " " + ("abc[31m" + "x" * 300)[:200])

    def test_ungated_command_is_allowed_silently(self):
        self.assert_allowed(self.run_hook(review(1, [ID]), command="echo git push"))
        self.assertEqual(self.trace(), "")

    def test_wrapper_starts_python_for_every_gated_command(self):
        # The stand-in python3 leaves an error line whenever it is started.
        path = self.fake_python()
        for command in GATED:
            with self.subTest(command):
                if os.path.exists(self.log):
                    os.remove(self.log)
                self.run_hook(command=command, PATH=path)
                self.assertIn("error | python-exit=2", self.trace())

    def test_wrapper_reads_escaped_json(self):
        self.write(self.main, review(1, [ID]))
        payload = json.dumps({"transcript_path": self.main, "tool_input": {"command": "git push"}}).replace("push", "\\u0070ush")
        self.assert_refused(subprocess.run([os.path.join(HOOKS, "check-ship")], input=payload, capture_output=True, text=True,
                                           env=hook_env(self.log), check=False))

    def test_ordinary_command_does_not_start_python(self):
        path = self.fake_python()
        for command in ("git status", 'grep -n "a\\|b" f.txt', "printf 'x\n' \\\n  > out"):
            with self.subTest(command):
                self.assert_allowed(self.run_hook(command=command, PATH=path))
                self.assertEqual(self.trace(), "")

    def test_unreadable_main_transcript_allows_with_a_trace(self):
        self.assert_allowed(self.run_hook())
        self.assertIn("skip | unreadable-transcript", self.trace())

    def test_unreadable_subagent_file_is_skipped_with_a_trace(self):
        folder = os.path.join(self.tmp.name, "main", "subagents")
        os.makedirs(folder)
        os.symlink(os.path.join(folder, "gone"), os.path.join(folder, "agent-x.jsonl"))
        self.assert_refused(self.run_hook(review(1, [ID])))
        self.assertIn("skip-file | agent-x.jsonl", self.trace())

    def test_unreadable_payload_allows_with_a_trace(self):
        for payload in ("git push, not JSON", '["git push"]'):
            with self.subTest(payload):
                if os.path.exists(self.log):
                    os.remove(self.log)
                self.assert_allowed(subprocess.run(
                    [os.path.join(HOOKS, "check-ship")], input=payload, capture_output=True, text=True,
                    env=hook_env(self.log), check=False))
                self.assertIn("skip | bad-payload", self.trace())

    def test_a_check_killed_midway_leaves_its_start_line(self):
        # Opening a FIFO nobody writes to blocks, as a transcript too large to
        # read in time would until the hook's timeout kills it.
        os.mkfifo(self.main)
        payload = {"session_id": "main", "transcript_path": self.main, "tool_input": {"command": "git push"}}
        with subprocess.Popen([os.path.join(HOOKS, "check-ship")], stdin=subprocess.PIPE, text=True, start_new_session=True,
                              env=hook_env(self.log)) as hook:
            try:
                hook.stdin.write(json.dumps(payload))
                hook.stdin.close()
                deadline = time.monotonic() + 5
                while not self.trace() and time.monotonic() < deadline:
                    time.sleep(0.02)
                self.assertIsNone(hook.poll())
            finally:
                os.killpg(hook.pid, signal.SIGKILL)
        self.assertIn("ship | start", self.trace())

    def test_kill_switch(self):
        self.assert_allowed(self.run_hook(review(1, [ID]), ANTI_TANGENT_TEXT_MATCH_GUARD="0"))

    def test_body_that_cannot_start_allows(self):
        self.assert_allowed(self.run_hook(review(1, [ID]), PATH=self.fake_python()))
        self.assertIn("error | python-exit=2", self.trace())

    def fake_python(self):
        path = os.path.join(self.tmp.name, "bin")
        os.makedirs(path)
        with open(os.path.join(path, "python3"), "w", encoding="utf-8") as fh:
            fh.write("#!/bin/sh\ncat >/dev/null\nexit 2\n")
        os.chmod(os.path.join(path, "python3"), 0o755)
        return path + os.pathsep + os.environ["PATH"]


class TaskCloseTest(unittest.TestCase):
    """check-task-complete on a close whose last validate_completion failed."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)

    def close(self, *main, subagent=(), stored=None):
        path = os.path.join(self.tmp.name, "main.jsonl")
        begin = self.update(0, "in_progress")
        folder = os.path.join(self.tmp.name, "main", "subagents")
        os.makedirs(folder, exist_ok=True)
        for target, groups in ((path, (begin, *main)), (os.path.join(folder, "agent-a1.jsonl"), subagent)):
            with open(target, "w", encoding="utf-8") as fh:
                fh.write("".join(json.dumps(e) + "\n" for group in groups for e in group))
        self.log = os.path.join(self.tmp.name, "guard.log")
        payload = {"hook_event_name": "PostToolUse", "tool_name": "TaskUpdate", "session_id": "main", "transcript_path": path,
                   "tool_input": {"taskId": "1", "status": "completed",
                                  **({"metadata": {"anti_tangent_session_id": stored}} if stored else {})}}
        return subprocess.run([os.path.join(HOOKS, "check-task-complete")], input=json.dumps(payload), capture_output=True,
                              text=True, check=False, env=hook_env(self.log))

    def update(self, minute, status):
        return [{"type": "assistant", "timestamp": at(minute), "message": {"role": "assistant", "content": [
            {"type": "tool_use", "id": "t%d" % minute, "name": "TaskUpdate", "input": {"taskId": "1", "status": status}}]}}]

    def completion(self, minute, ids, *extra, called=None):
        findings = [{"id": i, "severity": "critical", "category": "text_matching", "evidence": "e"} for i in ids]
        return review(minute, ids, tool="validate_completion", findings=findings + list(extra), verdict="fail",
                      called=called)

    BLOCK = ("DONE\n\nanti-tangent envelope\n  tool:          validate_completion\n  session_id:    s1\n"
             "  verdict:       fail\n  human_override_required: %s\n" % ID)

    def pasted(self, minute):
        return report(minute, self.BLOCK)

    def test_overridden_findings_do_not_reopen_the_task(self):
        minor = {"id": OTHER, "severity": "minor", "category": "quality", "evidence": "e"}
        for name, result in {
            "called in this session": lambda: self.close(self.completion(1, [ID], minor), human(3, OVERRIDE)),
            "pasted by a subagent": lambda: self.close(self.pasted(2), human(3, OVERRIDE), subagent=[self.completion(1, [ID])]),
        }.items():
            with self.subTest(name):
                got = result()
                self.assertEqual((got.returncode, got.stderr), (0, ""))
                with open(self.log, encoding="utf-8") as fh:
                    self.assertIn("override | %s SMS opt-out is a carrier rule\n" % ID, fh.read())

    def test_a_stored_session_id_takes_only_its_own_sessions_override(self):
        own = self.completion(1, [ID])
        another = review(2, [OTHER], session="s2", tool="validate_completion", verdict="fail")
        override, anothers_override = human(3, OVERRIDE), human(3, OVERRIDE.replace(ID, OTHER))
        background = [{"type": "user", "timestamp": at(2), "origin": {"kind": "task-notification"}, "message": {
            "role": "user", "content": "<task-notification>\n<result>%s</result>\n</task-notification>" % self.BLOCK}}]
        for name, code, stored, main, subagent in (
            ("overridden, with another session failing later", 0, "s1", (own, another, override), []),
            ("no override", 2, "s1", (own,), []),
            ("only the other session's override", 2, "s1", (own, another, anothers_override), []),
            ("that override does cover the other session", 0, "s2", (own, another, anothers_override), []),
            ("background report, overridden", 0, "s1", (background, override), [own]),
            ("background report, no override", 2, "s1", (background,), [own]),
            ("background report without the subagent's transcript", 2, "s1", (background, override), []),
        ):
            with self.subTest(name):
                got = self.close(*main, subagent=subagent, stored=stored)
                self.assertEqual(got.returncode, code, got.stderr)
                self.assertEqual("TASK CLOSED ON A FAILED" in got.stderr, code == 2)

    def test_an_overlapping_review_does_not_close_an_id_without_an_override(self):
        opened = review(3, [OTHER], called=2)
        slow = self.completion(4, [ID], called=1)
        after = self.completion(6, [ID], called=5)
        for name, main, subagent in (("id in the main file", opened, slow), ("id in the subagent's file", slow, opened)):
            with self.subTest(name):
                self.assertEqual(self.close(main, self.pasted(5), human(7, OVERRIDE), subagent=[subagent]).returncode, 2)
                self.assertEqual(self.close(main, self.pasted(5), after, human(7, OVERRIDE), subagent=[subagent]).returncode, 0)

    def test_reopened_task_needs_a_review_from_after_the_reopen(self):
        # Closed at 4 and reopened at 5; the close under test comes last.
        reopened = (human(3, OVERRIDE), self.update(4, "completed"), self.update(5, "in_progress"))
        before, after = self.completion(1, [ID]), self.completion(6, [ID])
        batched = self.completion(6, [ID], called=4)
        no_call_time = untimed(self.completion(6, [ID]), "call")
        for name, code, main, subagent in (
            ("a pasted copy of the subagent's earlier review", 2, (*reopened, self.pasted(7)), [before]),
            ("a pasted copy of this session's earlier review", 2, (before, *reopened, self.pasted(7)), []),
            ("a new review in a subagent", 0, (*reopened, self.pasted(7)), [before, after]),
            ("a new review in this session", 0, (before, *reopened, after), []),
            ("a call in the batch that reopened it", 2, (batched[:1], *reopened, batched[1:], human(7, OVERRIDE)), []),
            ("a subagent's call from before the reopen", 2, (*reopened, self.pasted(7), human(7, OVERRIDE)), [batched]),
            ("a new review whose call has no time", 2, (*reopened, no_call_time, human(7, OVERRIDE)), []),
            ("a review whose call has no time, without a reopen", 0, (no_call_time, human(7, OVERRIDE)), []),
            ("a second in_progress without a close", 0, (human(3, OVERRIDE), self.update(5, "in_progress"), self.pasted(7)), [before]),
            ("the close under test already recorded", 0, (self.pasted(2), human(3, OVERRIDE), self.update(8, "completed")), [before]),
        ):
            with self.subTest(name):
                self.assertEqual(self.close(*main, subagent=subagent).returncode, code)

    def test_anything_else_still_reopens_it(self):
        major = {"id": OTHER, "severity": "major", "category": "correctness", "evidence": "e"}
        lost = {"id": OTHER, "severity": "critical", "category": "session_not_found", "evidence": "e"}

        def expired(minute, called=None):
            return review(minute, [], tool="validate_completion", findings=[lost], drop_key=True, verdict="fail", called=called)
        for name, main in {
            "no override": (self.completion(1, [ID]),),
            "override written by the agent": (self.completion(1, [ID]), report(3, OVERRIDE)),
            "a second id without one": (self.completion(1, [ID, OTHER]), human(3, OVERRIDE)),
            "an id a later check_progress opened": (self.completion(1, [ID]), human(3, OVERRIDE), review(4, [ID, OTHER])),
            "another major finding": (self.completion(1, [ID], major), human(3, OVERRIDE)),
            "a failed retry after the override": (self.completion(1, [ID]), human(3, OVERRIDE), self.completion(4, [ID], major)),
            "a failed retry on an expired session": (self.completion(1, [ID]), human(3, OVERRIDE), expired(4)),
            "a retry on an expired session whose result has no time": (
                self.completion(1, [ID]), human(3, OVERRIDE), untimed(expired(4), "result")),
            "an expired session's answer that overlapped the last review": (
                expired(3, called=2), self.completion(4, [ID], called=1), human(5, OVERRIDE)),
            "another major finding in a review whose result has no time": (
                self.completion(1, [ID]), human(3, OVERRIDE), untimed(self.completion(4, [ID], major), "result")),
            "another major finding in a review that overlapped the last": (
                self.completion(3, [ID], major, called=2), self.completion(4, [ID], called=1), human(5, OVERRIDE)),
            "a fail with nothing open": (self.completion(1, [], major), human(3, OVERRIDE)),
            "another major finding in a review tied with the last": (
                self.completion(1, [ID], major), self.completion(1, [ID]), human(3, OVERRIDE)),
            "a pasted block whose review is not in the transcripts": (self.pasted(2), human(3, OVERRIDE)),
        }.items():
            with self.subTest(name):
                got = self.close(*main)
                self.assertEqual(got.returncode, 2)
                self.assertIn("TASK CLOSED ON A FAILED anti-tangent VERDICT", got.stderr)


if __name__ == "__main__":
    unittest.main()
