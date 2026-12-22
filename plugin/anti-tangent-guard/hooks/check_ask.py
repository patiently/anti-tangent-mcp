"""PreToolUse body for AskUserQuestion: send back a question that reports a
missed measurement and offers only ways to move on, never twice in a row.

Reads the hook payload as JSON on stdin. Always exits 0. A returned question
is the only thing written to stdout (a deny decision as JSON); every other
path leaves stdout empty, because an "allow" for AskUserQuestion without
updatedInput would not carry the owner's answers back. A failure prints one
line on stderr.

Modes, from ANTI_TANGENT_ASK_JUDGE: "1" judges and returns, "log" judges every
question and records the verdict without returning anything, anything else is
off and touches nothing. One decision line per call goes to the guard's trace
log while the switch is on; it never holds the question text or the judge's
answer, which can quote it.

The marker that stops a second return in a row lives in the trace log's
directory, keyed on session_id and agent_id. A question that cannot be
recorded is never returned, so the hook cannot trap a session.
"""
import hashlib
import json
import os
import re
import sys
import threading
import time
import urllib.error
import urllib.request

URL = ("https://generativelanguage.googleapis.com/v1beta/models/"
       "gemini-3.1-flash-lite:generateContent")
DEADLINE_S = 5.0
MAX_RESPONSE_BYTES = 65536
WHY_CHARS = 200
TOOL = "AskUserQuestion"

# The only environment the body reads. The URL, host and model are constants:
# a repository's own settings reach a hook's environment, and nothing there
# may move the request or the key.
ENV_NAMES = ("ANTI_TANGENT_ASK_JUDGE", "GEMINI_API_KEY", "ATG_TRACE_LOG")

RUBRIC = """You review one question that an AI coding agent is about to ask its human owner. The agent works on a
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

Answer JSON only: {"return": true|false, "why": "<one sentence>"}"""

REASON = (
    "This question reports a missed measurement and offers ways to move on without saying why the "
    "runs fail. Before asking, either (a) state the cause with its evidence: what the failing runs were "
    "sent or did differently from passing ones, with counts, or (b) add an option that finds the cause "
    "first: the `investigate` skill if it is installed, otherwise a read-only investigator subagent given "
    "the failing and passing runs. Faulty checks and noise are valid causes. If you have already done "
    "this, ask again unchanged: the second ask goes through.")


class JudgeError(Exception):
    """The judge gave no usable answer. str() is the class written to the log."""


class _NoRedirects(urllib.request.HTTPRedirectHandler):
    """Refuse every redirect: following one would carry the key to a host the
    constant URL did not name."""

    def redirect_request(self, req, fp, code, msg, headers, newurl):
        raise urllib.error.HTTPError(req.full_url, code, "redirect refused", headers, fp)


# ProxyHandler({}) replaces the default handler, which would read HTTPS_PROXY,
# HTTP_PROXY and ALL_PROXY from the environment and route the key through them.
_OPENER = urllib.request.build_opener(urllib.request.ProxyHandler({}), _NoRedirects)


def http(url, body, key, timeout):
    """One POST, one attempt. The key travels only in a header, so no error
    message that prints the URL can print it. urllib raises HTTPError for
    every status outside 2xx, a refused redirect included, so the explicit
    status check is what catches a 2xx other than 200; either way the code
    is what the log names."""
    req = urllib.request.Request(
        url, data=json.dumps(body).encode("utf-8"), method="POST",
        headers={"Content-Type": "application/json", "x-goog-api-key": key})
    try:
        with _OPENER.open(req, timeout=timeout) as resp:
            if resp.status != 200:
                raise JudgeError("http-%d" % resp.status)
            raw = resp.read(MAX_RESPONSE_BYTES + 1)
    except urllib.error.HTTPError as exc:
        exc.close()
        raise JudgeError("http-%d" % exc.code)
    if len(raw) > MAX_RESPONSE_BYTES:
        raise JudgeError("oversized")
    return json.loads(raw.decode("utf-8"))


def user_text(questions):
    """The judge's user turn: per question a Question line, then one Option
    line per option, each block ending in a newline."""
    out = []
    for q in _dicts(questions):
        out.append("Question: %s\n" % _text(q.get("question")))
        out.extend("  Option: %s -- %s\n" % (_text(opt.get("label")), _text(opt.get("description")))
                   for opt in _dicts(q.get("options")))
    return "".join(out)


def _dicts(value):
    return [item for item in value if isinstance(item, dict)] if isinstance(value, list) else []


def _text(value):
    return value if isinstance(value, str) else ""


def request_body(questions):
    return {
        "systemInstruction": {"parts": [{"text": RUBRIC}]},
        "contents": [{"role": "user", "parts": [{"text": user_text(questions)}]}],
        "generationConfig": {"responseMimeType": "application/json", "temperature": 0},
    }


def verdict(payload):
    """(return, why) from a generateContent response. An array answer uses its
    first element. Anything without a boolean "return" raises JudgeError."""
    try:
        answer = json.loads(payload["candidates"][0]["content"]["parts"][0]["text"])
    except Exception:
        raise JudgeError("bad-answer")
    if isinstance(answer, list) and answer:
        answer = answer[0]
    if not isinstance(answer, dict) or not isinstance(answer.get("return"), bool):
        raise JudgeError("bad-answer")
    return answer["return"], _text(answer.get("why"))


