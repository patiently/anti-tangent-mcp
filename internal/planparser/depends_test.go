package planparser

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// splitOne parses a plan holding one task with the given header lines.
func splitOne(t *testing.T, header string) RawTask {
	t.Helper()
	tasks, _ := SplitTasks("# P\n\n### Task 1: One\n\n" + header + "\n\n**Goal:** g\n")
	require.Len(t, tasks, 1)
	return tasks[0]
}

func TestSplitTasks_DependsOn(t *testing.T) {
	cases := []struct {
		name, header string
		dependsOn    []int
		unresolved   []string
		dispatch     bool
	}{
		{"missing", "", nil, nil, false},
		{"empty", "**Depends on:**", nil, nil, true},
		{"none", "**Depends on:** none", nil, nil, true},
		{"none in backticks with a period", "**Depends on:** `None`.", nil, nil, true},
		{"one", "**Depends on:** Task 2", []int{2}, nil, true},
		{"list", "**Depends on:** Task 1, Task 3", []int{1, 3}, nil, true},
		{"bare numbers", "**Depends on:** 1, 3", []int{1, 3}, nil, true},
		{"each in backticks", "**Depends on:** `Task 1`, `Task 3`", []int{1, 3}, nil, true},
		{"repeats", "**Depends on:** Task 1, 1, task 1", []int{1}, nil, true},
		{"blank pieces", "**Depends on:** Task 1, , Task 2,", []int{1, 2}, nil, true},
		{"unresolved", "**Depends on:** Task 1, the parser, the parser, Task 2 and 3", []int{1}, []string{"the parser", "task 2 and 3"}, true},
		{"none beside another item", "**Depends on:** none, Task 2", []int{2}, []string{"none"}, true},
		{"number out of range", "**Depends on:** 99999999999999999999", nil, []string{"99999999999999999999"}, true},
		{"case and bullet", "- **DEPENDS ON:** TASK 2", []int{2}, nil, true},
		{"colon outside the bold", "**Depends on**: Task 1, 3", []int{1, 3}, nil, true},
		{"colon outside the bold, empty", "**Depends on**:", nil, nil, true},
		{"fenced", "```markdown\n**Depends on:** Task 2\n```", nil, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task := splitOne(t, c.header)
			require.Equal(t, c.dependsOn, task.DependsOn)
			require.Equal(t, c.unresolved, task.UnresolvedDependsOn)
			require.Equal(t, c.dispatch, task.HasDispatchHeader)
		})
	}
}

func TestSplitTasks_Tier(t *testing.T) {
	cases := []struct {
		name, header, tier, unknown string
		dispatch                    bool
	}{
		{"missing", "", TierFrontier, "", false},
		{"empty", "**Tier:**", TierFrontier, "", true},
		{"cheap", "**Tier:** cheap", TierCheap, "", true},
		{"standard", "**Tier:** standard", TierStandard, "", true},
		{"frontier", "**Tier:** frontier", TierFrontier, "", true},
		{"cheap with a reason", "**Tier:** cheap — docs only", TierCheap, "", true},
		{"frontier with a reason", "**Tier:** frontier because it is new", TierFrontier, "", true},
		{"backticks and a reason", "**Tier:** `standard` — follows `a.go`", TierStandard, "", true},
		{"punctuation inside backticks", "**Tier:** `standard,` follows a.go", TierStandard, "", true},
		{"comma", "**Tier:** standard, follows a.go", TierStandard, "", true},
		{"colon", "**Tier:** cheap: docs", TierCheap, "", true},
		{"unspaced dash", "**Tier:** cheap—docs", TierCheap, "", true},
		{"unspaced parenthesis", "**Tier:** standard(wiring)", TierStandard, "", true},
		{"unknown", "**Tier:** medium — small", TierFrontier, "medium", true},
		{"two tiers in one word", "**Tier:** cheap/standard", TierFrontier, "cheap/standard", true},
		{"punctuation only", "**Tier:** —", TierFrontier, "—", true},
		{"case and bullet", "* **TIER:** Cheap", TierCheap, "", true},
		{"colon outside the bold", "**Tier**: cheap — docs", TierCheap, "", true},
		{"colon outside the bold, empty", "**Tier**:", TierFrontier, "", true},
		{"fenced", "```markdown\n**Tier:** cheap\n```", TierFrontier, "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			task := splitOne(t, c.header)
			require.Equal(t, c.tier, task.Tier)
			require.Equal(t, c.unknown, task.UnknownTier)
			require.Equal(t, c.dispatch, task.HasDispatchHeader)
		})
	}
}
