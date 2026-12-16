package mcpsrv

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/patiently/anti-tangent-mcp/internal/planrun"
	"github.com/patiently/anti-tangent-mcp/internal/providers"
	"github.com/patiently/anti-tangent-mcp/internal/stats"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

const (
	optOutCriterion = "text_matching:bot/reply.py:is_opt_out"
	optOutDiff      = "--- a/bot/reply.py\n+++ b/bot/reply.py\n@@ -1,0 +2,2 @@\n+def is_opt_out(reply):\n+    return \"stop\" in reply.lower()\n"
)

func textMatchID(criterion string) string {
	return verdict.Fingerprint(verdict.CategoryTextMatching, "", criterion)
}

// textMatchObj is a reviewer text_matching finding. It is sent as a minor, so
// every test that sees a critical also sees the server raise the severity.
func textMatchObj(criterion, sameAs string) string {
	return findingObj("minor", "text_matching", criterion, "bot/reply.py:3 matches on the reply", sameAs)
}

// startAgentTask opens a session with agent_code true, on the cheap tier so an
// escalation would also ask for a redispatch.
func startAgentTask(t *testing.T, h *handlers, rv *fakeReviewer) string {
	t.Helper()
	agentCode := true
	rv.resp = passResp("claude-sonnet-4-6")
	_, pre, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{
		TaskTitle: "T", Goal: "G", AcceptanceCriteria: []string{"AC 1"}, AgentCode: &agentCode, DispatchTier: "cheap",
	})
	require.NoError(t, err)
	assert.Nil(t, pre.HumanOverrideRequired, "validate_task_spec never carries the key")
	return pre.SessionID
}

func diffArgs(sessionID string) ValidateCompletionArgs {
	return ValidateCompletionArgs{SessionID: sessionID, Summary: "done", FinalDiff: optOutDiff}
}

func progressWith(t *testing.T, h *handlers, rv *fakeReviewer, args CheckProgressArgs, resp providers.Response) Envelope {
	t.Helper()
	rv.resp = resp
	args.WorkingOn = "the reply router"
	_, env, err := h.CheckProgress(context.Background(), nil, args)
	require.NoError(t, err)
	return env
}

func findingByCriterion(fs []verdict.Finding, criterion string) []verdict.Finding {
	var out []verdict.Finding
	for _, f := range fs {
		if f.Criterion == criterion {
			out = append(out, f)
		}
	}
	return out
}

// requireOpen asserts everything an envelope says while ids are open.
func requireOpen(t *testing.T, env Envelope, ids ...string) {
	t.Helper()
	require.Equal(t, ids, env.HumanOverrideRequired)
	assert.Equal(t, "fail", env.Verdict)
	assert.True(t, strings.HasPrefix(env.NextAction, "Open text_matching finding(s): "+strings.Join(ids, ", ")+". Fix each matcher, or stop and report"), env.NextAction)
	assert.NotContains(t, env.NextAction, "ruling")
	assert.Contains(t, env.SummaryBlock, "  human_override_required: "+strings.Join(ids, ", ")+"\n")
	assert.False(t, env.SubmissionDefectOnly)
}

func TestAgentCode_StoredAndGuidanceGiven(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name string
		arg  *bool
		want bool
	}{{"absent", nil, false}, {"false", &no, false}, {"true", &yes, true}} {
		t.Run(c.name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AgentCode: c.arg})
			require.NoError(t, err)
			_, stored, ok := h.deps.Sessions.TextMatches(env.SessionID)
			require.True(t, ok)
			assert.Equal(t, c.want, stored)
			assert.Equal(t, c.want, strings.Contains(env.ImplementationGuidance, "Never match on free-form text"))
			assert.Equal(t, c.arg == nil, strings.Contains(rv.LastRequest.User, agentCodeUndeclared))
		})
	}
}

func TestAgentCode_NonBooleanIsRejected(t *testing.T) {
	rv := &fakeReviewer{name: "anthropic", resp: passResp("claude-sonnet-4-6")}
	srv := New(newDeps(t, rv))
	st, ct := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	go func() { _ = srv.Run(ctx, st) }()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	defer func() { _ = cs.Close() }()

	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "validate_task_spec", Arguments: map[string]any{
		"task_title": "T", "goal": "G", "agent_code": "yes",
	}})
	if err == nil {
		require.True(t, res.IsError)
		b, _ := json.Marshal(res.Content)
		assert.Contains(t, string(b), "agent_code")
	} else {
		assert.Contains(t, err.Error(), "agent_code")
	}
	assert.Zero(t, rv.Calls)
}

