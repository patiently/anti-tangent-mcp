// Package session defines the per-task session structures and an in-memory
// store with TTL eviction.
package session

import (
	"time"

	"github.com/patiently/anti-tangent-mcp/internal/config"
	"github.com/patiently/anti-tangent-mcp/internal/planparser"
	"github.com/patiently/anti-tangent-mcp/internal/planrun"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

// HarnessShapeAttestation declares a caller-attested shape fact about a test
// harness or fixture referenced in a task spec. The reviewer treats each
// attestation as authoritative context (no independent verification) and
// flags ACs that explicitly contradict an entry as
// `attestation_contradiction` findings. See docs/protocol/authoring.md §3
// for the use case.
//
// JSON tags pin the caller-visible field names. Without them, reflection on
// ValidateTaskSpecArgs would surface capitalized Go names (Harness, Path,
// Assertions) in the generated MCP input schema instead of the documented
// lowercase ones.
type HarnessShapeAttestation struct {
	Harness    string   `json:"harness" jsonschema:"Name of the test harness or fixture. At most 240 characters."`
	Path       string   `json:"path" jsonschema:"Path of the harness or fixture file. At most 240 characters."`
	Assertions []string `json:"assertions" jsonschema:"Facts about the harness's shape that the caller attests to. At most 10 entries of at most 480 characters each."`
}

type TaskSpec struct {
	Title                        string                    `json:"title"`
	Goal                         string                    `json:"goal"`
	AcceptanceCriteria           []string                  `json:"acceptance_criteria,omitempty"`
	NonGoals                     []string                  `json:"non_goals,omitempty"`
	Context                      string                    `json:"context,omitempty"`
	Verification                 []string                  `json:"verification,omitempty"`
	PinnedBy                     []string                  `json:"pinned_by,omitempty"`
	ControllerVerifiedReferences []string                  `json:"controller_verified_references,omitempty"`
	TestStrategyNotes            []string                  `json:"test_strategy_notes,omitempty"`
	CodebaseConventions          []string                  `json:"codebase_conventions,omitempty"`
	TestabilityExtractions       []string                  `json:"testability_extractions,omitempty"`
	NormativeTestBodies          []string                  `json:"normative_test_bodies,omitempty"`
	HarnessShapeAttestations     []HarnessShapeAttestation `json:"harness_shape_attestations,omitempty"`
	Phase                        string                    `json:"phase,omitempty"`
	// TaskKind is "experiment" or "build", Rung the task's fix-ladder rung,
	// PlanKind "agent-network" or "", and BoundaryRules the caller's boundary
	// rules. Resolved once by validate_task_spec, so check_progress and
	// validate_completion review the task in the same mode.
	TaskKind      string   `json:"task_kind,omitempty"`
	Rung          string   `json:"rung,omitempty"`
	PlanKind      string   `json:"plan_kind,omitempty"`
	BoundaryRules []string `json:"boundary_rules,omitempty"`
	// KindFromRun reports that TaskKind and Rung came from the plan run, so a
	// revision of the plan that clears them clears them here too.
	KindFromRun bool `json:"kind_from_run,omitempty"`
}

// Experiment reports whether the task is an experiment: a model-behaviour
// change that is measured, then kept or reverted.
func (s TaskSpec) Experiment() bool { return s.TaskKind == planparser.TaskKindExperiment }

// AgentMode reports whether the task is reviewed as agent-network work: an
// experiment, or any task of an agent-network plan.
func (s TaskSpec) AgentMode() bool {
	return s.Experiment() || s.PlanKind == planparser.PlanKindAgentNetwork
}

// RigidityOn reports whether over-building findings count rigidity: the plan
// is agent-network work, or the caller sent boundary rules.
func (s TaskSpec) RigidityOn() bool {
	return s.PlanKind == planparser.PlanKindAgentNetwork || len(s.BoundaryRules) > 0
}

type ModelDefaults struct {
	Pre, Mid, Post config.ModelRef
}

type Checkpoint struct {
	At        time.Time         `json:"at"`
	WorkingOn string            `json:"working_on"`
	FileCount int               `json:"file_count"`
	Verdict   verdict.Verdict   `json:"verdict"`
	Findings  []verdict.Finding `json:"findings,omitempty"`
}

// MaxRulings is how many ruled fingerprints one session keeps. A ruling on a
// new fingerprint past that is dropped, so a caller cannot grow a session
// without bound by ruling on every finding it is shown.
const MaxRulings = 50

// Ruling is a controller's decision on a finding. A session stores it under
// the finding's fingerprint, and it covers every later finding with that
// fingerprint. Category and Criterion describe the ruled finding when the
// session still held it at ruling time, so a reviewer prompt can say what was
// ruled on; both are empty otherwise.
type Ruling struct {
	ID        string
	Category  verdict.Category
	Criterion string
	Text      string
}

// TextMatch is the state of one text_matching finding. Open is false once a
// complete review of a diff no longer raised it. RaisedAt is the session's
// TextMatchRevision when a review last raised it.
type TextMatch struct {
	Open     bool
	RaisedAt int
}

type Session struct {
	ID           string
	CreatedAt    time.Time
	LastAccessed time.Time
	Spec         TaskSpec
	PreFindings  []verdict.Finding
	Checkpoints  []Checkpoint
	// PostFindings is the reviewer's own findings from the most recent
	// validate_completion whose review completed, with the IDs that response
	// showed and without the findings a ruling waived. The next
	// validate_completion shows them to the reviewer as prior findings.
	PostFindings  []verdict.Finding
	ModelDefaults ModelDefaults
	// PlanRunID ties this session to a plan_run_id minted by validate_plan, so
	// check_progress and validate_completion can update the right planrun row
	// without new arguments. Empty for tasks not dispatched under a plan run.
	PlanRunID string
	// Row is the task row of a session with no plan run; plan-run tasks keep
	// theirs in the plan-run store.
	Row planrun.TaskRow
	// RunHeaderWritten is set once the session's run header line is written.
	RunHeaderWritten bool
	// ImplementerModel is the implementer's self-reported model ID, stored as
	// sent; empty when it reported none.
	ImplementerModel string
	// DispatchTier is the tier the controller dispatched the implementer on:
	// cheap, standard or frontier; empty when none was sent.
	DispatchTier string
	// EvidencePlan is the evidence the pre-task review said completion will
	// accept, one entry per criterion it covered, in criterion order.
	EvidencePlan []verdict.EvidencePlanEntry
	// IssuedIDs is every finding ID a response on this session carried, from
	// any of its tools. A controller ruling must name one of them.
	IssuedIDs map[string]bool
	// Rulings holds the controller's rulings, keyed by fingerprint.
	Rulings map[string]Ruling
	// Escalated is set once any validate_completion on the session escalates,
	// and never cleared.
	Escalated bool
	// CodesceneSkipReported is set once a validate_completion on the session
	// has returned the finding for an evidenced CodeScene skip, and never
	// cleared. Nothing the implementer does clears that finding, so it is
	// returned once.
	CodesceneSkipReported bool
	// CodesceneEventKey identifies the CodeScene run most recently written to
	// the stats event file for this session, so a call that sends the same
	// result again does not record the run a second time.
	CodesceneEventKey string
	// AgentCode is set when the task was declared as code that builds model
	// input or acts on what a person or a model wrote. Such a task's diffs are
	// checked for matching on free-form text.
	AgentCode bool
	// TextMatches holds the base id of every text_matching finding a review on
	// this session raised. A closed id stays, so a ruling that names it is
	// still recognised as one no ruling can settle.
	TextMatches map[string]TextMatch
	// TextMatchRevision counts the updates to TextMatches.
	TextMatchRevision int
	// OverBuildingAnswered is set once a validate_completion on the session
	// carried a finding_responses answer to an over_building finding, and
	// never cleared: an answer is sent once, and must still stand on the
	// calls after it.
	OverBuildingAnswered bool
}
