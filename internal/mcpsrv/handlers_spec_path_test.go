package mcpsrv

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const specMarker = "SPEC-MARKER-7f3a"

func specFile(t *testing.T, text string) string {
	t.Helper()
	return writeFile(t, gateDir(t), "spec.md", text)
}

func planWithTiers(n int, tiers map[int]string) string {
	var b strings.Builder
	b.WriteString("# Plan\n\n")
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "### Task %d: t%d\n\n", i, i)
		if tier, ok := tiers[i]; ok {
			fmt.Fprintf(&b, "**Tier:** %s\n\n", tier)
		}
		fmt.Fprintf(&b, "**Goal:** g%d\n\n**Acceptance criteria:**\n- ac%d\n\n", i, i)
	}
	return b.String()
}

func TestValidatePlan_SpecPathReachesSinglePromptOnly(t *testing.T) {
	h, sr := roundHandlers(t, 8, roundSingleResp("", roundTitles(2)...))
	spec := specFile(t, "# Spec\n"+specMarker+"\n")

	validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), SpecPath: spec})

	require.Equal(t, 1, sr.calls)
	assert.Contains(t, sr.requests[0].User, specMarker)
}

func TestValidatePlan_SpecPathReachesFindingsOnlyNotChunks(t *testing.T) {
	spec := specFile(t, specMarker+"\n")
	h, sr := roundHandlers(t, 1,
		roundPlanLevelResp("", "n"),
		roundChunkResp(roundTitles(2)[0]),
		roundChunkResp(roundTask{title: "Task 2: t2"}),
		roundPlanLevelResp("", "n"),
	)
	first := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), SpecPath: spec})
	require.Equal(t, 3, sr.calls)
	assert.Contains(t, sr.requests[0].User, specMarker, "findings-only prompt")
	for _, req := range sr.requests[1:] {
		assert.NotContains(t, req.System+req.User+req.CachePrefix, specMarker, "chunk prompt")
	}

	// A round that names the run and changes only the plan outside its tasks
	// runs the plan-level pass alone, which carries the spec.
	edited := strings.Replace(buildPlanWithNTasks(2), "# Plan\n", "# Plan\n\nIn order.\n", 1)
	validatePlanRound(t, h, ValidatePlanArgs{PlanText: edited, PlanRunID: first.PlanRunID, SpecPath: spec})
	require.Equal(t, 4, sr.calls)
	assert.Contains(t, sr.requests[3].User, specMarker)
}

func TestValidatePlan_SpecPathErrors(t *testing.T) {
	dir := gateDir(t)
	cases := []struct {
		name string
		path func(t *testing.T, h *handlers) string
	}{
		{"relative", func(*testing.T, *handlers) string { return "spec.md" }},
		{"missing", func(*testing.T, *handlers) string { return dir + "/missing.md" }},
		{"unreadable directory", func(*testing.T, *handlers) string { return dir }},
		{"empty", func(t *testing.T, _ *handlers) string { return writeFile(t, dir, "empty.md", "") }},
		{"whitespace only", func(t *testing.T, _ *handlers) string { return writeFile(t, dir, "ws.md", " \n\t\n") }},
		{"out of roots", func(t *testing.T, h *handlers) string {
			p := writeFile(t, dir, "out.md", "x")
			h.deps.Cfg.PlanRoots = []string{gateDir(t)}
			return p
		}},
		{"secret gate", func(t *testing.T, _ *handlers) string { return writeFile(t, dir, ".env", "A=1\n") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, sr := roundHandlers(t, 8)
			path := tc.path(t, h)
			_, _, err := h.ValidatePlan(context.Background(), nil, ValidatePlanArgs{PlanText: buildPlanWithNTasks(1), SpecPath: path})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "spec_path")
			assert.Equal(t, 0, sr.calls)
		})
	}
}

func TestValidatePlan_SpecBytesCountTowardThePayloadCap(t *testing.T) {
	h, sr := roundHandlers(t, 8)
	plan := buildPlanWithNTasks(1)
	spec := specFile(t, strings.Repeat("s", 200))
	h.deps.Cfg.PlanMaxPayloadBytes = len(plan) + 199

	pr := validatePlanRound(t, h, ValidatePlanArgs{PlanText: plan, SpecPath: spec})

	assert.Equal(t, 0, sr.calls)
	require.NotEmpty(t, pr.PlanFindings)
	assert.Contains(t, pr.PlanFindings[0].Evidence, "spec: 200")
	assert.Contains(t, pr.PlanFindings[0].Suggestion, "shorten the spec, or omit spec_path")
}

func TestValidatePlan_ASpecOverTheCapAloneIsTooLarge(t *testing.T) {
	h, sr := roundHandlers(t, 8)
	h.deps.Cfg.PlanMaxPayloadBytes = 1000
	spec := specFile(t, strings.Repeat("s", 1500))

	pr := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(1), SpecPath: spec})

	assert.Equal(t, 0, sr.calls)
	require.NotEmpty(t, pr.PlanFindings)
	assert.Contains(t, pr.PlanFindings[0].Evidence, "spec: 1500")
}

