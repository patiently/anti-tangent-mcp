package verdict

import (
	"bytes"
	_ "embed"
	"encoding/json"
)

//go:embed pre_schema.json
var preSchema []byte

// PreSchema returns a defensive byte copy of the validate_task_spec reviewer
// schema: schema.json's fields plus evidence_plan.
func PreSchema() []byte {
	out := make([]byte, len(preSchema))
	copy(out, preSchema)
	return out
}

// EvidencePlanEntry is what completion will accept as evidence for one
// acceptance criterion. CriterionIndex is the criterion's 1-based position in
// acceptance_criteria. Criterion is server-filled from the spec; the reviewer
// never sends it.
type EvidencePlanEntry struct {
	CriterionIndex int    `json:"criterion_index" jsonschema:"The criterion's 1-based position in acceptance_criteria."`
	Criterion      string `json:"criterion,omitempty" jsonschema:"The criterion's text, from the spec."`
	Evidence       string `json:"evidence" jsonschema:"What validate_completion will accept as evidence for the criterion."`
	ProvableByDiff bool   `json:"provable_by_diff" jsonschema:"False when no diff or test output can show the criterion."`
}

// EvidencePlan is the plan a validate_task_spec reviewer response carried.
// Malformed counts the array items ParsePre dropped because they did not
// decode or lacked a field, so a caller can tell a plan that lost entries in
// parsing from one the reviewer sent short.
type EvidencePlan struct {
	Entries   []EvidencePlanEntry
	Malformed int
}

// ParsePre decodes a validate_task_spec reviewer response. Everything but
// evidence_plan is parsed exactly as Parse does. The plan is best effort: an
// absent or wrong-typed evidence_plan yields no entries, and an entry that does
// not decode, or lacks one of its three fields, is dropped and counted in
// Malformed. A plan problem never fails the parse.
func ParsePre(raw []byte) (Result, EvidencePlan, error) {
	body := stripFences(bytes.TrimSpace(raw))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		r, perr := Parse(raw)
		return r, EvidencePlan{}, perr
	}
	plan, hasPlan := fields["evidence_plan"]
	if !hasPlan {
		r, err := Parse(body)
		return r, EvidencePlan{}, err
	}
	delete(fields, "evidence_plan")
	rest, err := json.Marshal(fields)
	if err != nil {
		return Result{}, EvidencePlan{}, err
	}
	r, err := Parse(rest)
	if err != nil {
		return Result{}, EvidencePlan{}, err
	}
	return r, decodeEvidencePlan(plan), nil
}

// rawPlanEntry is one evidence_plan item as the reviewer sent it; a nil field
// was absent.
type rawPlanEntry struct {
	CriterionIndex *int    `json:"criterion_index"`
	Evidence       *string `json:"evidence"`
	ProvableByDiff *bool   `json:"provable_by_diff"`
}

func (e rawPlanEntry) complete() bool {
	return e.CriterionIndex != nil && e.Evidence != nil && e.ProvableByDiff != nil
}

func decodeEvidencePlan(raw json.RawMessage) EvidencePlan {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return EvidencePlan{}
	}
	var out EvidencePlan
	for _, item := range items {
		var e rawPlanEntry
		if json.Unmarshal(item, &e) != nil || !e.complete() {
			out.Malformed++
			continue
		}
		out.Entries = append(out.Entries, EvidencePlanEntry{
			CriterionIndex: *e.CriterionIndex,
			Evidence:       *e.Evidence,
			ProvableByDiff: *e.ProvableByDiff,
		})
	}
	return out
}
