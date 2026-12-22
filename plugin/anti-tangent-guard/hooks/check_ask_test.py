import http.server
import json
import os
import re
import shutil
import stat
import subprocess
import sys
import tempfile
import threading
import time
import unittest
import urllib.error

import check_ask
from check_ask import REASON, RUBRIC, run

HOOKS = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(os.path.dirname(HOOKS)))
SPEC = os.path.join(REPO, "docs", "superpowers", "specs", "2026-12-21-root-cause-nudge-design.md")

QUESTION = "Run 3 scored 4 of 10 against a bar of 8. Another round, ship, or park?"
WHY = "Reports a missed bar\nand\u2028offers\x0bonly\x0cways\x85to\u2029move\r\non. " + "x" * 400


def payload(session="sess-1", agent=None, tool_use_id="toolu_01", questions=None):
    data = {"session_id": session, "tool_name": "AskUserQuestion", "tool_use_id": tool_use_id,
            "tool_input": {"questions": questions or [{
                "question": QUESTION, "header": "Next", "multiSelect": False,
                "options": [{"label": "Another round", "description": "Reword the prompt"},
                            {"label": "Park", "description": "Leave it"}]}]}}
    if agent:
        data["agent_id"] = agent
    return json.dumps(data)


def answer(ret, why=WHY):
    return {"candidates": [{"content": {"parts": [{"text": json.dumps({"return": ret, "why": why})}]}}]}


class Recorder(object):
    """A fake transport that records each call and returns a fixed answer."""

    def __init__(self, result=None, error=None, delay=0.0):
        self.calls, self.result, self.error, self.delay = [], result, error, delay

    def __call__(self, url, body, key, timeout):
        self.calls.append((url, body, key))
        if self.delay:
            time.sleep(self.delay)
        if self.error is not None:
            raise self.error
        return self.result


