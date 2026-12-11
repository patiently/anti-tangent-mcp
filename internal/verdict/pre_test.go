package verdict

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPreSchema_RequiresEvidencePlan(t *testing.T) {
	var s map[string]any
	require.NoError(t, json.Unmarshal(PreSchema(), &s))
	assert.Contains(t, s["required"], "evidence_plan")
	item := s["properties"].(map[string]any)["evidence_plan"].(map[string]any)["items"].(map[string]any)
	assert.ElementsMatch(t, []any{"criterion_index", "evidence", "provable_by_diff"}, item["required"])
}

func TestParsePre_PlanNeverFailsTheParse(t *testing.T) {
	const head = `{"verdict":"warn","findings":[{"severity":"minor","category":"ambiguous_spec","criterion":"c","evidence":"e","suggestion":"s","same_as":null}],"next_action":"n"`
	cases := []struct {
		name string
		raw  string
		want EvidencePlan
	}{
		{"absent", head + `}`, EvidencePlan{}},
		{"empty", head + `,"evidence_plan":[]}`, EvidencePlan{}},
		{"wrong type", head + `,"evidence_plan":"all of them"}`, EvidencePlan{}},
		{"bad entries dropped", head + `,"evidence_plan":[` +
			`{"criterion_index":1,"evidence":"a test","provable_by_diff":true},` +
			`{"criterion_index":"two","evidence":"x","provable_by_diff":true},` +
			`{"criterion_index":3,"provable_by_diff":false},` +
			`7,` +
			`{"criterion_index":4,"evidence":"git log output","provable_by_diff":false}]}`,
			EvidencePlan{Entries: []EvidencePlanEntry{
				{CriterionIndex: 1, Evidence: "a test", ProvableByDiff: true},
				{CriterionIndex: 4, Evidence: "git log output", ProvableByDiff: false},
			}, Malformed: 3}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r, plan, err := ParsePre([]byte(tc.raw))
			require.NoError(t, err)
			assert.Equal(t, VerdictWarn, r.Verdict)
			require.Len(t, r.Findings, 1)
			assert.Equal(t, tc.want, plan)
		})
	}
}

func TestParsePre_RestIsParsedLikeParse(t *testing.T) {
	_, _, err := ParsePre([]byte(`{"verdict":"maybe","findings":[],"evidence_plan":[],"next_action":"n"}`))
	assert.Error(t, err)
	_, _, err = ParsePre([]byte(`{"verdict":"pass","findings":[],"evidence_plan":[],"next_action":"n","extra":1}`))
	assert.Error(t, err)
}
