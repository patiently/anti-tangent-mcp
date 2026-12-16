"""PreToolUse body for Bash: refuse `git push` and `gh pr create` while a
text_matching finding is open and the human has not overridden it.

Reads the hook payload as JSON on stdin; the wrapper consumes the hook's own
stdin and re-feeds it here, so nothing else in this process may read stdin.
Exit 0 = allow, 2 = block (the message is on stderr), 3 = allow without
deciding. The wrapper maps every other exit to allow. stdout carries one
tab-separated "<event>\t<detail>" line per trace line to write; the wrapper
only blocks on an exit 2 that came with a "block" line, because the
interpreter itself exits 2 when it cannot start this file.

The server cannot see an override, so it keeps listing an overridden id. What
decides is the transcripts: the anti-tangent results in the main session's and
its subagents' say which ids are open, and a message the human submitted in the
main session's says which are overridden. Inside a subagent, transcript_path is
already the parent's.

check-task-complete asks the same question about one session with
`check_ship.py <main transcript> <session_id> [<reopened at>]`: exit 0 when
human overrides cover everything that session's last validate_completion blocks
on, with one "override" line each, and 1 when they do not. With a third
argument, the time the task was reopened, only a review called after it counts.

Records are ordered by their timestamp and never by line: a subagent's file and
the main one grow at the same time. One call is later than another only when it
was made after the other's result came back. An unknown time never makes
something later: a call without one counts as made at EARLIEST, a result
without one as back at LATEST.
"""
import collections
import datetime
import json
import os
import re
import shlex
import sys
import unicodedata

# The wrapper runs this under python3 -I, which leaves the script's own
# directory off sys.path, so the sibling module is put back by hand.
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from check_task_start import as_list, text_of  # noqa: E402

TOOL_PREFIX = "mcp__anti-tangent__"
SPEC_TOOL = TOOL_PREFIX + "validate_task_spec"
COMPLETION_TOOL = TOOL_PREFIX + "validate_completion"
REVIEW_TOOLS = (TOOL_PREFIX + "check_progress", COMPLETION_TOOL)
OPEN_KEY = "human_override_required"
PERSISTED = "<persisted-output>"
OVERRIDE_PHRASE = "allow text-matching"
# A line is parsed only when it can matter: an anti-tangent call, one of its
# results, or an override. A main transcript can be tens of megabytes, most of
# it other tools' output.
WATCHED = (TOOL_PREFIX, OPEN_KEY, "validate_task_spec", "validate_completion", OVERRIDE_PHRASE)

OPERATORS = ";&|()\n"
ASSIGNMENT = re.compile(r"[A-Za-z_]\w*\+?=")
SHELL_WORDS = {"if", "then", "elif", "else", "while", "until", "do", "!", "{", "time"}
GIT_VALUE_OPTIONS = {"-C", "-c", "--git-dir", "--work-tree", "--namespace"}
GH_VALUE_OPTIONS = {"-R", "--repo"}

# Matches a shell comment, as the only named group, or a stretch of text a
# comment cannot start in. Bash starts one at an unquoted # that begins a word,
# which one straight after a ) may not: $(date)#b is a single word.
# An expansion or quoted string this cannot follow to its end, such as a command
# substitution with quotes of its own inside double quotes, matches through the
# end of the command, so what comes after it is kept and checked.
SHELL_COMMENT = re.compile(r"""
    \\[\s\S]                                                       # an escaped character
  | \$'(?:\\[\s\S]|[^'\\])*'                                      # $'...', where \' is text
  | '[^']*'
  | "(?:\\[\s\S]|\$\([^"'`()\#]*\)|\$(?!\()|[^"\\`$])*"
  | `[^`]*`
  | \$\{[^\s{}'"`\\]*\}
  | (?:['"`]|\$\{)[\s\S]*
  | (?<![^ \t\n;&|(])(?<!\\[\s\S])(?P<comment>\#[^\n]*)
""", re.VERBOSE)

