package mcpsrv

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/patiently/anti-tangent-mcp/internal/providers"
	"github.com/patiently/anti-tangent-mcp/internal/session"
	"github.com/patiently/anti-tangent-mcp/internal/stats"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
	"github.com/patiently/anti-tangent-mcp/scorecard"
)

func preResp(findings, plan string) providers.Response {
	return providers.Response{
		RawJSON: []byte(`{"verdict":"pass","findings":[` + findings + `],"evidence_plan":` + plan + `,"next_action":"go"}`),
		Model:   "claude-sonnet-4-6",
	}
}

var twoACs = []string{"AC one", "AC two"}

func TestValidateTaskSpec_EvidencePlanIsNormalizedReturnedAndStored(t *testing.T) {
	long := strings.Repeat("é", 600)
	h, rv := newRulingsHandlers(t)
	rv.resp = preResp("", `[`+
		`{"criterion_index":1,"evidence":" a test for one ","provable_by_diff":true},`+
		`{"criterion_index":0,"evidence":"zero","provable_by_diff":true},`+
		`{"criterion_index":3,"evidence":"out of range","provable_by_diff":true},`+
		`{"criterion_index":1,"evidence":"duplicate","provable_by_diff":true},`+
		`{"criterion_index":2,"evidence":"`+long+`","provable_by_diff":false}]`)
	_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs})
	require.NoError(t, err)

	want := []verdict.EvidencePlanEntry{
		{CriterionIndex: 1, Criterion: "AC one", Evidence: "a test for one", ProvableByDiff: true},
		{CriterionIndex: 2, Criterion: "AC two", Evidence: strings.Repeat("é", 500), ProvableByDiff: false},
	}
	assert.Equal(t, want, env.EvidencePlan)
	assert.Equal(t, verdict.PreSchema(), rv.LastRequest.JSONSchema)
	assert.NotContains(t, env.SummaryBlock, "evidence_plan")
	assert.NotContains(t, env.SummaryBlock, "a test for one")
	sess, ok := h.deps.Sessions.Get(env.SessionID)
	require.True(t, ok)
	assert.Equal(t, want, sess.EvidencePlan)
}

func TestValidateTaskSpec_MalformedEvidencePlanDoesNotFailTheCall(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	rv.resp = preResp("", `{"criterion_index":1}`)
	_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs})
	require.NoError(t, err)
	assert.Equal(t, "pass", env.Verdict)
	assert.Empty(t, env.EvidencePlan)
	assert.NotEmpty(t, env.SessionID)
}

// A degraded evidence plan still returns a session, so the operator learns of
// it only from stderr: one warning per call, none for a clean plan.
func TestValidateTaskSpec_DegradedEvidencePlanLogsOneWarning(t *testing.T) {
	for _, tc := range []struct {
		name, plan string
		warns      int
	}{
		{"clean plan", `[{"criterion_index":1,"evidence":"a","provable_by_diff":true},{"criterion_index":2,"evidence":"b","provable_by_diff":true}]`, 0},
		{"entries dropped", `[{"criterion_index":1,"evidence":"a","provable_by_diff":true},{"criterion_index":3,"evidence":"x","provable_by_diff":true},{"criterion_index":1,"evidence":"dup","provable_by_diff":true}]`, 1},
		{"empty plan", `[]`, 1},
		{"malformed entry dropped by the parser", `[{"criterion_index":1,"evidence":"a","provable_by_diff":true},{"criterion_index":"two","evidence":"b","provable_by_diff":true},{"criterion_index":2,"evidence":"b","provable_by_diff":true}]`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			h, rv := newRulingsHandlers(t)
			rv.resp = preResp("", tc.plan)
			_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs})
			require.NoError(t, err)
			require.NotEmpty(t, env.SessionID)

			var warns int
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				if strings.Contains(line, `"level":"WARN"`) && strings.Contains(line, "evidence plan degraded") {
					warns++
					assert.Contains(t, line, `"session_id":"`+env.SessionID+`"`)
				}
			}
			assert.Equal(t, tc.warns, warns, buf.String())
		})
	}
}

