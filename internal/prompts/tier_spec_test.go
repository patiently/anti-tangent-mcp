package prompts

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/patiently/anti-tangent-mcp/internal/planparser"
)

const tierSpecPlan = "## Phase 1\n\n### Task 1: do thing\n\n### Task 2: do other thing\n"

var tierSpecTasks = []planparser.RawTask{
	{Title: "Task 1: do thing", Body: "### Task 1: do thing\n"},
	{Title: "Task 2: do other thing", Body: "### Task 2: do other thing\n"},
}

var tierTasks = []TierTask{{Title: "Task 1: do thing", Tier: "cheap"}, {Title: "Task 2: do other thing", Tier: "standard"}}

const tierSpecText = "# Spec\n\n## What to evaluate\n\n```go\nx := 1\n````\nmore\n\n**Acceptance criteria:**\n- thing happens\n"

func goldenOut(t *testing.T, name string, out Output, err error) {
	t.Helper()
	require.NoError(t, err)
	golden(t, name, out.System+"\n---USER---\n"+out.User)
}

func TestRenderPlan_TiersAndSpec(t *testing.T) {
	out, err := RenderPlan(PlanInput{PlanText: tierSpecPlan, TierTasks: tierTasks})
	goldenOut(t, "plan_with_tiers", out, err)
	out, err = RenderPlan(PlanInput{PlanText: tierSpecPlan, SpecPath: "/r/spec.md", SpecText: tierSpecText})
	goldenOut(t, "plan_with_spec", out, err)
}

func TestRenderPlanTasksChunk_Tiers(t *testing.T) {
	out, err := RenderPlanTasksChunk(PlanChunkInput{PlanText: tierSpecPlan, ChunkTasks: tierSpecTasks, TierTasks: tierTasks})
	goldenOut(t, "plan_tasks_chunk_with_tiers", out, err)
}

func TestRenderPlanFindingsOnly_SpecAndNoTiers(t *testing.T) {
	out, err := RenderPlanFindingsOnly(PlanInput{PlanText: tierSpecPlan, SpecPath: "/r/spec.md", SpecText: tierSpecText, TierTasks: tierTasks})
	goldenOut(t, "plan_findings_only_with_spec", out, err)
	assert.NotContains(t, out.User, "tier_underprovisioned")
}

func TestPlanPrefixSharedWithSpec(t *testing.T) {
	findings, err := RenderPlanFindingsOnly(PlanInput{PlanText: tierSpecPlan, SpecPath: "/r/spec.md", SpecText: tierSpecText})
	require.NoError(t, err)
	chunk, err := RenderPlanTasksChunk(PlanChunkInput{PlanText: tierSpecPlan, ChunkTasks: tierSpecTasks})
	require.NoError(t, err)
	assert.NotEmpty(t, findings.UserPrefix)
	assert.Equal(t, chunk.UserPrefix, findings.UserPrefix)
	assert.True(t, strings.HasPrefix(findings.UserSuffix, planSuffixMarker))
	assert.Contains(t, findings.UserSuffix, tierSpecText)
}

func TestRenderPre_TierRuleNoFixRoundClause(t *testing.T) {
	out, err := RenderPre(PreInput{Spec: sampleSpec(), DispatchTier: "cheap"})
	require.NoError(t, err)
	assert.NotContains(t, out.User, "is not a fix round")
}
