import json
import os
import subprocess
import tempfile
import unittest

HOOK = os.path.join(os.path.dirname(os.path.abspath(__file__)), "check-task-complete")
COMPLETION_TOOL = "mcp__anti-tangent__validate_completion"
ID_KEY = "anti_tangent_session_id"
TASK = "4"
MISMATCH = "TASK CLOSED WITHOUT ITS OWN SESSION'S REVIEW"
UNSET = object()


def envelope(session, verdict="pass"):
    return ("DONE\n```\nanti-tangent envelope\n  tool:          validate_completion\n"
            f"  session_id:    {session}\n  verdict:       {verdict}\n```\n")


def tool_use(name, call_id, inp):
    return {"type": "assistant", "message": {"role": "assistant", "content": [
        {"type": "tool_use", "id": call_id, "name": name, "input": inp}]}}


def tool_result(call_id, text, is_error=False):
    return {"type": "user", "message": {"role": "user", "content": [
        {"type": "tool_result", "tool_use_id": call_id, "is_error": is_error, "content": text}]}}


def report(text):
    return tool_result("agent", text)


def user(text):
    return {"type": "user", "message": {"role": "user", "content": text}}


def wrapped(text):
    """A background report as the harness delivers it: no line break inside the result tags."""
    return ("<task-notification>\n<task-id>a1</task-id>\n<status>completed</status>\n"
            "<summary>Agent \"Implement task\" finished</summary>\n"
            f"<result>{text}</result>\n<usage><tool_uses>3</tool_uses></usage>\n</task-notification>")


def notification(text):
    return {**user(wrapped(text)), "origin": {"kind": "task-notification"}}


def queued(text, kind="task-notification"):
    return {"type": "attachment", "attachment": {
        "type": "queued_command", "prompt": wrapped(text), "origin": {"kind": kind}}}


def metadata(value):
    return {} if value is UNSET else {"metadata": {ID_KEY: value}}


def update(task=TASK, stored=UNSET, call_id="update", **fields):
    return tool_use("TaskUpdate", call_id, {"taskId": task, **fields, **metadata(stored)})


def rejected(call_id, text="Task not found"):
    """A refused TaskUpdate as the harness records it: the result is not flagged is_error."""
    return {**tool_result(call_id, text), "toolUseResult": {"success": False, "taskId": TASK, "error": text}}


def create(task=TASK, stored=UNSET):
    call_id = f"create-{task}"
    return [tool_use("TaskCreate", call_id, {"subject": "x", **metadata(stored)}),
            tool_result(call_id, f"Task #{task} created successfully: x")]


def direct(session, verdict="pass", call_id="c1", **evidence):
    body = {"tool": "validate_completion", "session_id": session, "verdict": verdict}
    return [tool_use(COMPLETION_TOOL, call_id, {"session_id": session, **evidence}),
            tool_result(call_id, json.dumps(body))]


def diff(comment):
    return f"--- a/x.py\n+++ b/x.py\n@@ -0,0 +1 @@\n+# {comment}\n"