// Every validate_task_spec call, an argument error included, logs one
// summary line on exit with its outcome, verdict and duration.
func TestValidateTaskSpec_EmitsOneExitLogLinePerCall(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		args                     ValidateTaskSpecArgs
		wantOutcome, wantVerdict string
		wantSession              bool
	}{
		{"success", ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs}, "success", "pass", true},
		{"argument error", ValidateTaskSpecArgs{TaskTitle: "T"}, "validation_error", "", false},
		{"unresolvable context_paths", ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", ContextPaths: []string{filepath.Join(t.TempDir(), "missing.md")}}, "context_paths_error", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf strings.Builder
			prev := slog.Default()
			slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
			t.Cleanup(func() { slog.SetDefault(prev) })

			h, rv := newRulingsHandlers(t)
			rv.resp = preResp("", `[{"criterion_index":1,"evidence":"a","provable_by_diff":true},{"criterion_index":2,"evidence":"b","provable_by_diff":true}]`)
			_, env, _ := h.ValidateTaskSpec(context.Background(), nil, tc.args)

			var lines []map[string]any
			for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
				var rec map[string]any
				require.NoError(t, json.Unmarshal([]byte(line), &rec), line)
				if rec["msg"] == "validate_task_spec" {
					lines = append(lines, rec)
				}
			}
			require.Len(t, lines, 1, buf.String())
			rec := lines[0]
			assert.Equal(t, "INFO", rec["level"])
			assert.Equal(t, "validate_task_spec", rec["tool"])
			assert.Equal(t, tc.wantOutcome, rec["outcome"])
			assert.Equal(t, tc.wantVerdict, rec["verdict"])
			assert.Contains(t, rec, "duration_ms")
			if tc.wantSession {
				assert.Equal(t, env.SessionID, rec["session_id"])
				assert.NotEmpty(t, env.SessionID)
			} else {
				assert.Equal(t, "", rec["session_id"])
			}
		})
	}
}

func TestValidateTaskSpec_DispatchTier(t *testing.T) {
	t.Run("trimmed, lower-cased and stored", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", DispatchTier: " Cheap "})
		require.NoError(t, err)
		sess, _ := h.deps.Sessions.Get(env.SessionID)
		assert.Equal(t, "cheap", sess.DispatchTier)
		assert.Contains(t, rv.LastRequest.User, "### Implementer tier")
	})
	t.Run("unknown tier rejected", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		_, _, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", DispatchTier: "turbo"})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dispatch_tier")
		assert.Zero(t, rv.Calls)
	})
	t.Run("tier_underprovisioned major warns and is stored", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		rv.resp = preResp(findingObj("major", "other", "tier_underprovisioned", "touches a lock", ""), `[]`)
		_, env, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", DispatchTier: "cheap"})
		require.NoError(t, err)
		assert.Equal(t, "warn", env.Verdict)
		st, _ := h.deps.Sessions.ReviewState(env.SessionID)
		require.Len(t, st.PreFindings, 1)
		assert.Equal(t, "tier_underprovisioned", st.PreFindings[0].Criterion)
	})
}

// startPlannedTask runs validate_task_spec with a one-entry plan for the first
// of twoACs and the given tier.
func startPlannedTask(t *testing.T, h *handlers, rv *fakeReviewer, tier string) string {
	t.Helper()
	rv.resp = preResp("", `[{"criterion_index":1,"evidence":"a test for one","provable_by_diff":true}]`)
	_, pre, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs, DispatchTier: tier})
	require.NoError(t, err)
	return pre.SessionID
}

