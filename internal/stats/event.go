// Package stats records compact, counts-only statistics about anti-tangent hook
// calls and periodically asks a reviewer LLM for a prose performance summary.
// Everything is opt-in via ANTI_TANGENT_STATS_DIR and best-effort: a stats
// failure never affects a hook's result or latency.
//
// Import direction: stats imports internal/verdict, internal/providers and the
// public scorecard package only.
// internal/mcpsrv imports stats, never the reverse, so there is no import cycle.
package stats

import (
	"strings"
	"time"

	"github.com/patiently/anti-tangent-mcp/internal/verdict"
	"github.com/patiently/anti-tangent-mcp/scorecard"
)

// Event is one counts-only record appended per hook call. It deliberately holds
// NO finding text, plan/spec content, or raw session id (SessionHash is a salted
// digest, never the raw id).
type Event struct {
	Ts              time.Time      `json:"ts"`
	Tool            string         `json:"tool"`
	Verdict         string         `json:"verdict,omitempty"`
	FindingsTotal   int            `json:"findings_total"`
	SeverityCounts  map[string]int `json:"severity_counts,omitempty"`
	CategoryCounts  map[string]int `json:"category_counts,omitempty"`
	CriterionCounts map[string]int `json:"criterion_counts,omitempty"`
	ReviewMS        int64          `json:"review_ms"`
	Model           string         `json:"model,omitempty"`
	Cached          bool           `json:"cached,omitempty"`
	Partial         bool           `json:"partial,omitempty"`
	PayloadBytes    int            `json:"payload_bytes,omitempty"`
	SessionHash     string         `json:"session_hash,omitempty"`

	// TasksTotal and TasksWithHeader are set only on validate_plan events:
	// how many tasks the plan parsed into, and how many carried a structured
	// Goal / Acceptance criteria header. Plan-header adoption telemetry.
	TasksTotal      int `json:"tasks_total,omitempty"`
	TasksWithHeader int `json:"tasks_with_header,omitempty"`
	// TasksCarried is set only on validate_plan events: how many of the plan's
	// tasks the call answered from an earlier round's result, or from the pass
	// cache, without sending them to the reviewer.
	TasksCarried int `json:"tasks_carried,omitempty"`

	// ChecklistItems is how many codebase_reference_checklist entries a
	// validate_task_spec or validate_plan call returned. The checklist is not
	// a finding, so no other field counts it.
	ChecklistItems int `json:"checklist_items,omitempty"`

	// ImplementerModel and the test counts are set only on validate_completion
	// events. TestsAdded is nil when the diff did not allow a count.
	ImplementerModel string `json:"implementer_model,omitempty"`
	TestsAdded       *int   `json:"tests_added,omitempty"`
	ACCount          int    `json:"ac_count,omitempty"`
	LedgerEntries    int    `json:"ledger_entries,omitempty"`
	TestsDeclined    int    `json:"tests_declined,omitempty"`

	// DispatchTier is set on validate_task_spec and validate_completion events
	// whose session carries one. EvidencePlanEntries and NotProvableByDiff
	// are set only on validate_task_spec events: how many evidence plan
	// entries the call returned, and how many of them no diff can prove.
	DispatchTier        string `json:"dispatch_tier,omitempty"`
	EvidencePlanEntries int    `json:"evidence_plan_entries,omitempty"`
	NotProvableByDiff   int    `json:"not_provable_by_diff,omitempty"`

	// AgentCode is set on the events of a task declared as agent code, whose
	// added code is checked for matching on free-form text.
	AgentCode bool `json:"agent_code,omitempty"`

	// InputTokens / OutputTokens are set only by the I/O-delegation tools
	// (bulk_read, code_write). They are what makes "tokens kept out of the
	// implementer's context" computable. omitempty so no existing event shape
	// changes.
	InputTokens  int `json:"input_tokens,omitempty"`
	OutputTokens int `json:"output_tokens,omitempty"`
}

// CountFindings builds severity, category, and criterion histograms (and the total) from a
// finding slice. Returns nil maps when there are no findings so empty Events
// serialize without empty objects.
func CountFindings(findings []verdict.Finding) (severity, category, criterion map[string]int, total int) {
	if len(findings) == 0 {
		return nil, nil, nil, 0
	}
	severity = make(map[string]int)
	category = make(map[string]int)
	for _, f := range findings {
		severity[string(f.Severity)]++
		category[string(f.Category)]++
		key := strings.ToLower(strings.TrimSpace(f.Criterion))
		if scorecard.CountedCriterion(key) {
			if criterion == nil {
				criterion = make(map[string]int)
			}
			criterion[key]++
		}
	}
	return severity, category, criterion, len(findings)
}