func TestAgentCodeUndeclared_OpensNextAction(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	rv.resp = reviewerFindingsResp(findingObj("major", "other", "Agent_Code_Undeclared", "the task parses the driver's reply", ""))
	_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G"})
	require.NoError(t, err)
	assert.True(t, strings.HasPrefix(env.NextAction, "Stop before editing and report to your controller"), env.NextAction)
}

func TestTextMatching_SameIDFromBothToolsAndCritical(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	mid := progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(optOutCriterion, "")))
	assert.Contains(t, rv.LastRequest.User, "### Matching on free-form text")
	requireOpen(t, mid, textMatchID(optOutCriterion))
	assert.Equal(t, verdict.SeverityCritical, mid.Findings[0].Severity)

	post := completeWith(t, h, rv, diffArgs(sid), reviewerFindingsResp(textMatchObj(optOutCriterion, "")))
	assert.Contains(t, rv.LastRequest.User, "### Matching on free-form text")
	found := findingByCriterion(post.Findings, optOutCriterion)
	require.Len(t, found, 1)
	assert.Equal(t, verdict.SeverityCritical, found[0].Severity)
	assert.Equal(t, mid.Findings[0].ID, found[0].ID)
	requireOpen(t, post, mid.Findings[0].ID)

	for _, other := range []string{"text_matching:bot/other.py:is_opt_out", "text_matching:bot/reply.py:is_yes"} {
		assert.NotEqual(t, mid.Findings[0].ID, textMatchID(other))
	}
}

func TestTextMatching_OpenSet(t *testing.T) {
	a, b := optOutCriterion, "text_matching:bot/reply.py:is_yes"
	idA, idB := textMatchID(a), textMatchID(b)
	both := []string{idA, idB}
	if idB < idA {
		both = []string{idB, idA}
	}
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	raise := func(criteria ...string) providers.Response {
		objs := make([]string, len(criteria))
		for i, c := range criteria {
			objs[i] = textMatchObj(c, "")
		}
		return reviewerFindingsResp(objs...)
	}

	clean := progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, passResp("m"))
	assert.Equal(t, []string{}, clean.HumanOverrideRequired)
	assert.Equal(t, "pass", clean.Verdict)
	raw, err := json.Marshal(clean)
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"human_override_required":[]`)
	assert.NotContains(t, clean.SummaryBlock, "human_override_required")

	requireOpen(t, progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, raise(a)), idA)
	requireOpen(t, progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, raise(b)), both...)
	requireOpen(t, progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, passResp("m")), both...)

	// A completion with no diff reviews no added line, so it closes nothing.
	requireOpen(t, completeWith(t, h, rv, completionCallArgs(sid), passResp("m")), both...)

	// A truncated review adds what it raised and closes nothing.
	requireOpen(t, completeWith(t, h, rv, diffArgs(sid), raise(a)), idA)
	rv.err = providers.ErrResponseTruncated
	truncated := completeWith(t, h, rv, diffArgs(sid), providers.Response{
		RawJSON: []byte(`{"verdict":"fail","findings":[` + textMatchObj(b, "") + `,{"severity":"minor","crit`), Model: "m",
	})
	rv.err = nil
	require.True(t, truncated.Partial)
	requireOpen(t, truncated, both...)

	// Output that never parses, the retry included, fails the call and changes
	// nothing, although the call carried a diff.
	calls := rv.Calls
	rv.resp = providers.Response{RawJSON: []byte("not json"), Model: "m"}
	_, _, err = h.ValidateCompletion(context.Background(), nil, diffArgs(sid))
	require.Error(t, err)
	assert.Equal(t, calls+2, rv.Calls, "one review and one retry")
	open, _, ok := h.deps.Sessions.TextMatches(sid)
	require.True(t, ok)
	assert.Equal(t, both, open)

	// A complete review of a diff is the one call that closes an id.
	requireOpen(t, completeWith(t, h, rv, diffArgs(sid), raise(b)), idB)
	done := completeWith(t, h, rv, diffArgs(sid), passResp("m"))
	assert.Equal(t, []string{}, done.HumanOverrideRequired)
	assert.Equal(t, "pass", done.Verdict)
}