func TestValidateCompletion_ACEvidenceReachesThePromptAndUnmatchedIsReportedOnce(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startPlannedTask(t, h, rv, "")
	args := completionCallArgs(sid)
	args.ACEvidence = []ACEvidenceArg{
		{CriterionIndex: 1, Where: "TestOne in f_test.go"},
		{CriterionIndex: 2, Where: "TestTwo run in test_evidence"},
		{CriterionIndex: 7, Where: "UNMATCHED-POINTER-7"},
		{CriterionIndex: 9, Where: "UNMATCHED-POINTER-9"},
	}
	env := completeWith(t, h, rv, args, passResp("claude-opus-4-7"))

	user := rv.LastRequest.User
	assert.Equal(t, verdict.Schema(), rv.LastRequest.JSONSchema)
	assert.Contains(t, user, "## Evidence plan (binding)")
	assert.Contains(t, user, "\ncriterion 1: TestOne in f_test.go\n")
	assert.Contains(t, user, "## Evidence pointers (caller-attested)")
	assert.Contains(t, user, "\ncriterion 2 (AC two): TestTwo run in test_evidence\n")
	assert.NotContains(t, user, "UNMATCHED-POINTER-7")
	assert.NotContains(t, user, "UNMATCHED-POINTER-9")

	assert.Equal(t, "pass", env.Verdict)
	assert.True(t, scorecard.CountedCriterion(acEvidenceUnmatched))
	var unmatched []verdict.Finding
	for _, f := range env.Findings {
		if f.Criterion == acEvidenceUnmatched {
			unmatched = append(unmatched, f)
		}
	}
	require.Len(t, unmatched, 1)
	assert.Equal(t, verdict.SeverityMinor, unmatched[0].Severity)
	assert.Equal(t, verdict.CategoryOther, unmatched[0].Category)
	assert.Contains(t, unmatched[0].Evidence, "7, 9")
}

func TestValidateCompletion_LightweightPointersAreUnbound(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	args := completionCallArgs("")
	args.ACEvidence = []ACEvidenceArg{{CriterionIndex: 3, Where: "TestThree"}}
	env := completeWith(t, h, rv, args, passResp("claude-opus-4-7"))

	assert.Contains(t, rv.LastRequest.User, "## Evidence pointers (unbound)")
	assert.Contains(t, rv.LastRequest.User, "\ncriterion 3: TestThree")
	assert.NotContains(t, rv.LastRequest.User, "## Evidence plan (binding)")
	for _, f := range env.Findings {
		assert.NotEqual(t, acEvidenceUnmatched, f.Criterion)
	}
}

func TestValidateCompletion_ACEvidenceLimitsAreArgumentErrors(t *testing.T) {
	many := make([]ACEvidenceArg, maxACEvidenceEntries+1)
	for i := range many {
		many[i] = ACEvidenceArg{CriterionIndex: i + 1, Where: "w"}
	}
	cases := map[string][]ACEvidenceArg{
		"too many entries":  many,
		"where too long":    {{CriterionIndex: 1, Where: strings.Repeat("x", maxACEvidenceRunes+1)}},
		"index below one":   {{CriterionIndex: 0, Where: "w"}},
		"line separator":    {{CriterionIndex: 1, Where: "a b"}},
		"control character": {{CriterionIndex: 1, Where: "a\nb"}},
		"format character":  {{CriterionIndex: 1, Where: "a‮b"}},
	}
	for name, ev := range cases {
		t.Run(name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			sid := startTask(t, h, rv)
			calls := rv.Calls
			args := completionCallArgs(sid)
			args.ACEvidence = ev
			_, _, err := h.ValidateCompletion(context.Background(), nil, args)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "ac_evidence")
			assert.Equal(t, calls, rv.Calls, "rejected before the reviewer")
		})
	}
	t.Run("at the limits", func(t *testing.T) {
		h, rv := newRulingsHandlers(t)
		sid := startTask(t, h, rv)
		args := completionCallArgs(sid)
		args.ACEvidence = append([]ACEvidenceArg(nil), many[:maxACEvidenceEntries]...)
		args.ACEvidence[0].Where = strings.Repeat("x", maxACEvidenceRunes)
		_, _, err := h.ValidateCompletion(context.Background(), nil, args)
		require.NoError(t, err)
	})
}

