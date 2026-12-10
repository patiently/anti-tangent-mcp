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

// ParsePre decodes a validate_task_spec reviewer response. Everything but
// evidence_plan is parsed exactly as Parse does. The plan is best effort: an
// absent or wrong-typed evidence_plan yields no entries, and an entry that does
// not decode, or lacks one of its three fields, is dropped. A plan problem
// never fails the parse.
func ParsePre(raw []byte) (Result, []EvidencePlanEntry, error) {
	body := stripFences(bytes.TrimSpace(raw))
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		r, perr := Parse(raw)
		return r, nil, perr
	}
	plan, hasPlan := fields["evidence_plan"]
	if !hasPlan {
		r, err := Parse(body)
		return r, nil, err
	}
	delete(fields, "evidence_plan")
	rest, err := json.Marshal(fields)
	if err != nil {
		return Result{}, nil, err
	}
	r, err := Parse(rest)
	if err != nil {
		return Result{}, nil, err
	}
	return r, decodeEvidencePlan(plan), nil
}

func decodeEvidencePlan(raw json.RawMessage) []EvidencePlanEntry {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	var out []EvidencePlanEntry
	for _, item := range items {
		var e struct {
			CriterionIndex *int    `json:"criterion_index"`
			Evidence       *string `json:"evidence"`
			ProvableByDiff *bool   `json:"provable_by_diff"`
		}
		if err := json.Unmarshal(item, &e); err != nil {
			continue
		}
		if e.CriterionIndex == nil || e.Evidence == nil || e.ProvableByDiff == nil {
			continue
		}
		out = append(out, EvidencePlanEntry{
			CriterionIndex: *e.CriterionIndex,
			Evidence:       *e.Evidence,
			ProvableByDiff: *e.ProvableByDiff,
		})
	}
	return out
}