func TestValidatePlan_SpecChangeReviewsEveryTaskAgain(t *testing.T) {
	dir := gateDir(t)
	specA := writeFile(t, dir, "a.md", "spec one\n")
	cases := []struct {
		name         string
		first, again func() string
		sent, absent string
	}{
		{"edited in place", func() string { return specA }, func() string { writeFile(t, dir, "a.md", "spec two\n"); return specA }, "spec two", "spec one"},
		{"added", func() string { return "" }, func() string { return specA }, "spec one", ""},
		{"left out", func() string { return specA }, func() string { return "" }, "", "spec one"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, dir, "a.md", "spec one\n")
			h, sr := roundHandlers(t, 8,
				roundSingleResp("", roundTitles(2)...),
				roundPlanLevelResp("", "n"),
				roundChunkResp(roundTitles(2)...),
			)
			first := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), SpecPath: tc.first()})
			second := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), PlanRunID: first.PlanRunID, SpecPath: tc.again()})
			assert.Equal(t, 3, sr.calls)
			assert.Equal(t, 2, second.ReviewScope.TasksReviewed)
			assert.Equal(t, 0, second.ReviewScope.TasksCarried)
			planLevel := sr.requests[1].User
			if tc.sent != "" {
				assert.Contains(t, planLevel, tc.sent)
			} else {
				assert.NotContains(t, planLevel, "Spec the plan implements")
			}
			if tc.absent != "" {
				assert.NotContains(t, planLevel, tc.absent)
			}
		})
	}
}

func TestValidatePlan_UnchangedPlanAndSpecMakeNoReviewerCall(t *testing.T) {
	spec := specFile(t, "spec\n")
	h, sr := roundHandlers(t, 8, roundSingleResp("", roundTitles(2)...))
	first := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), SpecPath: spec})
	second := validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2), PlanRunID: first.PlanRunID, SpecPath: spec})
	assert.Equal(t, 1, sr.calls)
	assert.Equal(t, 2, second.ReviewScope.TasksCarried)
}

func TestValidatePlan_TierRuleReachesOnlyTheChunkOfADeclaredTask(t *testing.T) {
	plan := planWithTiers(2, map[int]string{2: "cheap"})
	h, sr := roundHandlers(t, 1,
		roundPlanLevelResp("", "n"),
		roundChunkResp(roundTitles(2)[0]),
		roundChunkResp(roundTask{title: "Task 2: t2"}),
	)
	validatePlanRound(t, h, ValidatePlanArgs{PlanText: plan})
	require.Equal(t, 3, sr.calls)
	chunk1, chunk2 := sr.requests[1].User, sr.requests[2].User
	assert.NotContains(t, chunk1, "Implementer tiers")
	assert.Contains(t, chunk2, "Implementer tiers")
	assert.Contains(t, chunk2, "- Task 2: t2: `cheap`")
	assert.NotContains(t, chunk2, "Task 1: t1: `")

	single, ssr := roundHandlers(t, 8, roundSingleResp("", roundTitles(2)...))
	validatePlanRound(t, single, ValidatePlanArgs{PlanText: planWithTiers(2, map[int]string{1: "standard", 2: "frontier"})})
	assert.Contains(t, ssr.requests[0].User, "- Task 1: t1: `standard`")
	assert.NotContains(t, ssr.requests[0].User, "Task 2: t2: `")
}

func TestValidatePlan_WithoutHeadersOrSpecThePromptHasNeitherSection(t *testing.T) {
	h, sr := roundHandlers(t, 8, roundSingleResp("", roundTitles(2)...))
	validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(2)})
	assert.NotContains(t, sr.requests[0].User, "Implementer tiers")
	assert.NotContains(t, sr.requests[0].User, "spec_criterion_unowned")
}

func TestValidatePlan_LogLineCarriesSpecBytes(t *testing.T) {
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&buf, nil)))
	defer slog.SetDefault(prev)
	h, _ := roundHandlers(t, 8, roundSingleResp("", roundTitles(1)...))
	validatePlanRound(t, h, ValidatePlanArgs{PlanText: buildPlanWithNTasks(1), SpecPath: specFile(t, "12345")})
	assert.Contains(t, buf.String(), `"spec_bytes":5`)
}

func TestValidatePlan_StatsCountTheSpecOnce(t *testing.T) {
	dir := t.TempDir()
	h, _ := roundHandlers(t, 8, roundSingleResp("", roundTitles(1)...))
	h.deps.Stats = newStatsRecorder(t, dir)
	plan := buildPlanWithNTasks(1)
	validatePlanRound(t, h, ValidatePlanArgs{PlanText: plan, SpecPath: specFile(t, "12345")})
	assert.Equal(t, len(plan)+5, readSingleEvent(t, dir).PayloadBytes)
}