class Base(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.log = os.path.join(self.dir, "guard.log")
        self.addCleanup(shutil.rmtree, self.dir, True)

    def env(self, mode="1", key="k-secret"):
        return {"ANTI_TANGENT_ASK_JUDGE": mode, "GEMINI_API_KEY": key, "ATG_TRACE_LOG": self.log}

    def log_lines(self):
        if not os.path.exists(self.log):
            return []
        with open(self.log) as fh:
            return fh.read().splitlines()


class ReturnCycleTest(Base):
    def test_return_then_unjudged_pass_then_judged_again(self):
        judge = Recorder(answer(True))
        out, err = run(payload(), self.env(), transport=judge)
        decision = json.loads(out)["hookSpecificOutput"]
        self.assertEqual(decision["permissionDecision"], "deny")
        reason = decision["permissionDecisionReason"]
        self.assertTrue(reason.startswith(REASON))
        tail = reason[len(REASON):].split("Judge: ", 1)[1]
        self.assertEqual(tail, " ".join(WHY.split())[:200])
        self.assertEqual(tail.splitlines(), [tail])
        self.assertEqual(err, "")
        self.assertEqual([f for f in os.listdir(self.dir) if f.startswith("ask-returned-")].__len__(), 1)

        out, err = run(payload(), self.env(), transport=judge)
        self.assertEqual((out, err), ("", ""))
        self.assertEqual(len(judge.calls), 1)
        self.assertFalse([f for f in os.listdir(self.dir) if f.startswith("ask-returned-")])

        out, _ = run(payload(), self.env(), transport=judge)
        self.assertEqual(len(judge.calls), 2)
        self.assertIn("deny", out)
        decisions = [line.split(" | ")[3] for line in self.log_lines()]
        self.assertEqual(decisions, ["returned", "skipped-marker", "returned"])

    def test_session_and_agent_keep_separate_markers(self):
        judge = Recorder(answer(True))
        run(payload(session="a"), self.env(), transport=judge)
        for other in (payload(session="b"), payload(session="a", agent="sub1"), payload(session="a!")):
            out, _ = run(other, self.env(), transport=judge)
            self.assertIn("deny", out)
        self.assertEqual(len(judge.calls), 4)
        out, _ = run(payload(session="a", agent="sub1"), self.env(), transport=judge)
        self.assertEqual(out, "")
        self.assertEqual(len(judge.calls), 4)

    @unittest.skipIf(hasattr(os, "geteuid") and os.geteuid() == 0, "root ignores directory modes")
    def test_unwritable_state_directory_passes_with_no_state(self):
        state = os.path.join(self.dir, "ro")
        os.mkdir(state)
        os.chmod(state, stat.S_IRUSR | stat.S_IXUSR)
        self.addCleanup(os.chmod, state, stat.S_IRWXU)
        env = self.env()
        env["ATG_TRACE_LOG"] = os.path.join(state, "guard.log")
        out, err = run(payload(), env, transport=Recorder(answer(True)))
        self.assertEqual(out, "")
        self.assertEqual(err, "anti-tangent-guard check-ask: no-state\n")


class PassingPathsTest(Base):
    def assert_silent_pass(self, out, err, stderr_lines):
        self.assertEqual(out, "")
        self.assertEqual(len(err.splitlines()), stderr_lines)

    def test_switch_off_passes_silently_and_logs_nothing(self):
        judge = Recorder(answer(True))
        for mode in ("", "0", "true", "LOG", " 1"):
            out, err = run(payload(), self.env(mode=mode), transport=judge)
            self.assert_silent_pass(out, err, 0)
        self.assertEqual(judge.calls, [])
        self.assertEqual(self.log_lines(), [])

    def test_log_mode_records_would_return_and_never_returns(self):
        out, err = run(payload(), self.env(mode="log"), transport=Recorder(answer(True)))
        self.assert_silent_pass(out, err, 0)
        self.assertEqual(self.log_lines()[0].split(" | ")[3], "would-return")
        self.assertFalse([f for f in os.listdir(self.dir) if f.startswith("ask-returned-")])

    def test_log_mode_judges_a_question_a_mode_1_marker_is_pending_for(self):
        judge = Recorder(answer(True))
        run(payload(agent="sub1"), self.env(), transport=judge)
        self.assertEqual(len(judge.calls), 1)
        out, err = run(payload(agent="sub1"), self.env(mode="log"), transport=judge)
        self.assert_silent_pass(out, err, 0)
        self.assertEqual(len(judge.calls), 2)
        self.assertFalse([f for f in os.listdir(self.dir) if f.startswith("ask-returned-")])
        decisions = [line.split(" | ")[3] for line in self.log_lines()]
        self.assertEqual(decisions, ["returned", "would-return"])

    def test_judge_false_passes(self):
        out, err = run(payload(), self.env(), transport=Recorder(answer(False)))
        self.assert_silent_pass(out, err, 0)
        self.assertEqual(self.log_lines()[0].split(" | ")[3], "passed")

    def test_every_failure_fails_open_with_one_stderr_line(self):
        bad_json = {"candidates": [{"content": {"parts": [{"text": "not json"}]}}]}
        no_bool = {"candidates": [{"content": {"parts": [{"text": '{"return": "yes"}'}]}}]}
        cases = [
            ("no-key", self.env(key=""), Recorder(answer(True))),
            ("deadline", self.env(), Recorder(answer(True), delay=1.0)),
            ("URLError", self.env(), Recorder(error=urllib.error.URLError("refused"))),
            ("oversized", self.env(), Recorder(error=check_ask.JudgeError("oversized"))),
            ("bad-answer", self.env(), Recorder(bad_json)),
            ("bad-answer", self.env(), Recorder(no_bool)),
        ]
        for cls, env, transport in cases:
            with self.subTest(cls=cls):
                start = time.monotonic()
                out, err = run(payload(), env, transport=transport, deadline=0.2)
                self.assertLess(time.monotonic() - start, 0.9)
                self.assert_silent_pass(out, err, 1)
                self.assertIn(cls, err)
                self.assertEqual(self.log_lines()[-1].split(" | ")[3], "failed-open:" + cls)

    def test_wrapper_passes_silently_when_off_and_when_the_key_is_missing(self):
        hook = os.path.join(HOOKS, "check-ask")
        base = {k: v for k, v in os.environ.items() if k not in check_ask.ENV_NAMES}
        base.update({"ANTI_TANGENT_GUARD_TRACE_LOG": self.log, "CLAUDE_PLUGIN_ROOT": os.path.dirname(HOOKS)})
        base.pop("GEMINI_API_KEY", None)
        for mode, lines in (("", 0), ("1", 1)):
            env = dict(base, ANTI_TANGENT_ASK_JUDGE=mode)
            proc = subprocess.run([hook], input=payload(), env=env, capture_output=True, text=True, timeout=20)
            self.assertEqual((proc.returncode, proc.stdout), (0, ""))
            self.assertEqual(len(proc.stderr.splitlines()), lines)
        self.assertEqual([line.split(" | ")[3] for line in self.log_lines()], ["failed-open:no-key"])

    def test_wrapper_forwards_a_deny_the_body_prints(self):
        root = os.path.join(self.dir, "plugin")
        os.makedirs(os.path.join(root, "hooks"))
        deny = json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny",
                                                  "permissionDecisionReason": "stub"}})
        with open(os.path.join(root, "hooks", "check_ask.py"), "w") as fh:
            fh.write("import sys\nsys.stdin.read()\nsys.stdout.write(%r)\n" % deny)
        env = {k: v for k, v in os.environ.items() if k not in check_ask.ENV_NAMES}
        env.update({"ANTI_TANGENT_GUARD_TRACE_LOG": self.log, "CLAUDE_PLUGIN_ROOT": root,
                    "ANTI_TANGENT_ASK_JUDGE": "1"})
        proc = subprocess.run([os.path.join(HOOKS, "check-ask")], input=payload(), env=env,
                              capture_output=True, text=True, timeout=20)
        self.assertEqual((proc.returncode, proc.stdout, proc.stderr), (0, deny + "\n", ""))