// overlapReviewer runs during once, inside its next review, so another call on
// the session lands while that review is in flight.
type overlapReviewer struct {
	*fakeReviewer
	during func()
}

func (r *overlapReviewer) Review(ctx context.Context, req providers.Request) (providers.Response, error) {
	if during := r.during; during != nil {
		r.during = nil
		during()
	}
	return r.fakeReviewer.Review(ctx, req)
}

func TestTextMatching_CompletionKeepsWhatAnOverlappingReviewOpened(t *testing.T) {
	a, b := optOutCriterion, "text_matching:bot/reply.py:is_yes"
	for name, c := range map[string]struct {
		during func(t *testing.T, h *handlers, rv *fakeReviewer, sid string)
		open   string
	}{
		"another id opened, and the one open at the start closes": {
			during: func(t *testing.T, h *handlers, rv *fakeReviewer, sid string) {
				progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(b, "")))
			},
			open: b,
		},
		"the same id closed and opened again": {
			during: func(t *testing.T, h *handlers, rv *fakeReviewer, sid string) {
				require.Empty(t, completeWith(t, h, rv, diffArgs(sid), passResp("m")).HumanOverrideRequired)
				progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(a, "")))
			},
			open: a,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			overlap := &overlapReviewer{fakeReviewer: rv}
			h.deps.Reviews = providers.Registry{"anthropic": overlap}
			sid := startAgentTask(t, h, rv)
			progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(a, "")))

			overlap.during = func() {
				c.during(t, h, rv, sid)
				rv.resp = passResp("m")
			}
			requireOpen(t, completeWith(t, h, rv, diffArgs(sid), passResp("m")), textMatchID(c.open))

			done := completeWith(t, h, rv, diffArgs(sid), passResp("m"))
			assert.Equal(t, []string{}, done.HumanOverrideRequired, "the next complete review closes it")
		})
	}
}

func TestTextMatching_RejectionsListTheOpenIDs(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	id := textMatchID(optOutCriterion)
	empty := filepath.Join(t.TempDir(), "empty.diff")
	require.NoError(t, os.WriteFile(empty, nil, 0o600))
	big := strings.Repeat("x", h.deps.Cfg.MaxPayloadBytes+1)
	bigFile := filepath.Join(t.TempDir(), "big.diff")
	require.NoError(t, os.WriteFile(bigFile, []byte(big), 0o600))
	malformed := ValidateCompletionArgs{SessionID: sid, Summary: "s", FinalFiles: []CompletionFileArg{{Path: "a.go", Content: strPtr("package a\n" + evidenceTruncationPatterns[0] + "\n")}}}

	// Stored in the rejection cache while nothing is open.
	before := completeWith(t, h, rv, malformed, passResp("m"))
	require.Equal(t, verdict.CategoryMalformedEvidence, before.Findings[0].Category)
	require.Equal(t, []string{}, before.HumanOverrideRequired)

	progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(optOutCriterion, "")))
	calls := rv.Calls
	for name, env := range map[string]Envelope{
		"progress payload":   progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: big}, passResp("m")),
		"progress big path":  progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, DiffPath: bigFile}, passResp("m")),
		"progress empty":     progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, DiffPath: empty}, passResp("m")),
		"completion payload": completeWith(t, h, rv, ValidateCompletionArgs{SessionID: sid, Summary: "s", FinalDiff: big}, passResp("m")),
		"completion empty":   completeWith(t, h, rv, ValidateCompletionArgs{SessionID: sid, Summary: "s", FinalDiffPath: empty}, passResp("m")),
		"completion cached":  completeWith(t, h, rv, malformed, passResp("m")),
	} {
		t.Run(name, func(t *testing.T) { requireOpen(t, env, id) })
	}
	assert.Equal(t, calls, rv.Calls, "a rejected call makes no reviewer call")

	missing := progressWith(t, h, rv, CheckProgressArgs{SessionID: "gone", Diff: optOutDiff}, passResp("m"))
	raw, err := json.Marshal(missing)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "human_override_required")
}

