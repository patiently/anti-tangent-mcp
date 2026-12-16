package mcpsrv

import (
	"errors"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

const (
	// agentCodeUndeclared is the criterion of the pre-task finding that a spec
	// describes agent code the caller did not declare.
	agentCodeUndeclared = "agent_code_undeclared"
	// criterionMalformed reports a text_matching finding whose criterion does
	// not name its instance, so a later review may give it another id.
	criterionMalformed = "criterion_malformed"
	// rulingNotApplicable reports a controller ruling on a text_matching id.
	rulingNotApplicable = "ruling_not_applicable"
)

// undeclaredAgentCodeNextAction is prefixed onto next_action when the pre-task
// review says the spec describes agent code and the caller did not say so.
const undeclaredAgentCodeNextAction = "Stop before editing and report to your controller: this task writes agent code " +
	"but was dispatched without `agent_code`. The controller redispatches it with `agent_code: true`. Then: "

// raisesUndeclaredAgentCode reports whether fs carries the agent_code_undeclared
// finding. Criterion is free text on the wire, so case and surrounding space
// are ignored.
func raisesUndeclaredAgentCode(fs []verdict.Finding) bool {
	for _, f := range fs {
		if f.Category == verdict.CategoryOther && strings.EqualFold(strings.TrimSpace(f.Criterion), agentCodeUndeclared) {
			return true
		}
	}
	return false
}

// settleTextMatches removes the text_matching findings of a review whose prompt
// did not carry the text-matching section, since the reviewer had no rule to
// judge against, and makes the rest critical whatever severity they came with.
func settleTextMatches(fs []verdict.Finding, rendered bool) []verdict.Finding {
	out := make([]verdict.Finding, 0, len(fs))
	for _, f := range fs {
		if f.Category == verdict.CategoryTextMatching {
			if !rendered {
				continue
			}
			f.Severity = verdict.SeverityCritical
			f.Criterion = trimTextMatch(f.Criterion)
		}
		out = append(out, f)
	}
	return out
}

// settleOwnVerdict removes the text_matching findings of a tool whose prompt
// never asks for them and whose verdict is the reviewer's own, not derived from
// the findings. When one was removed and no critical or major finding is left,
// a verdict worse than pass falls to what the remaining findings support. Call
// it once every other finding has joined fs.
func settleOwnVerdict(v verdict.Verdict, fs []verdict.Finding) (verdict.Verdict, []verdict.Finding) {
	kept := settleTextMatches(fs, false)
	if len(kept) == len(fs) || v == verdict.VerdictPass {
		return v, kept
	}
	for _, f := range kept {
		if f.Severity != verdict.SeverityMinor {
			return v, kept
		}
	}
	return verdict.FinalizeVerdict(verdict.Result{Findings: kept}).Verdict, kept
}

// textMatchIDs lists the base id of every text_matching finding in fs, once.
func textMatchIDs(fs []verdict.Finding) []string {
	var ids []string
	for _, f := range fs {
		if f.Category == verdict.CategoryTextMatching {
			ids = appendUnique(ids, fingerprintOf(f))
		}
	}
	return ids
}

// namesTextMatch reports whether criterion has the shape
// text_matching:<path>:<symbol>. The symbol may itself contain colons.
func namesTextMatch(criterion string) bool {
	parts := strings.SplitN(criterion, ":", 3)
	return len(parts) == 3 &&
		strings.EqualFold(strings.TrimSpace(parts[0]), string(verdict.CategoryTextMatching)) &&
		strings.TrimSpace(parts[1]) != "" && strings.TrimSpace(parts[2]) != ""
}

// trimTextMatch removes the spaces around the parts of a well-formed criterion,
// which would otherwise give the same matcher a different id.
func trimTextMatch(criterion string) string {
	if !namesTextMatch(criterion) {
		return criterion
	}
	parts := strings.SplitN(criterion, ":", 3)
	for i, part := range parts {
		parts[i] = strings.TrimSpace(part)
	}
	return strings.Join(parts, ":")
}

// malformedTextMatchNote is the one note a call adds when any of its
// text_matching findings does not name its instance. The findings themselves
// are kept: they need an override like any other.
func malformedTextMatchNote(fs []verdict.Finding) (verdict.Finding, bool) {
	var ids []string
	for _, f := range fs {
		if f.Category == verdict.CategoryTextMatching && !namesTextMatch(f.Criterion) {
			ids = appendUnique(ids, fingerprintOf(f))
		}
	}
	if len(ids) == 0 {
		return verdict.Finding{}, false
	}
	return ignoredArgumentAdvisory(criterionMalformed,
		"The reviewer raised these text_matching findings without the criterion form text_matching:<path>:<symbol>: "+strings.Join(ids, ", ")+".",
		"Nothing to fix in the submission. A later review may give the same matcher another id, which then needs its own override, "+
			"and findings without that form can share one id, so one override can cover more than one matcher."), true
}

// textMatchRulingAdvisory reports controller rulings that named a
// text_matching finding.
func textMatchRulingAdvisory(ids []string) verdict.Finding {
	return ignoredArgumentAdvisory(rulingNotApplicable,
		"These controller_rulings ids name text_matching findings, which no controller ruling can waive, so they were ignored: "+strings.Join(ids, ", ")+".",
		"Fix the matcher, or report the id to the human: only a message the human submits overrides it.")
}

// humanOverrideNextAction is prefixed onto next_action while a session has open
// text_matching findings.
func humanOverrideNextAction(ids []string) string {
	return "Open text_matching finding(s): " + strings.Join(ids, ", ") + ". Fix each matcher, or stop and report these ids " +
		"with their evidence for a human override. A fixed matcher closes at the next validate_completion that carries the complete diff. Then: "
}

// withHumanOverride adds the session's open text_matching ids to env, and while
// there are any makes the response a fail that opens by naming them. It leaves
// env alone when its session does not exist or is not an agent-code task, and
// when the ids are already on it, so a response that records its stats before
// it is rendered can call it early.
func (h *handlers) withHumanOverride(env Envelope) Envelope {
	if env.HumanOverrideRequired != nil {
		return env
	}
	open, agentCode, ok := h.deps.Sessions.TextMatches(env.SessionID)
	if !ok || !agentCode {
		return env
	}
	env.HumanOverrideRequired = open
	if len(open) > 0 {
		env.Verdict = string(verdict.VerdictFail)
		// The flag says no code rework is implied, which an open matcher is.
		env.SubmissionDefectOnly = false
		env.NextAction = humanOverrideNextAction(open) + env.NextAction
	}
	return env
}

// resolveProgressDiff returns the diff of a check_progress call, read from
// diff_path when the call sent one. rejection is set when the file is over the
// payload cap or empty, and size is then the file's size in bytes; any other
// failure to read it is an argument error.
func (h *handlers) resolveProgressDiff(args CheckProgressArgs) (diff string, rejection *Envelope, size int, err error) {
	if args.DiffPath == "" {
		return args.Diff, nil, 0, nil
	}
	maxBytes := h.deps.Cfg.MaxPayloadBytes
	content, src, err := resolveFileInput(args.DiffPath, h.deps.Cfg.PlanRoots, h.deps.Cfg.SecretGate, maxBytes)
	if errors.Is(err, errTooLarge) {
		env := tooLargeEnvelope("check_progress", args.SessionID, h.deps.Cfg.MidModel, src.Bytes, maxBytes, progressShrinkAdvice)
		return "", &env, src.Bytes, nil
	}
	if err != nil {
		return "", nil, 0, fmt.Errorf("diff_path: %w", err)
	}
	if content == "" {
		env := malformedEvidenceEnvelope("check_progress", args.SessionID, "diff_path resolved to 0 bytes: "+args.DiffPath, "", h.deps.Cfg.MidModel.String())
		env.Findings[0].Suggestion = "Regenerate the diff file, or leave diff_path out when there is nothing to show yet."
		env.NextAction = "Re-send with a diff_path that is not empty, or without one."
		return "", &env, 0, nil
	}
	return content, nil, 0, nil
}

// progressShrinkAdvice is what an oversized check_progress call is told.
const progressShrinkAdvice = "Send a smaller changed_files set or diff, or split the checkpoint into smaller chunks."

// rejectProgress records and renders a check_progress call that never reached
// the reviewer. payloadBytes is 0 when the payload was not measured.
func (h *handlers) rejectProgress(env Envelope, clamp verdict.Finding, payloadBytes int) (*mcp.CallToolResult, Envelope, error) {
	env = h.withHumanOverride(prependClamp(env, clamp))
	h.recordStat(statParams{
		tool:         "check_progress",
		verdict:      env.Verdict,
		findings:     env.Findings,
		modelUsed:    env.ModelUsed,
		sessionID:    env.SessionID,
		payloadBytes: payloadBytes,
	})
	return h.rejectionEnvelopeResult(env)
}
