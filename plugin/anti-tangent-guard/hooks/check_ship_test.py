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


def at(minute):
    return "2030-01-01T10:%02d:00.000Z" % minute


def review(minute, ids, session="s1", tool="check_progress", findings=None, drop_key=False, persisted=False, error=False,
           verdict=None):
    """One anti-tangent review: the assistant's call and its result."""
    envelope = {"tool": tool, "session_id": session, "verdict": verdict or ("fail" if ids else "pass"),
                "findings": findings if findings is not None else
                [{"id": i, "category": "text_matching", "evidence": "bot/reply.py:3 matches " + i} for i in ids or []]}
    if not drop_key:
        envelope["human_override_required"] = ids
    return call(minute, tool, {"session_id": session}, envelope, persisted, error)


def spec(minute, session, title="Route the reply", error=False):
    return call(minute, "validate_task_spec", {"task_title": title, "goal": "g"},
                {"tool": "validate_task_spec", "session_id": session, "verdict": "pass", "findings": []}, False, error)


def call(minute, tool, given, envelope, persisted=False, error=False):
    call_id = "toolu_%s_%d_%s" % (tool, minute, envelope["session_id"])
    text = json.dumps(envelope, indent=2)
    inline = "<persisted-output>\nOutput too large (60KB). Full output saved to: /x/y.txt\n</persisted-output>" if persisted else text
    return [
        {"type": "assistant", "timestamp": at(minute), "message": {"role": "assistant", "content": [
            {"type": "tool_use", "id": call_id, "name": PREFIX + tool, "input": given}]}},
        {"type": "user", "timestamp": at(minute), "toolUseResult": text, "message": {"role": "user", "content": [
            {"type": "tool_result", "tool_use_id": call_id, "content": inline, **({"is_error": True} if error else {})}]}},
    ]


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


