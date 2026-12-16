package mcpsrv

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/patiently/anti-tangent-mcp/internal/providers"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

// graphTask is one task block of a plan: its heading number, its header lines
// and the bullets of its Files section.
type graphTask struct {
	number  int
	headers string
	files   string
}

func graphPlan(tasks ...graphTask) string {
	var b strings.Builder
	b.WriteString("# Plan\n\n")
	for i, task := range tasks {
		fmt.Fprintf(&b, "### Task %d: t%d\n\n%s\n\n**Goal:** g\n\n**Acceptance criteria:**\n- ac\n\n**Files:**\n%s\n\n",
			task.number, i+1, task.headers, task.files)
	}
	return b.String()
}

// graphFindings returns the evidence of the deterministic plan findings in pr
// by criterion, each of which must appear once, as a major of category other.
func graphFindings(t *testing.T, pr verdict.PlanResult) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, f := range pr.PlanFindings {
		switch f.Criterion {
		case "depends_on_unknown", "depends_on_cycle", "parallel_file_overlap", "tier_invalid", "task_order_contradiction":
			assert.NotContains(t, out, f.Criterion)
			assert.Equal(t, verdict.CategoryOther, f.Category)
			assert.Equal(t, verdict.SeverityMajor, f.Severity)
			out[f.Criterion] = f.Evidence
		}
	}
	return out
}

const dependsOnLabel = "**Depends on:** "

var taskGraphCases = []struct {
	name  string
	tasks []graphTask
	want  map[string]string
}{
	{"no defect", []graphTask{
		{1, dependsOnLabel + "none\n**Tier:** cheap — docs", "- Modify: `a.go`"},
		{2, dependsOnLabel + "Task 1", "- Modify: `b.go`"},
	}, nil},
	{"every kind of unknown reference, one line each", []graphTask{
		{1, dependsOnLabel + "Task 9, Task 1, the parser", ""},
		{2, dependsOnLabel + "Task 3", ""},
		{3, "", ""},
		{3, "", ""},
	}, map[string]string{"depends_on_unknown": "Task 1 depends on Task 9, which is not in the plan\n" +
		"Task 1 depends on itself\n" +
		"Task 1 depends on \"the parser\", which is not a task number\n" +
		"Task 2 depends on Task 3, a number 2 headings carry"}},
	{"direct cycle", []graphTask{
		{1, dependsOnLabel + "Task 2", ""},
		{2, dependsOnLabel + "Task 1", ""},
	}, map[string]string{"depends_on_cycle": "Task 1, Task 2 depend on each other"}},
	{"transitive cycle, without the task that only leads into it", []graphTask{
		{4, dependsOnLabel + "Task 5", ""},
		{5, dependsOnLabel + "Task 6", ""},
		{6, dependsOnLabel + "Task 7", ""},
		{7, dependsOnLabel + "Task 5", ""},
	}, map[string]string{"depends_on_cycle": "Task 5, Task 6, Task 7 depend on each other"}},
	{"two cycles", []graphTask{
		{1, dependsOnLabel + "2", ""}, {2, dependsOnLabel + "1", ""}, {3, dependsOnLabel + "4", ""}, {4, dependsOnLabel + "3", ""},
	}, map[string]string{"depends_on_cycle": "Task 1, Task 2 depend on each other\nTask 3, Task 4 depend on each other"}},
	{"overlap across spellings, with a task that has no header", []graphTask{
		{3, dependsOnLabel + "none", "- Modify: `./a.go`"},
		{8, "", "- Test: `a.go:57-70`"},
	}, map[string]string{"parallel_file_overlap": "Task 3 and Task 8 both list `a.go`, and neither depends on the other"}},
	{"a tier header alone turns the overlap check on", []graphTask{
		{1, "**Tier:** frontier", "- Modify: `a.go`"},
		{2, "", "- Modify: `a.go`"},
	}, map[string]string{"parallel_file_overlap": "Task 1 and Task 2 both list `a.go`, and neither depends on the other"}},
	{"no overlap with a direct or transitive dependency", []graphTask{
		{1, dependsOnLabel + "none", "- Modify: `a.go`"},
		{2, dependsOnLabel + "Task 1", "- Modify: `a.go`"},
		{3, dependsOnLabel + "Task 2", "- Modify: `a.go`"},
	}, nil},
	{"siblings of one dependency still overlap", []graphTask{
		{1, dependsOnLabel + "none", ""},
		{2, dependsOnLabel + "Task 1", "- Modify: `a.go`"},
		{3, dependsOnLabel + "Task 1", "- Modify: `a.go`"},
	}, map[string]string{"parallel_file_overlap": "Task 2 and Task 3 both list `a.go`, and neither depends on the other"}},
	{"shared file in a plan with neither header", []graphTask{
		{1, "", "- Modify: `a.go`"},
		{2, "", "- Modify: `a.go`"},
	}, nil},
	{"unknown tier", []graphTask{
		{1, "**Tier:** medium — small", ""},
		{2, "**Tier:** cheap/standard", ""},
	}, map[string]string{"tier_invalid": "Task 1 has tier \"medium\"\nTask 2 has tier \"cheap/standard\""}},
	{"modifies what a later task it depends on creates", []graphTask{
		{1, dependsOnLabel + "Task 3", "- Modify: `a.go`\n- Modify: `b.go`"},
		{2, dependsOnLabel + "none", "- Create: `a.go`"},
		{3, dependsOnLabel + "Task 2", "- Create: `b.go`"},
	}, nil},
	{"modifies what a later task it does not depend on creates", []graphTask{
		{1, "", "- Modify: `a.go`"},
		{2, "", "- Create: `a.go`"},
	}, map[string]string{"task_order_contradiction": "Task 1 modifies `a.go`, which is not created until Task 2"}},
}