// A diff_required rejection is a warn that says no rework is implied, which an
// open matcher contradicts.
func TestTextMatching_WarnRejectionBecomesAFail(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	agentCode := true
	_, pre, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AgentCode: &agentCode, BoundaryRules: testRules})
	require.NoError(t, err)
	progressWith(t, h, rv, CheckProgressArgs{SessionID: pre.SessionID, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(optOutCriterion, "")))
	env := completeWith(t, h, rv, completionCallArgs(pre.SessionID), passResp("m"))
	require.Equal(t, verdict.CategoryDiffRequired, env.Findings[0].Category)
	requireOpen(t, env, textMatchID(optOutCriterion))
}

func TestTextMatching_DroppedWhereTheSectionWasNotRendered(t *testing.T) {
	raised := reviewerFindingsResp(textMatchObj(optOutCriterion, ""))
	noTextMatch := func(t *testing.T, env Envelope) {
		t.Helper()
		assert.Empty(t, findingByCriterion(env.Findings, optOutCriterion))
		assert.Equal(t, "pass", env.Verdict)
	}
	t.Run("agent_code without a diff", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		sid := startAgentTask(t, h, rv)
		mid := progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, ChangedFiles: []FileArg{{Path: "bot/reply.py", Content: "x"}}}, raised)
		noTextMatch(t, mid)
		post := completeWith(t, h, rv, completionCallArgs(sid), raised)
		noTextMatch(t, post)
		assert.Equal(t, []string{}, post.HumanOverrideRequired)
	})
	t.Run("not agent code", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		sid := startTask(t, h, rv)
		mid := progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, raised)
		noTextMatch(t, mid)
		assert.Nil(t, mid.HumanOverrideRequired)
		assert.Contains(t, rv.LastRequest.User, optOutDiff, "the diff itself still renders")
		post := completeWith(t, h, rv, diffArgs(sid), raised)
		noTextMatch(t, post)
		assert.Nil(t, post.HumanOverrideRequired)
	})
	t.Run("validate_task_spec and lightweight", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		rv.resp = raised
		_, pre, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G"})
		require.NoError(t, err)
		noTextMatch(t, pre)
		light := completeWith(t, h, rv, diffArgs(""), raised)
		noTextMatch(t, light)
		assert.Nil(t, light.HumanOverrideRequired)
	})
	t.Run("plan", func(t *testing.T) {
		resp := agentNetworkPlanResp()
		resp.RawJSON = []byte(strings.ReplaceAll(string(resp.RawJSON), `"boundary_violation"`, `"text_matching"`))
		h, _ := agentNetworkPlanHandlers(t, resp)
		_, pr, err := h.ValidatePlan(context.Background(), nil, ValidatePlanArgs{PlanText: agentNetworkPlanText, BoundaryRules: testRules})
		require.NoError(t, err)
		assert.NotContains(t, findingCategories(planFindings(pr)), verdict.CategoryTextMatching)
		assert.Equal(t, verdict.VerdictPass, pr.PlanVerdict)
		assert.Equal(t, verdict.VerdictPass, pr.Tasks[1].Verdict)
	})
	t.Run("prime and extract", func(t *testing.T) {
		const asked = `{"severity":"%s","category":"other","criterion":"kept","evidence":"e","suggestion":"s"}`
		dropped := `{"severity":"critical","category":"text_matching","criterion":"c","evidence":"e","suggestion":"s"}`
		for _, c := range []struct {
			name, verdict, findings string
			want                    verdict.Verdict
		}{
			{"a fail with nothing else behind it", "fail", dropped, verdict.VerdictPass},
			{"a warn with only a minor left", "warn", dropped + "," + fmt.Sprintf(asked, "minor"), verdict.VerdictPass},
			{"a fail another major backs", "fail", dropped + "," + fmt.Sprintf(asked, "major"), verdict.VerdictFail},
			{"a pass is never raised", "pass", dropped + strings.Repeat(","+fmt.Sprintf(asked, "minor"), 3), verdict.VerdictPass},
			{"nothing dropped", "fail", fmt.Sprintf(asked, "minor"), verdict.VerdictFail},
		} {
			t.Run(c.name, func(t *testing.T) {
				respond := func(raw string) providers.Response {
					raw = strings.Replace(raw, `"verdict": "pass"`, `"verdict": "`+c.verdict+`"`, 1)
					return providers.Response{RawJSON: []byte(strings.Replace(raw, `"findings": []`, `"findings": [`+c.findings+`]`, 1)), Model: "m"}
				}
				h, rv := newRulingsHandlers(t)
				rv.resp = respond(primePassRaw)
				_, prime, err := h.PrimeProjectKnowledge(context.Background(), nil, primeArgs())
				require.NoError(t, err)
				assert.Empty(t, findingByCriterion(prime.Findings, "c"))
				assert.Equal(t, c.want, prime.Verdict)
				rv.resp = respond(extractPassRaw)
				_, extract, err := h.ExtractProjectKnowledge(context.Background(), nil, extractArgs())
				require.NoError(t, err)
				assert.Empty(t, findingByCriterion(extract.Findings, "c"))
				assert.Equal(t, c.want, extract.Verdict)
			})
		}
	})
}