func TestValidateCompletion_TierAwareEscalation(t *testing.T) {
	code := findingObj("major", "scope_drift", "AC one", "still wires it", "")
	gap := findingObj("major", "insufficient_evidence", "AC one", "no run shown", "")
	cases := []struct {
		tier, finding, want string
	}{
		{"cheap", code, "standard"},
		{"standard", code, "frontier"},
		{"frontier", code, ""},
		{"", code, ""},
		{"cheap", gap, ""},
		{"standard", gap, ""},
		{"frontier", gap, ""},
		{"", gap, ""},
	}
	for _, tc := range cases {
		name := tc.tier + "/" + strings.Split(strings.Split(tc.finding, `"category":"`)[1], `"`)[0]
		t.Run(name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			sid := startPlannedTask(t, h, rv, tc.tier)
			first := completeWith(t, h, rv, completionCallArgs(sid), reviewerFindingsResp(tc.finding))
			args := completionCallArgs(sid)
			args.FindingResponses = []FindingResponseArg{{FindingID: first.Findings[0].ID, Response: "already covered"}}
			env := completeWith(t, h, rv, args, reviewerFindingsResp(tc.finding))

			require.True(t, env.Escalate)
			assert.Equal(t, tc.want, env.RedispatchTier)
			if tc.want == "" {
				assert.True(t, strings.HasPrefix(env.NextAction, "Stop resubmitting"), env.NextAction)
				assert.NotContains(t, env.SummaryBlock, "redispatch_tier")
				return
			}
			assert.True(t, strings.HasPrefix(env.NextAction,
				"Stop: this task needs a higher tier. Report back and ask to be redispatched on `"+tc.want+"`."), env.NextAction)
			assert.Contains(t, env.SummaryBlock, "escalate:      true")
			assert.Contains(t, env.SummaryBlock, "redispatch_tier: "+tc.want)
		})
	}
}

// The controller quotes the finding that caused a redispatch in the fresh
// brief, so next_action names it: a repeated, answered code finding, and
// neither a new finding nor a repeated submission defect.
func TestValidateCompletion_RedispatchNamesTheTriggeringFinding(t *testing.T) {
	code := findingObj("major", "scope_drift", "AC one", "still wires it", "")
	gap := findingObj("major", "insufficient_evidence", "AC one", "no run shown", "")
	fresh := findingObj("major", "scope_drift", "AC two", "adds an unrelated flag", "")
	h, rv := newRulingsHandlers(t)
	sid := startPlannedTask(t, h, rv, "cheap")
	first := completeWith(t, h, rv, completionCallArgs(sid), reviewerFindingsResp(code, gap))
	args := completionCallArgs(sid)
	for _, f := range first.Findings[:2] {
		args.FindingResponses = append(args.FindingResponses, FindingResponseArg{FindingID: f.ID, Response: "already covered"})
	}
	env := completeWith(t, h, rv, args, reviewerFindingsResp(code, gap, fresh))

	require.Equal(t, "standard", env.RedispatchTier)
	ids := map[string]string{}
	for _, f := range env.Findings {
		ids[f.Evidence] = f.ID
	}
	require.NotEmpty(t, ids["still wires it"])
	assert.Contains(t, env.NextAction, "Name the finding that triggered it in your report: "+ids["still wires it"]+". Then: ")
	trigger := strings.SplitN(env.NextAction, "Then: ", 2)[0]
	assert.NotContains(t, trigger, ids["no run shown"])
	assert.NotContains(t, trigger, ids["adds an unrelated flag"])
	assert.Contains(t, env.SummaryBlock, ids["still wires it"]+". Then: ")
}