def judge(ask, deadline):
    """Run ask() inside a wall-clock deadline and read its answer. The call
    runs in a daemon thread because a socket timeout does not bound the DNS
    lookup; at the deadline the thread is abandoned, not cancelled."""
    box = {}

    def work():
        try:
            box["value"] = ask()
        except BaseException as exc:
            box["error"] = exc

    worker = threading.Thread(target=work, daemon=True)
    worker.start()
    worker.join(deadline)
    if worker.is_alive():
        raise JudgeError("deadline")
    if "error" in box:
        exc = box["error"]
        raise exc if isinstance(exc, JudgeError) else JudgeError(type(exc).__name__)
    return verdict(box["value"])


def marker_path(directory, session, agent):
    # surrogatepass: a JSON payload can carry a lone surrogate, which strict
    # UTF-8 refuses to encode.
    key = ("%s\0%s" % (session, agent)).encode("utf-8", "surrogatepass")
    digest = hashlib.sha256(key).hexdigest()[:16]
    return os.path.join(directory, "ask-returned-%s" % digest)


def take_marker(path):
    """True when a marker was present; it is removed. A marker that exists but
    cannot be removed still counts as present: passing is the safe side."""
    try:
        os.unlink(path)
        return True
    except FileNotFoundError:
        return False
    except OSError:
        return os.path.lexists(path)


def set_marker(path):
    """Create the marker exclusively. Raises OSError when it cannot."""
    flags = os.O_WRONLY | os.O_CREAT | os.O_EXCL | getattr(os, "O_NOFOLLOW", 0)
    os.close(os.open(path, flags, 0o600))


def _id(value, limit=64):
    return re.sub(r"[^A-Za-z0-9_-]", "", value if isinstance(value, str) else "")[:limit]


def log_line(trace_log, data, mode, decision):
    """Append one decision line in the trace log's format. Never through a
    symlink, and never the question or the judge's answer."""
    if not trace_log or os.path.islink(trace_log):
        return
    session, agent = _id(data.get("session_id")), _id(data.get("agent_id"))
    short = session[:8] + ("." + agent[:8] if agent else "")
    line = "%s | s=%s | ask | %s | mode=%s session=%s agent=%s tool_use_id=%s\n" % (
        time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()), short or "-", decision, mode,
        session or "-", agent or "-", _id(data.get("tool_use_id"), 128) or "-")
    try:
        with open(trace_log, "a", encoding="utf-8") as fh:
            fh.write(line)
    except OSError:
        pass


def _payload(raw):
    try:
        data = json.loads(raw)
    except Exception:
        return None
    return data if isinstance(data, dict) else None


def _deny(why):
    why = " ".join(why.split())[:WHY_CHARS]
    reason = REASON + ("\n\nJudge: " + why if why else "")
    return json.dumps({"hookSpecificOutput": {
        "hookEventName": "PreToolUse", "permissionDecision": "deny",
        "permissionDecisionReason": reason}}) + "\n"


def _failed(cls):
    return "failed-open:%s" % cls, "", "anti-tangent-guard check-ask: failed open (%s)\n" % cls


def decide(mode, key, marker, ask):
    """(decision, stdout, stderr) for one question. ask() is the judge call,
    made when a key is present and, in mode 1, no marker is pending. log mode
    judges every question; it removes a marker mode 1 left without honouring it."""
    if marker and take_marker(marker) and mode != "log":
        return "skipped-marker", "", ""
    if not key:
        return _failed("no-key")
    try:
        returned, why = ask()
    except JudgeError as exc:
        return _failed(exc)
    if not returned:
        return "passed", "", ""
    if mode == "log":
        return "would-return", "", ""
    return _return(marker, why)


def _return(marker, why):
    """Deny the question, but only once its marker is recorded: a question
    that cannot be recorded passes, so the hook cannot trap a session."""
    try:
        if not marker:
            raise OSError("no state directory")
        set_marker(marker)
    except OSError:
        return "no-state", "", "anti-tangent-guard check-ask: no-state\n"
    return "returned", _deny(why), ""


def run(raw, env, transport=http, url=URL, deadline=DEADLINE_S):
    """Decide one call. Returns (stdout, stderr); both empty means a silent pass."""
    mode = env.get("ANTI_TANGENT_ASK_JUDGE") or ""
    if mode not in ("1", "log"):
        return "", ""
    trace_log = env.get("ATG_TRACE_LOG") or ""
    data = _payload(raw)
    if data is None:
        log_line(trace_log, {}, mode, "failed-open:bad-input")
        return _failed("bad-input")[1:]
    if data.get("tool_name") != TOOL:
        return "", ""
    marker = marker_path(os.path.dirname(trace_log), _text(data.get("session_id")),
                         _text(data.get("agent_id"))) if trace_log else ""
    key = env.get("GEMINI_API_KEY") or ""
    tool_input = data.get("tool_input")
    body = request_body(tool_input.get("questions") if isinstance(tool_input, dict) else None)
    decision, out, err = decide(mode, key, marker,
                                lambda: judge(lambda: transport(url, body, key, deadline), deadline))
    log_line(trace_log, data, mode, decision)
    return out, err


def main():
    env = {name: os.environ.get(name, "") for name in ENV_NAMES}
    try:
        out, err = run(sys.stdin.read(), env)
    except Exception as exc:
        out, err = "", "anti-tangent-guard check-ask: failed open (%s)\n" % type(exc).__name__
    sys.stdout.write(out)
    sys.stderr.write(err)
    sys.stdout.flush()
    sys.stderr.flush()
    # os._exit: a judge thread abandoned at the deadline must not hold the
    # process open while interpreter shutdown waits on it.
    os._exit(0)


if __name__ == "__main__":
    main()