func TestTextMatching_MalformedCriterion(t *testing.T) {
	for criterion, wellFormed := range map[string]bool{
		"text_matching:a/b.rs:Router::route": true,
		"Text_Matching: a/b.py : f":          true,
		"text_matching:a/b.py":               false,
		"text_matching:a/b.py: ":             false,
		"text_matching::f":                   false,
		"a/b.py:f:g":                         false,
	} {
		assert.Equal(t, wellFormed, namesTextMatch(criterion), criterion)
	}

	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	raised := reviewerFindingsResp(textMatchObj("is_opt_out", ""), textMatchObj("text_matching:bot/reply.py", ""))
	for _, env := range []Envelope{
		progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, raised),
		completeWith(t, h, rv, diffArgs(sid), raised),
	} {
		require.Len(t, env.HumanOverrideRequired, 2)
		assert.Equal(t, verdict.SeverityCritical, findingByCriterion(env.Findings, "is_opt_out")[0].Severity)
		notes := findingByCriterion(env.Findings, criterionMalformed)
		require.Len(t, notes, 1, "one note per call, not per finding")
		assert.Equal(t, verdict.SeverityMinor, notes[0].Severity)
		assert.Equal(t, verdict.CategoryOther, notes[0].Category)
	}
}

func TestTextMatching_SpacingInTheCriterionKeepsTheID(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	spaced := reviewerFindingsResp(textMatchObj("text_matching: bot/reply.py : is_opt_out ", ""))
	requireOpen(t, progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, spaced), textMatchID(optOutCriterion))
	requireOpen(t, completeWith(t, h, rv, diffArgs(sid), spaced), textMatchID(optOutCriterion))
}

func TestTextMatching_RulingsDoNotApply(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	drift := func(sameAs string) string { return findingObj("major", "scope_drift", "AC 1", "wires it", sameAs) }
	first := completeWith(t, h, rv, diffArgs(sid), reviewerFindingsResp(drift(""), textMatchObj(optOutCriterion, "")))
	driftID, matchID := first.Findings[0].ID, first.Findings[1].ID
	require.Equal(t, textMatchID(optOutCriterion), matchID)

	args := diffArgs(sid)
	args.ControllerRulings = []ControllerRulingArg{
		{FindingID: matchID, Ruling: "the keyword list is fine"},
		{FindingID: matchID + "-2", Ruling: "this one too"},
		{FindingID: driftID, Ruling: "the wiring is in scope"},
	}
	env := completeWith(t, h, rv, args, reviewerFindingsResp(drift(""), textMatchObj(optOutCriterion, driftID)))
	requireOpen(t, env, matchID)
	require.Len(t, env.WaivedFindings, 1, "the other finding still waives")
	assert.Equal(t, verdict.CategoryScopeDrift, env.WaivedFindings[0].Category)
	assert.Len(t, findingByCriterion(env.Findings, optOutCriterion), 1, "same_as naming a ruled finding waives nothing")
	notes := findingByCriterion(env.Findings, rulingNotApplicable)
	require.Len(t, notes, 1)
	assert.Equal(t, verdict.SeverityMinor, notes[0].Severity)
	assert.Contains(t, notes[0].Evidence, matchID)
	assert.NotContains(t, rv.LastRequest.User, "the keyword list is fine")

	state, _ := h.deps.Sessions.ReviewState(sid)
	assert.NotContains(t, state.Rulings, matchID)
	assert.Contains(t, state.Rulings, driftID)
	progressWith(t, h, rv, CheckProgressArgs{SessionID: sid}, passResp("m"))
	assert.NotContains(t, rv.LastRequest.User, "the keyword list is fine")
	assert.Contains(t, rv.LastRequest.User, "the wiring is in scope")
}