// TestStats_DispatchTierAndEvidencePlanCounts covers the new stats event fields
// and the run snapshot's tiers: set when the session has them, absent when not.
func TestStats_DispatchTierAndEvidencePlanCounts(t *testing.T) {
	dir := t.TempDir()
	rec, err := stats.New(stats.Options{
		Dir: dir, SummaryInterval: 24 * time.Hour, SummaryThreshold: 100000, RetentionDays: 30,
		Logger: slog.Default(),
	})
	require.NoError(t, err)
	rv := &fakeReviewer{name: "anthropic"}
	d := newDeps(t, rv)
	d.Stats = rec
	h := &handlers{deps: d}
	ctx := context.Background()

	rv.resp = preResp(findingObj("major", "other", "tier_underprovisioned", "touches a lock", ""), `[`+
		`{"criterion_index":1,"evidence":"a test","provable_by_diff":true},`+
		`{"criterion_index":2,"evidence":"git log -1 output","provable_by_diff":false}]`)
	_, tiered, err := h.ValidateTaskSpec(ctx, nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs, DispatchTier: "cheap"})
	require.NoError(t, err)
	rv.resp = passResp("claude-opus-4-7")
	_, _, err = h.ValidateCompletion(ctx, nil, completionCallArgs(tiered.SessionID))
	require.NoError(t, err)

	rv.resp = passResp("claude-sonnet-4-6")
	_, plain, err := h.ValidateTaskSpec(ctx, nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: twoACs})
	require.NoError(t, err)
	_, _, err = h.ValidateCompletion(ctx, nil, completionCallArgs(plain.SessionID))
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(dir, "events.jsonl"))
	require.NoError(t, err)
	tieredHash, plainHash := rec.HashSession(tiered.SessionID), rec.HashSession(plain.SessionID)
	seen := map[string]bool{}
	for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var ev stats.Event
		require.NoError(t, json.Unmarshal([]byte(ln), &ev))
		key := ev.Tool
		switch ev.SessionHash {
		case tieredHash:
			key = "tiered " + key
			assert.Equal(t, "cheap", ev.DispatchTier, key)
			if ev.Tool == "validate_task_spec" {
				assert.Equal(t, 2, ev.EvidencePlanEntries)
				assert.Equal(t, 1, ev.NotProvableByDiff)
				assert.Equal(t, 1, ev.CriterionCounts["tier_underprovisioned"])
			}
		case plainHash:
			key = "plain " + key
			for _, field := range []string{"dispatch_tier", "evidence_plan_entries", "not_provable_by_diff"} {
				assert.NotContains(t, ln, field, key)
			}
		}
		seen[key] = true
	}
	for _, k := range []string{"tiered validate_task_spec", "tiered validate_completion", "plain validate_task_spec", "plain validate_completion"} {
		assert.True(t, seen[k], k)
	}

	lines, err := rec.RunLines(rec.SessionRunHash(tiered.SessionID))
	require.NoError(t, err)
	var task *scorecard.TaskSnapshot
	for _, l := range lines {
		if l.Task != nil {
			task = l.Task
		}
	}
	require.NotNil(t, task)
	assert.Equal(t, "cheap", task.DispatchTier)
	assert.Equal(t, "cheap", task.CompletionTier)
	lines, err = rec.RunLines(rec.SessionRunHash(plain.SessionID))
	require.NoError(t, err)
	for _, l := range lines {
		if l.Task != nil {
			b, _ := json.Marshal(l.Task)
			assert.NotContains(t, string(b), "dispatch_tier")
			assert.NotContains(t, string(b), "completion_tier")
		}
	}
}

// pointerArgs is a completion call on sid that points criterion 1 at where.
func pointerArgs(sid, where string) ValidateCompletionArgs {
	args := completionCallArgs(sid)
	args.ACEvidence = []ACEvidenceArg{{CriterionIndex: 1, Where: where}}
	return args
}

func TestValidateCompletion_ARulingOnOtherEvidenceDoesNotWaiveAnUnresolvedPointer(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startPlannedTask(t, h, rv, "")
	first := completeWith(t, h, rv, completionCallArgs(sid),
		reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "benchmark output missing", "")))
	require.Len(t, first.Findings, 1)
	ruled := first.Findings[0].ID

	args := pointerArgs(sid, "missing-a.txt")
	args.ControllerRulings = []ControllerRulingArg{{FindingID: ruled, Ruling: "the benchmark is not needed"}}
	env := completeWith(t, h, rv, args,
		reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "pointer missing-a.txt resolves to nothing", ruled)))

	assert.Empty(t, env.WaivedFindings)
	require.Len(t, env.Findings, 1)
	assert.Equal(t, pointerKey(1, "missing-a.txt"), env.Findings[0].Criterion)
	assert.Equal(t, "warn", env.Verdict)
}