FINDING_ID = re.compile(r"(f_[0-9a-f]{8})(?:-\d+)?")
OVERRIDE_LINE = re.compile(OVERRIDE_PHRASE + r" (f_[0-9a-f]{8})(?:-\d+)?:\s*(\S.*)")
HUMAN_PROMPT_SOURCES = ("typed", "queued", "suggestion_accepted")

MAX_REASON = 200
MAX_EVIDENCE = 600
EARLIEST = datetime.datetime.min.replace(tzinfo=datetime.timezone.utc)
LATEST = datetime.datetime.max.replace(tzinfo=datetime.timezone.utc)

BLOCK_MESSAGE = """SHIP REFUSED: open text_matching finding(s) without a human override

anti-tangent found code that matches on free-form text a person or a model
wrote. This command is refused until each finding below is closed or overridden.

{items}
Either fix the matcher (act on a structured value the model returns instead of
its words) and call mcp__anti-tangent__validate_completion with the complete
diff in the session that raised the finding, which closes it, or stop, show the
human the findings above, and ask for an override. A fix made in another task's
session closes nothing: to fix it in a new session, dispatch the task again
under the identical task_title with agent_code: true, without which the finding
stays open. The human overrides one by submitting its "allow text-matching"
line, with a reason, as a message in the main session. The line counts only when
the human submits it: writing it yourself changes nothing, and neither does a
controller ruling.

Whether this gate is on is the user's setting. Do not change it. (Trace: {trace})
"""

# called is when the tool call was made, at when its result came back.
Review = collections.namedtuple("Review", "called at tool session ids findings")
Spec = collections.namedtuple("Spec", "called at session title agent_code")
Override = collections.namedtuple("Override", "at id reason")


def without_comments(command):
    """Return command without its shell comments. One with a heredoc is returned
    whole, because a # in the heredoc's text starts no comment."""
    if "<<" in command:
        return command
    return SHELL_COMMENT.sub(lambda match: "" if match.group("comment") else match.group(), command)


def split_parts(command):
    """Return the command's parts, each a list of words, split at the shell's
    operators. Quoted operators are text and comments are dropped. A quoted word made only of operator
    characters is taken for an operator, and a command shlex cannot tokenise is
    split without regard to quotes: both err toward checking a command, which
    is only refused when an id is open."""
    # Comments go first: a backslash at the end of one continues nothing.
    command = without_comments(command).replace("\\\n", "")
    lexer = shlex.shlex(command, posix=True, punctuation_chars=OPERATORS)
    lexer.whitespace = " \t\r"
    lexer.whitespace_split = True
    lexer.commenters = ""
    try:
        tokens = list(lexer)
    except ValueError:
        return [[word.strip("'\"") for word in part.split()]
                for part in re.split("[" + re.escape(OPERATORS) + "]+", command)]
    parts = [[]]
    for token in tokens:
        if token and all(ch in OPERATORS for ch in token):
            parts.append([])
        else:
            parts[-1].append(token)
    return parts


def subcommands(words, value_options):
    """Return the words that are neither an option nor the value of one, each
    without a redirection written against it (`push>log`)."""
    out = []
    skip = False
    for word in words:
        if skip:
            skip = False
        elif word in value_options:
            skip = True
        elif not word.startswith("-"):
            out.append(re.split("[<>]", word, maxsplit=1)[0])
    return out


def ships(words):
    """Report whether one command part is a git push or a gh pr create."""
    start = 0
    while start < len(words) and (ASSIGNMENT.match(words[start]) or words[start] in SHELL_WORDS):
        start += 1
    if start == len(words):
        return False
    program, rest = os.path.basename(words[start]), words[start + 1:]
    if program == "git":
        return subcommands(rest, GIT_VALUE_OPTIONS)[:1] == ["push"]
    if program == "gh":
        return subcommands(rest, GH_VALUE_OPTIONS)[:2] == ["pr", "create"]
    return False