class DecisionLogTest(Base):
    def test_log_carries_ids_but_never_the_question_or_why(self):
        run(payload(agent="sub1", tool_use_id="toolu_ABC"), self.env(), transport=Recorder(answer(True)))
        run(payload(tool_use_id="toolu_DEF"), self.env(mode="log"), transport=Recorder(answer(True)))
        lines = self.log_lines()
        self.assertEqual(len(lines), 2)
        self.assertIn("tool_use_id=toolu_ABC", lines[0])
        self.assertIn("agent=sub1", lines[0])
        self.assertIn("mode=log", lines[1])
        text = "\n".join(lines)
        for secret in (QUESTION[:20], "Another round", "Reports a missed bar", "k-secret"):
            self.assertNotIn(secret, text)

    def test_ids_with_a_lone_surrogate_still_log(self):
        out, err = run(payload(session="s\ud800x", agent="a\udfffy"), self.env(), transport=Recorder(answer(True)))
        self.assertIn("deny", out)
        self.assertEqual(err, "")
        line = self.log_lines()[-1]
        self.assertEqual(line.split(" | ")[3], "returned")
        self.assertIn("session=sx agent=ay", line)


class RequestTest(Base):
    def test_request_matches_the_spec(self):
        with open(SPEC, encoding="utf-8") as fh:
            spec = fh.read()
        rubric = re.search(r"^Rubric \(the judge's system text.*?\n```text\n(.*?)\n```", spec, re.S | re.M).group(1)
        questions = [
            {"question": "Q one?", "header": "H1", "multiSelect": True,
             "options": [{"label": "A", "description": "do a"}, {"label": "B", "description": "do b"}]},
            {"question": "Q two?", "header": "H2", "options": [{"label": "C", "description": "do c"}]},
        ]
        judge = Recorder(answer(False))
        run(payload(questions=questions), self.env(), transport=judge)
        url, body, key = judge.calls[0]
        self.assertEqual(url, "https://generativelanguage.googleapis.com/v1beta/models/"
                              "gemini-3.1-flash-lite:generateContent")
        self.assertEqual(key, "k-secret")
        self.assertEqual(body["systemInstruction"]["parts"][0]["text"], rubric)
        self.assertEqual(RUBRIC, rubric)
        self.assertEqual(body["contents"], [{"role": "user", "parts": [{"text":
            "Question: Q one?\n  Option: A -- do a\n  Option: B -- do b\n"
            "Question: Q two?\n  Option: C -- do c\n"}]}])
        self.assertEqual(body["generationConfig"], {"responseMimeType": "application/json", "temperature": 0})
        self.assertNotIn("H1", json.dumps(body))

    def test_an_array_answer_uses_its_first_element(self):
        text = json.dumps([{"return": True, "why": "first"}, {"return": False, "why": "second"}])
        result = {"candidates": [{"content": {"parts": [{"text": text}]}}]}
        out, _ = run(payload(), self.env(), transport=Recorder(result))
        self.assertTrue(out.strip().endswith('Judge: first"}}'))