func TestValidateCompletion_UnresolvedPointerRepeatsOnlyForTheSamePointer(t *testing.T) {
	for _, tc := range []struct {
		name, where string
		repeat      bool
	}{
		{"same pointer", "missing-a.txt", true},
		{"different pointer", "missing-b.txt", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			sid := startPlannedTask(t, h, rv, "")
			first := completeWith(t, h, rv, pointerArgs(sid, "missing-a.txt"),
				reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "pointer missing-a.txt resolves to nothing", "")))
			require.Len(t, first.Findings, 1)
			id := first.Findings[0].ID
			assert.Equal(t, pointerKey(1, "missing-a.txt"), first.Findings[0].Criterion)

			args := pointerArgs(sid, tc.where)
			args.FindingResponses = []FindingResponseArg{{FindingID: id, Response: "the file is attached"}}
			env := completeWith(t, h, rv, args,
				reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "pointer "+tc.where+" is not in the evidence", id)))

			require.Len(t, env.Findings, 1)
			assert.Equal(t, pointerKey(1, tc.where), env.Findings[0].Criterion)
			if tc.repeat {
				assert.Equal(t, id, env.Findings[0].RepeatOf)
			} else {
				assert.Empty(t, env.Findings[0].RepeatOf)
			}
			assert.Equal(t, tc.repeat, env.Escalate)
		})
	}
}

func TestKeyUnresolvedPointers(t *testing.T) {
	pointers := []ACEvidenceArg{{CriterionIndex: 2, Where: "a.txt"}, {CriterionIndex: 1, Where: "missing-a.txt"}}
	for _, tc := range []struct {
		name, category, criterion, evidence, want string
		criteria                                  []string
	}{
		{"quotes no pointer", "insufficient_evidence", "AC one", "benchmark output missing", "AC one", twoACs},
		{"quotes its criterion's pointer", "insufficient_evidence", "AC one", "missing-a.txt resolves to nothing", pointerKey(1, "missing-a.txt"), twoACs},
		{"criterion matched after normalization", "insufficient_evidence", " ac  ONE. ", "missing-a.txt resolves to nothing", pointerKey(1, "missing-a.txt"), twoACs},
		{"a longer path containing the pointer is not a quote", "insufficient_evidence", "AC two", "missing-a.txt resolves to nothing", "AC two", twoACs},
		{"quotes the pointer as a whole value", "insufficient_evidence", "AC two", "pointer `a.txt` resolves to nothing", pointerKey(2, "a.txt"), twoACs},
		{"a whole-value quote after a partial one counts", "insufficient_evidence", "AC two", "missing-a.txt and a.txt resolve to nothing", pointerKey(2, "a.txt"), twoACs},
		{"quotes only another criterion's pointer", "insufficient_evidence", "AC one", "a.txt resolves to nothing", "AC one", twoACs},
		{"names no criterion", "insufficient_evidence", "benchmark", "missing-a.txt resolves to nothing", "benchmark", twoACs},
		{"names two identical criteria", "insufficient_evidence", "AC one", "missing-a.txt resolves to nothing", "AC one", []string{"AC one", "ac one."}},
		{"no session criteria", "insufficient_evidence", "AC one", "missing-a.txt resolves to nothing", "AC one", nil},
		{"other category", "correctness", "AC one", "missing-a.txt resolves to nothing", "AC one", twoACs},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs := []verdict.Finding{{Severity: verdict.SeverityMajor, Category: verdict.Category(tc.category), Criterion: tc.criterion, Evidence: tc.evidence}}
			keyUnresolvedPointers(fs, tc.criteria, pointers, completionReview{})
			assert.Equal(t, tc.want, fs[0].Criterion)
		})
	}
}