func TestValidatePlan_TaskGraphFindings(t *testing.T) {
	for _, c := range taskGraphCases {
		t.Run(c.name, func(t *testing.T) {
			h, sr := roundHandlers(t, 8, singlePlanResp(t, len(c.tasks)))

			pr := validatePlanRound(t, h, ValidatePlanArgs{PlanText: graphPlan(c.tasks...)})

			assert.Equal(t, 1, sr.calls, "a deterministic check makes no reviewer call")
			want := c.want
			if want == nil {
				want = map[string]string{}
			}
			assert.Equal(t, want, graphFindings(t, pr))
		})
	}
}

// everyGraphDefect is a plan that draws each of the four task-graph findings.
var everyGraphDefect = graphPlan(
	graphTask{1, "**Depends on:** Task 2, Task 9", "- Modify: `a.go`"},
	graphTask{2, "**Depends on:** Task 1", ""},
	graphTask{3, "**Tier:** medium", "- Modify: `a.go`"},
)

var graphCriteria = []string{"depends_on_unknown", "depends_on_cycle", "parallel_file_overlap", "tier_invalid"}

func TestValidatePlan_TaskGraphFindingsSurviveTruncation(t *testing.T) {
	sr := &scriptedReviewer{
		responses: []providers.Response{{RawJSON: []byte(`{"plan_verdict":"warn","plan_findings":[` +
			`{"severity":"major","category":"other","criterion":"pf1","evidence":"e","suggestion":"s"}],"tasks":[{"task_index":1,"ta`), Model: "claude-sonnet-4-6"}},
		errors: []error{providers.ErrResponseTruncated},
	}
	h := &handlers{deps: newDepsWithScripted(t, sr, 8)}

	pr := validatePlanRound(t, h, ValidatePlanArgs{PlanText: everyGraphDefect})

	require.True(t, pr.Partial)
	for _, criterion := range graphCriteria {
		assert.True(t, hasCriterion(pr.PlanFindings, criterion), criterion)
	}
}

// A round that makes no reviewer call applies the same checks, and rulings on
// the ids the first round reported waive every one of them.
func TestValidatePlan_RulingsWaiveTaskGraphFindings(t *testing.T) {
	h, sr := roundHandlers(t, 8, singlePlanResp(t, 3))
	first := validatePlanRound(t, h, ValidatePlanArgs{PlanText: everyGraphDefect})
	require.NotEqual(t, verdict.VerdictPass, first.PlanVerdict)

	var rulings []ControllerRulingArg
	for _, f := range first.PlanFindings {
		if _, ok := graphFindings(t, first)[f.Criterion]; ok {
			rulings = append(rulings, ControllerRulingArg{FindingID: f.ID, Ruling: "Intended"})
		}
	}
	require.Len(t, rulings, len(graphCriteria))

	second := validatePlanRound(t, h, ValidatePlanArgs{
		PlanText: everyGraphDefect, PlanRunID: first.PlanRunID, ControllerRulings: rulings,
	})

	assert.Equal(t, 1, sr.calls)
	assert.Empty(t, graphFindings(t, second))
	assert.Len(t, second.WaivedFindings, len(graphCriteria))
	assert.Equal(t, verdict.VerdictPass, second.PlanVerdict)
}

// The stored next_action was written by a reviewer that does not know the
// server's findings, so a carried round that still has them must not repeat it.
func TestValidatePlan_TaskGraphFindingsReplaceACarriedNextAction(t *testing.T) {
	h, sr := roundHandlers(t, 8, roundSingleResp("", roundTitles(3)...))
	first := validatePlanRound(t, h, ValidatePlanArgs{PlanText: everyGraphDefect})

	second := validatePlanRound(t, h, ValidatePlanArgs{PlanText: everyGraphDefect, PlanRunID: first.PlanRunID})

	assert.Equal(t, 1, sr.calls)
	assert.Contains(t, second.NextAction, "This round made no reviewer call")
}