class GatedCommandTest(unittest.TestCase):
    def test_gated(self):
        for command in ("git push", "git push origin HEAD --force-with-lease", "git -C d push", "git -c a=b --git-dir x push",
                        "cd x && git push", "A=b git push", "make test\ngit push", "(git push)", "true|git push", "git add . ;git push",
                        "git \\\n  push", "if ! git push; then exit 1; fi", "/usr/bin/git push",
                        "gh pr create", "gh -R o/r pr create --title 'a; b'", "gh pr --repo o/r create",
                        "make test # quick\ngit push",
                        "git push>log", "git push>>log 2>&1", "git push<in", "gh pr create>out",
                        # shlex cannot tokenise the open quote.
                        "git push # don't wait"):
            self.assertTrue(is_gated(command), command)

    def test_not_gated(self):
        for command in ("git pushx", "echo git push", 'git commit -m "a; git push"', "git commit -m 'x\ngit push'",
                        "git log", "git -C push log", "git stash push", "gh pr view", "gh issue create", "gh pr list --search create",
                        "# git push", ""):
            self.assertFalse(is_gated(command), command)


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
                              env={**os.environ, "ANTI_TANGENT_GUARD_TRACE_LOG": self.log, **env}, check=False)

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

    def test_a_clean_session_does_not_close_anothers_id(self):
        self.assert_refused(self.run_hook(review(1, [ID]), review(2, [], session="s2")))

    def test_override_after_a_later_relisting_is_not_needed(self):
        self.assert_allowed(self.run_hook(review(1, [ID]), human(2, OVERRIDE), review(3, [ID], tool="validate_completion")))

    def test_id_open_only_in_a_subagent(self):
        self.assert_refused(self.run_hook(subagent=[review(1, [ID])]))
        self.assert_allowed(self.run_hook(human(2, OVERRIDE), subagent=[review(1, [ID])]))

    def test_superseded_session(self):
        def after(*later):
            return self.run_hook(spec(1, "s1"), review(2, [ID]), *later)
        self.assert_allowed(after(spec(3, "s2", title=" Route the reply ")))
        self.assert_refused(after(spec(3, "s2", title="Another task")))
        self.assert_refused(after(spec(3, "s2", error=True)))
        self.assert_refused(after(spec(0, "s0")))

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
                    env={**os.environ, "ANTI_TANGENT_GUARD_TRACE_LOG": self.log}, check=False))
                self.assertIn("skip | bad-payload", self.trace())

    def test_a_check_killed_midway_leaves_its_start_line(self):
        # Opening a FIFO nobody writes to blocks, as a transcript too large to
        # read in time would until the hook's timeout kills it.
        os.mkfifo(self.main)
        payload = {"session_id": "main", "transcript_path": self.main, "tool_input": {"command": "git push"}}
        with subprocess.Popen([os.path.join(HOOKS, "check-ship")], stdin=subprocess.PIPE, text=True, start_new_session=True,
                              env={**os.environ, "ANTI_TANGENT_GUARD_TRACE_LOG": self.log}) as hook:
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

    def close(self, *main, subagent=()):
        path = os.path.join(self.tmp.name, "main.jsonl")
        begin = [{"type": "assistant", "timestamp": at(0), "message": {"role": "assistant", "content": [
            {"type": "tool_use", "id": "t0", "name": "TaskUpdate", "input": {"taskId": "1", "status": "in_progress"}}]}}]
        folder = os.path.join(self.tmp.name, "main", "subagents")
        os.makedirs(folder, exist_ok=True)
        for target, groups in ((path, (begin, *main)), (os.path.join(folder, "agent-a1.jsonl"), subagent)):
            with open(target, "w", encoding="utf-8") as fh:
                fh.write("".join(json.dumps(e) + "\n" for group in groups for e in group))
        self.log = os.path.join(self.tmp.name, "guard.log")
        payload = {"hook_event_name": "PostToolUse", "tool_name": "TaskUpdate", "session_id": "main", "transcript_path": path,
                   "tool_input": {"taskId": "1", "status": "completed"}}
        return subprocess.run([os.path.join(HOOKS, "check-task-complete")], input=json.dumps(payload), capture_output=True,
                              text=True, check=False, env={**os.environ, "ANTI_TANGENT_GUARD_TRACE_LOG": self.log,
                                                       "ANTI_TANGENT_COMPLETION_GUARD": "1"})

    def completion(self, minute, ids, *extra):
        findings = [{"id": i, "severity": "critical", "category": "text_matching", "evidence": "e"} for i in ids]
        return review(minute, ids, tool="validate_completion", findings=findings + list(extra), verdict="fail")

    PASTED = report(2, "DONE\n\nanti-tangent envelope\n  tool:          validate_completion\n  session_id:    s1\n"
                       "  verdict:       fail\n  human_override_required: %s\n" % ID)

    def test_overridden_findings_do_not_reopen_the_task(self):
        minor = {"id": OTHER, "severity": "minor", "category": "quality", "evidence": "e"}
        for name, result in {
            "called in this session": lambda: self.close(self.completion(1, [ID], minor), human(3, OVERRIDE)),
            "pasted by a subagent": lambda: self.close(self.PASTED, human(3, OVERRIDE), subagent=[self.completion(1, [ID])]),
        }.items():
            with self.subTest(name):
                got = result()
                self.assertEqual((got.returncode, got.stderr), (0, ""))
                with open(self.log, encoding="utf-8") as fh:
                    self.assertIn("override | %s SMS opt-out is a carrier rule\n" % ID, fh.read())

    def test_anything_else_still_reopens_it(self):
        major = {"id": OTHER, "severity": "major", "category": "correctness", "evidence": "e"}
        lost = {"id": OTHER, "severity": "critical", "category": "session_not_found", "evidence": "e"}
        for name, main in {
            "no override": (self.completion(1, [ID]),),
            "override written by the agent": (self.completion(1, [ID]), report(3, OVERRIDE)),
            "a second id without one": (self.completion(1, [ID, OTHER]), human(3, OVERRIDE)),
            "an id a later check_progress opened": (self.completion(1, [ID]), human(3, OVERRIDE), review(4, [ID, OTHER])),
            "another major finding": (self.completion(1, [ID], major), human(3, OVERRIDE)),
            "a failed retry after the override": (self.completion(1, [ID]), human(3, OVERRIDE), self.completion(4, [ID], major)),
            "a failed retry on an expired session": (self.completion(1, [ID]), human(3, OVERRIDE), review(
                4, [], tool="validate_completion", findings=[lost], drop_key=True, verdict="fail")),
            "a fail with nothing open": (self.completion(1, [], major), human(3, OVERRIDE)),
            "a pasted block whose review is not in the transcripts": (self.PASTED, human(3, OVERRIDE)),
        }.items():
            with self.subTest(name):
                got = self.close(*main)
                self.assertEqual(got.returncode, 2)
                self.assertIn("TASK CLOSED ON A FAILED anti-tangent VERDICT", got.stderr)


if __name__ == "__main__":
    unittest.main()