// Two criteria whose pointers share a where each keep their own finding, so a
// ruling on one does not waive the other.
func TestValidateCompletion_ASharedWhereKeepsEachCriterionsFinding(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startPlannedTask(t, h, rv, "")
	args := completionCallArgs(sid)
	args.ACEvidence = []ACEvidenceArg{{CriterionIndex: 1, Where: "missing.txt"}, {CriterionIndex: 2, Where: "missing.txt"}}
	findings := reviewerFindingsResp(
		findingObj("major", "insufficient_evidence", "AC one", "pointer missing.txt resolves to nothing", ""),
		findingObj("major", "insufficient_evidence", "AC two", "pointer missing.txt resolves to nothing", ""))
	first := completeWith(t, h, rv, args, findings)
	require.Len(t, first.Findings, 2)
	assert.Equal(t, pointerKey(1, "missing.txt"), first.Findings[0].Criterion)
	assert.Equal(t, pointerKey(2, "missing.txt"), first.Findings[1].Criterion)

	args.ControllerRulings = []ControllerRulingArg{{FindingID: first.Findings[0].ID, Ruling: "criterion 1 is covered elsewhere"}}
	env := completeWith(t, h, rv, args, findings)

	require.Len(t, env.WaivedFindings, 1)
	assert.Equal(t, pointerKey(1, "missing.txt"), env.WaivedFindings[0].Criterion)
	require.Len(t, env.Findings, 1)
	assert.Equal(t, pointerKey(2, "missing.txt"), env.Findings[0].Criterion)
}

// A ruling on one pointer does not reach a pointer that differs from it only
// in case.
func TestValidateCompletion_ACaseOnlyPointerChangeIsANewFinding(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	sid := startPlannedTask(t, h, rv, "")
	first := completeWith(t, h, rv, pointerArgs(sid, "missing-A.txt"),
		reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "pointer missing-A.txt resolves to nothing", "")))
	require.Len(t, first.Findings, 1)

	args := pointerArgs(sid, "missing-a.txt")
	args.ControllerRulings = []ControllerRulingArg{{FindingID: first.Findings[0].ID, Ruling: "the file is not needed"}}
	env := completeWith(t, h, rv, args,
		reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "pointer missing-a.txt resolves to nothing", "")))

	assert.Empty(t, env.WaivedFindings)
	require.Len(t, env.Findings, 1)
	assert.NotEqual(t, first.Findings[0].ID, env.Findings[0].ID)
	assert.Equal(t, pointerKey(1, "missing-a.txt"), env.Findings[0].Criterion)
}

// A pointer past the last criterion is never shown to the reviewer, so it does
// not change the key of a finding that happens to quote its where.
func TestValidateCompletion_AnOutOfRangePointerDoesNotKeyAFinding(t *testing.T) {
	h, rv := newRulingsHandlers(t)
	rv.resp = preResp("", `[{"criterion_index":1,"evidence":"a test for one","provable_by_diff":true}]`)
	_, pre, err := h.ValidateTaskSpec(context.Background(), nil, ValidateTaskSpecArgs{TaskTitle: "T", Goal: "G", AcceptanceCriteria: []string{"AC one"}})
	require.NoError(t, err)
	missing := reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "benchmark.txt is not in the evidence", ""))
	first := completeWith(t, h, rv, completionCallArgs(pre.SessionID), missing)
	require.Len(t, first.Findings, 1)

	args := completionCallArgs(pre.SessionID)
	args.ACEvidence = []ACEvidenceArg{{CriterionIndex: 2, Where: "benchmark.txt"}}
	args.ControllerRulings = []ControllerRulingArg{{FindingID: first.Findings[0].ID, Ruling: "the benchmark is not needed"}}
	env := completeWith(t, h, rv, args, missing)

	require.Len(t, env.WaivedFindings, 1)
	assert.Equal(t, "AC one", env.WaivedFindings[0].Criterion)
	var criteria []string
	for _, f := range env.Findings {
		criteria = append(criteria, f.Criterion)
	}
	assert.Equal(t, []string{acEvidenceUnmatched}, criteria)

	sess, ok := h.deps.Sessions.Get(pre.SessionID)
	require.True(t, ok)
	ce := buildCompletionEvidence(sess, []string{"AC one"}, []ACEvidenceArg{{CriterionIndex: 1, Where: "one.txt"}, {CriterionIndex: 2, Where: "benchmark.txt"}})
	assert.Equal(t, []ACEvidenceArg{{CriterionIndex: 1, Where: "one.txt"}}, ce.inRange, "only in-range pointers reach the rekeyer")
	assert.Equal(t, []int{2}, ce.unmatched)
}