def is_gated(command):
    return any(ships(words) for words in split_parts(command))


def timestamp(entry):
    """Return the record's time, or None when it has none that parses."""
    raw = entry.get("timestamp")
    if not isinstance(raw, str):
        return None
    try:
        at = datetime.datetime.fromisoformat(raw.replace("Z", "+00:00"))
    except ValueError:
        return None
    return at if at.tzinfo else at.replace(tzinfo=datetime.timezone.utc)


def base_id(value):
    """Return a finding id without its -n suffix, or "" for anything else."""
    match = FINDING_ID.fullmatch(value) if isinstance(value, str) else None
    return match.group(1) if match else ""


def one_line(text, limit):
    """Return text without control, format or line-separator characters and
    without the trace's field separator, cut to limit characters."""
    kept = (" " if ch in "\t\r\n" else ch for ch in text if ch in "\t\r\n" or
            (ch != "|" and unicodedata.category(ch) not in ("Cc", "Cf", "Cs", "Zl", "Zp")))
    return "".join(kept).strip()[:limit]


def envelope_of(entry, block):
    """Return the envelope a tool_result block carries, or None. A result too
    large to show inline is a pointer to a file, and the record's own
    toolUseResult then holds the full text."""
    text = text_of(block.get("content"))
    if text.lstrip().startswith(PERSISTED):
        text = text_of(entry.get("toolUseResult"))
    try:
        envelope = json.loads(text)
    except ValueError:
        return None
    return envelope if isinstance(envelope, dict) else None


def from_human(record):
    origin = record.get("origin")
    return isinstance(origin, dict) and origin.get("kind") == "human"


def human_text(entry):
    """Return the text of a message the human submitted, or "" for any other
    record: model text, tool output, another agent's or session's message, a
    launch prompt and a compaction summary all land in the transcript too."""
    if entry.get("type") == "user":
        machine_made = any(entry.get(flag) for flag in ("isMeta", "isCompactSummary", "isSidechain"))
        if machine_made or not from_human(entry) or entry.get("promptSource") not in HUMAN_PROMPT_SOURCES:
            return ""
        message = entry.get("message")
        return text_of(message.get("content")) if isinstance(message, dict) else ""
    queued = entry.get("attachment")
    if entry.get("type") != "attachment" or not isinstance(queued, dict) or not from_human(queued):
        return ""
    is_prompt = queued.get("type") == "queued_command" and queued.get("commandMode") == "prompt"
    return text_of(queued.get("prompt")) if is_prompt else ""