// An id only a truncated check_progress raised was never issued to the session
// as a ruling target, and still reads as a text_matching id.
func TestTextMatching_RulingOnAnIDFromATruncatedReview(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	rv.err = providers.ErrResponseTruncated
	requireOpen(t, progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: optOutDiff}, providers.Response{
		RawJSON: []byte(`{"verdict":"fail","findings":[` + textMatchObj(optOutCriterion, "") + `,{"sev`), Model: "m",
	}), textMatchID(optOutCriterion))
	rv.err = nil
	args := diffArgs(sid)
	args.ControllerRulings = []ControllerRulingArg{{FindingID: textMatchID(optOutCriterion), Ruling: "fine"}}
	env := completeWith(t, h, rv, args, passResp("m"))
	assert.Len(t, findingByCriterion(env.Findings, rulingNotApplicable), 1)
	assert.Empty(t, findingByCriterion(env.Findings, "controller_rulings"))
}

func TestTextMatching_AnsweredRepeatNeitherEscalatesNorRedispatches(t *testing.T) {
	answered := func(t *testing.T) (*handlers, *fakeReviewer, ValidateCompletionArgs, string) {
		h, rv := newRulingsHandlers(t)
		sid := startAgentTask(t, h, rv)
		id := completeWith(t, h, rv, diffArgs(sid), reviewerFindingsResp(textMatchObj(optOutCriterion, ""))).Findings[0].ID
		args := diffArgs(sid)
		args.FindingResponses = []FindingResponseArg{{FindingID: id, Response: "the list is complete"}}
		return h, rv, args, id
	}
	t.Run("repeated under its own category", func(t *testing.T) {
		h, rv, args, id := answered(t)
		env := completeWith(t, h, rv, args, reviewerFindingsResp(textMatchObj(optOutCriterion, id)))
		assert.Contains(t, rv.LastRequest.User, "the list is complete")
		assert.Equal(t, id, env.Findings[0].RepeatOf)
		assert.False(t, env.Escalate)
		assert.Empty(t, env.RedispatchTier)
		requireOpen(t, env, id)
	})
	t.Run("repeated under another category", func(t *testing.T) {
		h, rv, args, id := answered(t)
		env := completeWith(t, h, rv, args, reviewerFindingsResp(findingObj("major", "correctness", "correctness", "misses no thanks", id)))
		assert.Equal(t, []string{}, env.HumanOverrideRequired)
		assert.False(t, env.Escalate)
		assert.Empty(t, env.RedispatchTier)
		assert.NotContains(t, env.NextAction, id, "no next_action offers a ruling on a text_matching id")
	})
}

// The other finding escalates on its own account; the text_matching finding
// that repeats it must not turn that into a redispatch, and next_action must
// not offer the ruling the escalation asks for.
func TestTextMatching_PrefixWinsOverAnotherFindingsEscalation(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startAgentTask(t, h, rv)
	gap := func(sameAs string) string {
		return findingObj("major", "insufficient_evidence", "AC 1", "no test output", sameAs)
	}
	id := completeWith(t, h, rv, diffArgs(sid), reviewerFindingsResp(gap(""))).Findings[0].ID
	args := diffArgs(sid)
	args.FindingResponses = []FindingResponseArg{{FindingID: id, Response: "it is in the diff"}}
	env := completeWith(t, h, rv, args, reviewerFindingsResp(gap(id), textMatchObj(optOutCriterion, id)))
	assert.True(t, env.Escalate)
	assert.Empty(t, env.RedispatchTier)
	requireOpen(t, env, textMatchID(optOutCriterion))
}

func TestCheckProgress_DiffInputs(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	root := t.TempDir()
	h.deps.Cfg.PlanRoots = []string{root}
	sid := startAgentTask(t, h, rv)
	inside, outside := filepath.Join(root, "change.diff"), filepath.Join(t.TempDir(), "change.diff")
	for _, p := range []string{inside, outside} {
		require.NoError(t, os.WriteFile(p, []byte(optOutDiff), 0o600))
	}

	progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, DiffPath: inside}, passResp("m"))
	assert.Contains(t, rv.LastRequest.User, optOutDiff)

	calls := rv.Calls
	for want, args := range map[string]CheckProgressArgs{
		"mutually exclusive":       {Diff: optOutDiff, DiffPath: inside},
		"diff_path":                {DiffPath: outside},
		"diff_path: path must be ": {DiffPath: "change.diff"},
	} {
		args.SessionID, args.WorkingOn = sid, "w"
		_, _, err := h.CheckProgress(context.Background(), nil, args)
		require.ErrorContains(t, err, want)
	}

	// Neither half is over the cap alone.
	half := strings.Repeat("x", h.deps.Cfg.MaxPayloadBytes/2+1)
	env := progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, Diff: half, ChangedFiles: []FileArg{{Path: "a", Content: half}}}, passResp("m"))
	assert.Equal(t, verdict.CategoryTooLarge, env.Findings[0].Category)
	assert.Equal(t, calls, rv.Calls)
}