// A same_as on a finding that quotes no pointer carries a ruling on a pointer
// key only while the criterion still points at that same pointer; a link to a
// finding about the criterion's other evidence is untouched.
func TestValidateCompletion_APointerRulingReachesOnlyItsOwnPointer(t *testing.T) {
	for _, tc := range []struct {
		name, ruledWhere, nowWhere, ordinary string
		waived                               bool
	}{
		{"pointer changed", "missing-a.txt", "missing-b.txt", "", false},
		{"same pointer", "missing-a.txt", "missing-a.txt", "", true},
		{"criterion no longer has a pointer", "missing-a.txt", "", "", false},
		{"link to an ordinary-criterion ruling", "", "missing-b.txt", "AC one", true},
		{"link to an ordinary criterion shaped like a key", "", "missing-b.txt", "ac_evidence 1: notes [0000000000000000]", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, rv := newRulingsHandlers(t)
			sid := startPlannedTask(t, h, rv, "")
			firstArgs, firstCriterion, firstEvidence := completionCallArgs(sid), tc.ordinary, "benchmark output missing"
			if tc.ordinary == "" {
				firstArgs, firstCriterion, firstEvidence = pointerArgs(sid, tc.ruledWhere), "AC one", "pointer "+tc.ruledWhere+" resolves to nothing"
			}
			first := completeWith(t, h, rv, firstArgs,
				reviewerFindingsResp(findingObj("major", "insufficient_evidence", firstCriterion, firstEvidence, "")))
			require.Len(t, first.Findings, 1)
			ruled := first.Findings[0].ID

			args := completionCallArgs(sid)
			if tc.nowWhere != "" {
				args = pointerArgs(sid, tc.nowWhere)
			}
			args.ControllerRulings = []ControllerRulingArg{{FindingID: ruled, Ruling: "not needed"}}
			env := completeWith(t, h, rv, args,
				reviewerFindingsResp(findingObj("major", "insufficient_evidence", "AC one", "the criterion's evidence is incomplete", ruled)))

			if tc.waived {
				require.Len(t, env.WaivedFindings, 1)
				assert.Empty(t, env.Findings)
				return
			}
			assert.Empty(t, env.WaivedFindings)
			require.Len(t, env.Findings, 1)
			assert.Equal(t, "AC one", env.Findings[0].Criterion)
		})
	}
}

// A finding whose criterion matches no single acceptance criterion has no
// current pointer, so a same_as naming a pointer-keyed finding is cleared.
func TestKeyUnresolvedPointers_ASameAsToAPointerKeyNeedsOneMatchingCriterion(t *testing.T) {
	ruled := "f_ruled"
	cr := completionReview{
		shown:   map[string]bool{ruled: true},
		rulings: map[string]session.Ruling{"fp": {ID: ruled, Criterion: pointerKey(1, "missing-a.txt")}},
	}
	fs := []verdict.Finding{{Category: verdict.CategoryInsufficientEvidence, Criterion: "AC one", Evidence: "evidence is incomplete", SameAs: &ruled}}
	keyUnresolvedPointers(fs, []string{"AC one", "ac one."}, []ACEvidenceArg{{CriterionIndex: 1, Where: "missing-a.txt"}}, cr)
	assert.Nil(t, fs[0].SameAs)
}