class Handler(http.server.BaseHTTPRequestHandler):
    seen = []

    def do_POST(self):
        self.rfile.read(int(self.headers.get("Content-Length", 0)))
        Handler.seen.append((self.path, dict(self.headers)))
        if self.path.endswith("/redirect"):
            self.send_response(302)
            self.send_header("Location", "http://127.0.0.1:9/elsewhere")
            self.end_headers()
            return
        body = json.dumps(answer(False)).encode()
        if self.path.endswith("/forbidden"):
            self.send_response(403)
            self.send_header("Content-Length", "0")
            self.end_headers()
            return
        if self.path.endswith("/huge"):
            body = b" " * (check_ask.MAX_RESPONSE_BYTES + 1)
        self.send_response(206 if self.path.endswith("/partial") else 200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass


class RealOpenerTest(Base):
    def setUp(self):
        super().setUp()
        Handler.seen = []
        self.server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.addCleanup(self.server.server_close)
        self.addCleanup(self.server.shutdown)
        self.base = "http://127.0.0.1:%d/v1beta/models/m:generateContent" % self.server.server_port

    def run_with_proxies_set(self):
        """Run the hook in a fresh interpreter whose environment names a dead
        proxy before check_ask is imported, so an opener that reads proxy
        variables at build time would route through it and fail."""
        dead = "http://127.0.0.1:9"
        env = dict(os.environ, HTTPS_PROXY=dead, HTTP_PROXY=dead, ALL_PROXY=dead, https_proxy=dead,
                   http_proxy=dead, all_proxy=dead, NO_PROXY="", no_proxy="")
        script = ("import json, sys, check_ask\n"
                  "out, err = check_ask.run(sys.stdin.read(), json.loads(sys.argv[1]),"
                  " transport=check_ask.http, url=sys.argv[2])\n"
                  "sys.stdout.write(out)\nsys.stderr.write(err)\n")
        proc = subprocess.run([sys.executable, "-B", "-c", script, json.dumps(self.env()), self.base],
                              input=payload(), env=env, cwd=HOOKS, capture_output=True, text=True, timeout=20)
        self.assertEqual(proc.returncode, 0, proc.stderr)
        return proc.stdout, proc.stderr

    def test_reaches_the_given_url_directly_with_the_key_only_in_the_header(self):
        out, err = self.run_with_proxies_set()
        self.assertEqual((out, err), ("", ""))
        self.assertEqual(self.log_lines()[-1].split(" | ")[3], "passed")
        path, headers = Handler.seen[0]
        self.assertEqual(path, "/v1beta/models/m:generateContent")
        self.assertEqual({k.lower(): v for k, v in headers.items()}["x-goog-api-key"], "k-secret")
        self.assertNotIn("k-secret", path)
        self.assertEqual([k for k, v in headers.items() if "k-secret" in v], ["X-Goog-Api-Key"])

    def test_a_redirect_a_non_200_answer_and_an_oversized_body_fail_open(self):
        for suffix, cls in (("/redirect", "http-302"), ("/forbidden", "http-403"), ("/partial", "http-206"),
                            ("/huge", "oversized")):
            with self.subTest(suffix=suffix):
                out, err = run(payload(), self.env(), transport=check_ask.http, url=self.base + suffix)
                self.assertEqual(out, "")
                self.assertEqual(err, "anti-tangent-guard check-ask: failed open (%s)\n" % cls)
                self.assertEqual(self.log_lines()[-1].split(" | ")[3], "failed-open:" + cls)
        self.assertEqual([p for p, _ in Handler.seen], ["/v1beta/models/m:generateContent/redirect",
                                                         "/v1beta/models/m:generateContent/forbidden",
                                                         "/v1beta/models/m:generateContent/partial",
                                                         "/v1beta/models/m:generateContent/huge"])


class EnvironmentReadsTest(unittest.TestCase):
    """The hook reads no URL, host or model variable: every environment read
    in both files is listed here and checked against what is allowed."""

    ALLOWED = {"ANTI_TANGENT_ASK_JUDGE", "GEMINI_API_KEY", "ATG_TRACE_LOG",
               "CLAUDE_PLUGIN_ROOT", "ANTI_TANGENT_GUARD_TRACE_LOG", "ANTI_TANGENT_GUARD_TRACE_MAX_BYTES"}

    def test_every_environment_read_is_allowed(self):
        with open(os.path.join(HOOKS, "check_ask.py")) as fh:
            body = fh.read()
        self.assertNotIn("getenv", body)
        environ_lines = [line.strip() for line in body.splitlines() if "os.environ" in line]
        self.assertEqual(environ_lines, ['env = {name: os.environ.get(name, "") for name in ENV_NAMES}'])
        reads = set(check_ask.ENV_NAMES)
        with open(os.path.join(HOOKS, "check-ask")) as fh:
            wrapper = fh.read()
        assigned = set(re.findall(r"^\s*(?:local\s+)?([A-Za-z_][A-Za-z0-9_]*)=", wrapper, re.M))
        assigned |= set(re.findall(r"\blocal\s+([A-Za-z_][A-Za-z0-9_]*)", wrapper))
        referenced = set(re.findall(r"\$\{?([A-Za-z_][A-Za-z0-9_]*)", wrapper))
        reads |= referenced - assigned - {"BASH_SOURCE"}
        self.assertEqual(reads - self.ALLOWED, set())


if __name__ == "__main__":
    unittest.main()