class CheckTaskCompleteTest(unittest.TestCase):
    def close(self, entries, stored=UNSET, **env):
        """Run the real hook on a close of TASK. -> (exit code, stderr)."""
        clean = {k: v for k, v in os.environ.items()
                 if not k.startswith(("ANTI_TANGENT_", "ATG_", "CLAUDE_"))}
        with tempfile.TemporaryDirectory() as tmp:
            transcript = os.path.join(tmp, "transcript.jsonl")
            with open(transcript, "w") as f:
                f.writelines(json.dumps(e) + "\n" for e in entries)
            clean["ANTI_TANGENT_GUARD_TRACE_LOG"] = os.path.join(tmp, "trace.log")
            payload = {"session_id": "s", "tool_name": "TaskUpdate", "transcript_path": transcript,
                       "tool_input": {"taskId": TASK, "status": "completed", **metadata(stored)}}
            proc = subprocess.run(["bash", HOOK], input=json.dumps(payload), capture_output=True,
                                  text=True, env={**clean, **env}, timeout=60)
            with open(clean["ANTI_TANGENT_GUARD_TRACE_LOG"]) as f:
                self.trace = f.read()
        return proc.returncode, proc.stderr

    def assert_allowed(self, entries, stored=UNSET, **env):
        self.assertEqual(self.close(entries, stored, **env), (0, ""))

    def assert_blocked(self, message, entries, stored=UNSET, **env):
        code, err = self.close(entries, stored, **env)
        self.assertEqual(code, 2, err)
        self.assertIn(message, err)
        return err

    def test_own_passing_review_allows_by_every_route(self):
        routes = {"tool_result": [report(envelope("S1"))], "notification": [notification(envelope("S1"))],
                  "queued": [queued(envelope("S1"))], "direct": direct("S1")}
        for route, entries in routes.items():
            with self.subTest(route):
                # The later S2 failure would block if it were read.
                self.assert_allowed([update(status="in_progress"), *entries, report(envelope("S2", "fail"))], "S1")

    def test_only_another_sessions_review_blocks_and_names_the_stored_id(self):
        for route, entries in {"pasted": [report(envelope("S2"))], "direct": direct("S2"), "nothing": []}.items():
            with self.subTest(route):
                err = self.assert_blocked(MISMATCH, [update(status="in_progress"), *entries], "S1")
                self.assertIn("anti_tangent_session_id S1", err)
                self.assertRegex(err, r"redispatched[^:]*Correct the\s+metadata")

    def test_own_last_verdict_fail_blocks_despite_anothers_later_pass(self):
        for route, entries in {"pasted": [notification(envelope("S1", "fail"))], "direct": direct("S1", "fail")}.items():
            with self.subTest(route):
                self.assert_blocked("TASK CLOSED ON A FAILED", [*entries, report(envelope("S2"))], "S1")
        self.assert_allowed([report(envelope("S1", "fail")), notification(envelope("S1"))], "S1")

    def test_a_background_report_that_is_only_the_envelope_is_read(self):
        def bare(verdict):
            return ("anti-tangent envelope\n  tool:          validate_completion\n"
                    f"  verdict:       {verdict}\n  session_id:    S1")
        for route, deliver in {"notification": notification, "queued": queued}.items():
            with self.subTest(route, verdict="pass"):
                self.assert_allowed([deliver(bare("pass"))], "S1")
                self.assertRegex(self.trace, r"parsed \| .*verdict=pass .*expected=S1\n")
            with self.subTest(route, verdict="later fail"):
                self.assert_blocked("TASK CLOSED ON A FAILED",
                                    [report(envelope("S1")), deliver(bare("fail"))], "S1")

    def test_every_report_batched_in_one_entry_is_read(self):
        def bare(verdict):
            return ("anti-tangent envelope\n  tool:          validate_completion\n"
                    f"  verdict:       {verdict}\n  session_id:    S1")

        def batch(verdict):
            return {**user(wrapped("another session\nnothing to see") + "\n" + wrapped(bare(verdict))),
                    "origin": {"kind": "task-notification"}}
        self.assert_allowed([batch("pass")], "S1")
        self.assert_blocked("TASK CLOSED ON A FAILED", [report(envelope("S1")), batch("fail")], "S1")

    def test_envelope_in_an_ordinary_message_does_not_count(self):
        for route, entry in {"user": user(envelope("S1")), "queued": queued(envelope("S1"), "human")}.items():
            with self.subTest(route):
                self.assert_blocked(MISMATCH, [entry], "S1")

    def test_review_before_the_current_attempt_does_not_count(self):
        self.assert_blocked(MISMATCH, [notification(envelope("S1")), update(status="in_progress")], "S1")

    def test_errored_call_of_the_stored_session_does_not_count(self):
        err = self.assert_blocked(MISMATCH, [tool_use(COMPLETION_TOOL, "c1", {"session_id": "S1"}),
                                             tool_result("c1", "refused", is_error=True)], "S1")
        self.assertIn("tool error", err)

    def test_direct_call_without_a_verdict_does_not_count_for_a_stored_session(self):
        call = tool_use(COMPLETION_TOOL, "c1", {"session_id": "S1"})
        windows = {"no result": [call], "not JSON": [call, tool_result("c1", "Output too large, saved to a file")],
                   "no verdict": direct("S1", verdict="")}
        for name, entries in windows.items():
            with self.subTest(name):
                self.assert_blocked(MISMATCH, entries, "S1")
                self.assert_allowed(entries)

    def test_comment_scan_reads_only_the_stored_sessions_call(self):
        clean, dirty = diff("Sorted, so lookups can bisect."), diff("Added in PR #4821.")
        hygiene = "COMMENTS CARRYING CHANGE HISTORY"
        own_dirty = direct("S1", final_diff=dirty) + direct("S2", call_id="c2", final_diff=clean)
        other_dirty = direct("S1", final_diff=clean) + direct("S2", call_id="c2", final_diff=dirty)
        self.assert_blocked(hygiene, own_dirty, "S1")
        self.assert_allowed(other_dirty, "S1")
        self.assert_blocked(hygiene, other_dirty)

    def test_no_session_rule_reads_only_the_stored_sessions_calls(self):
        entries = direct("S1") + direct("", call_id="c2")
        self.assert_allowed(entries, "S1")
        self.assert_blocked("TASK CLOSED WITHOUT A TASK SESSION", entries)

    def test_where_the_stored_id_comes_from(self):
        # Every case must resolve to S1 or to no id, so a passing S1 review is
        # allowed in all of them. A passing S2 review tells the two apart: it
        # counts only when no id is stored.
        s1, s2 = report(envelope("S1")), report(envelope("S2"))
        cases = [
            ("closing call wins", [update(stored="S2")], "S1", "S1"),
            ("earlier update", [update(stored="S1")], UNSET, "S1"),
            ("earlier create", create(stored="S1"), UNSET, "S1"),
            ("outside the window", [update(stored="S1"), update(status="in_progress")], UNSET, "S1"),
            ("later value replaces", [*create(stored="S2"), update(stored="S2"), update(stored="S1")], UNSET, "S1"),
            ("update without the key keeps it", [update(stored="S1"), update(owner="a")], UNSET, "S1"),
            ("null clears", [update(stored="S1"), update(stored=None)], UNSET, None),
            ("null in the closing call clears", [update(stored="S1")], None, None),
            ("set again after null", [update(stored=None), update(stored="S1")], UNSET, "S1"),
            ("other tasks", [update("5", "S1"), *create("44", "S1")], UNSET, None),
            ("a reused task id", [update(stored="S1"), *create()], UNSET, None),
            ("rejected update", [update(stored="S1"), update(stored="S2", call_id="u2"), rejected("u2")], UNSET, "S1"),
            ("update refused as a tool error", [update(stored="S1"), update(stored="S2", call_id="u2"),
                                                tool_result("u2", "refused", is_error=True)], UNSET, "S1"),
            ("rejected update in a subagent", [update(stored="S1"), update(stored="S2", call_id="u2"),
                                               tool_result("u2", "Task not found")], UNSET, "S1"),
            ("rejection recorded after a later update", [update(stored="S2", call_id="u2"),
                                                         update(stored="S1", call_id="u3"), rejected("u2")], UNSET, "S1"),
            ("accepted update", [update(stored="S2"), update(stored="S1", call_id="u2"),
                                 tool_result("u2", "Updated task #4 metadata")], UNSET, "S1"),
            ("not a string", [update(stored=7)], UNSET, None),
            ("empty", [update(stored="")], UNSET, None),
            ("a list in the closing call", [], ["S1"], None),
        ]
        for name, entries, closing, expected in cases:
            with self.subTest(name):
                self.assert_allowed([*entries, s1], closing)
                if expected is None:
                    self.assert_allowed([*entries, s2], closing)
                else:
                    err = self.assert_blocked(MISMATCH, [*entries, s2], closing)
                    self.assertIn(f"{ID_KEY} {expected} ", err)

    def test_a_stored_id_is_matched_exactly(self):
        for stored in ("  ", " S1 ", "S1x"):
            with self.subTest(stored):
                self.assert_blocked(f"{ID_KEY} {stored} ", [report(envelope("S1"))], stored)

    def test_completion_guard_switch_turns_the_block_off(self):
        self.assert_allowed([report(envelope("S2"))], "S1", ANTI_TANGENT_COMPLETION_GUARD="0")

    def test_without_a_stored_id_a_background_report_does_not_count(self):
        dispatch = tool_use("Agent", "agent", {"prompt": "## Drift-protection protocol (anti-tangent-mcp)"})
        for entry in (notification(envelope("S1")), queued(envelope("S1"))):
            with self.subTest(entry["type"]):
                self.assert_blocked("TASK CLOSED WITHOUT anti-tangent validate_completion", [dispatch, entry])


if __name__ == "__main__":
    unittest.main()