class Transcripts:
    """What the transcripts say: the reviews, the task sessions and the
    overrides, from every file scanned."""

    def __init__(self):
        self.reviews = []
        # (time, session) of each validate_completion result with no list of
        # open ids, which is how the server answers for a session it has lost.
        # Such a result closes no id, so only the task close reads these.
        self.unlisted_completions = []
        self.specs = []
        self.overrides = []

    def scan(self, lines, is_main):
        """Fold one file's lines in. Only the main session's file can hold an
        override. A line that does not parse is no information."""
        calls = {}
        for line in lines:
            if not any(word in line for word in WATCHED):
                continue
            try:
                entry = json.loads(line)
            except ValueError:
                continue
            if not isinstance(entry, dict):
                continue
            if is_main:
                self._add_overrides(entry)
            message = entry.get("message")
            if not isinstance(message, dict):
                continue
            for block in as_list(message.get("content")):
                if isinstance(block, dict):
                    self._add_block(entry, block, calls)

    def _add_overrides(self, entry):
        at = timestamp(entry)
        if at is None:
            return
        for line in re.split(r"\r\n|\r|\n", human_text(entry)):
            match = OVERRIDE_LINE.fullmatch(line.strip())
            reason = one_line(match.group(2), MAX_REASON) if match else ""
            if reason:
                self.overrides.append(Override(at, match.group(1), reason))

    def _add_block(self, entry, block, calls):
        if entry.get("type") == "assistant" and block.get("type") == "tool_use":
            if isinstance(block.get("id"), str) and str(block.get("name")).startswith(TOOL_PREFIX):
                calls[block["id"]] = (timestamp(entry), block)
            return
        if entry.get("type") != "user" or block.get("type") != "tool_result" or block.get("is_error"):
            return
        made = calls.get(block["tool_use_id"]) if isinstance(block.get("tool_use_id"), str) else None
        if made is None:
            return
        called, call = made
        envelope = envelope_of(entry, block)
        session = envelope.get("session_id") if envelope else None
        if isinstance(session, str) and session:
            self._add_result(called, timestamp(entry), call, session, envelope)

    def _add_result(self, called, at, call, session, envelope):
        if call["name"] == SPEC_TOOL:
            given = call.get("input")
            title = given.get("task_title") if isinstance(given, dict) else None
            if at is not None and isinstance(title, str):
                self.specs.append(Spec(called or EARLIEST, at, session, title.strip(), given.get("agent_code") is True))
        elif call["name"] in REVIEW_TOOLS and isinstance(envelope.get(OPEN_KEY), list):
            ids = {base_id(value) for value in envelope[OPEN_KEY]} - {""}
            # Without a usable time for both ends, the review counts as called
            # before every other one, so it closes no id.
            called = min(called, at) if called and at else EARLIEST
            self.reviews.append(Review(called, at or LATEST, call["name"], session, ids, as_list(envelope.get("findings"))))
        elif call["name"] == COMPLETION_TOOL:
            self.unlisted_completions.append((at or LATEST, session))

    @staticmethod
    def latest(reviews):
        """Return the reviews that no other was called after, more than one
        when they overlapped: nothing says which of those came last."""
        return [review for review in reviews if not any(other.called > review.at for other in reviews)]

    def open_in(self, session):
        """Return the base ids open in session: each one a review listed, until
        a review called after that result does not list it. One called earlier
        may have been answered before the id was raised, however late its own
        result came back."""
        own = [review for review in self.reviews if review.session == session]
        return {finding for review in own for finding in review.ids
                if not any(other.called > review.at and finding not in other.ids for other in own)}

    def superseded(self, session):
        """Report whether a task of the same title, also declared as agent code
        and opened by a later call, replaced session. One without
        agent_code: true is never checked for text matching, so it replaces
        nothing."""
        own = [spec for spec in self.specs if spec.session == session]
        return any(other.agent_code and other.session != session and other.title == spec.title and other.called > spec.at
                   for spec in own for other in self.specs)

    def open_ids(self):
        """Return the base ids open in every session not superseded."""
        sessions = {review.session for review in self.reviews}
        return sorted({finding for session in sessions if not self.superseded(session) for finding in self.open_in(session)})

    def override_for(self, finding):
        """Return the latest override of finding the human submitted after a
        review first listed it, or None."""
        first = min(review.at for review in self.reviews if finding in review.ids)
        valid = [o for o in self.overrides if o.id == finding and o.at > first]
        return max(valid, key=lambda o: o.at) if valid else None

    def completion_overrides(self, session, reopened=None):
        """Return the override of each id open in session when overrides cover
        everything its last validate_completion blocks on, and {} when another
        critical or major finding, or an id without an override, remains, when
        that last result does not say which ids are open, or when it was not
        called after reopened. Reviews that overlapped count as last together."""
        completions = self.latest([review for review in self.reviews
                                   if review.session == session and review.tool == COMPLETION_TOOL])
        if not completions or (reopened and any(review.called <= reopened for review in completions)) or any(
                isinstance(item, dict) and item.get("severity") in ("critical", "major")
                and item.get("category") != "text_matching" for review in completions for item in review.findings):
            return {}
        if any(lost == session and not any(review.called > at for review in completions)
               for at, lost in self.unlisted_completions):
            return {}
        overrides = {finding: self.override_for(finding) for finding in sorted(self.open_in(session))}
        return overrides if all(overrides.values()) else {}

    def evidence_for(self, finding):
        found, at = "", EARLIEST
        for review in self.reviews:
            for item in review.findings:
                if (isinstance(item, dict) and base_id(item.get("id")) == finding
                        and isinstance(item.get("evidence"), str) and review.at >= at):
                    found, at = item["evidence"], review.at
        return one_line(found, MAX_EVIDENCE) or "(the review recorded none)"