// A call rejected before the reviewer, and before any session exists in one
// case, still records what the caller sent.
func TestStats_RejectedCallsRecordTheirInput(t *testing.T) {
	dir := t.TempDir()
	rec, err := stats.New(stats.Options{Dir: dir, SummaryInterval: 24 * time.Hour, SummaryThreshold: 100000, RetentionDays: 30, Logger: slog.Default()})
	require.NoError(t, err)
	rv := &fakeReviewer{name: "anthropic"}
	d := newDeps(t, rv)
	d.Stats = rec
	h := &handlers{deps: d}
	sid := startAgentTask(t, h, rv)

	size := d.Cfg.MaxPayloadBytes + 7
	big := filepath.Join(t.TempDir(), "big.diff")
	require.NoError(t, os.WriteFile(big, []byte(strings.Repeat("x", size)), 0o600))
	progressWith(t, h, rv, CheckProgressArgs{SessionID: sid, DiffPath: big}, passResp("m"))

	h.deps.Cfg.ContextMaxFileBytes = 1
	agentCode := true
	_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{
		TaskTitle: "T", Goal: "G", AgentCode: &agentCode, ContextPaths: []string{big},
	})
	require.NoError(t, err)
	require.Empty(t, env.SessionID)

	events, err := readEventsFromDir(dir)
	require.NoError(t, err)
	// Keyed by tool: the last event of each is the rejected call's.
	last := map[string]stats.Event{}
	for _, ev := range events {
		last[ev.Tool] = ev
	}
	progress, spec := last["check_progress"], last["validate_task_spec"]
	assert.Equal(t, size, progress.PayloadBytes)
	assert.True(t, spec.AgentCode)
	assert.Equal(t, "fail", spec.Verdict)
}

func TestStats_AgentCode(t *testing.T) {
	dir := t.TempDir()
	rec, err := stats.New(stats.Options{Dir: dir, SummaryInterval: 24 * time.Hour, SummaryThreshold: 100000, RetentionDays: 30, Logger: slog.Default()})
	require.NoError(t, err)
	rv := &fakeReviewer{name: "anthropic"}
	d := newDeps(t, rv)
	d.Stats, d.PlanRuns = rec, planrun.NewStore(time.Hour)
	h := &handlers{deps: d}

	agent := startAgentTask(t, h, rv)
	progressWith(t, h, rv, CheckProgressArgs{SessionID: agent, Diff: optOutDiff}, reviewerFindingsResp(textMatchObj(optOutCriterion, "")))
	progressWith(t, h, rv, CheckProgressArgs{SessionID: agent, Diff: strings.Repeat("x", d.Cfg.MaxPayloadBytes+1)}, passResp("m"))
	completeWith(t, h, rv, diffArgs(agent), reviewerFindingsResp(textMatchObj(optOutCriterion, "")))

	rv.resp = reviewerFindingsResp(findingObj("major", "other", agentCodeUndeclared, "e", ""))
	_, plain, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G"})
	require.NoError(t, err)
	completeWith(t, h, rv, completionCallArgs(plain.SessionID), passResp("m"))

	raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	require.Len(t, lines, 6)
	events := make([]stats.Event, len(lines))
	for i, ln := range lines {
		require.NoError(t, json.Unmarshal([]byte(ln), &events[i]))
		if i < 4 {
			assert.True(t, events[i].AgentCode, ln)
		} else {
			assert.NotContains(t, ln, `"agent_code"`)
		}
	}
	assert.Equal(t, 1, events[1].CategoryCounts["text_matching"])
	assert.Equal(t, "fail", events[2].Verdict)
	assert.Equal(t, 1, events[3].CategoryCounts["text_matching"])
	assert.Equal(t, 1, events[4].CriterionCounts[agentCodeUndeclared])
}