def subagent_files(main_path):
    root = os.path.join(os.path.splitext(main_path)[0], "subagents")
    return sorted(os.path.join(folder, name) for folder, _, names in os.walk(root)
                  for name in names if name.endswith(".jsonl"))


def trace(event, detail):
    # Flushed at once, so the wrapper has the line even when the hook's timeout
    # kills this process later.
    print(event + "\t" + detail, flush=True)


def read_transcripts(main_path):
    """Return what the main transcript and its subagents' say. Raises OSError
    when the main one cannot be read; a subagent's is skipped."""
    transcripts = Transcripts()
    with open(main_path if isinstance(main_path, str) else "", encoding="utf-8", errors="replace") as lines:
        transcripts.scan(lines, is_main=True)
    for path in subagent_files(main_path):
        try:
            with open(path, encoding="utf-8", errors="replace") as lines:
                transcripts.scan(lines, is_main=False)
        except OSError:
            trace("skip-file", one_line(os.path.basename(path), MAX_REASON))
    return transcripts


def check_close(main_path, session, *reopened_at):
    """Return 0 when overrides cover session's failed completion, else 1. A
    reopen time that does not parse leaves nothing to compare with, so it is 1."""
    reopened = timestamp({"timestamp": reopened_at[0]}) if reopened_at else None
    if reopened_at and reopened is None:
        return 1
    try:
        overrides = read_transcripts(main_path).completion_overrides(session, reopened)
    except OSError:
        return 1
    for finding, override in overrides.items():
        trace("override", finding + " " + override.reason)
    return 0 if overrides else 1


def decide(data):
    """Return the exit code for one hook payload, printing its trace lines and,
    for a refusal, the message."""
    tool_input = data.get("tool_input")
    command = tool_input.get("command") if isinstance(tool_input, dict) else None
    if not isinstance(command, str) or not is_gated(command):
        return 0
    trace("start", "")
    try:
        transcripts = read_transcripts(data.get("transcript_path"))
    except OSError:
        trace("skip", "unreadable-transcript")
        return 3

    open_ids = transcripts.open_ids()
    overrides = {finding: transcripts.override_for(finding) for finding in open_ids}
    blocked = [finding for finding in open_ids if overrides[finding] is None]
    if blocked:
        items = "".join("- {0}: {1}\n  To override, the human submits:  allow text-matching {0}: <reason>\n\n".format(
            finding, transcripts.evidence_for(finding)) for finding in blocked)
        sys.stderr.write(BLOCK_MESSAGE.format(items=items, trace=os.environ.get("ATG_TRACE_LOG", "")))
        trace("block", " ".join(blocked))
        return 2
    for finding in open_ids:
        trace("override", finding + " " + overrides[finding].reason)
    if not open_ids:
        trace("pass", "none-open")
    return 0


def main():
    # A reason can hold any character, and the locale may not be UTF-8.
    sys.stdout.reconfigure(encoding="utf-8", errors="replace")
    sys.stderr.reconfigure(encoding="utf-8", errors="replace")
    if len(sys.argv) in (3, 4):
        return check_close(*sys.argv[1:])
    try:
        data = json.load(sys.stdin)
    except ValueError:
        data = None
    if not isinstance(data, dict):
        trace("skip", "bad-payload")
        return 3
    return decide(data)


if __name__ == "__main__":
    sys.exit(main())
