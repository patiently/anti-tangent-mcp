package mcpsrv

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/patiently/anti-tangent-mcp/internal/codescene"
	"github.com/patiently/anti-tangent-mcp/internal/config"
	"github.com/patiently/anti-tangent-mcp/internal/planparser"
	"github.com/patiently/anti-tangent-mcp/internal/planrun"
	"github.com/patiently/anti-tangent-mcp/internal/prompts"
	"github.com/patiently/anti-tangent-mcp/internal/providers"
	"github.com/patiently/anti-tangent-mcp/internal/ratedigest"
	"github.com/patiently/anti-tangent-mcp/internal/secretgate"
	"github.com/patiently/anti-tangent-mcp/internal/session"
	"github.com/patiently/anti-tangent-mcp/internal/stats"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
	"github.com/patiently/anti-tangent-mcp/scorecard"
)

// Envelope is the JSON returned to the subagent for every hook.
type Envelope struct {
	// Tool is the MCP tool name (without the mcp__anti-tangent__ prefix)
	// that produced this envelope: "validate_task_spec", "check_progress",
	// or "validate_completion". Set at every construction site so
	// formatEnvelopeSummary can emit a `tool:` marker line and consumers
	// (notably plugin/anti-tangent-guard/hooks/check-task-complete) can
	// tell a validate_completion envelope apart from the other two —
	// they share this exact struct and summary format otherwise.
	Tool                       string            `json:"tool"`
	SessionID                  string            `json:"session_id"`
	Verdict                    string            `json:"verdict"`
	Findings                   []verdict.Finding `json:"findings"`
	NextAction                 string            `json:"next_action"`
	ModelUsed                  string            `json:"model_used"`
	ReviewMS                   int64             `json:"review_ms"`
	Partial                    bool              `json:"partial,omitempty"`
	SessionExpiresAt           *time.Time        `json:"session_expires_at,omitempty"`
	SessionTTLRemainingSeconds *int              `json:"session_ttl_remaining_seconds,omitempty"`
	SummaryBlock               string            `json:"summary_block,omitempty"`
	// SubmissionDefectOnly is set on validate_completion responses whose
	// blocking findings are all about the submission rather than the code.
	// The implementer should attach what is missing and re-submit; no rework
	// is implied. Server-computed; see submission_defect.go.
	SubmissionDefectOnly bool `json:"submission_defect_only,omitempty"`
	// Escalate is set on validate_completion when the reviewer raised a
	// critical or major finding again after the implementer answered it.
	Escalate bool `json:"escalate,omitempty"`
	// WaivedFindings holds the reviewer findings a controller ruling covered.
	// They do not count toward Verdict.
	WaivedFindings []verdict.WaivedFinding `json:"waived_findings,omitempty"`
	// ControllerRulings lists every ruling a validate_completion review
	// applied, including the ones that waived nothing because the reviewer
	// obeyed them. Only a call that reached the reviewer on a session sets it.
	ControllerRulings []AppliedRuling `json:"controller_rulings,omitempty"`
	// Lightweight marks a validate_completion invoked with no task session —
	// an empty session_id, not the outcome of the call. It is set on every
	// envelope such a call can return: one from the reviewer, which in
	// lightweight mode used a synthesized spec (Goal only, no acceptance
	// criteria), and one from a pre-review rejection (payload too large,
	// malformed evidence) where no reviewer ran at all. A controller reading
	// the DONE report can tell any of these apart from a session-backed
	// review on any host. formatEnvelopeSummary prints it as a
	// `mode: lightweight` header line.
	Lightweight bool `json:"lightweight,omitempty"`
	// Tests is the test count a validate_completion diff adds against the
	// task's acceptance criteria. Only validate_completion sets it.
	Tests *TestTally `json:"tests,omitempty"`
	// ImplementationGuidance is what the implementer applies while working:
	// the lean build ruleset (lean.tmpl, which mid.tmpl and post.tmpl also
	// include as the reviewer's definition of over-building) followed by the
	// working practice (practice.tmpl). Only validate_task_spec sets
	// it, because only implementers call that tool; it is not part of the
	// summary block, which is what gets pasted into DONE reports.
	ImplementationGuidance string `json:"implementation_guidance,omitempty"`
	// CodebaseReferenceChecklist lists the codebase references a
	// validate_task_spec review could not verify from the spec text, one per
	// entry. It is a to-do list for the controller, not a list of findings: it
	// does not count toward Verdict.
	CodebaseReferenceChecklist []string `json:"codebase_reference_checklist,omitempty"`
	// EvidencePlan is what validate_completion will accept as evidence for
	// each acceptance criterion the pre-task review covered. Only
	// validate_task_spec sets it; like ImplementationGuidance it is not part
	// of the summary block.
	EvidencePlan []verdict.EvidencePlanEntry `json:"evidence_plan,omitempty"`
	// RedispatchTier is set on validate_completion when an escalation shows
	// the task needs a higher tier than it was dispatched on.
	RedispatchTier string `json:"redispatch_tier,omitempty"`
	// HumanOverrideRequired lists the open text_matching findings' base ids,
	// sorted. nil leaves the key out; an agent-code session's check_progress
	// and validate_completion envelopes always set it, to an empty list when
	// nothing is open, because the anti-tangent-guard plugin reads the key's
	// presence as "this review knows the current set". omitzero, not
	// omitempty, keeps that empty list on the wire.
	HumanOverrideRequired []string `json:"human_override_required,omitzero"`
}

// ValidateTaskSpecArgs is the input schema for the pre-hook.
type ValidateTaskSpecArgs struct {
	TaskTitle                    string                            `json:"task_title"           jsonschema:"The task's title, verbatim from its heading in the plan."`
	Goal                         string                            `json:"goal"                 jsonschema:"The task's Goal line, verbatim."`
	AcceptanceCriteria           []string                          `json:"acceptance_criteria,omitempty" jsonschema:"The task's acceptance criteria, one entry per bullet, verbatim."`
	NonGoals                     []string                          `json:"non_goals,omitempty" jsonschema:"The task's Non-goals bullets, verbatim, when the task has them."`
	Context                      string                            `json:"context,omitempty" jsonschema:"The task's Context section, verbatim: constraints, repo carve-outs and prior decisions a fresh implementer needs. The reviewer treats it as authoritative."`
	Verification                 []string                          `json:"verification,omitempty" jsonschema:"The task's steps and verify commands, one entry per step or command, such as a Verify line or a no-new-warnings gate. The pre-task review checks each gate against the Non-goals, and the final review uses them to tell a Non-goal violation a gate forced from ordinary scope drift. At most 50 entries of at most 2000 characters each."`
	PinnedBy                     []string                          `json:"pinned_by,omitempty" jsonschema:"Existing tests, docs, commands or static checks that pin behavior an acceptance criterion says stays unchanged. Caller-supplied anchors, not verified facts. At most 50 entries of at most 500 characters each."`
	ControllerVerifiedReferences []string                          `json:"controller_verified_references,omitempty" jsonschema:"Paths, symbols, line anchors, commands or adjacent patterns the controller already verified before dispatch; a matching unverifiable_codebase_claim finding is suppressed by substring match. At most 200 entries of at most 500 characters each, so split a long reference into several short entries."`
	TestStrategyNotes            []string                          `json:"test_strategy_notes,omitempty" jsonschema:"How tests divide coverage between this task and adjacent ones, so complementary tests read as joint coverage. At most 50 entries of at most 500 characters each."`
	CodebaseConventions          []string                          `json:"codebase_conventions,omitempty" jsonschema:"Module conventions the task must follow; a spec that conflicts with one draws convention_deviation. At most 50 entries of at most 500 characters each."`
	TestabilityExtractions       []string                          `json:"testability_extractions,omitempty" jsonschema:"Code the task deliberately extracts to make it testable, so the reviewer does not flag the extraction as scope_drift. At most 50 entries of at most 500 characters each."`
	NormativeTestBodies          []string                          `json:"normative_test_bodies,omitempty" jsonschema:"Test bodies the implementer must land verbatim; the reviewer treats each as binding scope. At most 20 entries of at most 4000 characters each."`
	HarnessShapeAttestation      []session.HarnessShapeAttestation `json:"harness_shape_attestation,omitempty" jsonschema:"Caller-attested facts about test harnesses or fixtures; an acceptance criterion that contradicts one draws attestation_contradiction. At most 25 entries."`
	ProjectKnowledge             string                            `json:"project_knowledge,omitempty" jsonschema:"Markdown excerpts from the project knowledge base that the controller selected for this task. The reviewer treats them as authoritative. Counts toward the payload cap, ANTI_TANGENT_MAX_PAYLOAD_BYTES, default 204800 bytes."`
	Phase                        string                            `json:"phase,omitempty" jsonschema:"pre, the default, for the review at task start; post only for a post-hoc or session-recovery review."`
	ModelOverride                string                            `json:"model_override,omitempty" jsonschema:"Reviewer model for this call only, as provider:model, such as anthropic:claude-opus-4-7. Must be on the server's model allowlist."`
	MaxTokensOverride            int                               `json:"max_tokens_override,omitempty" jsonschema:"Reviewer output-token budget for this call only. 0 uses the configured default; a value above ANTI_TANGENT_MAX_TOKENS_CEILING is clamped with a minor finding; a negative value is rejected."`
	// PlanRunID ties this task to a plan run minted by validate_plan. Best
	// effort: an unknown or expired id must not fail the review.
	PlanRunID        string   `json:"plan_run_id,omitempty" jsonschema:"The plan_run_id from the controller's final passing validate_plan call. It attaches this task to that plan run so plan_run_report can include it; an unknown or expired id does not fail the call. Left out, the task is attached only when this server holds exactly one live plan run and task_title matches exactly one of its headings."`
	ContextPaths     []string `json:"context_paths,omitempty" jsonschema:"Absolute paths to files the implementer was told to work from, such as its dispatch brief: the server reads them and shows the reviewer their whole contents, so a term or step they define is not reported as missing from the spec. With ANTI_TANGENT_PLAN_ROOTS set each path must be under one of those roots. At most 50 files, each within ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES and together within ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES; they do not count toward the task-spec payload cap. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	TaskIndex        int      `json:"task_index,omitempty" jsonschema:"The task's 1-based position in the plan, from the controller's dispatch. With plan_run_id it names the plan task this call belongs to; without it the task is found by matching task_title against the plan's headings. Validating the same task again updates its plan_run_report row instead of adding one."`
	TaskKind         string   `json:"task_kind,omitempty" jsonschema:"experiment or build, the default: validate_plan's task_kind for this task. An experiment is reviewed as a measured, keep-or-revert change and can never close lightweight. When this call attaches to a plan run, the run's value wins and a different one draws a minor kind_conflict finding."`
	Rung             string   `json:"rung,omitempty" jsonschema:"The task's fix-ladder rung, validate_plan's rung for this task: oracle, variance, facts, tool, commitment, prompt or owner. An experiment without one draws a minor rung_missing finding. The plan run's value wins, as for task_kind."`
	PlanKind         string   `json:"plan_kind,omitempty" jsonschema:"agent-network when the plan is agent-network work: validate_plan's plan_kind. The plan run's value wins, as for task_kind."`
	BoundaryRules    []string `json:"boundary_rules,omitempty" jsonschema:"Your project's rules for what code may do with reply and user text. A spec, and later a change, that does what a rule forbids draws boundary_violation. Left out on a call that attaches to a plan run, the run's rules apply. Stored on the session for check_progress and validate_completion. At most 20 entries of at most 1000 characters each."`
	ImplementerModel string   `json:"implementer_model,omitempty" jsonschema:"Your exact model ID, as the host reports it (for example claude-sonnet-5-5). Used only to group statistics by implementer model. At most 100 characters, no control character."`
	DispatchTier     string   `json:"dispatch_tier,omitempty" jsonschema:"The tier your controller dispatched you on: cheap, standard or frontier. Below frontier the review checks the spec against the tier rule, and validate_completion asks for a redispatch when an escalation shows the task needs a higher tier. Any other value is rejected."`
	AgentCode        *bool    `json:"agent_code,omitempty" jsonschema:"true when the task's code builds model input, or acts on what a person or a model wrote; false when it does neither. Copy it from your dispatch. When true, check_progress and validate_completion check the lines a diff adds for matching on free-form text, and such a finding needs a human override. Left out, the review judges from the spec whether it should have been set."`
}

type handlers struct {
	deps          Deps
	planCacheOnce sync.Once
	// rowMu holds a task row's mutation together with the run line and plan
	// ledger line that record it. Without it two concurrent updates to one
	// row can append their lines in the opposite order, and the scorecard,
	// which keeps a task's latest-timestamped line, would keep the older row.
	rowMu sync.Mutex
}

func (h *handlers) planCache() *planPassCache {
	h.planCacheOnce.Do(func() {
		if h.deps.planCache == nil {
			h.deps.planCache = newPlanPassCache()
		}
	})
	return h.deps.planCache
}

func validateTaskSpecTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "validate_task_spec",
		Description: "Validate that a task specification is clear and implementable BEFORE you start coding. " +
			"Returns findings on missing/ambiguous goals, weak acceptance criteria, and unstated assumptions. " +
			"Call this once at the start of every task. " +
			"Optional pinned_by entries can name existing tests/docs/commands that pin behavior; optional phase=post is for post-hoc/session-recovery reviews only.",
	}
}

func (h *handlers) ValidateTaskSpec(ctx context.Context, _ *mcp.CallToolRequest, args ValidateTaskSpecArgs) (_ *mcp.CallToolResult, retEnv Envelope, retErr error) {
	// One stderr summary line per call, on exit so it carries the verdict and
	// the duration, registered before the first return so every exit logs.
	// Each early return sets logOutcome; any other error exit logs "error".
	start := time.Now()
	logOutcome := "success"
	defer func() {
		if retErr != nil && logOutcome == "success" {
			logOutcome = "error"
		}
		slog.Info("validate_task_spec",
			slog.String("tool", "validate_task_spec"),
			slog.String("session_id", retEnv.SessionID),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("verdict", retEnv.Verdict),
			slog.String("outcome", logOutcome),
		)
	}()

	if args.TaskTitle == "" || args.Goal == "" {
		logOutcome = "validation_error"
		return nil, Envelope{}, errors.New("task_title and goal are required")
	}
	if !scorecard.ValidModelString(strings.TrimSpace(args.ImplementerModel)) {
		logOutcome = "validation_error"
		return nil, Envelope{}, errors.New("implementer_model must be at most 100 characters with no control character")
	}

	inputs, err := normalizeTaskSpecInputs(args, h.deps.Cfg.MaxPayloadBytes)
	if err != nil {
		logOutcome = "validation_error"
		return nil, Envelope{}, err
	}

	contextFiles, _, cerr := resolveContextPaths(args.ContextPaths, h.deps.Cfg)
	if cerr != nil {
		logOutcome = "context_paths_error"
		return h.rejectTaskSpecContextPaths(cerr, args.AgentCode != nil && *args.AgentCode)
	}

	resolved, err := h.taskSpecAgentNetwork(args)
	if err != nil {
		logOutcome = "validation_error"
		return nil, Envelope{}, err
	}
	mode, modeFindings := resolved.mode, resolved.notes

	spec := session.TaskSpec{
		Title:                        args.TaskTitle,
		Goal:                         args.Goal,
		AcceptanceCriteria:           args.AcceptanceCriteria,
		NonGoals:                     args.NonGoals,
		Context:                      args.Context,
		Verification:                 inputs.Verification,
		PinnedBy:                     inputs.PinnedBy,
		ControllerVerifiedReferences: inputs.ControllerVerifiedReferences,
		TestStrategyNotes:            inputs.TestStrategyNotes,
		CodebaseConventions:          inputs.CodebaseConventions,
		TestabilityExtractions:       inputs.TestabilityExtractions,
		NormativeTestBodies:          inputs.NormativeTestBodies,
		HarnessShapeAttestations:     inputs.HarnessShapeAttestations,
		Phase:                        inputs.Phase,
	}
	mode.applyTo(&spec)

	cc, err := h.resolvePreCallContext(
		args.MaxTokensOverride,
		h.deps.Cfg.PerTaskMaxTokens,
		args.ModelOverride,
		h.deps.Cfg.PreModel,
		func() (prompts.Output, error) {
			return prompts.RenderPre(prompts.PreInput{
				Spec:             spec,
				ProjectKnowledge: inputs.ProjectKnowledge,
				ContextFiles:     toPromptContextFiles(contextFiles),
				DispatchTier:     inputs.DispatchTier,
				AgentCode:        args.AgentCode,
			})
		},
		"render pre prompt",
	)
	if err != nil {
		return nil, Envelope{}, err
	}

	call, rawPlan := withPreSchema(h.perTaskReviewCall(cc.Model, cc.Rendered, cc.MaxTokens, args.MaxTokensOverride))
	out, err := h.runReview(ctx, call)
	if err != nil {
		return nil, Envelope{}, err
	}
	result := out.Result
	result.Findings = settleTextMatches(result.Findings, false)
	result.Findings = dropUnrequestedBoundaryViolations(result.Findings, len(spec.BoundaryRules) > 0, false)
	result.Findings = suppressTestabilityExtractionScopeDrift(result.Findings, inputs.TestabilityExtractions)
	result.Findings = suppressUnverifiableCodebaseClaim(result.Findings, inputs.ControllerVerifiedReferences)
	planRunID, attachedByTitle := resolved.runID, resolved.byTitle
	if out.Truncated {
		// A truncated review creates no session, so it attaches to no run
		// by title.
		planRunID, attachedByTitle = args.PlanRunID, false
	}
	taskRef := planrun.TaskRef{Index: args.TaskIndex, Title: args.TaskTitle}
	if attachedByTitle {
		// The title is what found the run and the task, so it alone names
		// the row: a task_index sent without a run was never checked against
		// this plan.
		taskRef.Index = 0
	}
	result.Findings = dropListedFileClaims(result.Findings, h.taskSpecListedFiles(args.Context, planRunID, taskRef))
	var checklist []string
	result.Findings, checklist = splitTaskSpecChecklist(result.Findings)
	result.Findings = withServerFindings(cc.Clamp, result.Findings, out.Server)
	result = verdict.FinalizeVerdict(result)

	env := Envelope{
		Tool:                       "validate_task_spec",
		Verdict:                    string(result.Verdict),
		Findings:                   result.Findings,
		NextAction:                 result.NextAction,
		ModelUsed:                  out.ModelUsed,
		ReviewMS:                   out.ReviewMS,
		Partial:                    result.Partial,
		CodebaseReferenceChecklist: checklist,
	}

	agentCode := args.AgentCode != nil && *args.AgentCode
	guidance, err := prompts.ImplementationGuidance(agentCode)
	if err != nil {
		return nil, Envelope{}, fmt.Errorf("render implementation guidance: %w", err)
	}
	env.ImplementationGuidance = guidance
	env.NextAction = strings.TrimRight(env.NextAction, " \t\r\n") + " Read `implementation_guidance` before writing code."
	if len(checklist) > 0 {
		env.NextAction += taskSpecChecklistNextAction
	}
	if raisesUndeclaredAgentCode(env.Findings) {
		env.NextAction = undeclaredAgentCodeNextAction + env.NextAction
	}

	// After the verdict, like the plan_run_id advisory: the notes describe
	// how the call declared its mode, not the spec, and are never stored as
	// pre-task findings. The advisory goes last, where withdrawAttachedByTitle
	// finds it.
	env.Findings = append(env.Findings, modeFindings...)
	if f, ok := h.taskSpecPlanRunAdvisory(planRunID, attachedByTitle, args.TaskIndex); ok {
		env.Findings = append(env.Findings, f)
	}
	assignEnvelopeIDs(&env)

	// A truncated review creates no session: the spec was not reviewed in full,
	// so there is no pre-task review for the rest of the task to build on. A
	// failed review has already returned above, so it leaves no orphan session
	// waiting for TTL eviction either.
	if !out.Truncated {
		sess := h.deps.Sessions.Create(spec, planRunID)
		// The plan_run_id advisory describes this call's arguments, not the
		// spec, so later prompts must not show it as a pre-task finding.
		h.deps.Sessions.SetPreFindings(sess.ID, append([]verdict.Finding(nil), env.Findings[:len(result.Findings)]...))
		if model := strings.TrimSpace(args.ImplementerModel); model != "" {
			h.deps.Sessions.SetImplementerModel(sess.ID, model)
		}
		env.EvidencePlan = normalizeEvidencePlan(rawPlan.Entries, spec.AcceptanceCriteria)
		warnDegradedEvidencePlan(sess.ID, len(rawPlan.Entries)+rawPlan.Malformed, len(env.EvidencePlan), len(spec.AcceptanceCriteria))
		h.deps.Sessions.SetDispatch(sess.ID, inputs.DispatchTier, env.EvidencePlan)
		h.deps.Sessions.RecordIssuedIDs(sess.ID, envelopeIDs(env))
		if agentCode {
			h.deps.Sessions.SetAgentCode(sess.ID)
		}
		// Re-fetch so LastAccessed reflects the final mutation.
		if refreshed, ok := h.deps.Sessions.Get(sess.ID); ok {
			sess = refreshed
		}
		env.SessionID = sess.ID
		env = h.withSessionTTL(env, sess)
	}

	if env.SessionID != "" {
		h.recordTaskSpecRow(&env, planRunID, taskRef, attachedByTitle)
	}

	h.recordStat(statParams{
		tool:      "validate_task_spec",
		verdict:   env.Verdict,
		findings:  env.Findings,
		modelUsed: env.ModelUsed,
		reviewMS:  env.ReviewMS,
		partial:   env.Partial,
		sessionID: env.SessionID,

		checklistItems: len(env.CodebaseReferenceChecklist),

		dispatchTier:        inputs.DispatchTier,
		evidencePlanEntries: len(env.EvidencePlan),
		notProvableByDiff:   notProvableByDiff(env.EvidencePlan),
		agentCode:           agentCode,
	})
	return envelopeResult(env)
}

// review runs a single reviewer call with one parse-retry on malformed JSON.
// On ErrResponseTruncated, the returned []byte carries the partial response
// bytes (possibly empty if the provider returned none) so the caller can
// attempt partial-findings recovery via recoverPartialFindings.
//
// maxTokens is the per-call max-tokens value (computed by effectiveMaxTokens
// from the configured default and any caller-supplied override). Passing it
// in lets the four per-task handlers share a single review() while still
// honoring per-call overrides.
func (h *handlers) review(ctx context.Context, call reviewCall, maxTokens int) (verdict.Result, string, int64, []byte, error) {
	model, p, parse := call.Model, call.Prompt, call.Parse
	rv, err := h.deps.Reviews.Get(model.Provider)
	if err != nil {
		return verdict.Result{}, "", 0, nil, err
	}
	start := time.Now()

	req := providers.Request{
		Model:      model.Model,
		System:     p.System,
		User:       p.User,
		MaxTokens:  maxTokens,
		JSONSchema: call.Schema,
	}
	resp, err := rv.Review(ctx, req)
	if err != nil {
		if errors.Is(err, providers.ErrResponseTruncated) {
			return verdict.Result{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
		}
		return verdict.Result{}, "", 0, nil, err
	}
	r, err := parse(resp.RawJSON)
	if err != nil {
		// One retry with explicit reminder.
		req.User = p.User + "\n\n" + verdict.RetryHint()
		resp, err = rv.Review(ctx, req)
		if err != nil {
			if errors.Is(err, providers.ErrResponseTruncated) {
				return verdict.Result{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
			}
			return verdict.Result{}, "", 0, nil, err
		}
		r, err = parse(resp.RawJSON)
		if err != nil {
			return verdict.Result{}, "", 0, nil, fmt.Errorf("provider response failed schema after retry: %w", err)
		}
	}

	modelUsed := model.Provider + ":" + resp.Model
	if resp.Model == "" {
		modelUsed = model.String()
	}
	return r, modelUsed, time.Since(start).Milliseconds(), nil, nil
}

func (h *handlers) resolveModel(override string, fallback config.ModelRef) (config.ModelRef, error) {
	if override == "" {
		return fallback, nil
	}
	mr, err := config.ParseModelRef(override)
	if err != nil {
		return config.ModelRef{}, err
	}
	if err := providers.ValidateModel(mr); err != nil {
		return config.ModelRef{}, err
	}
	return mr, nil
}

// withSessionTTL populates the session expiry fields on env from the store's
// own record of the session. Call it after the call's last store mutation so
// the surfaced expiry reflects it. Returns env unchanged if sess is nil or the
// session is gone.
func (h *handlers) withSessionTTL(env Envelope, sess *session.Session) Envelope {
	if sess == nil || h.deps.Sessions == nil {
		return env
	}
	expiresAt, ok := h.deps.Sessions.ExpiresAt(sess.ID)
	if !ok {
		return env
	}
	remaining := int(time.Until(expiresAt).Seconds())
	if remaining < 0 {
		remaining = 0
	}
	env.SessionExpiresAt = &expiresAt
	env.SessionTTLRemainingSeconds = &remaining
	return env
}

// statParams carries the fields needed to record one hook call. Grouping them
// avoids a long primitive argument list across the per-handler record sites.
type statParams struct {
	tool         string
	verdict      string
	findings     []verdict.Finding
	modelUsed    string
	reviewMS     int64
	partial      bool
	cached       bool
	payloadBytes int
	sessionID    string // raw id; hashed (salted) inside, never stored raw

	tasksTotal      int
	tasksWithHeader int
	// tasksCarried is how many tasks a validate_plan round took from an
	// earlier round, or from the pass cache, without a reviewer call.
	tasksCarried int
	// checklistItems is how many codebase_reference_checklist entries the
	// call returned.
	checklistItems int
	// implementerModel and tests are set only on validate_completion events.
	implementerModel string
	tests            *TestTally
	// dispatchTier is set on validate_task_spec and validate_completion
	// events; the evidence plan counts on validate_task_spec events only.
	dispatchTier        string
	evidencePlanEntries int
	notProvableByDiff   int
	// agentCode is set by validate_task_spec, whose truncated review has no
	// session to read it from. recordStat reads it off the session otherwise,
	// so a rejected call's event carries it too.
	agentCode bool
}

// recordStat maps a statParams into a stats.Event and records it.
// Nil-safe: when stats are disabled this is a single nil check with no
// allocation.
func (h *handlers) recordStat(p statParams) {
	if h.deps.Stats == nil {
		return
	}
	sev, cat, crit, total := stats.CountFindings(p.findings)
	if p.sessionID != "" && !p.agentCode {
		_, p.agentCode, _ = h.deps.Sessions.TextMatches(p.sessionID)
	}
	ev := stats.Event{
		Ts:              time.Now().UTC().Truncate(time.Second),
		Tool:            p.tool,
		Verdict:         p.verdict,
		FindingsTotal:   total,
		SeverityCounts:  sev,
		CategoryCounts:  cat,
		CriterionCounts: crit,
		ReviewMS:        p.reviewMS,
		Model:           p.modelUsed,
		Cached:          p.cached,
		Partial:         p.partial,
		PayloadBytes:    p.payloadBytes,
		SessionHash:     h.deps.Stats.HashSession(p.sessionID),
		TasksTotal:      p.tasksTotal,
		TasksWithHeader: p.tasksWithHeader,
		ChecklistItems:  p.checklistItems,
		TasksCarried:    p.tasksCarried,

		ImplementerModel: p.implementerModel,

		DispatchTier:        p.dispatchTier,
		EvidencePlanEntries: p.evidencePlanEntries,
		NotProvableByDiff:   p.notProvableByDiff,

		AgentCode: p.agentCode,
	}
	if p.tests != nil {
		ev.TestsAdded = p.tests.Added
		ev.ACCount = p.tests.ACs
		ev.LedgerEntries = p.tests.Ledger
		ev.TestsDeclined = p.tests.Declined
	}
	h.deps.Stats.Record(ev)
}

// planFindings aggregates plan-level and per-task findings from a PlanResult
// into a single slice for stats recording.
func planFindings(pr verdict.PlanResult) []verdict.Finding {
	findings := append([]verdict.Finding(nil), pr.PlanFindings...)
	for _, t := range pr.Tasks {
		findings = append(findings, t.Findings...)
	}
	return findings
}

func envelopeResult(env Envelope) (*mcp.CallToolResult, Envelope, error) {
	env.SummaryBlock = formatEnvelopeSummary(env)
	body, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		return nil, Envelope{}, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(body)}},
	}, env, nil
}

func checkProgressTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "check_progress",
		Description: "Check that your in-progress work is staying aligned with the task spec. " +
			"Call this at natural checkpoints — after a meaningful chunk of code is written, " +
			"before moving to a new sub-area, or whenever you're unsure whether you're drifting.",
	}
}

// FileArg is the shared file-entry shape for check_progress's changed_files
// and extract_project_knowledge's completion-envelope final_files. Content
// is REQUIRED (matches 0.15.0's schema exactly): jsonschema-go derives
// `required` from the absence of `omitempty`/`omitzero`, so dropping this
// tag would silently make content optional on both of those tools too —
// neither resolves a bare path from disk, so an omitted content would ship
// an empty file body to the reviewer with no error. validate_completion does
// NOT use this type for final_files; it has its own CompletionFileArg, whose
// pointer Content field can distinguish "omitted" from "explicitly empty".
type FileArg struct {
	Path    string `json:"path" jsonschema:"Path of the file, as the task names it."`
	Content string `json:"content" jsonschema:"The file's full current content."`
}

// CompletionFileArg is validate_completion's final_files entry — the only
// tool whose file entries may omit content to have the server read Path from
// disk. Content is a *pointer* so an omitted field (nil) is distinguishable
// from an explicit empty string (""), which Go's JSON unmarshal cannot
// otherwise tell apart: nil means "read Path from disk"; "" means "this file
// is genuinely empty" (e.g. a deletion) and must NOT trigger a read — a read
// would either fail EvalSymlinks on a path that no longer exists, or (for a
// caller using this codebase's own relative-path convention) fail the
// path-must-be-absolute check, either way losing the whole call to a
// transport error instead of a structured envelope.
//
// If both Path and a non-nil Content are supplied, Content wins and Path is
// never read; a caller sending both is not treated as an error.
type CompletionFileArg struct {
	Path    string  `json:"path" jsonschema:"Path of the file. When content is omitted it must be absolute and the server reads the file itself; with ANTI_TANGENT_PLAN_ROOTS set, it must be under one of those roots."`
	Content *string `json:"content,omitempty" jsonschema:"The file's full content. Omit it to have the server read path from disk; send an empty string for a deleted or genuinely empty file."`
}

type CheckProgressArgs struct {
	SessionID         string    `json:"session_id"     jsonschema:"The session_id returned by this task's validate_task_spec call."`
	WorkingOn         string    `json:"working_on"     jsonschema:"What you are doing right now, in a sentence or two. The reviewer checks the changed files against it for drift."`
	ChangedFiles      []FileArg `json:"changed_files,omitempty" jsonschema:"Files changed so far, each with its full current content. Counts toward the payload cap, ANTI_TANGENT_MAX_PAYLOAD_BYTES, default 204800 bytes."`
	Diff              string    `json:"diff,omitempty" jsonschema:"A unified diff of the task's changes so far. On a task declared with agent_code the lines it adds are checked for matching on free-form text. Counts toward the payload cap. Mutually exclusive with diff_path."`
	DiffPath          string    `json:"diff_path,omitempty" jsonschema:"Absolute path to a unified diff file that the server reads instead of diff. With ANTI_TANGENT_PLAN_ROOTS set it must be under one of those roots, for example inside the repository. An empty file is rejected. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	Questions         []string  `json:"questions,omitempty" jsonschema:"Open questions you want the reviewer to weigh in on."`
	ModelOverride     string    `json:"model_override,omitempty" jsonschema:"Reviewer model for this call only, as provider:model, such as anthropic:claude-opus-4-7. Must be on the server's model allowlist."`
	MaxTokensOverride int       `json:"max_tokens_override,omitempty" jsonschema:"Reviewer output-token budget for this call only. 0 uses the configured default; a value above ANTI_TANGENT_MAX_TOKENS_CEILING is clamped with a minor finding; a negative value is rejected."`
}

func (h *handlers) CheckProgress(ctx context.Context, _ *mcp.CallToolRequest, args CheckProgressArgs) (*mcp.CallToolResult, Envelope, error) {
	if args.SessionID == "" || args.WorkingOn == "" {
		return nil, Envelope{}, errors.New("session_id and working_on are required")
	}

	if args.Diff != "" && args.DiffPath != "" {
		return nil, Envelope{}, errors.New("diff and diff_path are mutually exclusive")
	}

	maxTokens, clamp, err := effectiveMaxTokens(args.MaxTokensOverride, h.deps.Cfg.PerTaskMaxTokens, h.deps.Cfg.MaxTokensCeiling)
	if err != nil {
		return nil, Envelope{}, err
	}

	sess, ok := h.deps.Sessions.Get(args.SessionID)
	if !ok {
		return h.rejectProgress(notFoundEnvelope("check_progress", args.SessionID, h.deps.Cfg.MidModel), clamp, 0)
	}

	diff, rejection, rejectedBytes, err := h.resolveProgressDiff(args)
	if err != nil {
		return nil, Envelope{}, err
	}
	if rejection != nil {
		return h.rejectProgress(*rejection, clamp, rejectedBytes)
	}
	payloadBytes := totalBytes(args.ChangedFiles) + len(diff)
	if payloadBytes > h.deps.Cfg.MaxPayloadBytes {
		return h.rejectProgress(tooLargeEnvelope("check_progress", sess.ID, h.deps.Cfg.MidModel, payloadBytes, h.deps.Cfg.MaxPayloadBytes,
			progressShrinkAdvice), clamp, payloadBytes)
	}
	// Whether the prompt carries the text-matching section, which is also
	// whether this review may raise a text_matching finding.
	textMatching := sess.AgentCode && strings.TrimSpace(diff) != ""

	state, _ := h.deps.Sessions.ReviewState(sess.ID)
	spec := h.sessionSpec(sess)
	model, rendered, err := h.resolveModelAndRender(
		args.ModelOverride,
		h.deps.Cfg.MidModel,
		func() (prompts.Output, error) {
			return prompts.RenderMid(prompts.MidInput{
				Spec:              spec,
				PriorFindings:     priorFindings(state),
				ControllerRulings: rulingsForPrompt(state.Rulings),
				WorkingOn:         args.WorkingOn,
				Files:             toPromptFiles(args.ChangedFiles),
				Questions:         args.Questions,
				Diff:              diff,
				AgentCode:         textMatching,
			})
		},
		"render mid prompt",
	)
	if err != nil {
		return nil, Envelope{}, err
	}

	out, err := h.runReview(ctx, h.perTaskReviewCall(model, rendered, maxTokens, args.MaxTokensOverride))
	if err != nil {
		return nil, Envelope{}, err
	}
	result := out.Result
	result.Findings = settleTextMatches(result.Findings, textMatching)
	malformedNote, malformed := malformedTextMatchNote(result.Findings)
	result.Findings = capProgressBoundaryViolations(dropUnrequestedBoundaryViolations(result.Findings, len(spec.BoundaryRules) > 0, false))
	result.Findings = withServerFindings(clamp, result.Findings, out.Server)
	result = verdict.FinalizeVerdict(result)

	env := Envelope{
		Tool:       "check_progress",
		SessionID:  sess.ID,
		Verdict:    string(result.Verdict),
		Findings:   result.Findings,
		NextAction: result.NextAction,
		ModelUsed:  out.ModelUsed,
		ReviewMS:   out.ReviewMS,
		Partial:    result.Partial,
	}
	if malformed {
		env.Findings = append(env.Findings, malformedNote)
	}
	assignEnvelopeIDs(&env)
	if textMatching {
		h.deps.Sessions.UpdateTextMatches(sess.ID, textMatchIDs(env.Findings), 0)
	}
	env = h.withHumanOverride(env)

	// A truncated review records no checkpoint: its findings are incomplete,
	// and a later check_progress would list them as the task's prior findings.
	if !out.Truncated {
		h.deps.Sessions.AppendCheckpoint(sess.ID, session.Checkpoint{
			At:        time.Now(),
			WorkingOn: args.WorkingOn,
			FileCount: len(args.ChangedFiles),
			Verdict:   verdict.Verdict(env.Verdict),
			Findings:  env.Findings,
		})
		h.deps.Sessions.RecordIssuedIDs(sess.ID, envelopeIDs(env))

		h.recordCheckpointRow(sess, env)
	}

	// Re-fetch so LastAccessed reflects the final access.
	if refreshed, ok := h.deps.Sessions.Get(sess.ID); ok {
		sess = refreshed
	}
	env = h.withSessionTTL(env, sess)
	h.recordStat(statParams{
		tool:         "check_progress",
		verdict:      env.Verdict,
		findings:     env.Findings,
		modelUsed:    env.ModelUsed,
		reviewMS:     env.ReviewMS,
		partial:      env.Partial,
		sessionID:    env.SessionID,
		payloadBytes: payloadBytes,
	})
	return envelopeResult(env)
}

func totalBytes(files []FileArg) int {
	n := 0
	for _, f := range files {
		n += len(f.Content) + len(f.Path)
	}
	return n
}

func toPromptFiles(files []FileArg) []prompts.File {
	out := make([]prompts.File, len(files))
	for i, f := range files {
		out[i] = prompts.File{Path: f.Path, Content: f.Content}
	}
	return out
}

// toPromptContextFiles converts resolved attachments into the prompts
// package's render-facing shape. The short hash is the same 8-digit prefix
// the summary block shows, so a reviewer citing a file and a human reading
// the summary are looking at the same identity.
func toPromptContextFiles(files []contextFile) []prompts.ContextFile {
	out := make([]prompts.ContextFile, 0, len(files))
	for _, f := range files {
		out = append(out, prompts.ContextFile{
			Path:        f.Source.Path,
			Bytes:       f.Source.Bytes,
			SHA256Short: shortHash(f.Source.SHA256),
			Content:     f.Content,
		})
	}
	return out
}

// contextFilePaths lists the resolved attachment paths, for the one stderr
// line validate_plan logs per call.
func contextFilePaths(files []contextFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Source.Path)
	}
	return out
}

// fileSourcePaths is contextFilePaths for the already-projected provenance
// form. handlePlanReviewErr carries []fileSource rather than []contextFile
// (it never needs the content), and both call sites of
// verdict.DemoteUnattachedContradictions must pass the SAME attached set —
// a divergence there is exactly how the demotion would go all-or-nothing
// again on one path only.
func fileSourcePaths(files []fileSource) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

// contextSources projects the resolved attachment set down to the provenance
// used by planSummaryMeta.ContextFiles — path and byte count for the summary
// block, nothing the reviewer prompt needed (Content).
func contextSources(files []contextFile) []fileSource {
	out := make([]fileSource, 0, len(files))
	for _, f := range files {
		out = append(out, f.Source)
	}
	return out
}

// priorFindings lists what check_progress shows as prior findings: the
// pre-task findings and every checkpoint's, read from state rather than a
// live *session.Session because a concurrent validate_completion call mutates
// the session outside this call's lock. For each fingerprint it keeps only
// the findings of the most recent call that raised it, so a finding raised at
// every checkpoint is listed once rather than once per checkpoint, and it
// leaves out a finding whose fingerprint carries a ruling.
func priorFindings(state session.ReviewState) []verdict.Finding {
	calls := make([][]verdict.Finding, 0, 1+len(state.CheckpointFindings))
	calls = append(calls, state.PreFindings)
	calls = append(calls, state.CheckpointFindings...)
	latest := map[string]int{}
	for i, fs := range calls {
		for _, f := range fs {
			latest[fingerprintOf(f)] = i
		}
	}
	var out []verdict.Finding
	for i, fs := range calls {
		for _, f := range fs {
			fp := fingerprintOf(f)
			if latest[fp] != i {
				continue
			}
			if _, ruled := state.Rulings[fp]; ruled {
				continue
			}
			out = append(out, f)
		}
	}
	return out
}

func notFoundEnvelope(tool, id string, model config.ModelRef) Envelope {
	return Envelope{
		Tool:      tool,
		SessionID: id,
		Verdict:   string(verdict.VerdictFail),
		Findings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategorySessionMissing,
			Criterion:  "session",
			Evidence:   "session_id " + id + " not found or expired",
			Suggestion: "Call validate_task_spec first and use the returned session_id.",
		}},
		NextAction: "Call validate_task_spec first.",
		ModelUsed:  model.String(),
	}
}

// truncatedResult is the no-recovery fallback for per-task truncation. It
// returns a Result (not an Envelope) so the caller can fold any clamp into
// Findings, run FinalizeVerdict, and assemble the envelope. The synthetic
// finding is SeverityMajor so the ladder derives warn, matching the Verdict
// set here.
//
// used is the token budget the LAST reviewer attempt actually ran at —
// distinct from ceiling, the configured maximum. The three ways used can
// already equal or exceed ceiling (runReview's own automatic retry lands
// exactly on ceiling; the caller passed max_tokens_override at or above it;
// or the configured default, which effectiveMaxTokens passes through
// unclamped when override is 0, already sits there) all share one property:
// re-issuing the same call at max_tokens_override: ceiling reproduces the
// attempt that just truncated, so that advice would send the caller back
// for a second, equally futile review instead of telling them the budget
// itself needs to grow.
func truncatedResult(used, ceiling int) verdict.Result {
	suggestion := fmt.Sprintf("Retry with max_tokens_override: %d, or raise %s.", ceiling, perTaskMaxTokensEnvVar)
	next := fmt.Sprintf("Retry with max_tokens_override: %d.", ceiling)
	if used >= ceiling {
		suggestion = fmt.Sprintf("The review already ran at %d tokens, at or above the %d-token ceiling, and was still truncated. Raise ANTI_TANGENT_MAX_TOKENS_CEILING, or shrink the input.", used, ceiling)
		next = "Raise ANTI_TANGENT_MAX_TOKENS_CEILING or shrink the input before retrying."
	}
	return verdict.Result{
		Verdict: verdict.VerdictWarn,
		Findings: []verdict.Finding{{
			Severity:   verdict.SeverityMajor,
			Category:   verdict.CategoryOther,
			Criterion:  "reviewer_response",
			Evidence:   providers.ErrResponseTruncated.Error(),
			Suggestion: suggestion,
		}},
		NextAction: next,
	}
}

// effectiveMaxTokens returns the max-tokens value to send to the provider,
// the optional clamp finding (zero value if no clamp occurred), and an
// error if the override is invalid.
//
//	override < 0          → return error (rejected at handler boundary)
//	override == 0         → use defaultMaxTokens; no clamp finding
//	override <= ceiling   → use override; no clamp finding
//	override > ceiling    → use ceiling; emit minor clamp finding
//
// Configured defaults are passed through unchanged when override==0 even if
// they exceed the ceiling — the ceiling only constrains caller-supplied
// override values for this single call.
func effectiveMaxTokens(override, defaultMaxTokens, ceiling int) (int, verdict.Finding, error) {
	if override < 0 {
		return 0, verdict.Finding{}, errors.New("max_tokens_override must be ≥ 0")
	}
	if override == 0 {
		return defaultMaxTokens, verdict.Finding{}, nil
	}
	if override <= ceiling {
		return override, verdict.Finding{}, nil
	}
	finding := verdict.Finding{
		Severity:   verdict.SeverityMinor,
		Category:   verdict.CategoryOther,
		Criterion:  "max_tokens_override",
		Evidence:   fmt.Sprintf("max_tokens_override (%d) exceeds ceiling (%d); used %d", override, ceiling, ceiling),
		Suggestion: "Raise ANTI_TANGENT_MAX_TOKENS_CEILING if you need a larger budget.",
	}
	return ceiling, finding, nil
}

// perTaskRetryBudget is the budget one automatic retry of a truncated per-task
// review uses: the ceiling, unless the caller chose the budget itself or the
// budget already is the ceiling, in which case there is nothing to raise.
func perTaskRetryBudget(override, maxTokens, ceiling int) int {
	if override != 0 || maxTokens >= ceiling {
		return 0
	}
	return ceiling
}

// prependClamp inserts the clamp finding at the head of the envelope's
// findings list if clamp is non-zero. Idempotent on the empty-clamp case.
// Centralises the clamp-composition rule so every handler flow (success,
// partial recovery, legacy truncation) treats it identically.
func prependClamp(env Envelope, clamp verdict.Finding) Envelope {
	if clamp.Severity == "" {
		return env
	}
	env.Findings = append([]verdict.Finding{clamp}, env.Findings...)
	return env
}

// prependPlanClamp is the PlanResult counterpart of prependClamp: it inserts
// the clamp finding at the head of pr.PlanFindings when clamp is non-zero.
// Clamp findings use a non-unverifiable category, so order relative to the
// later unverifiable-rollup finalization does not change rollup behavior.
func prependPlanClamp(pr verdict.PlanResult, clamp verdict.Finding) verdict.PlanResult {
	if clamp.Severity == "" {
		return pr
	}
	pr.PlanFindings = append([]verdict.Finding{clamp}, pr.PlanFindings...)
	return pr
}

// prependPlanDeprecation prepends the plan_text deprecation notice. Minor
// severity so it never changes a verdict — the server is advisory, and a
// deprecated input is not a plan defect. Mirrors prependPlanClamp so it
// survives every early-exit path.
func prependPlanDeprecation(pr verdict.PlanResult, usedPlanText bool) verdict.PlanResult {
	if !usedPlanText {
		return pr
	}
	f := verdict.Finding{
		Severity:   verdict.SeverityMinor,
		Category:   verdict.CategoryOther,
		Criterion:  "input",
		Evidence:   "plan_text was supplied; it is deprecated and will be removed in 1.0.0",
		Suggestion: "pass plan_path with the absolute path to the plan file instead",
	}
	pr.PlanFindings = append([]verdict.Finding{f}, pr.PlanFindings...)
	return pr
}

// planRunIDAdvisory tells a validate_task_spec caller that this server holds a
// live plan run the call did not name. It describes the call's arguments, not
// the task, so it is appended after the verdict is finalized and must never
// move it. It names the most recently created run: a controller that named no
// run on its later validate_plan rounds minted one per round, and the last is
// the one it dispatched from.
func planRunIDAdvisory(runID string) verdict.Finding {
	return verdict.Finding{
		Severity:  verdict.SeverityMinor,
		Category:  verdict.CategoryOther,
		Criterion: "plan_run_id",
		Evidence: fmt.Sprintf("This call passed no plan_run_id, but this server holds a live plan run, %s, "+
			"minted by the most recent validate_plan.", runID),
		Suggestion: fmt.Sprintf("If this task belongs to that plan, call validate_task_spec with plan_run_id=%s "+
			"so plan_run_report can include it. Use the session_id that call returns for the rest of the task. "+
			"Ignore this if the task is not part of a plan run.", runID),
	}
}

// unattachedPlanRunFinding explains a known plan run with no task rows. The
// cause differs by source: a run found in the live store has no rows because
// rows are appended at validate_task_spec, so no call ever passed its id. A
// run recovered from the ledger has no rows because no task attached to it
// while the ledger was enabled.
func unattachedPlanRunFinding(run *planrun.Run, fromLedger bool) verdict.Finding {
	if fromLedger {
		return verdict.Finding{
			Severity:  verdict.SeverityMinor,
			Category:  verdict.CategoryOther,
			Criterion: "plan_run_id",
			Evidence: fmt.Sprintf("Plan run %s is known from the plan ledger (%d tasks in the plan), but no task attached to it "+
				"while the ledger was enabled: the ledger records a task as soon as validate_task_spec, or a lightweight "+
				"validate_completion, passes this plan_run_id.", run.ID, run.TaskCount),
			Suggestion: "Report from the per-task DONE envelopes. Pass plan_run_id on every validate_task_spec call, " +
				"and on a lightweight task's validate_completion.",
		}
	}
	return verdict.Finding{
		Severity:  verdict.SeverityMinor,
		Category:  verdict.CategoryOther,
		Criterion: "plan_run_id",
		Evidence: fmt.Sprintf("Plan run %s is known (%d tasks in the plan), but no validate_task_spec call passed "+
			"its plan_run_id, so no task is attached to it.", run.ID, run.TaskCount),
		Suggestion: "Pass plan_run_id on every implementing subagent's validate_task_spec call. " +
			"For this run, report from the per-task DONE envelopes instead.",
	}
}

// prependRepoRootUnusable adds the in-band signal that a supplied repo_root
// could not be used and the Create/Modify disk tier was therefore skipped.
// reason is empty when repo_root was usable or was never supplied, in which
// case pr is returned untouched.
//
// Without it, an unusable repo_root produced an envelope, a summary and a
// findings list byte-identical to a call that never passed repo_root at all
// — including for a plain relative path, which resolveDirInput rejects
// outright. controller.md §5.8 and the tool description both promise
// repo_root "enables the disk tier", so silence there reads as "the tier ran
// and found nothing". A summary-only line would not do: findings are what
// callers parse.
//
// Modelled on prependPlanDeprecation, and applied at the same call sites,
// for the same reason: it is a minor CategoryOther finding, so running it
// through verdict.FinalizeVerdict would let it count toward the
// noise_cluster (3rd-minor) trigger and flip a pass to warn. It must be
// applied POST-ladder and per-call, and never stored on a cache entry.
func prependRepoRootUnusable(pr verdict.PlanResult, reason string) verdict.PlanResult {
	if reason == "" {
		return pr
	}
	f := verdict.Finding{
		Severity:   verdict.SeverityMinor,
		Category:   verdict.CategoryOther,
		Criterion:  "repo_root",
		Evidence:   "repo_root unusable (" + reason + "); Create/Modify disk tier skipped",
		Suggestion: "pass repo_root as an absolute path to an existing directory inside ANTI_TANGENT_PLAN_ROOTS, or omit it and rely on the plan-order tier alone",
	}
	pr.PlanFindings = append([]verdict.Finding{f}, pr.PlanFindings...)
	return pr
}

// recoverPartialFindings attempts to extract complete findings from a
// truncated reviewer response. It returns (result, marker, true) when at least
// one finding was recovered, and (zero, zero, false) when the caller should
// fall back to truncatedResult.
//
// result holds only the recovered reviewer findings, with Partial=true and a
// NextAction that mentions max_tokens_override. marker is the server's minor
// truncation finding, noting the count and both mitigations. It is returned
// apart from result so a step that must see only reviewer findings never sees
// it; the caller places it after them.
func recoverPartialFindings(rawJSON []byte, envVar string) (verdict.Result, verdict.Finding, bool) {
	if len(rawJSON) == 0 {
		return verdict.Result{}, verdict.Finding{}, false
	}
	r, ok := verdict.ParseResultPartial(rawJSON)
	if !ok || len(r.Findings) == 0 {
		return verdict.Result{}, verdict.Finding{}, false
	}
	marker := verdict.Finding{
		Severity:   verdict.SeverityMinor,
		Category:   verdict.CategoryOther,
		Criterion:  "reviewer_response",
		Evidence:   fmt.Sprintf("reviewer output truncated at the max_tokens cap; %d complete findings recovered", len(r.Findings)),
		Suggestion: "Raise " + envVar + " or pass max_tokens_override on the next call to capture more.",
	}
	// next_action MUST mention re-running with max_tokens_override: keep a
	// reviewer-supplied value that already does, append the hint to one that
	// does not, and supply a fallback when it is empty.
	switch {
	case r.NextAction == "":
		r.NextAction = "Address recovered findings; reviewer output was truncated. Re-call with a higher max_tokens_override (or raise " + envVar + ") to capture the full review."
	case !strings.Contains(r.NextAction, "max_tokens_override"):
		r.NextAction = r.NextAction + " Reviewer output was truncated; re-call with a higher max_tokens_override (or raise " + envVar + ") to capture the full review."
	}
	r.Partial = true
	return r, marker, true
}

// truncatedPlanResult builds the synthetic PlanResult returned when a
// validate_plan reviewer call truncates AND no usable findings/tasks could be
// recovered from the partial bytes (the "no-analysis" path).
//
// Severity is major (not minor) because the caller received zero plan analysis
// and would otherwise mistake the result for a cosmetic concern. PlanQuality
// is set explicitly to rough so that ApplyPlanQualitySanity — which otherwise
// defaults a Warn verdict to actionable — does not silently upgrade a
// no-analysis response. The Suggestion and NextAction name all three retry
// knobs so the caller can self-diagnose without rereading docs.
//
// Partial-recovery truncation markers (emitted by recoverPartialPlanFindings)
// remain minor on purpose: those callers received at least some review signal.
func truncatedPlanResult() verdict.PlanResult {
	return verdict.PlanResult{
		PlanVerdict: verdict.VerdictWarn,
		PlanQuality: verdict.PlanQualityRough,
		PlanFindings: []verdict.Finding{{
			Severity:   verdict.SeverityMajor,
			Category:   verdict.CategoryOther,
			Criterion:  "reviewer_response",
			Evidence:   providers.ErrResponseTruncated.Error(),
			Suggestion: "Retry with max_tokens_override >= 16000, set ANTI_TANGENT_PLAN_MAX_TOKENS in the MCP server env, or raise ANTI_TANGENT_MAX_TOKENS_CEILING if overrides are clamped.",
		}},
		Tasks:      []verdict.PlanTaskResult{},
		NextAction: "Retry with max_tokens_override >= 16000, or set ANTI_TANGENT_PLAN_MAX_TOKENS in the MCP server env. If overrides are clamped, raise ANTI_TANGENT_MAX_TOKENS_CEILING.",
	}
}

// recoverPartialPlanFindings attempts to extract complete plan findings and
// tasks from a truncated reviewer response. Returns (planResult, true) when
// at least one complete finding or task was recovered anywhere in the
// structure OR the supplied `prior` PlanResult already carries findings/tasks
// to preserve; (zero, false) otherwise.
//
// The optional `prior` argument carries plan-level findings and task results
// that were already collected before the truncation point — e.g. the Pass-1
// `plan_findings` and any complete Pass-2 chunk task results accumulated in
// the chunked path. Prior plan_findings are prepended to recovered ones; prior
// tasks are prepended to recovered tasks (de-duped by task_index, with prior
// winning on collisions since the prior copy is the complete one).
//
// The returned PlanResult has Partial=true, a single minor "truncation
// marker" finding appended to PlanFindings noting the total merged count
// across plan and tasks, and a NextAction that either preserves the parsed
// value (when non-empty) or falls back to a generic message pointing the
// caller at ANTI_TANGENT_PLAN_MAX_TOKENS / max_tokens_override.
func recoverPartialPlanFindings(rawJSON []byte, prior verdict.PlanResult) (verdict.PlanResult, bool) {
	pr, parsedOK := verdict.PlanResult{}, false
	if len(rawJSON) > 0 {
		pr, parsedOK = verdict.ParsePlanResultPartial(rawJSON)
	}
	priorHasContent := len(prior.PlanFindings) > 0 || len(prior.Tasks) > 0
	if !parsedOK && !priorHasContent {
		return verdict.PlanResult{}, false
	}
	// Merge prior into pr. Prior findings/tasks come first so they appear
	// before anything salvaged from the truncating chunk's partial bytes.
	if priorHasContent {
		pr.PlanFindings = append(append([]verdict.Finding{}, prior.PlanFindings...), pr.PlanFindings...)
		// De-dupe tasks by TaskIndex: prior wins on collision because prior
		// task results came from cleanly-closed chunks.
		seen := make(map[int]struct{}, len(prior.Tasks))
		merged := make([]verdict.PlanTaskResult, 0, len(prior.Tasks)+len(pr.Tasks))
		for _, t := range prior.Tasks {
			seen[t.TaskIndex] = struct{}{}
			merged = append(merged, t)
		}
		for _, t := range pr.Tasks {
			if _, dup := seen[t.TaskIndex]; dup {
				continue
			}
			merged = append(merged, t)
		}
		pr.Tasks = merged
		// Prefer the prior PlanVerdict/NextAction when pr is empty (the
		// truncating chunk may not have re-emitted them).
		if pr.PlanVerdict == "" {
			pr.PlanVerdict = prior.PlanVerdict
		}
		if pr.NextAction == "" {
			pr.NextAction = prior.NextAction
		}
	}
	count := len(pr.PlanFindings)
	for _, t := range pr.Tasks {
		count += len(t.Findings)
	}
	pr.PlanFindings = append(pr.PlanFindings, verdict.Finding{
		Severity:   verdict.SeverityMinor,
		Category:   verdict.CategoryOther,
		Criterion:  "reviewer_response",
		Evidence:   fmt.Sprintf("reviewer output truncated at the max_tokens cap; %d complete findings recovered across plan and tasks", count),
		Suggestion: "Raise ANTI_TANGENT_PLAN_MAX_TOKENS or pass max_tokens_override on the next call to capture more.",
	})
	// Mirror the per-task helper's contract: NextAction MUST mention
	// re-running with max_tokens_override. Preserve a non-empty
	// reviewer-supplied NextAction but append the mitigation hint when it
	// doesn't already mention the override.
	switch {
	case pr.NextAction == "":
		pr.NextAction = "Address recovered findings; reviewer output was truncated. Re-call with a higher max_tokens_override (or raise ANTI_TANGENT_PLAN_MAX_TOKENS) to capture the full review."
	case !strings.Contains(pr.NextAction, "max_tokens_override"):
		pr.NextAction = pr.NextAction + " Reviewer output was truncated; re-call with a higher max_tokens_override (or raise ANTI_TANGENT_PLAN_MAX_TOKENS) to capture the full review."
	}
	// Ensure Tasks is non-nil so JSON marshaling emits [] rather than null.
	if pr.Tasks == nil {
		pr.Tasks = []verdict.PlanTaskResult{}
	}
	pr.Partial = true
	return pr, true
}

// testEvidenceShrinkAdvice is the remedy for a test_evidence_path over its
// own cap.
const testEvidenceShrinkAdvice = "Attach the Markdown scoreboard, or a per-eval summary, rather than raw run output. " +
	"The operator can raise the cap with ANTI_TANGENT_TEST_EVIDENCE_MAX_BYTES."

// resolveTestEvidencePath reads a test_evidence_path under roots and its own
// cap. An oversized file is a completionInputTooLargeError, so each tool can
// answer it with its payload_too_large shape.
func resolveTestEvidencePath(path string, roots []string, gate *secretgate.Gate, maxBytes int) (string, error) {
	content, src, err := resolveFileInput(path, roots, gate, maxBytes)
	if errors.Is(err, errTooLarge) {
		return "", &completionInputTooLargeError{field: "test_evidence_path", bytes: src.Bytes, err: err}
	}
	if err != nil {
		return "", fmt.Errorf("test_evidence_path: %w", err)
	}
	return content, nil
}

// completionShrinkAdvice is the recovery advice on validate_completion's
// payload_too_large finding. It must not suggest spreading evidence over
// several calls: each call is reviewed on its own, so the reviewer never sees
// split evidence together and answers every part with insufficient_evidence.
const completionShrinkAdvice = "Each call is reviewed on its own, so evidence spread over several calls is never seen together. " +
	"Regenerate the diff with -U1, leave out generated, lockfile and snapshot files, " +
	"and do not send a file in both final_diff and final_files. " +
	"The operator can raise the cap with ANTI_TANGENT_MAX_PAYLOAD_BYTES."

// tooLargeEnvelope builds the rejection envelope for a payload-too-large hit.
// Critical so the ladder derives fail from one critical, matching the explicit Verdict: fail.
func tooLargeEnvelope(tool, id string, model config.ModelRef, size, limit int, suggestion string) Envelope {
	return Envelope{
		Tool:      tool,
		SessionID: id,
		Verdict:   string(verdict.VerdictFail),
		Findings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryTooLarge,
			Criterion:  "payload",
			Evidence:   fmt.Sprintf("payload %d bytes exceeds cap %d", size, limit),
			Suggestion: suggestion,
		}},
		NextAction: "Reduce the payload and retry.",
		ModelUsed:  model.String(),
	}
}

// contextTooLargeEnvelope refuses a validate_task_spec or validate_completion
// call whose context_paths do not fit, before any reviewer call. The error
// carries the shape that failed and the cap in force; its message is the
// evidence.
func contextTooLargeEnvelope(tool string, err *contextTooLargeError, model config.ModelRef) Envelope {
	return Envelope{
		Tool:      tool,
		Verdict:   string(verdict.VerdictFail),
		ModelUsed: model.String(),
		Findings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryTooLarge,
			Criterion:  "context_paths",
			Evidence:   err.Error(),
			Suggestion: "Attach fewer or smaller files, or raise ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES (staying at or below ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES).",
		}},
		NextAction: "Reduce the attached set and retry.",
	}
}

// rejectTaskSpecContextPaths turns a resolveContextPaths failure for
// validate_task_spec into its response: a cap breach (contextTooLargeError)
// becomes a rejection envelope with no reviewer call, and any other
// resolution failure (bad path, outside ANTI_TANGENT_PLAN_ROOTS) stays a
// transport error. Kept out of ValidateTaskSpec, whose own branch count is
// what this rejection would otherwise add to. agentCode is the caller's
// argument: no session exists yet for the stats record to read it from.
func (h *handlers) rejectTaskSpecContextPaths(cerr error, agentCode bool) (*mcp.CallToolResult, Envelope, error) {
	var tle *contextTooLargeError
	if !errors.As(cerr, &tle) {
		return nil, Envelope{}, cerr
	}
	env := contextTooLargeEnvelope("validate_task_spec", tle, h.deps.Cfg.PreModel)
	h.recordStat(statParams{
		tool:      "validate_task_spec",
		verdict:   env.Verdict,
		findings:  env.Findings,
		modelUsed: env.ModelUsed,
		agentCode: agentCode,
	})
	return h.rejectionEnvelopeResult(env)
}

// rejectCompletionContextPaths is rejectTaskSpecContextPaths for
// validate_completion: a cap breach is a rejection envelope with no reviewer
// call, anything else a transport error. sessionID is the caller's own
// args.SessionID, carried onto the envelope the same way the payload-cap
// rejection does, so a controller reading the rejection still knows which
// session it belongs to.
func (h *handlers) rejectCompletionContextPaths(cerr error, sessionID string, lightweight bool, clamp verdict.Finding) (*mcp.CallToolResult, Envelope, error) {
	var tle *contextTooLargeError
	if !errors.As(cerr, &tle) {
		return nil, Envelope{}, cerr
	}
	env := prependClamp(contextTooLargeEnvelope("validate_completion", tle, h.deps.Cfg.PostModel), clamp)
	env.SessionID = sessionID
	env.Lightweight = lightweight
	h.recordStat(statParams{tool: "validate_completion", verdict: env.Verdict, findings: env.Findings, modelUsed: env.ModelUsed, sessionID: env.SessionID})
	return h.rejectionEnvelopeResult(env)
}

func validateCompletionTool() *mcp.Tool {
	return &mcp.Tool{
		Name:        "validate_completion",
		InputSchema: validateCompletionInputSchema(),
		Description: "Final validation before declaring a task complete. " +
			"The reviewer checks the full implementation against every acceptance criterion " +
			"and non-goal. Treat any `fail` or `warn` findings as work to do before claiming done. " +
			"Omit a final_files entry's content to have the server read its absolute path, and pass final_diff_path instead of final_diff, to avoid emitting large evidence as output tokens. " +
			"When ANTI_TANGENT_PLAN_ROOTS is set, both kinds of path must be under one of its roots, for example inside the repository; a per-session scratch directory under /tmp usually is not. " +
			"Optionally pass repo_root, the checkout's absolute path, so the reviewer also sees comments outside the diff that still name a symbol the diff removes. " +
			"Optionally pass context_paths, absolute paths to related files the change does not touch, so the reviewer can see a helper the change re-implements.",
	}
}

type ValidateCompletionArgs struct {
	SessionID             string                `json:"session_id"  jsonschema:"The session_id returned by this task's validate_task_spec call. An empty string runs a lightweight review with no session."`
	Summary               string                `json:"summary"     jsonschema:"What you implemented and how each acceptance criterion is met. A claim in the summary is not evidence on its own."`
	FinalFiles            []CompletionFileArg   `json:"final_files,omitempty" jsonschema:"Changed files, with full content or with content omitted so the server reads them. Counts toward the payload cap, ANTI_TANGENT_MAX_PAYLOAD_BYTES, default 204800 bytes; do not also send a file that final_diff already covers. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	FinalDiff             string                `json:"final_diff,omitempty" jsonschema:"A unified diff of the task's changes. Counts toward the payload cap, ANTI_TANGENT_MAX_PAYLOAD_BYTES, default 204800 bytes; when it is large, generate it with -U1 and leave out generated, lockfile and snapshot files."`
	FinalDiffPath         string                `json:"final_diff_path,omitempty" jsonschema:"Absolute path to a unified diff file that the server reads instead of final_diff. With ANTI_TANGENT_PLAN_ROOTS set it must be under one of those roots, for example inside the repository; a per-session scratch directory under /tmp usually is not. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	RepoRoot              string                `json:"repo_root,omitempty" jsonschema:"Absolute path to the checkout the diff applies to. The server reads the post-change version of each file the diff names beneath it, within ANTI_TANGENT_PLAN_ROOTS and the context_paths byte caps, and shows the reviewer only the comment lines that still name a symbol the diff removes, so nothing it reads counts toward the payload cap. Without it those comments are looked for in the evidence alone; an unusable repo_root draws a minor finding."`
	ContextPaths          []string              `json:"context_paths,omitempty" jsonschema:"Absolute paths to related files that are not part of the change, such as a sibling helper the change might re-implement: the server reads them and shows the reviewer their whole contents. The reviewer is told they are never evidence for an acceptance criterion — the server cannot enforce what a model counts — and that the reuse: check needs a diff (final_diff or final_diff_path); with final_files alone it raises no over-building finding. With ANTI_TANGENT_PLAN_ROOTS set each path must be under one of those roots. At most 50 files, each within ANTI_TANGENT_CONTEXT_MAX_FILE_BYTES and together within ANTI_TANGENT_CONTEXT_MAX_PAYLOAD_BYTES; they do not count toward the validate_completion payload cap. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	TestEvidence          string                `json:"test_evidence,omitempty" jsonschema:"The test run output that proves the change, verbatim. Output showing no test executed draws a finding."`
	TestEvidencePath      string                `json:"test_evidence_path,omitempty" jsonschema:"Absolute path to a file the server reads as test_evidence, such as an eval scoreboard; mutually exclusive with test_evidence. Within ANTI_TANGENT_PLAN_ROOTS when set, and within ANTI_TANGENT_TEST_EVIDENCE_MAX_BYTES, default 262144 bytes; it does not count toward the payload cap. The whole file goes to the reviewer vendor. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	ExitContracts         []string              `json:"exit_contracts,omitempty" jsonschema:"Symbols or behavior later tasks rely on this task leaving in place, copied from validate_plan's exit_contracts for this task; a hard miss draws missing_acceptance_criterion. At most 50 entries of at most 500 characters each."`
	ExitContractsInferred bool                  `json:"exit_contracts_inferred,omitempty" jsonschema:"validate_plan's exit_contracts_inferred for this task: true when the contracts were inferred from cross-task references rather than written in the plan, which caps a miss at minor."`
	ModelOverride         string                `json:"model_override,omitempty" jsonschema:"Reviewer model for this call only, as provider:model, such as anthropic:claude-opus-4-7. Must be on the server's model allowlist."`
	MaxTokensOverride     int                   `json:"max_tokens_override,omitempty" jsonschema:"Reviewer output-token budget for this call only. 0 uses the configured default; a value above ANTI_TANGENT_MAX_TOKENS_CEILING is clamped with a minor finding; a negative value is rejected."`
	RateDigest            any                   `json:"rate_digest,omitempty" jsonschema:"Optional and unverified, like codescene: the eval run behind the change, as an object. n (required, 1 to 10000) and before_k / after_k (0 to n) are the target eval's counts; target_eval (at most 300 characters), interval_after ([low, high] between 0 and 1), suite ({evals, regressions}), kept (true when the change is kept, false when reverted) and rigidity_delta ({outbound_strings, veto_keys, state_markers, strategy_lines}) are optional; other keys are ignored. A malformed digest is dropped with a minor finding. With boundary rules or an experiment task, kept true and no diff is rejected with diff_required."`
	Codescene             *codescene.Digest     `json:"codescene,omitempty" jsonschema:"The CodeScene result for this task: analyze_change_set's raw JSON, or the reduced digest. Unknown keys are ignored. pre_commit_code_health_safeguard sees only uncommitted changes, so after a commit it reports zero files and is not a run of the task. When a run was attempted and failed, send ran false with skip_reason and skip_evidence."`
	FindingResponses      []FindingResponseArg  `json:"finding_responses,omitempty" jsonschema:"Your answers to findings you dispute from this task's last validate_completion response that was not partial, one per finding id. If the reviewer raises a critical or major finding you answered again, the response sets escalate. At most 50 entries of at most 2000 characters each; not counted toward the payload cap."`
	ControllerRulings     []ControllerRulingArg `json:"controller_rulings,omitempty" jsonschema:"Rulings your controller issued on findings from this task's session, copied verbatim. A ruling covers every later finding with the same id, ignoring any -n suffix, for the rest of the session, which keeps at most 50 rulings. At most 50 entries of at most 2000 characters each; not counted toward the payload cap. On a lightweight call (no session_id) a ruling applies only with plan_run_id and task_index or task_title, and only to an id an earlier validate_completion on that task returned."`
	PlanRunID             string                `json:"plan_run_id,omitempty" jsonschema:"Lightweight calls only (empty session_id): the plan_run_id from the controller's final passing validate_plan call, so plan_run_report counts this task. Pass task_index or task_title with it. Ignored when session_id is set, because the session already carries it; an unknown or expired id does not fail the call."`
	TaskIndex             int                   `json:"task_index,omitempty" jsonschema:"Lightweight calls only: the task's 1-based position in the plan. Ignored when session_id is set."`
	TaskTitle             string                `json:"task_title,omitempty" jsonschema:"Lightweight calls only: the task's heading in the plan, used to find the task when task_index is absent. Ignored when session_id is set."`
	TaskKind              string                `json:"task_kind,omitempty" jsonschema:"Lightweight calls only: experiment or build, as for validate_task_spec. A lightweight experiment is rejected before review: experiments need a session. Ignored when session_id is set, because the session carries it; the plan run's value wins over both."`
	Rung                  string                `json:"rung,omitempty" jsonschema:"Lightweight calls only: the task's fix-ladder rung, as for validate_task_spec. Ignored when session_id is set."`
	PlanKind              string                `json:"plan_kind,omitempty" jsonschema:"Lightweight calls only: agent-network or empty, as for validate_task_spec. Ignored when session_id is set."`
	BoundaryRules         []string              `json:"boundary_rules,omitempty" jsonschema:"Lightweight calls only: boundary rules, as for validate_task_spec. With boundary rules, a call that sends final_files and no diff is rejected with diff_required. Ignored when session_id is set. At most 20 entries of at most 1000 characters each."`
	TestLedger            []TestLedgerEntryArg  `json:"test_ledger,omitempty" jsonschema:"One entry per test you added beyond the first for an acceptance criterion: the test, what it protects that the others cannot, and optionally how you saw it fail. At most 40 entries, each value at most 300 characters, 16 KB in total with tests_declined. Caller-attested and not verified."`
	TestsDeclined         []TestDeclinedArg     `json:"tests_declined,omitempty" jsonschema:"Tests you considered and did not write, with why. At most 40 entries, same bounds as test_ledger."`
	ACEvidence            []ACEvidenceArg       `json:"ac_evidence,omitempty" jsonschema:"Where the evidence for each acceptance criterion is, keyed by the criterion's 1-based position, as validate_task_spec's evidence_plan numbers them. The reviewer reads each pointer beside the plan entry for its criterion; a pointer that does not resolve draws a major insufficient_evidence finding. Caller-attested. At most 50 entries; not counted toward the payload cap."`
}

// ValidatePlanArgs is the input schema for the plan-level reviewer.
type ValidatePlanArgs struct {
	PlanText                     string                `json:"plan_text,omitempty" jsonschema:"Deprecated and removed in 1.0.0: the plan markdown inline. Pass plan_path instead; exactly one of plan_text and plan_path must be set. Counts toward the plan payload cap, ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES, default 1048576 bytes."`
	PlanPath                     string                `json:"plan_path,omitempty" jsonschema:"Absolute path to the plan markdown file, which the server reads. With ANTI_TANGENT_PLAN_ROOTS set it must be under one of those roots. Exactly one of plan_text and plan_path must be set. The file's content counts toward the plan payload cap, ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES, default 1048576 bytes."`
	ProjectKnowledge             string                `json:"project_knowledge,omitempty" jsonschema:"Markdown excerpts from the project knowledge base that the controller selected for this plan. The reviewer treats them as authoritative. Counts toward the plan payload cap, ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES, default 1048576 bytes."`
	ModelOverride                string                `json:"model_override,omitempty" jsonschema:"Reviewer model for this call only, as provider:model, such as anthropic:claude-opus-4-7. Must be on the server's model allowlist."`
	MaxTokensOverride            int                   `json:"max_tokens_override,omitempty" jsonschema:"Reviewer output-token budget for this call only. 0 uses the configured default scaled by task count; a value above ANTI_TANGENT_MAX_TOKENS_CEILING is clamped with a minor finding; a negative value is rejected."`
	Mode                         string                `json:"mode,omitempty" jsonschema:"thorough, the default, or quick, which surfaces only the most severe findings, at most 3 per scope."`
	ContextPaths                 []string              `json:"context_paths,omitempty" jsonschema:"Absolute paths to source files the plan makes claims about, at most 50. Each file is sent in full to the reviewer vendor on every reviewer call of the round, so attach only files the plan touches and never secrets. With ANTI_TANGENT_PLAN_ROOTS set they must be under those roots. A file the secret gate refuses (ANTI_TANGENT_SECRET_GATE) fails the call."`
	RepoRoot                     string                `json:"repo_root,omitempty" jsonschema:"Absolute path to the repository root; enables the disk tier of the Create/Modify consistency check. With ANTI_TANGENT_PLAN_ROOTS set it must be under those roots."`
	ControllerRulings            []ControllerRulingArg `json:"controller_rulings,omitempty" jsonschema:"Rulings you made on findings from earlier rounds, resent every round. Each waives every finding with the same id, ignoring any -n suffix; only an id's shape is checked. At most 50 entries of at most 2000 characters each."`
	PlanRunID                    string                `json:"plan_run_id,omitempty" jsonschema:"The plan_run_id an earlier validate_plan round on this plan returned. The round then keeps that id. When no other input of the round changed, it sends the reviewer only the tasks whose text changed, carries the other tasks' results forward, and re-runs the plan-level pass only when the plan text changed. When another input changed, such as the spec, project knowledge, mode, model or attached files, every task is reviewed again. A round in which nothing changed makes no reviewer call, except for a task the earlier round stored no result for. An unknown or expired id does not fail the call: the whole plan is reviewed under a new run, unless the pass cache holds an identical passing result from the last three minutes, and a finding says so. Leave it out to review the whole plan, unless the pass cache holds an identical passing result from the last three minutes."`
	ControllerVerifiedReferences []string              `json:"controller_verified_references,omitempty" jsonschema:"Paths, symbols, line anchors or commands you already verified; a matching unverifiable_codebase_claim finding is suppressed by substring match before the rolled-up checklist is built. At most 200 entries of at most 500 characters each."`
	SpecPath                     string                `json:"spec_path,omitempty" jsonschema:"Absolute path to the spec the plan implements, which the server reads. With ANTI_TANGENT_PLAN_ROOTS set it must be under those roots. The single-call and plan-level prompts carry its text and ask for a criterion no task owns; the per-task chunk prompts do not. Its bytes count toward the plan payload cap, ANTI_TANGENT_PLAN_MAX_PAYLOAD_BYTES, default 1048576 bytes. A changed spec reviews every task again on a round that names plan_run_id. A relative, unreadable, out-of-roots or empty file, or one the secret gate refuses (ANTI_TANGENT_SECRET_GATE), fails the call."`
	BoundaryRules                []string              `json:"boundary_rules,omitempty" jsonschema:"Your project's rules for what code may do with reply and user text, such as no regex over a reply. The reviewer reports a task that requires what a rule forbids as boundary_violation, major. Stored on the plan run, so a per-task call attached to it that sends none uses these. At most 20 entries of at most 1000 characters each."`
}

func validatePlanTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "validate_plan",
		Description: "Validate an implementation plan as a whole BEFORE dispatching subagents to implement individual tasks. " +
			"Returns per-task findings and ready-to-paste structured headers (Goal / Acceptance criteria / Non-goals / Context) for tasks that lack them. " +
			"Call this once at plan-handoff time; the per-task `validate_task_spec` is still called by each implementing subagent at task start. " +
			"Pass plan_path with the ABSOLUTE path to the plan file — the server reads it, so a large plan costs the caller no output tokens. " +
			"plan_text is deprecated and will be removed in 1.0.0. Exactly one of the two must be set. " +
			"If repo policy has carve-outs such as docs-only commit exceptions, state them literally in the plan — the reviewer cannot read external CLAUDE.md policy. " +
			"Optionally pass context_paths: ABSOLUTE paths to source files the plan makes claims about. " +
			"The server reads them whole and the reviewer verifies claims against them instead of emitting unverifiable_codebase_claim. " +
			"Attach only files the plan actually touches — this is by far the most expensive input the tool takes. " +
			"Every attached byte is sent VERBATIM to the configured reviewer vendor's API (a third party), in full, on every reviewer call of the round; " +
			"do not attach secrets, credentials, or files the repo would not otherwise send off-host. " +
			"Optionally pass spec_path: the ABSOLUTE path to the spec the plan implements. " +
			"The server reads it and the reviewer reports a spec criterion that no task owns. " +
			"ANTI_TANGENT_PLAN_ROOTS bounds which directories the server will read on your behalf. " +
			"Optionally pass repo_root (absolute) to enable the disk tier of the Create/Modify consistency check. " +
			"After editing the plan, call again with plan_run_id set to the id the previous round returned: " +
			"only the tasks whose text changed are reviewed again, the rest keep their results, and the id stays the same. ",
	}
}

func totalCompletionBytes(files []FileArg, finalDiff string) int {
	return totalBytes(files) + len(finalDiff)
}

// evidenceTruncationPatterns are case-insensitive substrings that strongly
// indicate the caller pasted truncated/elided evidence rather than a complete
// diff or full file contents. The checkEvidenceShape walker applies every
// entry to BOTH final_diff AND every final_files[].content, so adding a
// pattern here automatically extends both inputs. Patterns must be
// lowercased; the walker calls strings.ToLower on the input first.
//
// The list is intentionally narrow: only patterns that have negligible chance
// of appearing in legitimate code or diffs. "diff --git with zero @@" is NOT
// included — it false-fires on mode-only / rename-only / binary diffs.
//
// The bare `/...` substring that v0.5.2 added has been removed in v0.6.1
// because it false-positives on Go's standard `./pkg/...` package-recursion
// syntax in `test_evidence` strings and test-file contents (see #25). Every
// other v0.5.2 placeholder in the list is comment-form (`/* ... */`,
// `// snip`, etc.) and unambiguous; the bare form was the outlier. If a real
// `/...` truncation pattern surfaces in the field, re-add it as a regex that
// requires a leading comment marker (`//`, `/*`, `#`, or start-of-line) so
// the path case can never match.
var evidenceTruncationPatterns = []string{
	"(truncated)",
	"[truncated]",
	"// ... unchanged",
	"<!-- truncated -->",
	"/* ... */",
	"/* ...rest unchanged */",
	"// snip",
	"// elided",
	"// ... rest unchanged",
}

// evidenceEllipsisLine matches a line that contains only `...` (with optional
// surrounding whitespace). The (?m) flag anchors ^/$ to line boundaries.
var evidenceEllipsisLine = regexp.MustCompile(`(?m)^\s*\.\.\.\s*$`)

// diffEllipsisPlaceholderOffset returns the byte offset of the first bare `...`
// line in finalDiff, or -1. In a unified diff (one with hunk headers) an
// unchanged or removed line carries no new evidence and is skipped, and an
// added line is checked with its `+` stripped; a bare `...` on an unchanged
// line is ordinary code, while on an added line it is elided evidence. Text
// with no hunk header is not a unified diff and is checked line by line as it
// stands. Lines under a `+++` header for a file ellipsisExemptPath accepts are
// not checked.
func diffEllipsisPlaceholderOffset(finalDiff string) int {
	if !strings.HasPrefix(finalDiff, "@@ ") && !strings.Contains(finalDiff, "\n@@ ") {
		if loc := evidenceEllipsisLine.FindStringIndex(finalDiff); loc != nil {
			return loc[0]
		}
		return -1
	}
	offset := 0
	exempt := false
	for _, line := range strings.SplitAfter(finalDiff, "\n") {
		body := strings.TrimRight(line, "\r\n")
		switch {
		case strings.HasPrefix(body, "+++ "):
			name := strings.TrimPrefix(body, "+++ ")
			if tab := strings.IndexByte(name, '\t'); tab >= 0 {
				name = name[:tab]
			}
			exempt = ellipsisExemptPath(strings.TrimPrefix(unquoteDiffPathName(name), "b/"))
		case strings.HasPrefix(body, " "), strings.HasPrefix(body, "-"):
		case strings.HasPrefix(body, "+"):
			if !exempt && strings.TrimSpace(body[1:]) == "..." {
				return offset
			}
		default:
			if !exempt && strings.TrimSpace(body) == "..." {
				return offset
			}
		}
		offset += len(line)
	}
	return -1
}

// unquoteDiffPathName decodes a `+++`/`---` diff header's path that git
// C-quoted because the name holds a control character, a quote, a backslash
// or a non-ASCII byte (e.g. `"b/caf\303\251.py"`), so a caller trimming a
// `b/`/`a/` prefix afterward sees the bare filename either way. A quoted name
// that does not decode only loses its quotes.
func unquoteDiffPathName(name string) string {
	if len(name) < 2 || !strings.HasPrefix(name, `"`) || !strings.HasSuffix(name, `"`) {
		return name
	}
	if s, err := strconv.Unquote(name); err == nil {
		return s
	}
	return name[1 : len(name)-1]
}

// ellipsisExemptPath reports whether a bare `...` line is legitimate content
// in the file at path: in Python, `...` is the idiomatic body of a stub, and
// in YAML it ends a document. JSON is not exempt: valid JSON cannot hold a
// bare `...` line, so there it can only mean elided content.
func ellipsisExemptPath(path string) bool {
	switch strings.ToLower(filepath.Ext(strings.TrimSpace(path))) {
	case ".py", ".pyi", ".yaml", ".yml":
		return true
	}
	return false
}

// finalDiffRegenerateSuggestion is the remedy for a rejection whose reason
// names something wrong with final_diff itself: unlike a final_files defect,
// the fix is to regenerate the diff, not to resend file contents.
const finalDiffRegenerateSuggestion = "Regenerate the diff with `git diff`, and pass it as `final_diff_path`."

// checkEvidenceShape inspects finalDiff/files for malformed evidence shapes.
// Returns a non-empty human-readable reason string when a rule fires (empty
// string when the evidence looks structurally sound), plus a suggestion that
// is either "" (the caller's generic remedy applies) or
// finalDiffRegenerateSuggestion when the reason is final_diff-scoped. The
// reason populates the rejection finding's Evidence field.
//
// Decoupled from ValidateCompletionArgs (rather than taking the whole args
// struct) so it works identically for validate_completion's resolved
// []FileArg AND for extract_project_knowledge's per-envelope
// CompletionEnvelopeArg{FinalDiff, FinalFiles []FileArg} — both just pass
// their diff string and file slice directly.
//
// Order of checks (fail-fast on the first hit so the reason points at the
// most-likely cause):
//  1. final_diff checks (finalDiffMalformedReason): substring scan,
//     ellipsis-line scan, hunk-order scan
//  2. final_files empty Path
//  3. final_files content substring + ellipsis-line scan
func checkEvidenceShape(finalDiff string, files []FileArg) (reason, suggestion string) {
	if finalDiff != "" {
		if r := finalDiffMalformedReason(finalDiff); r != "" {
			return r, finalDiffRegenerateSuggestion
		}
	}
	for i, f := range files {
		if strings.TrimSpace(f.Path) == "" {
			return fmt.Sprintf("final_files[%d].path is empty", i), ""
		}
	}
	for i, f := range files {
		lower := strings.ToLower(f.Content)
		for _, p := range evidenceTruncationPatterns {
			if idx := strings.Index(lower, p); idx >= 0 {
				return fmt.Sprintf("final_files[%d].content (path %q) contains truncation marker %q at offset %d", i, f.Path, p, idx), ""
			}
		}
		if !ellipsisExemptPath(f.Path) {
			if loc := evidenceEllipsisLine.FindStringIndex(f.Content); loc != nil {
				return fmt.Sprintf("final_files[%d].content (path %q) contains a placeholder line `...` at offset %d", i, f.Path, loc[0]), ""
			}
		}
	}
	return "", ""
}

// finalDiffMalformedReason inspects finalDiff alone: truncation markers, an
// elided "..." placeholder line, and a hunk order git could not have
// produced. It stays separate from checkEvidenceShape's final_files loop so
// each function's own decision points stay easy to follow.
func finalDiffMalformedReason(finalDiff string) string {
	lower := strings.ToLower(finalDiff)
	for _, p := range evidenceTruncationPatterns {
		if idx := strings.Index(lower, p); idx >= 0 {
			return fmt.Sprintf("final_diff contains truncation marker %q at offset %d", p, idx)
		}
	}
	if off := diffEllipsisPlaceholderOffset(finalDiff); off >= 0 {
		return fmt.Sprintf("final_diff contains a placeholder line `...` at offset %d", off)
	}
	return diffHunkOrderReason(finalDiff)
}

// completionInputTooLargeError distinguishes an oversized final_diff_path or
// final_files[i].path from every other resolveCompletionInputs failure. Only
// this case gets mapped to the tooLargeEnvelope shape in ValidateCompletion;
// every other error (missing file, non-regular file, outside
// ANTI_TANGENT_PLAN_ROOTS) stays a plain transport error. bytes is the
// file's TRUE size (from fileSource.Bytes, populated even on the errTooLarge
// return — see resolveFileInput), not the configured cap.
type completionInputTooLargeError struct {
	field string // e.g. "final_diff_path" or "final_files[2].path"
	bytes int
	err   error // wraps errTooLarge
}

func (e *completionInputTooLargeError) Error() string {
	return fmt.Sprintf("%s: %s", e.field, e.err)
}

func (e *completionInputTooLargeError) Unwrap() error { return e.err }

// resolveCompletionInputs fills in args.FinalDiff from disk when
// final_diff_path was supplied, and returns args.FinalFiles converted to
// plain []FileArg with Content resolved from disk for every entry whose
// Content was omitted (nil).
//
// Content is resolved ONLY when nil — see CompletionFileArg: an explicit ""
// means "this file is genuinely empty" (e.g. a deletion) and must NOT
// trigger a read: a deleted file's read fails EvalSymlinks, and a relative
// path fails the path-must-be-absolute check.
//
// Returns the resolved slice rather than mutating args.FinalFiles in place,
// since ValidateCompletionArgs.FinalFiles is wire-typed []CompletionFileArg
// (path + nilable content) while every downstream consumer —
// totalCompletionBytes, checkEvidenceShape, evidenceCacheKey, toPromptFiles,
// referencedPathsMissingEvidence — needs plain []FileArg with Content always
// populated. Every later stage — payload cap, evidence-shape guard, evidence
// cache key, prompt render — must read this resolved slice, never
// args.FinalFiles directly.
//
// Uses the shared MaxPayloadBytes, never PlanMaxPayloadBytes: completion
// evidence did not gain the headroom validate_plan did.
//
// FIX 4: `diskTotal` tracks the running total of bytes actually READ FROM
// DISK during this call, and bails as soon as it crosses maxBytes. Before
// this, the aggregate was only checked AFTER every input had been fully
// resolved (the caller's step 5) — each of e.g. 500 final_files[].path
// entries at ~200KB passes THIS function's per-file resolveFileInput cap
// individually, so all ~100MB gets read into memory before the aggregate
// check downstream ever runs. Bailing here, the moment the running total
// crosses maxBytes, keeps peak memory bounded by the cap regardless of how
// many path entries remain unresolved.
//
// diskTotal deliberately does NOT count inline final_diff / final_files
// content (an explicit Content, or final_diff supplied directly rather
// than via final_diff_path): that content arrives already fully resident
// in memory in this one request (bounded by the client's own output
// ceiling, same as before this release — see the doc comment above), so
// there is no peak-memory reason to bail on it mid-loop, and doing so would
// only replace step 5's existing, more specific tooLargeEnvelope guidance
// with this function's generic one. It is still caught by the aggregate
// check at step 5 exactly as before.
func (h *handlers) resolveCompletionInputs(args *ValidateCompletionArgs) ([]FileArg, error) {
	maxBytes := h.deps.Cfg.MaxPayloadBytes
	roots := h.deps.Cfg.PlanRoots
	diskTotal := 0

	if args.TestEvidencePath != "" {
		content, err := resolveTestEvidencePath(args.TestEvidencePath, roots, h.deps.Cfg.SecretGate, h.deps.Cfg.TestEvidenceMaxBytes)
		if err != nil {
			return nil, err
		}
		args.TestEvidence = content
	}

	if args.FinalDiffPath != "" {
		content, src, err := resolveFileInput(args.FinalDiffPath, roots, h.deps.Cfg.SecretGate, maxBytes)
		if errors.Is(err, errTooLarge) {
			return nil, &completionInputTooLargeError{field: "final_diff_path", bytes: src.Bytes, err: err}
		}
		if err != nil {
			return nil, fmt.Errorf("final_diff_path: %w", err)
		}
		args.FinalDiff = content
		diskTotal += len(content)
	}

	files := make([]FileArg, len(args.FinalFiles))
	for i, f := range args.FinalFiles {
		files[i] = FileArg{Path: f.Path}
		// Content wins over Path when both are supplied — see
		// CompletionFileArg's doc comment. Only a nil Content (never an
		// explicit "") triggers a disk read.
		if f.Content != nil {
			files[i].Content = *f.Content
			continue // inline — not a disk read, not counted in diskTotal
		}
		// Matches checkEvidenceShape's own strings.TrimSpace(f.Path) == ""
		// check on the empty-Path guard below (see its case 2 comment). A
		// bare f.Path == "" check here let a whitespace-only path (content
		// omitted) fall through to resolveFileInput, whose own TrimSpace
		// guard then returned a bare transport error instead of routing back
		// to the malformed_evidence envelope checkEvidenceShape produces.
		if strings.TrimSpace(f.Path) == "" {
			continue
		}
		content, src, err := resolveFileInput(f.Path, roots, h.deps.Cfg.SecretGate, maxBytes)
		if errors.Is(err, errTooLarge) {
			return nil, &completionInputTooLargeError{field: fmt.Sprintf("final_files[%d].path", i), bytes: src.Bytes, err: err}
		}
		if err != nil {
			return nil, fmt.Errorf("final_files[%d].path: %w", i, err)
		}
		files[i].Content = content
		diskTotal += len(content)
		if diskTotal > maxBytes {
			// The aggregate of what's been READ FROM DISK so far crossed
			// the cap on this entry's read, even though it individually
			// passed resolveFileInput's own per-file cap above — bail now
			// rather than reading every remaining path entry into memory
			// first. bytes carries the cumulative total (not just this
			// entry's size) so the resulting tooLargeEnvelope's "payload N
			// bytes exceeds cap" evidence line is accurate.
			return nil, &completionInputTooLargeError{
				field: fmt.Sprintf("final_files[%d].path (combined disk-read payload)", i), bytes: diskTotal, err: errTooLarge}
		}
	}
	return files, nil
}

// rejectionCacheEntry is one cached rejection envelope keyed by canonical
// content hash. The envelope's ReviewMS field is preserved so cache-hit
// rejections look identical to the original rejection from the caller's POV.
type rejectionCacheEntry struct {
	envelope  Envelope
	expiresAt time.Time
}

// rejectionCache stores recent malformed-evidence rejections so repeat
// submissions of the same broken payload don't re-run the (cheap but still
// non-zero) guard logic and don't pollute logs. In-process, no persistence.
var (
	rejectionCacheMu sync.Mutex
	rejectionCache   = map[[32]byte]rejectionCacheEntry{}
)

const rejectionCacheTTL = 5 * time.Minute

// evidenceCacheKey returns a deterministic SHA-256 over a canonical JSON
// encoding of the rejection-relevant inputs. files is the RESOLVED slice
// (see resolveCompletionInputs), pre-sorted here by Path so that an
// order-only difference between two otherwise-identical submissions still
// hits the cache. Plain string concatenation would risk collisions (e.g.
// sessionID="a" + finalDiff="bc" vs sessionID="ab" + finalDiff="c");
// JSON-encoded boundaries make those distinct.
func evidenceCacheKey(sessionID, finalDiff string, files []FileArg, testEvidence string) [32]byte {
	sortedFiles := append([]FileArg(nil), files...)
	sort.Slice(sortedFiles, func(i, j int) bool { return sortedFiles[i].Path < sortedFiles[j].Path })
	keyInput := struct {
		SessionID    string    `json:"session_id"`
		FinalDiff    string    `json:"final_diff"`
		FinalFiles   []FileArg `json:"final_files"`
		TestEvidence string    `json:"test_evidence"`
	}{
		SessionID:    sessionID,
		FinalDiff:    finalDiff,
		FinalFiles:   sortedFiles,
		TestEvidence: testEvidence,
	}
	keyJSON, _ := json.Marshal(keyInput)
	return sha256.Sum256(keyJSON)
}

// lookupCachedRejection returns the cached rejection envelope and true when a
// non-expired entry exists for key; otherwise zero/false. Expired entries are
// evicted on lookup.
func lookupCachedRejection(key [32]byte) (Envelope, bool) {
	rejectionCacheMu.Lock()
	defer rejectionCacheMu.Unlock()
	entry, ok := rejectionCache[key]
	if !ok {
		return Envelope{}, false
	}
	if time.Now().After(entry.expiresAt) {
		delete(rejectionCache, key)
		return Envelope{}, false
	}
	return entry.envelope, true
}

// storeRejection caches env under key with a freshly-computed expiry.
func storeRejection(key [32]byte, env Envelope) {
	rejectionCacheMu.Lock()
	defer rejectionCacheMu.Unlock()
	now := time.Now()
	for k, v := range rejectionCache {
		if now.After(v.expiresAt) {
			delete(rejectionCache, k)
		}
	}
	rejectionCache[key] = rejectionCacheEntry{
		envelope:  env,
		expiresAt: now.Add(rejectionCacheTTL),
	}
}

// malformedEvidenceEnvelope builds the rejection envelope for a guard hit.
// extraSuggestion, when non-empty, is appended to the generic remedy — used
// for a reason specific enough to name its own fix (e.g. a final_diff shape
// problem, whose fix is to regenerate the diff, not to resend file
// contents); pass "" to get the generic remedy alone.
// Critical so the ladder derives fail from one critical, matching the explicit Verdict: fail.
func malformedEvidenceEnvelope(tool, sessionID, reason, extraSuggestion, modelUsed string) Envelope {
	suggestion := "Submit full file contents in final_files, or a complete unified diff (no truncation markers) in final_diff."
	if extraSuggestion != "" {
		suggestion += " " + extraSuggestion
	}
	return Envelope{
		Tool:      tool,
		SessionID: sessionID,
		Verdict:   string(verdict.VerdictFail),
		Findings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryMalformedEvidence,
			Criterion:  "evidence_shape",
			Evidence:   reason,
			Suggestion: suggestion,
		}},
		NextAction: "Re-submit with complete evidence; current submission appears truncated.",
		ModelUsed:  modelUsed,
	}
}

// resolvedEmptyPathInputs identifies every SUPPLIED path input —
// final_diff_path, or a final_files[i] entry whose content was read from
// disk rather than given inline — that resolved to 0 bytes. This catches
// the case the pre-resolution check at step 2b cannot see: a
// final_diff_path or final_files[i].path whose STRING is non-empty but
// whose file on disk is empty.
//
// This is FIX 2: a caller who supplied a path plainly intended to send that
// file, so a 0-byte resolution is always worth surfacing — regardless of
// what other evidence the call also carries. What differs by case is
// whether that surfacing is a hard rejection or a finding on an otherwise-
// proceeding call; see the two call sites in ValidateCompletion's step 2e.
//
// A final_files[i] entry whose Content was an EXPLICIT "" (never nil — see
// CompletionFileArg's doc comment) is a deliberate deletion marker, not a
// resolution accident, so it is never included here even when it is the
// only final_files entry present; only content this function can tell was
// actually read from disk and came back empty counts. A whitespace-only
// Path is left for checkEvidenceShape's own dedicated empty-path check
// downstream, which produces a clearer reason string for that specific
// case.
//
// Returns nil when no supplied path input resolved empty. Otherwise one
// reason string per offending field, each suitable for either the
// malformed_evidence envelope's Evidence field (hard-reject case) or an
// insufficient_evidence finding's Evidence field (soft case) — see
// ValidateCompletion.
func resolvedEmptyPathInputs(args *ValidateCompletionArgs, resolvedFiles []FileArg) []string {
	var reasons []string
	if args.FinalDiffPath != "" && args.FinalDiff == "" {
		reasons = append(reasons, fmt.Sprintf("final_diff_path resolved to 0 bytes: %s", args.FinalDiffPath))
	}
	if args.TestEvidencePath != "" && args.TestEvidence == "" {
		reasons = append(reasons, fmt.Sprintf("test_evidence_path resolved to 0 bytes: %s", args.TestEvidencePath))
	}
	for i, f := range resolvedFiles {
		if f.Content != "" {
			continue
		}
		if strings.TrimSpace(f.Path) == "" {
			continue
		}
		if i >= len(args.FinalFiles) || args.FinalFiles[i].Content != nil {
			// Not a disk-resolved entry: either out of range (shouldn't
			// happen — resolvedFiles is built 1:1 from args.FinalFiles) or
			// an explicit "" deletion marker, not a resolution accident.
			continue
		}
		reasons = append(reasons, fmt.Sprintf("final_files[%d].path resolved to 0 bytes: %s", i, args.FinalFiles[i].Path))
	}
	return reasons
}

// hasNonEmptyEvidence reports whether args/resolvedFiles carry any evidence
// content BESIDES path inputs that resolved to empty: non-empty
// test_evidence, a non-empty final_diff (which is already "" when
// final_diff_path resolved to nothing — see resolveCompletionInputs), or at
// least one final_files entry (disk-resolved or explicit) with non-empty
// content. An explicit "" deletion marker never counts as evidence here,
// same as it never counts as an "empty path input mistake" in
// resolvedEmptyPathInputs — it is simply absent from consideration either
// way, matching step 2b's original at-least-one-evidence semantics for that
// case.
func hasNonEmptyEvidence(args *ValidateCompletionArgs, resolvedFiles []FileArg) bool {
	if args.TestEvidence != "" || args.FinalDiff != "" {
		return true
	}
	for _, f := range resolvedFiles {
		if f.Content != "" {
			return true
		}
	}
	return false
}

// ValidateCompletion runs the post-implementation review. The numbered steps
// match the labels in the body.
//
//  1. summary is required.
//  2. final_diff and final_diff_path are mutually exclusive.
//     2b. At least one evidence input is non-empty; final_diff_path counts
//     before it is resolved.
//     2c. effectiveMaxTokens and the clamp finding are computed before path
//     resolution, so an oversized path input renders through the same
//     clamped tooLargeEnvelope as an oversized inline payload.
//     2c2. An empty session_id selects lightweight mode. Computed here,
//     before 2d, so every rejection from here through the payload cap at 5
//     can set Envelope.Lightweight too: the flag describes the call, not the
//     review, so it applies equally to a call rejected before the reviewer
//     is ever invoked.
//     2d. resolveCompletionInputs materializes final_diff_path and every
//     final_files[].path before the payload cap, the evidence-shape guard and
//     the evidence cache key see them. An oversized path input returns that
//     tooLargeEnvelope; every other resolve failure (missing file, non-regular
//     file, outside ANTI_TANGENT_PLAN_ROOTS) is a plain transport error, as
//     for validate_plan's plan_path.
//     2e. A path input that resolved to an empty file is a caller mistake.
//     When it is the only evidence the call is rejected with
//     malformed_evidence and no reviewer call is made; otherwise the review
//     proceeds and carries an insufficient_evidence finding naming the path.
//     See resolvedEmptyPathInputs and hasNonEmptyEvidence.
//  5. The payload cap.
//     5b. exit_contracts normalization.
//     5c. finding_responses and controller_rulings normalization; their
//     limits are argument errors.
//  6. The evidence-shape guard, with its rejection cache, before the session
//     lookup.
//  7. The session lookup, skipped in lightweight mode.
//  8. Spec selection: synthesized in lightweight mode, the session's
//     otherwise. On a session, buildCompletionReview matches this call's
//     finding_responses to the stored prior findings and its
//     controller_rulings to the IDs the session issued.
//     8b. The stale-comment hint: the names the diff removes, found in comment
//     lines of the post-change files, read under repo_root or taken from the
//     evidence. See staleCommentHint.
//
// A call rejected at any of these steps writes nothing to the session and
// carries no advisory about finding_responses, controller_rulings or
// repo_root. Once the
// reviewer answers (runReview folds a truncated answer into an ordinary one):
//
//   - the reviewer's findings alone go through the ruling waiver and repeat
//     marking; the server's own findings join them, and the verdict is
//     finalized once over the assembled list;
//   - advisories about this call's arguments are appended and display IDs
//     assigned; then open text_matching findings, or failing that an
//     escalation, or failing that submission_defect_only, rewrite next_action;
//   - one locked session update records the
//     issued IDs, this call's new rulings and the escalated flag, and replaces
//     the prior findings unless the review was truncated;
//   - the session TTL fields, the plan-run row and stats are updated, and the
//     response is rendered.
//
// In lightweight mode no session is created or updated, and SessionID,
// SessionExpiresAt and SessionTTLRemainingSeconds stay zero.
func (h *handlers) ValidateCompletion(ctx context.Context, _ *mcp.CallToolRequest, args ValidateCompletionArgs) (*mcp.CallToolResult, Envelope, error) {
	// 1. summary required. session_id is optional; see step 3.
	if args.Summary == "" {
		return nil, Envelope{}, errors.New("summary is required")
	}
	// Read before the diff is, so that an id another review opens from here on
	// is newer than the diff this call judges.
	textMatchRevision := h.deps.Sessions.TextMatchRevision(args.SessionID)

	// 2. final_diff / final_diff_path, and test_evidence / test_evidence_path,
	// are mutually exclusive.
	if args.FinalDiff != "" && args.FinalDiffPath != "" {
		return nil, Envelope{}, errors.New("final_diff and final_diff_path are mutually exclusive")
	}
	if args.TestEvidence != "" && args.TestEvidencePath != "" {
		return nil, Envelope{}, errors.New("test_evidence and test_evidence_path are mutually exclusive")
	}

	// 2b. at-least-one-evidence: rejects the "totally empty call" case
	// regardless of whether session_id is set. A path input counts as
	// evidence even before it is resolved.
	if len(args.FinalFiles) == 0 && args.FinalDiff == "" && args.FinalDiffPath == "" && args.TestEvidence == "" && args.TestEvidencePath == "" {
		return nil, Envelope{}, errors.New("validate_completion: at least one of final_files, final_diff, final_diff_path, test_evidence or test_evidence_path must be non-empty")
	}

	// 2c. max-tokens override + clamp finding. Computed before resolution so
	// an oversized path input (below) can be rendered through the same
	// clamped tooLargeEnvelope shape the inline payload-cap check uses.
	maxTokens, clamp, err := effectiveMaxTokens(args.MaxTokensOverride, h.deps.Cfg.PerTaskMaxTokens, h.deps.Cfg.MaxTokensCeiling)
	if err != nil {
		return nil, Envelope{}, err
	}

	// 2c2. lightweight marker: an empty session_id. Computed here so the 2d,
	// 2e and 5 rejections below can each set Envelope.Lightweight on their
	// way out too.
	lightweight := args.SessionID == ""

	// 2d. Resolve path inputs BEFORE the payload cap, the evidence-shape
	// guard, and the evidence cache key. checkEvidenceShape must see resolved
	// content: otherwise a caller could bypass the truncation guard entirely
	// by passing a path to a file full of elided content. See design §2.1.
	//
	// An oversized path input surfaces as the SAME tooLargeEnvelope shape an
	// oversized inline payload gets from the check at step 5 below — a
	// caller shouldn't get useful structured guidance one way and a bare
	// transport error the other. Every other resolve failure (missing file,
	// non-regular file, outside ANTI_TANGENT_PLAN_ROOTS) is a caller mistake,
	// not a size problem, and stays a plain transport error — consistent
	// with validate_plan's plan_path (see the errors.Is(rerr, errTooLarge)
	// branch there).
	resolvedFiles, err := h.resolveCompletionInputs(&args)
	if err != nil {
		var tooLarge *completionInputTooLargeError
		if errors.As(err, &tooLarge) {
			limit, advice := h.deps.Cfg.MaxPayloadBytes, completionShrinkAdvice
			if tooLarge.field == "test_evidence_path" {
				limit, advice = h.deps.Cfg.TestEvidenceMaxBytes, testEvidenceShrinkAdvice
			}
			env := prependClamp(tooLargeEnvelope("validate_completion", args.SessionID, h.deps.Cfg.PostModel, tooLarge.bytes, limit,
				fmt.Sprintf("%s is %d bytes, over the %d-byte cap. %s",
					tooLarge.field, tooLarge.bytes, limit, advice)), clamp)
			env.Lightweight = lightweight
			h.recordStat(statParams{
				tool:         "validate_completion",
				verdict:      env.Verdict,
				findings:     env.Findings,
				modelUsed:    env.ModelUsed,
				sessionID:    env.SessionID,
				payloadBytes: tooLarge.bytes,
			})
			return h.rejectionEnvelopeResult(env)
		}
		return nil, Envelope{}, err
	}

	// 2d2. Related files. Resolved before the payload cap because they do not
	// count toward it, and before any rejection that caches on the evidence
	// key, which leaves them out.
	relatedFiles, _, cerr := resolveContextPaths(args.ContextPaths, h.deps.Cfg)
	if cerr != nil {
		return h.rejectCompletionContextPaths(cerr, args.SessionID, lightweight, clamp)
	}

	// 2e. Check the RESOLVED content for path inputs that came back empty.
	// See resolvedEmptyPathInputs' doc comment for why this can't just
	// reuse the 2b check verbatim.
	var emptyPathFindings []verdict.Finding
	if emptyPathReasons := resolvedEmptyPathInputs(&args, resolvedFiles); len(emptyPathReasons) > 0 {
		if !hasNonEmptyEvidence(&args, resolvedFiles) {
			// The empty-resolved path is the ONLY evidence on the call:
			// hard reject, with no paid reviewer call when there is nothing
			// to review.
			env := malformedEvidenceEnvelope("validate_completion", args.SessionID, emptyPathReasons[0], "", h.deps.Cfg.PostModel.String())
			env.Lightweight = lightweight
			clamped := prependClamp(env, clamp)
			h.recordStat(statParams{
				tool:         "validate_completion",
				verdict:      clamped.Verdict,
				findings:     clamped.Findings,
				modelUsed:    clamped.ModelUsed,
				sessionID:    clamped.SessionID,
				payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),
			})
			return h.rejectionEnvelopeResult(clamped)
		}
		// Other real evidence exists (non-empty test_evidence, or another
		// non-empty file): do not reject the call, but do not let the gap go
		// unremarked either. These findings join the server findings placed
		// ahead of the reviewer's once the review returns, so both the caller
		// and whoever reads the envelope see exactly which path came back
		// empty.
		for _, reason := range emptyPathReasons {
			emptyPathFindings = append(emptyPathFindings, verdict.Finding{
				Severity:   verdict.SeverityMajor,
				Category:   verdict.CategoryInsufficientEvidence,
				Criterion:  "evidence_shape",
				Evidence:   reason,
				Suggestion: "Re-submit with non-empty content for this path, or drop the field if it was included by mistake.",
			})
		}
	}

	if args.Codescene != nil {
		args.Codescene.Normalize()
	}
	rateDigest, rateDigestProblem := ratedigest.Parse(args.RateDigest)

	// 5. payload-cap check. In lightweight mode the surfaced session_id stays
	// empty; otherwise we don't have the session yet, so use args.SessionID.
	if size := totalCompletionBytes(resolvedFiles, args.FinalDiff); size > h.deps.Cfg.MaxPayloadBytes {
		env := prependClamp(tooLargeEnvelope("validate_completion", args.SessionID, h.deps.Cfg.PostModel, size, h.deps.Cfg.MaxPayloadBytes,
			"Send a unified diff via final_diff rather than whole files. "+completionShrinkAdvice), clamp)
		env.Lightweight = lightweight
		h.recordStat(statParams{
			tool:         "validate_completion",
			verdict:      env.Verdict,
			findings:     env.Findings,
			modelUsed:    env.ModelUsed,
			sessionID:    env.SessionID,
			payloadBytes: size,
		})
		return h.rejectionEnvelopeResult(env)
	}

	// 5b. exit_contracts normalization. Runs after the payload-cap check
	// (input size already bounded) and before the evidence-shape guard so a
	// malformed exit_contracts list rejects fast regardless of session state.
	exitContracts, err := normalizeCompletionExitContracts(args.ExitContracts)
	if err != nil {
		return nil, Envelope{}, err
	}

	// 5c. finding_responses and controller_rulings. Their limits are argument
	// errors, like exit_contracts'; which entries apply is decided once the
	// session is known.
	responses, err := normalizeFindingResponses(args.FindingResponses)
	if err != nil {
		return nil, Envelope{}, err
	}
	rulingArgs, err := normalizeControllerRulings(args.ControllerRulings)
	if err != nil {
		return nil, Envelope{}, err
	}
	if err := validateTestLedger(args.TestLedger, args.TestsDeclined); err != nil {
		return nil, Envelope{}, err
	}
	acEvidence, err := normalizeACEvidence(args.ACEvidence)
	if err != nil {
		return nil, Envelope{}, err
	}

	// 6. evidence-shape guard. Runs BEFORE session lookup so a broken payload
	// rejects fast regardless of session state. Cache hit → return the same
	// envelope without re-running the guard or hitting the reviewer.
	cacheKey := evidenceCacheKey(args.SessionID, args.FinalDiff, resolvedFiles, args.TestEvidence)
	if cached, ok := lookupCachedRejection(cacheKey); ok {
		c := prependClamp(cached, clamp)
		// Set from THIS call's lightweight value, not trusted from the
		// cached copy: cacheKey folds in args.SessionID, so a hit is always
		// for the same session_id the cached envelope was stored under, but
		// deriving Lightweight here keeps that independent of the cache
		// key's shape rather than relying on it.
		c.Lightweight = lightweight
		h.recordStat(statParams{
			tool:         "validate_completion",
			verdict:      c.Verdict,
			findings:     c.Findings,
			modelUsed:    c.ModelUsed,
			sessionID:    c.SessionID,
			cached:       true,
			payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),
		})
		return h.rejectionEnvelopeResult(c)
	}
	if reason, suggestion := checkEvidenceShape(args.FinalDiff, resolvedFiles); reason != "" {
		env := malformedEvidenceEnvelope("validate_completion", args.SessionID, reason, suggestion, h.deps.Cfg.PostModel.String())
		env.Lightweight = lightweight
		storeRejection(cacheKey, env)
		clamped := prependClamp(env, clamp)
		h.recordStat(statParams{
			tool:         "validate_completion",
			verdict:      clamped.Verdict,
			findings:     clamped.Findings,
			modelUsed:    clamped.ModelUsed,
			sessionID:    clamped.SessionID,
			payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),
		})
		return h.rejectionEnvelopeResult(clamped)
	}

	// 7/8. session lookup + spec selection.
	var sess *session.Session
	var spec session.TaskSpec
	var review completionReview
	var lightweightMalformedRulingIDs, lightweightUnissuedRulingIDs []string
	var liteState planrun.LiteState
	var modeFindings []verdict.Finding
	skipReported, overBuildingAnswered := false, false
	var codesceneEventKey string
	if lightweight {
		// Synthesize a minimal spec for the reviewer. No session is created.
		spec = session.TaskSpec{
			Title: "(lightweight task)",
			Goal:  args.Summary,
		}
		var mode agentNetworkArgs
		mode, modeFindings, err = h.lightweightAgentNetwork(args)
		if err != nil {
			return nil, Envelope{}, err
		}
		mode.applyTo(&spec)
		// A lightweight task has no session to remember the IDs it was shown,
		// so its plan-run row does: rulings may name only those.
		liteState = h.liteRowState(args)
		var issued []string
		if liteState.Found && !liteState.SessionOwned {
			issued = liteState.IssuedIDs
		}
		review.rulings, review.shown, lightweightMalformedRulingIDs, lightweightUnissuedRulingIDs = lightweightRulings(rulingArgs, issued)
	} else {
		var ok bool
		sess, ok = h.deps.Sessions.Get(args.SessionID)
		if !ok {
			env := prependClamp(notFoundEnvelope("validate_completion", args.SessionID, h.deps.Cfg.PostModel), clamp)
			h.recordStat(statParams{
				tool:         "validate_completion",
				verdict:      env.Verdict,
				findings:     env.Findings,
				modelUsed:    env.ModelUsed,
				sessionID:    env.SessionID,
				payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),
			})
			return h.rejectionEnvelopeResult(env)
		}
		spec = h.sessionSpec(sess)
		state, _ := h.deps.Sessions.ReviewState(sess.ID)
		review = buildCompletionReview(state, state.PreFindings, knownSessionFindings(state), responses, rulingArgs)
		skipReported = state.CodesceneSkipReported
		overBuildingAnswered = state.OverBuildingAnswered
		codesceneEventKey = state.CodesceneEventKey
	}

	// 8a. Agent-network rejections, before any reviewer call.
	if f, nextAction, rejected := agentRejection(spec, lightweight, args.FinalDiff, resolvedFiles, ratedigest.RawKept(args.RateDigest)); rejected {
		// This rejection can be a warn, so the open ids join it before its
		// verdict is recorded.
		env := h.withHumanOverride(prependClamp(agentRejectionEnvelope(args.SessionID, h.deps.Cfg.PostModel.String(), lightweight, f, nextAction), clamp))
		h.recordStat(statParams{
			tool:         "validate_completion",
			verdict:      env.Verdict,
			findings:     env.Findings,
			modelUsed:    env.ModelUsed,
			sessionID:    env.SessionID,
			payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),
		})
		return h.rejectionEnvelopeResult(env)
	}

	// 8b. Built only once no rejection can follow: evidenceCacheKey leaves
	// repo_root out, so a cached rejection must not depend on it, and the
	// repo_root advisories belong only on a reviewed call.
	staleComments, repoRootAdvisories := staleCommentHint(h.deps.Cfg, args.FinalDiff, args.RepoRoot, resolvedFiles)
	evidence := buildCompletionEvidence(sess, spec.AcceptanceCriteria, acEvidence)
	// Whether the prompt carries the text-matching section, which is also
	// whether this review may raise a text_matching finding.
	textMatching := !lightweight && sess.AgentCode && strings.TrimSpace(args.FinalDiff) != ""

	model, rendered, err := h.resolveModelAndRender(
		args.ModelOverride,
		h.deps.Cfg.PostModel,
		func() (prompts.Output, error) {
			return prompts.RenderPost(prompts.PostInput{
				Spec:                           spec,
				Summary:                        args.Summary,
				Files:                          toPromptFiles(resolvedFiles),
				FinalDiff:                      args.FinalDiff,
				TestEvidence:                   args.TestEvidence,
				PreFindingsToVerify:            review.preToVerify,
				PriorFindings:                  review.prior,
				ControllerRulings:              rulingsForPrompt(review.rulings),
				ReferencedPathsMissingEvidence: referencedPathsMissingEvidence(args.Summary, resolvedFiles, args.FinalDiff),
				ExitContracts:                  exitContracts,
				ExitContractsInferred:          args.ExitContractsInferred,
				Codescene:                      args.Codescene,
				RateDigest:                     rateDigest,
				StaleComments:                  staleComments,
				TestLedger:                     toPromptTestLedger(args.TestLedger),
				TestsDeclined:                  toPromptTestsDeclined(args.TestsDeclined),
				ContextFiles:                   toPromptContextFiles(relatedFiles),
				EvidencePlan:                   evidence.plan,
				EvidencePointers:               evidence.pointers,
				EvidencePointersUnbound:        evidence.unbound,
				AgentCode:                      textMatching,
			})
		},
		"render post prompt",
	)
	if err != nil {
		return nil, Envelope{}, err
	}

	out, err := h.runReview(ctx, h.perTaskReviewCall(model, rendered, maxTokens, args.MaxTokensOverride))
	if err != nil {
		return nil, Envelope{}, err
	}

	// The server's own findings surround the reviewer's: test evidence,
	// CodeScene, empty paths and the clamp come first, and a truncation marker
	// or notice last. The list is assembled once, so the reviewer's findings
	// are the block [len(head), len(head)+len(reviewer)) of the final list —
	// the block the session keeps as this call's prior findings.
	var head []verdict.Finding
	head = append(head, testEvidenceFindings(args.TestEvidence)...)
	tally := testTally(args.FinalDiff, len(spec.AcceptanceCriteria), len(args.TestLedger), len(args.TestsDeclined))
	head = append(head, ledgerAbsentFindings(tally)...)
	// An evidenced skip's finding asks for nothing, so a session returns it
	// once. A lightweight call has no session to remember it in and returns it
	// every time.
	evidencedSkip := isEvidencedSkip(h.deps.Cfg.Codescene, args.Codescene)
	if !evidencedSkip || !skipReported {
		head = append(head, codesceneFindings(h.deps.Cfg.Codescene, args.Codescene)...)
	}
	head = append(head, emptyPathFindings...)
	if clamp.Severity != "" {
		head = append(head, clamp)
	}
	// Rulings and repeats see the reviewer's findings alone, before any server
	// finding joins them.
	reviewerFindings := settleTextMatches(out.Result.Findings, textMatching)
	reviewerFindings = dropUnrequestedBoundaryViolations(reviewerFindings, len(spec.BoundaryRules) > 0, false)
	keyUnresolvedPointers(reviewerFindings, spec.AcceptanceCriteria, evidence.inRange, review)
	reviewer, waived := waiveRuled(reviewerFindings, "", review.rulings, review.shown)
	// A same_as naming a pre-task finding is captured here, before markRepeats
	// clears same_as from every finding: the implementer never "answered" a
	// pre-task finding, so markRepeats has no way to tell that link apart from
	// the same_as it always suppresses, and it would be lost otherwise.
	preTaskLinks := make(map[int]string, len(reviewer))
	for i, f := range reviewer {
		if id := sameAsID(f, review.shown); id != "" && review.preShown[id] {
			preTaskLinks[i] = id
		}
	}
	escalateIDs := markRepeats(reviewer, review.prior, review.shown)
	// The companion sits after the reviewer's block, so it is never stored as
	// a prior finding and never shown to the next review as one.
	overBuilding := reviewOverBuilding(reviewer, review, overBuildingAnswered)
	tail := out.Server
	if companion, ok := overBuilding.companion(); ok {
		tail = append([]verdict.Finding{companion}, tail...)
	}
	findings := make([]verdict.Finding, 0, len(head)+len(reviewer)+len(tail))
	findings = append(findings, head...)
	findings = append(findings, reviewer...)
	findings = append(findings, tail...)
	result := verdict.FinalizeVerdict(verdict.Result{
		Findings:   findings,
		NextAction: out.Result.NextAction,
		Partial:    out.Result.Partial,
	})

	env := Envelope{
		Tool:              "validate_completion",
		Verdict:           string(result.Verdict),
		Findings:          result.Findings,
		NextAction:        result.NextAction,
		ModelUsed:         out.ModelUsed,
		ReviewMS:          out.ReviewMS,
		Partial:           result.Partial,
		Escalate:          len(escalateIDs) > 0,
		WaivedFindings:    waived,
		ControllerRulings: appliedRulings(review.rulings),
		Lightweight:       lightweight,
		Tests:             &tally,
	}
	env.Findings = append(env.Findings, review.advisories...)
	env.Findings = append(env.Findings, repoRootAdvisories...)
	if lightweight {
		if f, ok := h.lightweightPlanRunAdvisory(args.PlanRunID, args.TaskIndex, args.TaskTitle); ok {
			env.Findings = append(env.Findings, f)
		}
		if liteState.SessionOwned {
			env.Findings = append(env.Findings, sessionOwnedRowAdvisory())
		}
	}
	if len(lightweightMalformedRulingIDs) > 0 {
		env.Findings = append(env.Findings, malformedPlanRulingsAdvisory(lightweightMalformedRulingIDs))
	}
	if len(lightweightUnissuedRulingIDs) > 0 {
		switch {
		case liteState.SessionOwned:
			// sessionOwnedRowAdvisory already says where the task's rulings belong.
		case !liteState.Found:
			env.Findings = append(env.Findings, unboundLiteRulingsAdvisory())
		default:
			env.Findings = append(env.Findings, unissuedLiteRulingsAdvisory(lightweightUnissuedRulingIDs))
		}
	}
	if lightweight && len(responses) > 0 {
		env.Findings = append(env.Findings, noSessionResponsesAdvisory())
	}
	env.Findings = append(env.Findings, modeFindings...)
	if f, ok := boundaryUncheckedNote(spec, args.FinalDiff, resolvedFiles); ok {
		env.Findings = append(env.Findings, f)
	}
	if rateDigestProblem != "" {
		env.Findings = append(env.Findings, rateDigestNote(rateDigestProblem))
	}
	if len(evidence.unmatched) > 0 {
		env.Findings = append(env.Findings, acEvidenceUnmatchedFinding(evidence.unmatched, len(spec.AcceptanceCriteria)))
	}
	if f, ok := malformedTextMatchNote(reviewer); ok {
		env.Findings = append(env.Findings, f)
	}
	assignEnvelopeIDs(&env)
	// Restored after assignEnvelopeIDs, which clears same_as unconditionally:
	// this is the one case where the reviewer's same_as is the actual answer,
	// not a reviewer claim the server ignores.
	for i, id := range preTaskLinks {
		idCopy := id
		env.Findings[len(head)+i].SameAs = &idCopy
	}
	if !lightweight {
		if textMatching {
			closeThrough := 0
			if !out.Truncated && !out.Result.Partial {
				closeThrough = textMatchRevision
			}
			h.deps.Sessions.UpdateTextMatches(sess.ID, textMatchIDs(reviewer), closeThrough)
		}
		env.SessionID = sess.ID
		env = h.withHumanOverride(env)
	}
	// Open text_matching ids already opened next_action, and the prefixes
	// below would contradict it: some offer a controller ruling, or say no
	// rework is implied. An escalated response does not say resubmit: resubmitting without a code
	// change is the loop escalation stops, and a repeated insufficient_evidence
	// finding is both a submission defect and an escalation.
	var redispatchTriggers []string
	env.RedispatchTier, redispatchTriggers = redispatchTier(sessionDispatchTier(sess), env.Findings, escalateIDs)
	switch {
	case len(env.HumanOverrideRequired) > 0:
	case env.RedispatchTier != "":
		env.NextAction = redispatchNextAction(env.RedispatchTier, redispatchTriggers) + env.NextAction
	case env.Escalate:
		env.NextAction = escalationNextAction(escalateIDs) + env.NextAction
	case isSubmissionDefectOnly(env.Findings):
		env.SubmissionDefectOnly = true
		env.NextAction = resubmitNextAction + env.NextAction
	default:
		if ids := blockingCodeFindingIDs(env.Findings); len(ids) > 0 {
			env.NextAction = openFindingNextAction(ids) + env.NextAction
		}
	}

	// A lightweight call has no session to remember a recorded run in, so it
	// records the run on every call.
	codesceneEventKey = h.recordCodesceneRun(args.Codescene, codesceneEventKey)
	if !lightweight {
		update := session.ReviewUpdate{
			IssuedIDs:             envelopeIDs(env),
			Rulings:               review.newRulings,
			Escalated:             env.Escalate,
			CodesceneSkipReported: evidencedSkip,
			OverBuildingAnswered:  answersOverBuilding(review.prior),
			CodesceneEventKey:     codesceneEventKey,
		}
		// A truncated review keeps the prior findings of the last complete one:
		// its own list is incomplete, and a finding lost to truncation would
		// read as new on the next call.
		if !out.Truncated {
			update.ReplacePrior = true
			update.PriorFindings = env.Findings[len(head) : len(head)+len(reviewer)]
		}
		h.deps.Sessions.ApplyReview(sess.ID, update)
		// Re-fetch after ApplyReview so LastAccessed reflects the final mutation.
		if refreshed, ok := h.deps.Sessions.Get(sess.ID); ok {
			sess = refreshed
		}
		env = h.withSessionTTL(env, sess)
	}

	if lightweight {
		h.recordLightweightCompletionRow(args, env, overBuilding.ruled(waived), rateDigest)
	} else {
		h.recordCompletionRow(sess, env, args.Codescene, args.FinalDiff, overBuilding.ruled(waived), rateDigest)
	}

	h.recordStat(statParams{
		tool:         "validate_completion",
		verdict:      env.Verdict,
		findings:     env.Findings,
		modelUsed:    env.ModelUsed,
		reviewMS:     env.ReviewMS,
		partial:      env.Partial,
		sessionID:    env.SessionID,
		payloadBytes: totalCompletionBytes(resolvedFiles, args.FinalDiff),

		implementerModel: sessionImplementerModel(sess),
		tests:            env.Tests,
		dispatchTier:     sessionDispatchTier(sess),
	})
	return envelopeResult(env)
}

func (h *handlers) ValidatePlan(ctx context.Context, _ *mcp.CallToolRequest, args ValidatePlanArgs) (_ *mcp.CallToolResult, _ verdict.PlanResult, retErr error) {
	projectKnowledge := strings.TrimSpace(args.ProjectKnowledge)
	pkBytes := len(projectKnowledge)

	planText := args.PlanText
	var planSrc fileSource
	var contextFiles []contextFile
	var contextBytes int
	var specSrc fileSource
	var specText string
	var repoRoot string
	// repoRootUnusable is the reason repo_root could not be resolved, empty
	// when it was usable or was never supplied. See the resolution block
	// below and prependRepoRootUnusable.
	var repoRootUnusable string

	// EXACTLY ONE stderr line per validate_plan call (CLAUDE.md's logging
	// convention), emitted on EXIT rather than on entry: only an exit line
	// can carry the verdict and the duration, and only one registered here,
	// before argument validation, covers every return — a malformed argument
	// or a context_paths failure included. This is the deferred log-vars
	// pattern from prime_handler.go / extract_handler.go: each branch sets
	// logOutcome (and logVerdict where there is one) before returning, and
	// the closure reads the live locals for the byte counts, so the single
	// line always describes the actual outcome.
	start := time.Now()
	logVerdict := verdict.Verdict("")
	logOutcome := "success"
	defer func() {
		// planText is empty on the plan_path too-large exit (resolveFileInput
		// returns no content there), so fall back to the size the stat saw.
		planBytesLogged := len(planText)
		if planBytesLogged == 0 && planSrc.Bytes > 0 {
			planBytesLogged = planSrc.Bytes
		}
		specBytesLogged := len(specText)
		if specBytesLogged == 0 {
			specBytesLogged = specSrc.Bytes
		}
		if retErr != nil && logOutcome == "success" {
			logOutcome = "error"
		}
		slog.Info("validate_plan",
			slog.String("tool", "validate_plan"),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("verdict", string(logVerdict)),
			slog.String("outcome", logOutcome),
			slog.Int("plan_bytes", planBytesLogged),
			slog.Int("project_knowledge_bytes", pkBytes),
			slog.Int("spec_bytes", specBytesLogged),
			slog.Int("context_files", len(contextFiles)),
			slog.Int("context_bytes", contextBytes),
			slog.Any("context_paths", contextFilePaths(contextFiles)),
			// repo_root alone could not distinguish "omitted" from
			// "supplied and rejected": an unusable repo_root resolves to "",
			// so both logged repo_root=false. repo_root_unusable separates
			// them. The reason string stays on the Warn below rather than
			// being inlined here, so this line's width stays bounded.
			slog.Bool("repo_root", repoRoot != ""),
			slog.Bool("repo_root_unusable", repoRootUnusable != ""),
		)
	}()

	if args.PlanText == "" && args.PlanPath == "" {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, errors.New("plan_text or plan_path is required")
	}
	if args.PlanText != "" && args.PlanPath != "" {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, errors.New("plan_text and plan_path are mutually exclusive")
	}
	if args.Mode != "" && args.Mode != "quick" && args.Mode != "thorough" {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, errors.New(`mode must be "quick" or "thorough"`)
	}
	rulingArgs, err := normalizeControllerRulings(args.ControllerRulings)
	if err != nil {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, err
	}
	verifiedRefs, err := normalizeBoundedStringList("controller_verified_references", args.ControllerVerifiedReferences, maxVerifiedReferenceEntries, maxPinnedByChars)
	if err != nil {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, err
	}
	boundaryRules, err := normalizeBoundaryRules(args.BoundaryRules)
	if err != nil {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, err
	}
	rulings, malformedRulingIDs := planRulings(rulingArgs)

	maxTokens, clamp, err := effectiveMaxTokens(args.MaxTokensOverride, h.deps.Cfg.PlanMaxTokens, h.deps.Cfg.MaxTokensCeiling)
	if err != nil {
		logOutcome = "validation_error"
		return nil, verdict.PlanResult{}, err
	}

	if args.PlanPath != "" {
		var rerr error
		planText, planSrc, rerr = resolveFileInput(
			args.PlanPath, h.deps.Cfg.PlanRoots, h.deps.Cfg.SecretGate, h.deps.Cfg.PlanMaxPayloadBytes)
		if errors.Is(rerr, errTooLarge) {
			total := planSrc.Bytes + pkBytes
			pr := prependPlanClamp(
				tooLargePlanResult(total, planSrc.Bytes, pkBytes, 0, h.deps.Cfg.PlanMaxPayloadBytes), clamp)
			h.recordStat(statParams{
				tool:         "validate_plan",
				verdict:      string(pr.PlanVerdict),
				findings:     planFindings(pr),
				modelUsed:    h.deps.Cfg.PlanModel.String(),
				payloadBytes: total,
			})
			logOutcome, logVerdict = "plan_too_large", pr.PlanVerdict
			return planEnvelopeResult(pr, planSummaryMeta{ModelUsed: h.deps.Cfg.PlanModel.String(), Source: planSrc.String()}, nil)
		}
		if rerr != nil {
			logOutcome = "plan_path_error"
			return nil, verdict.PlanResult{}, rerr
		}
	}

	if args.SpecPath != "" {
		var serr error
		specText, specSrc, serr = h.resolveSpec(args.SpecPath)
		if serr != nil {
			logOutcome = "spec_path_error"
			return nil, verdict.PlanResult{}, serr
		}
	}
	// A spec over the cap comes back with its size and no text.
	specBytes := len(specText)
	if specBytes == 0 {
		specBytes = specSrc.Bytes
	}

	// repo_root resolves BEFORE any attachment is read, and a failure to
	// resolve it is NOT fatal.
	//
	// Order: resolving it after resolveContextPaths meant a typo'd or
	// since-deleted repo_root killed the whole review only AFTER every
	// attached file had been read off disk — the most expensive part of the
	// call, thrown away for an optional argument.
	//
	// Non-fatal: repoRoot == "" already means "skip the disk tier" (see
	// file_consistency.go, whose own comment rules out "refusing to review a
	// plan for want of an optional argument"). Degrading to that is the same
	// outcome as omitting repo_root.
	//
	// Silently, though, it was NOT the same outcome to the caller: envelope,
	// summary and findings became byte-identical to a call that never passed
	// repo_root, while controller.md §5.8 and the tool description both
	// promise repo_root "enables the disk tier". resolveDirInput also
	// rejects a plain relative path — an ordinary caller bug — and that was
	// swallowed too. The reason is therefore captured here and surfaced
	// in-band as a finding (prependRepoRootUnusable), not just on stderr:
	// findings are what callers parse.
	if args.RepoRoot != "" {
		resolved, rerr := resolveDirInput(args.RepoRoot, h.deps.Cfg.PlanRoots)
		if rerr != nil {
			repoRootUnusable = rerr.Error()
			slog.Warn("validate_plan: repo_root unusable, skipping the Create/Modify disk tier",
				slog.String("tool", "validate_plan"),
				slog.String("err", repoRootUnusable))
		} else {
			repoRoot = resolved
		}
	}

	var cerr error
	contextFiles, contextBytes, cerr = resolveContextPaths(args.ContextPaths, h.deps.Cfg)
	if cerr != nil {
		var tle *contextTooLargeError
		if errors.As(cerr, &tle) {
			pr := prependPlanDeprecation(
				prependPlanClamp(contextTooLargePlanResult(tle), clamp), args.PlanText != "")
			h.recordStat(statParams{
				tool:         "validate_plan",
				verdict:      string(pr.PlanVerdict),
				findings:     planFindings(pr),
				modelUsed:    h.deps.Cfg.PlanModel.String(),
				payloadBytes: len(planText) + pkBytes + specBytes,
			})
			logOutcome, logVerdict = "context_too_large", pr.PlanVerdict
			return planEnvelopeResult(pr, planSummaryMeta{ModelUsed: h.deps.Cfg.PlanModel.String(), Source: planSrc.String()}, nil)
		}
		logOutcome = "context_paths_error"
		return nil, verdict.PlanResult{}, cerr
	}

	planBytes := len(planText)
	if total := planBytes + pkBytes + specBytes; total > h.deps.Cfg.PlanMaxPayloadBytes {
		pr := prependPlanDeprecation(
			prependPlanClamp(tooLargePlanResultWithSpec(total, planBytes, pkBytes, specBytes, contextBytes, h.deps.Cfg.PlanMaxPayloadBytes), clamp),
			args.PlanText != "")
		h.recordStat(statParams{
			tool:         "validate_plan",
			verdict:      string(pr.PlanVerdict),
			findings:     planFindings(pr),
			modelUsed:    h.deps.Cfg.PlanModel.String(),
			payloadBytes: total + contextBytes,
		})
		logOutcome, logVerdict = "payload_too_large", pr.PlanVerdict
		return planEnvelopeResult(pr, planSummaryMeta{ModelUsed: h.deps.Cfg.PlanModel.String(), Source: planSrc.String(), ContextFiles: contextSources(contextFiles)}, nil)
	}
	tasks, preamble := planparser.SplitTasks(planText)
	tasksTotal := len(tasks)
	tasksWithHeader := 0
	for _, rt := range tasks {
		if rt.HasStructuredHeader {
			tasksWithHeader++
		}
	}
	if len(tasks) == 0 {
		pr := prependPlanDeprecation(
			prependPlanClamp(noHeadingsPlanResult(), clamp), args.PlanText != "")
		h.recordStat(statParams{
			tool:            "validate_plan",
			verdict:         string(pr.PlanVerdict),
			findings:        planFindings(pr),
			modelUsed:       h.deps.Cfg.PlanModel.String(),
			payloadBytes:    planBytes + pkBytes + specBytes + contextBytes,
			tasksTotal:      tasksTotal,
			tasksWithHeader: tasksWithHeader,
		})
		logOutcome, logVerdict = "no_headings", pr.PlanVerdict
		return planEnvelopeResult(pr, planSummaryMeta{ModelUsed: h.deps.Cfg.PlanModel.String(), Source: planSrc.String(), ContextFiles: contextSources(contextFiles)}, nil)
	}

	// Adaptive plan budget: apply only when no override was supplied. The
	// early effectiveMaxTokens call above already validated/clamped explicit
	// overrides and attached the clamp finding for payload-too-large and
	// no-headings early exits; we must not disturb that path.
	if args.MaxTokensOverride == 0 {
		maxTokens = adaptivePlanMaxTokens(h.deps.Cfg, len(tasks))
	}

	model, err := h.resolveModel(args.ModelOverride, h.deps.Cfg.PlanModel)
	if err != nil {
		logOutcome = "model_error"
		return nil, verdict.PlanResult{}, err
	}
	planKind, unknownPlanKind := planparser.PlanKind(preamble)
	round := h.newPlanRound(strings.TrimSpace(args.PlanRunID), preamble, tasks, planInputs{
		ProjectKnowledge: projectKnowledge,
		Mode:             args.Mode,
		Model:            model.String(),
		ContextFiles:     contextSources(contextFiles),
		PlanKind:         planKind,
		BoundaryRules:    boundaryRules,
		SpecPath:         specSrc.Path,
		SpecText:         specText,
	})
	renderInputs := renderPlanReviewInputs{
		PlanText:                     planText,
		ProjectKnowledge:             projectKnowledge,
		Tasks:                        tasks,
		ChunkSize:                    h.deps.Cfg.PlanTasksPerChunk,
		Mode:                         args.Mode,
		ContextFiles:                 toPromptContextFiles(contextFiles),
		ControllerRulings:            rulingsForPrompt(rulings),
		ControllerVerifiedReferences: verifiedRefs,
		PlanKind:                     planKind,
		BoundaryRules:                boundaryRules,
		SpecPath:                     specSrc.Path,
		SpecText:                     specText,
	}
	// A round on a known run renders only what it must review; any other call
	// renders the whole plan.
	var rendered renderedPlanReview
	if round.RunID != "" {
		rendered, err = renderPlanRound(renderInputs, round)
	} else {
		rendered, err = renderPlanReview(renderInputs)
	}
	if err != nil {
		logOutcome = "render_error"
		return nil, verdict.PlanResult{}, err
	}
	// The attached set is re-sent WHOLE on every reviewer call of the round —
	// the findings-only Pass 1 plus one call per task chunk — so it is billed
	// once per call. Plan text has the same property but is deliberately left
	// unmultiplied: payload_bytes means "the plan payload the caller
	// submitted", and scaling it would make rows incomparable with the ones
	// already recorded. Only the paths below that actually render a review use this;
	// the too-large / no-headings early exits never chose a chunking, so
	// they keep the plain figure.
	//
	// KNOWN INACCURACY, deliberately not fixed: this bills the PLANNED number
	// of reviewer calls. A round that truncates on Pass 1 made one call, not
	// three, so its stats row over-reports attachment traffic. Correcting it
	// needs an actual-calls count threaded out of reviewPlanSingle,
	// reviewPlanChunked AND reviewOnePlanChunk — three signatures and every
	// return statement in them, including the schema-retry attempts — which
	// is more API distortion than an opt-in stats edge case is worth. Rows
	// with partial=true should be read as an upper bound on attachment bytes.
	contextPayloadBytes := contextBytes * rendered.reviewerCalls()
	// The pass cache serves callers that name no run. A round on a known run
	// never reads or writes it: the run itself holds what an unchanged plan
	// needs, for as long as the run lives.
	var cacheKey [32]byte
	cached, cachedModelUsed, cacheHit := verdict.PlanResult{}, "", false
	if round.RunID == "" {
		cacheKey = planPassCacheKey(planText, projectKnowledge, args.Mode, model.String(), maxTokens, args.MaxTokensOverride, rendered, repoRoot)
		cached, cachedModelUsed, cacheHit = h.planCache().lookup(cacheKey, planSrc.String())
		cacheHit = cacheHit && h.cachedRunHoldsPlan(&cached, round)
	}
	if cacheHit {
		// Deprecation is a property of THIS call's input (plan_text vs.
		// plan_path), not of the cached plan content, so it is applied here
		// rather than stored on the entry — a plan_path call must not
		// inherit a deprecation finding left by an earlier plan_text call
		// (or vice versa) that happened to produce the same cache key.
		// lookup() already recomputed SummaryBlock (with THIS call's
		// provenance, never the stored entry's) without the deprecation
		// finding; recompute it again now that the finding may have been
		// added, so SummaryBlock's count/list stays consistent with
		// PlanFindings.
		//
		// The repo_root advisory rides the same rails for the same reason:
		// it describes THIS call's repo_root argument, not the cached plan
		// content, and an unusable repo_root resolves to repoRoot == "",
		// which is exactly the cache key a call that omitted repo_root
		// produces — so the entry really can be shared between the two.
		//
		// finish() ONLY — no applyPreLadder, and above all no verdict ladder:
		// the entry was finalized before it was stored, with its unverifiable
		// claims already moved to the checklist, so re-running the ladder on a
		// cached entry would empty that checklist. See
		// planCallContext for the three call orders and for the two
		// divergences (no server-side plan checks, no store) this path keeps on
		// purpose.
		cachedCall := planCallContext{
			PlanRuns:           h.deps.PlanRuns,
			PlanLedger:         h.deps.PlanLedger,
			OnHeader:           h.onPlanRunHeader,
			Round:              round,
			Source:             planSrc.String(),
			ModelUsed:          cachedModelUsed,
			ReviewMS:           0,
			UsedPlanText:       args.PlanText != "",
			RepoRootUnusable:   repoRootUnusable,
			ContextFiles:       contextSources(contextFiles),
			Tasks:              tasks,
			MalformedRulingIDs: malformedRulingIDs,
			PlanKind:           planKind,
			UnknownPlanKind:    unknownPlanKind,
			BoundaryRules:      boundaryRules,
		}
		cachedCall.finish(&cached)
		cachedMeta := cachedCall.meta()
		// The cache key uses the configured model ref. cachedModelUsed is the
		// provider-reported model from the original review being reused.
		h.recordStat(statParams{
			tool:           "validate_plan",
			verdict:        string(cached.PlanVerdict),
			findings:       planFindings(cached),
			modelUsed:      cachedModelUsed,
			reviewMS:       0,
			partial:        cached.Partial,
			cached:         true,
			checklistItems: len(cached.CodebaseReferenceChecklist),
			tasksCarried:   tasksTotal,
			// contextBytes, NOT contextPayloadBytes: a cache hit makes no
			// reviewer call at all, so it sends the attached set zero times.
			// Multiplying by reviewerCalls() here billed a 3-call chunked
			// round's worth of attachment traffic for a round that sent none.
			payloadBytes:    planBytes + pkBytes + specBytes + contextBytes,
			tasksTotal:      tasksTotal,
			tasksWithHeader: tasksWithHeader,
		})
		logOutcome, logVerdict = "cache_hit", cached.PlanVerdict
		return planEnvelopeResultFinalized(cached, cachedMeta)
	}

	var pr verdict.PlanResult
	var modelUsed string
	var ms int64
	var partialRaw []byte
	switch {
	case round.RunID != "":
		pr, modelUsed, ms, partialRaw, err = h.reviewPlanRound(ctx, model, rendered, round, maxTokens)
	case rendered.Single != nil:
		pr, modelUsed, ms, partialRaw, err = h.reviewPlanSingle(ctx, model, *rendered.Single, maxTokens)
	default:
		pr, modelUsed, ms, partialRaw, err = h.reviewPlanChunked(ctx, model, rendered, maxTokens)
	}
	// `pr` carries any partial state already collected before the truncation
	// point — for the chunked path that means Pass-1 plan_findings plus any
	// cleanly-closed Pass-2 chunk task results. Threading it through as
	// `prior` ensures those aren't dropped if the truncating chunk's bytes
	// yield further recovery.
	// Computed BEFORE the truncation handler so the truncation path can carry
	// it too: this check and checkTaskGraph need no reviewer and cannot be
	// truncated, so a truncated response must not drop a finding the server
	// knows for certain.
	fileConsistency := checkFileConsistency(tasks, repoRoot)
	// herr, not retErr: retErr is this function's NAMED return, read by the
	// deferred exit logger. Shadowing it here would still work (the return
	// statement assigns through), but the name would mean two different
	// things in one function.
	//
	// call is built ONCE and used by BOTH exits below — the truncation
	// recovery inside handlePlanReviewErr and the fresh-review tail after it.
	// That shared construction is the point: a tail assembled separately for
	// the recovery path can silently lack one of this one's steps. See
	// planCallContext.
	call := planCallContext{
		PlanRuns:           h.deps.PlanRuns,
		PlanLedger:         h.deps.PlanLedger,
		OnHeader:           h.onPlanRunHeader,
		Round:              round,
		Source:             planSrc.String(),
		ModelUsed:          modelUsed,
		ReviewMS:           ms,
		UsedPlanText:       args.PlanText != "",
		RepoRootUnusable:   repoRootUnusable,
		Clamp:              clamp,
		ContextFiles:       contextSources(contextFiles),
		FileConsistency:    fileConsistency,
		TaskGraph:          checkTaskGraph(tasks),
		Tasks:              tasks,
		Rulings:            rulings,
		VerifiedReferences: verifiedRefs,
		MalformedRulingIDs: malformedRulingIDs,
		PlanKind:           planKind,
		UnknownPlanKind:    unknownPlanKind,
		BoundaryRules:      boundaryRules,
	}
	if r, p, handled, herr := h.handlePlanReviewErr(planReviewErrInputs{
		Err:        err,
		Model:      model,
		PartialRaw: partialRaw,
		Prior:      pr,
		Call:       call,
	}); handled {
		if herr == nil {
			h.recordStat(statParams{
				tool:            "validate_plan",
				verdict:         string(p.PlanVerdict),
				findings:        planFindings(p),
				modelUsed:       model.String(),
				reviewMS:        ms,
				partial:         p.Partial,
				payloadBytes:    planBytes + pkBytes + specBytes + contextPayloadBytes,
				tasksTotal:      tasksTotal,
				tasksWithHeader: tasksWithHeader,
				checklistItems:  len(p.CodebaseReferenceChecklist),
				// Zero for a call that revises no run: it carries nothing.
				tasksCarried: round.tasksCarried(),
			})
			logOutcome, logVerdict = "truncated", p.PlanVerdict
		} else {
			logOutcome = "review_error"
		}
		return r, p, herr
	}
	// The run keeps the reviewer's output as it is here, before any ruling,
	// verified reference or ladder touches it, so a later round can apply its
	// own rulings to the tasks it carries.
	review := round.review(pr, tasks, modelUsed)
	raw := clonePlanResult(pr)
	call.applyPreLadder(&pr)
	// finalizePlanVerdict (not finalizePlanResult) here: it runs the
	// normalize/calibrate/FinalizePlanVerdict ladder without touching
	// SummaryBlock, so the PlanRunID assignment and the per-call advisories
	// below can all land before SummaryBlock is computed once. The ladder
	// stays at the call site rather than inside a planCallContext method
	// because the cache-hit path must NOT run it; see planCallContext.
	finalizePlanVerdict(&pr, tasks)
	pr.NextAction = call.carriedNextAction(pr, raw)
	pr.ReviewScope = round.scope()
	// The run is settled BEFORE store, so the cached entry carries the
	// plan_run_id and a later cache hit reuses this run instead of minting a
	// second one for the same plan. finish()'s own mint below is guarded on
	// PlanRunID == "" and is therefore a no-op here.
	call.settlePlanRun(&pr, review)
	if round.RunID == "" {
		// Cache the result WITHOUT the per-call advisories: the deprecation
		// notice, the repo_root advisory and the plan_run_id advisory are
		// properties of which arguments THIS call used, not of the plan
		// content, so a plan_text call and a plan_path call with
		// byte-identical content share one cache entry. finish() applies them
		// per call, after the entry is stored.
		h.planCache().store(cacheKey, pr, modelUsed)
	}
	call.finish(&pr)
	meta := call.meta()
	h.recordStat(statParams{
		tool:            "validate_plan",
		verdict:         string(pr.PlanVerdict),
		findings:        planFindings(pr),
		modelUsed:       modelUsed,
		reviewMS:        ms,
		partial:         pr.Partial,
		payloadBytes:    planBytes + pkBytes + specBytes + contextPayloadBytes,
		tasksTotal:      tasksTotal,
		tasksWithHeader: tasksWithHeader,
		checklistItems:  len(pr.CodebaseReferenceChecklist),
		tasksCarried:    pr.ReviewScope.TasksCarried,
	})
	if rendered.reviewerCalls() == 0 {
		logOutcome = "unchanged"
	}
	logVerdict = pr.PlanVerdict
	return planEnvelopeResultFinalized(pr, meta)
}

// cachedRunHoldsPlan reports whether a pass-cache entry may answer this call,
// and sets the entry's review scope for it: the call reviewed nothing and
// carried every task. An entry is refused when a later round revised its run
// to a different plan text, or reviewed it under other inputs: the id would
// then name a review this call did not ask for.
func (h *handlers) cachedRunHoldsPlan(cached *verdict.PlanResult, round planRound) bool {
	stored, revision, ok := h.deps.PlanRuns.Review(cached.PlanRunID)
	if review, _ := stored.(*planReview); ok && review != nil &&
		(review.PlanKey != round.planKey || review.InputsKey != round.inputsKey) {
		return false
	}
	cached.ReviewScope = &verdict.PlanReviewScope{
		Revision:      max(revision, 1),
		TasksCarried:  len(round.carried),
		TasksReviewed: 0,
	}
	return true
}

type renderedPlanChunk struct {
	Tasks  []planparser.RawTask
	Prompt prompts.Output
}

type renderedPlanReview struct {
	Single       *prompts.Output
	FindingsOnly *prompts.Output
	Chunks       []renderedPlanChunk
}

// reviewerCalls is how many provider calls this render costs: one for a
// single-call plan, or the findings-only Pass 1 plus one per task chunk.
// Used to bill the attached set correctly in stats — the whole attachment
// payload is re-sent on EVERY call of a chunked round, so counting it once
// under-reported a 3-call round's attachment traffic by 3x.
func (r renderedPlanReview) reviewerCalls() int {
	if r.Single != nil {
		return 1
	}
	n := len(r.Chunks)
	if r.FindingsOnly != nil {
		n++
	}
	return n
}

func (r renderedPlanReview) cachePrompts() []planCachePrompt {
	toPrompt := func(o prompts.Output) planCachePrompt {
		return planCachePrompt{System: o.System, UserPrefix: o.UserPrefix, UserSuffix: o.UserSuffix}
	}
	if r.Single != nil {
		return []planCachePrompt{toPrompt(*r.Single)}
	}
	out := make([]planCachePrompt, 0, 1+len(r.Chunks))
	if r.FindingsOnly != nil {
		out = append(out, toPrompt(*r.FindingsOnly))
	}
	for _, chunk := range r.Chunks {
		out = append(out, toPrompt(chunk.Prompt))
	}
	return out
}

// renderPlanReviewInputs bundles the inputs to renderPlanReview. Carrying
// these on a struct keeps the helper signature narrow (1 arg vs. 5) and
// matches CodeScene's "max arguments = 4" code-health threshold; mirrors
// the planReviewErrInputs pattern at review_error.go.
type renderPlanReviewInputs struct {
	PlanText                     string
	ProjectKnowledge             string
	Tasks                        []planparser.RawTask
	ChunkSize                    int
	Mode                         string
	ContextFiles                 []prompts.ContextFile
	ControllerRulings            []session.Ruling
	ControllerVerifiedReferences []string
	PlanKind                     string
	BoundaryRules                []string
	// SpecPath and SpecText go to the prompts that review the plan as a
	// whole, never to a chunk prompt.
	SpecPath string
	SpecText string
}

// resolveSpec reads the spec a plan implements. A spec over the plan cap
// alone returns no text and no error but its size in the source, which the
// caller's payload check then turns into the too-large response.
func (h *handlers) resolveSpec(path string) (string, fileSource, error) {
	text, src, err := resolveFileInput(path, h.deps.Cfg.PlanRoots, h.deps.Cfg.SecretGate, h.deps.Cfg.PlanMaxPayloadBytes)
	if errors.Is(err, errTooLarge) {
		return "", src, nil
	}
	if err != nil {
		return "", src, fmt.Errorf("spec_path: %w", err)
	}
	if strings.TrimSpace(text) == "" {
		return "", src, errors.New("spec_path: file is empty")
	}
	return text, src, nil
}

// tierTasks lists the tasks declared on a tier below frontier.
func tierTasks(tasks []planparser.RawTask) []prompts.TierTask {
	var out []prompts.TierTask
	for _, t := range tasks {
		if t.Tier == planparser.TierCheap || t.Tier == planparser.TierStandard {
			out = append(out, prompts.TierTask{Title: t.Title, Tier: t.Tier})
		}
	}
	return out
}

// experimentTitles names the plan's experiment tasks, for the single-call
// plan prompt.
func experimentTitles(tasks []planparser.RawTask) []string {
	var out []string
	for _, t := range tasks {
		if t.Kind == planparser.TaskKindExperiment {
			out = append(out, t.Title)
		}
	}
	return out
}

func renderPlanReview(in renderPlanReviewInputs) (renderedPlanReview, error) {
	// One nonce for the whole review, derived once here rather than left to
	// each Render* call: the chunked path below issues a findings-only call
	// plus one call per chunk, all sharing in.ContextFiles. Because the
	// nonce is DETERMINISTIC (prompts.DeriveContextFilesNonce), each of
	// those calls would arrive at the identical value on its own — deriving
	// it once up front and passing it explicitly just avoids repeating the
	// derivation per chunk, and keeps the byte-identical-UserPrefix
	// invariant (required for the provider-side prompt cache, see
	// prompts.PlanChunkInput.ContextFilesNonce) obvious rather than
	// incidental. Determinism ALSO matters one call up: mcpsrv's own
	// plan-pass cache (planPassCacheKey) hashes the rendered prompt text, so
	// a nonce that varied per render would make every validate_plan call
	// carrying context_paths a permanent cache miss.
	var contextFilesNonce string
	if len(in.ContextFiles) > 0 {
		nonce, err := prompts.DeriveContextFilesNonce(in.ContextFiles)
		if err != nil {
			return renderedPlanReview{}, fmt.Errorf("derive context files nonce: %w", err)
		}
		contextFilesNonce = nonce
	}
	if len(in.Tasks) <= in.ChunkSize {
		rendered, err := prompts.RenderPlan(prompts.PlanInput{
			PlanText:                     in.PlanText,
			ProjectKnowledge:             in.ProjectKnowledge,
			Mode:                         in.Mode,
			ContextFiles:                 in.ContextFiles,
			ContextFilesNonce:            contextFilesNonce,
			ControllerRulings:            in.ControllerRulings,
			ControllerVerifiedReferences: in.ControllerVerifiedReferences,
			PlanKind:                     in.PlanKind,
			BoundaryRules:                in.BoundaryRules,
			ExperimentTitles:             experimentTitles(in.Tasks),
			TierTasks:                    tierTasks(in.Tasks),
			SpecPath:                     in.SpecPath,
			SpecText:                     in.SpecText,
		})
		if err != nil {
			return renderedPlanReview{}, fmt.Errorf("render plan prompt: %w", err)
		}
		return renderedPlanReview{Single: &rendered}, nil
	}
	if in.ChunkSize <= 0 {
		return renderedPlanReview{}, fmt.Errorf("renderPlanReview: chunkSize must be positive, got %d", in.ChunkSize)
	}
	findingsOnly, err := prompts.RenderPlanFindingsOnly(prompts.PlanInput{
		PlanText:                     in.PlanText,
		ProjectKnowledge:             in.ProjectKnowledge,
		Mode:                         in.Mode,
		ContextFiles:                 in.ContextFiles,
		ContextFilesNonce:            contextFilesNonce,
		ControllerRulings:            in.ControllerRulings,
		ControllerVerifiedReferences: in.ControllerVerifiedReferences,
		PlanKind:                     in.PlanKind,
		BoundaryRules:                in.BoundaryRules,
		SpecPath:                     in.SpecPath,
		SpecText:                     in.SpecText,
	})
	if err != nil {
		return renderedPlanReview{}, fmt.Errorf("render plan_findings_only: %w", err)
	}
	rendered := renderedPlanReview{FindingsOnly: &findingsOnly}
	for i := 0; i < len(in.Tasks); i += in.ChunkSize {
		end := i + in.ChunkSize
		if end > len(in.Tasks) {
			end = len(in.Tasks)
		}
		chunkTasks := in.Tasks[i:end]
		chunkPrompt, err := prompts.RenderPlanTasksChunk(prompts.PlanChunkInput{
			PlanText:                     in.PlanText,
			ProjectKnowledge:             in.ProjectKnowledge,
			ChunkTasks:                   chunkTasks,
			Mode:                         in.Mode,
			ContextFiles:                 in.ContextFiles,
			ContextFilesNonce:            contextFilesNonce,
			ControllerRulings:            in.ControllerRulings,
			ControllerVerifiedReferences: in.ControllerVerifiedReferences,
			PlanKind:                     in.PlanKind,
			BoundaryRules:                in.BoundaryRules,
			TierTasks:                    tierTasks(chunkTasks),
		})
		if err != nil {
			return renderedPlanReview{}, fmt.Errorf("render plan_tasks_chunk: %w", err)
		}
		rendered.Chunks = append(rendered.Chunks, renderedPlanChunk{Tasks: chunkTasks, Prompt: chunkPrompt})
	}
	return rendered, nil
}

// reviewPlanSingle runs one reviewer call for the entire plan — the
// behavior used today for plans whose task count is at or below
// h.deps.Cfg.PlanTasksPerChunk.
// On ErrResponseTruncated, the returned []byte carries the partial response
// bytes (possibly empty if the provider returned none) so the caller can
// attempt partial-findings recovery via recoverPartialPlanFindings.
func (h *handlers) reviewPlanSingle(ctx context.Context, model config.ModelRef, rendered prompts.Output, maxTokens int) (verdict.PlanResult, string, int64, []byte, error) {
	rv, err := h.deps.Reviews.Get(model.Provider)
	if err != nil {
		return verdict.PlanResult{}, "", 0, nil, err
	}
	start := time.Now()
	req := providers.Request{
		Model:      model.Model,
		System:     rendered.System,
		User:       rendered.User,
		MaxTokens:  maxTokens,
		JSONSchema: verdict.PlanSchema(),
	}
	resp, err := rv.Review(ctx, req)
	if err != nil {
		if errors.Is(err, providers.ErrResponseTruncated) {
			return verdict.PlanResult{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
		}
		return verdict.PlanResult{}, "", 0, nil, err
	}
	r, err := verdict.ParsePlan(resp.RawJSON)
	if err != nil {
		// One retry with explicit reminder.
		req.User = rendered.User + "\n\n" + verdict.RetryHint()
		resp, err = rv.Review(ctx, req)
		if err != nil {
			if errors.Is(err, providers.ErrResponseTruncated) {
				return verdict.PlanResult{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
			}
			return verdict.PlanResult{}, "", 0, nil, err
		}
		r, err = verdict.ParsePlan(resp.RawJSON)
		if err != nil {
			return verdict.PlanResult{}, "", 0, nil, fmt.Errorf("plan provider response failed schema after retry: %w", err)
		}
	}
	modelUsed := model.Provider + ":" + resp.Model
	if resp.Model == "" {
		modelUsed = model.String()
	}
	return r, modelUsed, time.Since(start).Milliseconds(), nil, nil
}

// parsedTaskIndexes maps each reviewer task result to the index of the parsed
// plan task it reports on, or -1 when that cannot be told. The decision is
// made per result, so one drifted title only affects its own result rather
// than re-keying every result in the response.
//
// Result i maps by position when its task_title names the parsed task at
// position i (compared as validateChunkIdentity compares them). That is the
// chunked path's shape for a complete chunk, where validateChunkIdentity has
// checked titles and order but not task_index, so a chunk-local task_index
// survives and would otherwise name a task from the first chunk. A merged,
// partially-recovered response can mix complete chunks (title-aligned) with a
// truncation-recovered tail (title drifted, e.g. a restated heading) in one
// list; each result is judged on its own title, not the list's.
//
// A result whose title does not match its position instead maps by its
// de-based TaskIndex. The reviewer is prompted to emit a 1-based TaskIndex,
// but plan_schema.json accepts minimum:0 and some reviewers (and the
// parser_partial fixtures) emit 0-based: any result with TaskIndex 0 makes
// every index in the response 0-based. An index out of range after de-basing
// maps to -1 rather than to a guess.
func parsedTaskIndexes(results []verdict.PlanTaskResult, tasks []planparser.RawTask) []int {
	base := 1
	for _, t := range results {
		if t.TaskIndex == 0 {
			base = 0
			break
		}
	}
	out := make([]int, len(results))
	for i, r := range results {
		if i < len(tasks) && normalizeTaskTitle(r.TaskTitle) == normalizeTaskTitle(tasks[i].Title) {
			out[i] = i
			continue
		}
		idx := r.TaskIndex - base
		if idx < 0 || idx >= len(tasks) {
			idx = -1
		}
		out[i] = idx
	}
	return out
}

// populateNormativeTestBodies fills in pr.Tasks[i].NormativeTestBodies from
// the body of the parsed task the result reports on (see parsedTaskIndexes).
// A result that names no parsed task gets no extraction.
func populateNormativeTestBodies(pr *verdict.PlanResult, tasks []planparser.RawTask) {
	populateNormativeTestBodiesAt(pr, tasks, parsedTaskIndexes(pr.Tasks, tasks))
}

// populateNormativeTestBodiesAt is populateNormativeTestBodies for a caller
// that already knows which parsed task each result reports on: parsedIdx
// holds, per result, the task's index in tasks, or -1.
func populateNormativeTestBodiesAt(pr *verdict.PlanResult, tasks []planparser.RawTask, parsedIdx []int) {
	for i, idx := range parsedIdx {
		if idx < 0 {
			continue
		}
		pr.Tasks[i].NormativeTestBodies = planparser.ExtractNormativeTestBodies(tasks[idx].Body)
	}
}

func noHeadingsPlanResult() verdict.PlanResult {
	return verdict.PlanResult{
		PlanVerdict: verdict.VerdictFail,
		PlanFindings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryOther,
			Criterion:  "structure",
			Evidence:   "no `### Task N:` headings detected",
			Suggestion: "use `### Task N: Title` for each task; this tool expects numbered tasks",
		}},
		Tasks:      []verdict.PlanTaskResult{},
		NextAction: "Add `### Task N: Title` headings for each task and re-run validate_plan.",
	}
}

// tooLargePlanResult builds the rejection PlanResult for a cumulative
// payload-too-large hit on (plan content, from either plan_text or plan_path,
// + project_knowledge). total and the cap comparison deliberately exclude
// contextBytes — context_paths has its own separate budget enforced by
// resolveContextPaths/contextTooLargePlanResult — but contextBytes is still
// named in the evidence string so the caller can see the full cost picture
// even when it isn't what tripped this particular cap. Critical so the
// ladder derives fail from one critical, matching the explicit Verdict: fail.
func tooLargePlanResult(total, planBytes, pkBytes, contextBytes, limit int) verdict.PlanResult {
	return tooLargePlanResultWithSpec(total, planBytes, pkBytes, 0, contextBytes, limit)
}

// tooLargePlanResultWithSpec is tooLargePlanResult for a call that also
// carries a spec; the text names the spec only when there is one.
func tooLargePlanResultWithSpec(total, planBytes, pkBytes, specBytes, contextBytes, limit int) verdict.PlanResult {
	spec := ""
	suggestion := "Split the plan into smaller chunks or pass a unified diff."
	nextAction := "Reduce plan size and retry."
	if specBytes > 0 {
		spec = fmt.Sprintf(", spec: %d", specBytes)
		suggestion = "Split the plan into smaller chunks, shorten the spec, or omit spec_path."
		nextAction = "Reduce plan or spec size and retry."
	}
	return verdict.PlanResult{
		PlanVerdict: verdict.VerdictFail,
		PlanFindings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryTooLarge,
			Criterion:  "payload",
			Evidence:   fmt.Sprintf("payload %d bytes > cap %d (plan: %d, project_knowledge: %d%s, context_paths: %d)", total, limit, planBytes, pkBytes, spec, contextBytes),
			Suggestion: suggestion,
		}},
		Tasks:      []verdict.PlanTaskResult{},
		NextAction: nextAction,
	}
}

// contextTooLargePlanResult renders a context_paths cap breach as the same
// too-large envelope shape as an oversized plan, but with the attachment's
// own message — which names the offending file (or the running total) and
// the env var that governs it. A cap breach is content-too-large, so it is
// an envelope; a bad path is bad input, so it stays a transport error.
// See design §3.3.
func contextTooLargePlanResult(err *contextTooLargeError) verdict.PlanResult {
	return verdict.PlanResult{
		PlanVerdict: verdict.VerdictFail,
		PlanFindings: []verdict.Finding{{
			Severity:   verdict.SeverityCritical,
			Category:   verdict.CategoryTooLarge,
			Criterion:  "context_paths",
			Evidence:   err.Error(),
			Suggestion: "Attach fewer or smaller files, or raise the named cap.",
		}},
		Tasks:      []verdict.PlanTaskResult{},
		NextAction: "Reduce the attached file set and retry.",
	}
}

// planEnvelopeResult marshals the PlanResult into a CallToolResult (mirrors envelopeResult).
//
// Two universal post-processing steps run here so every exit path — happy,
// partial-recovery, legacy-truncation, too-large, no-headings — gets them
// for free:
//
//  1. finalizePlanResult runs unverifiable-claim rollup,
//     unverifiable-only calibration, and FinalizePlanVerdict (per-task +
//     plan-level severity ladder + noise_cluster + plan-quality sanity).
//  2. SummaryBlock is populated with the rendered paste-ready text block.
func planEnvelopeResult(pr verdict.PlanResult, meta planSummaryMeta, tasks []planparser.RawTask) (*mcp.CallToolResult, verdict.PlanResult, error) {
	return planEnvelopeResultFinalized(finalizePlanResult(pr, meta, tasks), meta)
}

// finalizePlanVerdict runs the plan verdict ladder without touching
// SummaryBlock, so ValidatePlan's fresh-review path can settle PlanRunID and
// the per-call advisories before computing formatPlanSummary once. tasks is
// the parsed plan the reviewer was shown, used to resolve each result to its
// real position for the checklist label (see stripTaskUnverifiableFindings);
// pass nil when there is no parsed plan (a synthetic error result, e.g.
// too-large or no-headings), which falls back to the merged-list position.
//
// Order is load-bearing:
//  1. strip task-level unverifiable_codebase_claim findings, keeping their
//     checklist lines;
//  2. calibrate for the unverifiable-only case, told whether anything was
//     stripped;
//  3. FinalizePlanVerdict (per-task and plan-level severity ladder,
//     noise_cluster, ApplyPlanQualitySanity);
//  4. set the checklist field from the stripped lines. It is not a finding,
//     so the ladder never sees it.
//
// It must run once per result: a second run finds nothing left to strip and
// would replace the checklist with an empty one.
func finalizePlanVerdict(pr *verdict.PlanResult, tasks []planparser.RawTask) {
	finalizePlanVerdictAt(pr, tasks, parsedTaskIndexes(pr.Tasks, tasks))
}

// finalizePlanVerdictAt is finalizePlanVerdict for a caller that already
// knows which parsed task each result reports on: parsedIdx holds, per
// result, the task's index in tasks, or -1.
func finalizePlanVerdictAt(pr *verdict.PlanResult, tasks []planparser.RawTask, parsedIdx []int) {
	lines := stripTaskUnverifiableFindings(pr, tasks, parsedIdx)
	calibratePlanVerdictForUnverifiableOnly(pr, len(lines) > 0)
	verdict.FinalizePlanVerdict(pr)
	pr.CodebaseReferenceChecklist = lines
}

func finalizePlanResult(pr verdict.PlanResult, meta planSummaryMeta, tasks []planparser.RawTask) verdict.PlanResult {
	finalizePlanVerdict(&pr, tasks)
	assignPlanIDs(&pr, nil)
	pr.SummaryBlock = formatPlanSummary(pr, meta)
	return pr
}

func planEnvelopeResultFinalized(pr verdict.PlanResult, meta planSummaryMeta) (*mcp.CallToolResult, verdict.PlanResult, error) {
	body, err := json.MarshalIndent(struct {
		verdict.PlanResult
		ModelUsed string `json:"model_used"`
		ReviewMS  int64  `json:"review_ms"`
	}{pr, meta.ModelUsed, meta.ReviewMS}, "", "  ")
	if err != nil {
		return nil, verdict.PlanResult{}, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(body)}},
	}, pr, nil
}

// reviewPlanChunked runs Pass 1 (plan-findings-only) plus one per-chunk call
// per ceil(len(tasks)/chunkSize) batches of tasks. Each per-chunk call carries
// the full plan as context but instructs the reviewer to emit results only for
// the tasks in the chunk. Results merge into a PlanResult identical in shape
// to the single-call path.
//
// On ErrResponseTruncated, the returned []byte carries the partial response
// bytes from the FIRST call that truncated. This is best-effort: if Pass 1
// truncates, the bytes can yield a plan_findings list; if a per-chunk Pass
// 2..K+1 truncates, the bytes can yield a partial tasks[] list for that
// chunk only. The chunked path does not aggregate partial bytes across
// multiple successful calls.
func (h *handlers) reviewPlanChunked(
	ctx context.Context,
	model config.ModelRef,
	rendered renderedPlanReview,
	maxTokens int,
) (verdict.PlanResult, string, int64, []byte, error) {
	if rendered.FindingsOnly == nil {
		return verdict.PlanResult{}, "", 0, nil, errors.New("reviewPlanChunked: missing plan_findings_only prompt")
	}
	rv, err := h.deps.Reviews.Get(model.Provider)
	if err != nil {
		return verdict.PlanResult{}, "", 0, nil, err
	}

	pf, modelUsed, totalMs, partialRaw, err := reviewPlanFindingsPass(ctx, rv, model, *rendered.FindingsOnly, maxTokens)
	if err != nil {
		return verdict.PlanResult{}, "", totalMs, partialRaw, err
	}
	result := verdict.PlanResult{
		PlanVerdict:  pf.PlanVerdict,
		PlanFindings: pf.PlanFindings,
		NextAction:   pf.NextAction,
		PlanQuality:  pf.PlanQuality,
		Tasks:        make([]verdict.PlanTaskResult, 0),
	}

	reviewed, ms, partialRaw, err := h.reviewPlanChunks(ctx, rv, model, rendered.Chunks, maxTokens)
	totalMs += ms
	result.Tasks = append(result.Tasks, reviewed...)
	if err != nil {
		if errors.Is(err, providers.ErrResponseTruncated) {
			// Return the partially-built result (Pass-1 plan_findings plus any
			// complete chunk task results accumulated so far) so the caller
			// can merge it with anything recoverable from the truncating
			// chunk's partial bytes.
			return result, modelUsed, totalMs, partialRaw, err
		}
		return verdict.PlanResult{}, "", 0, nil, err
	}
	return result, modelUsed, totalMs, nil, nil
}

// reviewPlanFindingsPass runs the plan-findings-only reviewer call, with one
// retry when the response fails its schema. On ErrResponseTruncated the
// returned []byte carries the partial response bytes and the elapsed time is
// reported; any other error returns zero values.
//
// The request carries no CachePrefix. Anthropic keys a cache entry on the
// full request prefix — tools, then system, then the cached message content —
// and this call's tools block is verdict.PlanFindingsOnlySchema(), while every
// chunk call sends verdict.TasksOnlySchema(). An entry written here could
// never be read by a chunk call: it would pay the cache-write premium for no
// reads. The first chunk call (reviewOnePlanChunk) writes the shared prefix.
func reviewPlanFindingsPass(
	ctx context.Context,
	rv providers.Reviewer,
	model config.ModelRef,
	rendered prompts.Output,
	maxTokens int,
) (verdict.PlanFindingsOnly, string, int64, []byte, error) {
	req := providers.Request{
		Model:      model.Model,
		System:     rendered.System,
		User:       rendered.User,
		MaxTokens:  maxTokens,
		JSONSchema: verdict.PlanFindingsOnlySchema(),
	}
	start := time.Now()
	resp, err := rv.Review(ctx, req)
	if err != nil {
		if errors.Is(err, providers.ErrResponseTruncated) {
			return verdict.PlanFindingsOnly{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
		}
		return verdict.PlanFindingsOnly{}, "", 0, nil, err
	}
	pf, err := verdict.ParsePlanFindingsOnly(resp.RawJSON)
	if err != nil {
		req.User = rendered.User + "\n\n" + verdict.RetryHint()
		resp, err = rv.Review(ctx, req)
		if err != nil {
			if errors.Is(err, providers.ErrResponseTruncated) {
				return verdict.PlanFindingsOnly{}, "", time.Since(start).Milliseconds(), resp.RawJSON, err
			}
			return verdict.PlanFindingsOnly{}, "", 0, nil, err
		}
		pf, err = verdict.ParsePlanFindingsOnly(resp.RawJSON)
		if err != nil {
			return verdict.PlanFindingsOnly{}, "", 0, nil, fmt.Errorf("plan_findings_only failed schema after retry: %w", err)
		}
	}
	modelUsed := model.Provider + ":" + resp.Model
	if resp.Model == "" {
		modelUsed = model.String()
	}
	return pf, modelUsed, time.Since(start).Milliseconds(), nil, nil
}

// reviewPlanChunks runs one reviewer call per chunk, in order, and returns the
// task results of every chunk that completed. On an error the results so far
// are still returned, with the time spent; on ErrResponseTruncated the
// returned []byte carries the truncating chunk's partial response bytes.
func (h *handlers) reviewPlanChunks(
	ctx context.Context,
	rv providers.Reviewer,
	model config.ModelRef,
	chunks []renderedPlanChunk,
	maxTokens int,
) ([]verdict.PlanTaskResult, int64, []byte, error) {
	var tasks []verdict.PlanTaskResult
	var totalMs int64
	expected := 0
	for _, chunk := range chunks {
		chunkResult, ms, partialRaw, err := h.reviewOnePlanChunk(ctx, rv, model, chunk.Prompt, chunk.Tasks, maxTokens)
		totalMs += ms
		if err != nil {
			return tasks, totalMs, partialRaw, err
		}
		tasks = append(tasks, chunkResult.Tasks...)
		expected += len(chunk.Tasks)
	}
	if len(tasks) != expected {
		return nil, totalMs, nil, fmt.Errorf("chunked plan review returned %d task results, expected %d", len(tasks), expected)
	}
	return tasks, totalMs, nil, nil
}

// reviewOnePlanChunk runs one per-chunk reviewer call with identity validation
// and the existing schema-retry-once pattern.
//
// On ErrResponseTruncated, the returned []byte carries the partial response
// bytes from whichever attempt truncated (first or retry) so the caller can
// attempt partial-findings recovery. Non-truncation errors return a nil
// []byte and are wrapped in the usual "plan_tasks_chunk failed after retry"
// message.
func (h *handlers) reviewOnePlanChunk(
	ctx context.Context,
	rv providers.Reviewer,
	model config.ModelRef,
	rendered prompts.Output,
	chunkTasks []planparser.RawTask,
	maxTokens int,
) (verdict.TasksOnly, int64, []byte, error) {
	// CachePrefix is set once here, outside the attempt closure below. Pass 1
	// (reviewPlanChunked) deliberately sends no breakpoint of its own — its
	// tools block differs from this one, so its entry could never be read
	// here — which makes THIS the first call to actually write the shared
	// head to the cache: chunk 1 pays the ~1.25x write, chunks 2+ read it
	// back at ~0.1x input price instead of re-billing the whole plan. The
	// values passed to attempt() are the SUFFIX only — never the full
	// rendered.User — or the prefix would be duplicated into the body and
	// the cache would never match.
	req := providers.Request{
		Model:       model.Model,
		System:      rendered.System,
		CachePrefix: rendered.UserPrefix,
		MaxTokens:   maxTokens,
		JSONSchema:  verdict.TasksOnlySchema(),
	}

	// attempt mutates req.User in place; each call overwrites it before
	// Review, so the retry sees the hint-augmented body cleanly. On
	// ErrResponseTruncated, the returned []byte carries resp.RawJSON.
	attempt := func(user string) (verdict.TasksOnly, int64, []byte, error) {
		req.User = user
		start := time.Now()
		resp, err := rv.Review(ctx, req)
		if err != nil {
			if errors.Is(err, providers.ErrResponseTruncated) {
				return verdict.TasksOnly{}, time.Since(start).Milliseconds(), resp.RawJSON, err
			}
			return verdict.TasksOnly{}, 0, nil, err
		}
		ms := time.Since(start).Milliseconds()
		parsed, err := verdict.ParseTasksOnly(resp.RawJSON)
		if err != nil {
			return verdict.TasksOnly{}, ms, nil, err
		}
		if err := validateChunkIdentity(parsed, chunkTasks); err != nil {
			return verdict.TasksOnly{}, ms, nil, err
		}
		return parsed, ms, nil, nil
	}

	parsed, ms, partialRaw, err := attempt(rendered.UserSuffix)
	if err == nil {
		return parsed, ms, nil, nil
	}
	// Truncation on the first attempt: surface partial bytes immediately
	// rather than retry — the retry would just be cut off the same way.
	if errors.Is(err, providers.ErrResponseTruncated) {
		return verdict.TasksOnly{}, ms, partialRaw, err
	}
	// Schema or identity failure → retry once with hint.
	parsed2, ms2, partialRaw2, err2 := attempt(rendered.UserSuffix + "\n\n" + verdict.RetryHint())
	if err2 != nil {
		if errors.Is(err2, providers.ErrResponseTruncated) {
			return verdict.TasksOnly{}, ms + ms2, partialRaw2, err2
		}
		return verdict.TasksOnly{}, ms + ms2, nil, fmt.Errorf("plan_tasks_chunk failed after retry: %w", err2)
	}
	return parsed2, ms + ms2, nil, nil
}

// taskPrefixRe matches a leading "Task <number>: " prefix (with optional
// trailing whitespace) so we can normalize reviewer-returned task_title values
// that drop the prefix compared to the planparser.RawTask.Title form.
var taskPrefixRe = regexp.MustCompile(`^Task \d+:\s*`)

// normalizeTaskTitle trims surrounding whitespace then removes a single leading
// "Task N: " prefix if present. Comparison is case-sensitive after normalization.
func normalizeTaskTitle(s string) string {
	return taskPrefixRe.ReplaceAllString(strings.TrimSpace(s), "")
}

// validateChunkIdentity checks that the parsed chunk response contains exactly
// the expected tasks **in the same order** as chunkTasks: count match, each
// position's task_title equals the corresponding chunkTasks[i].Title (after
// normalizing both sides by trimming whitespace and removing any leading
// "Task N: " prefix), and no normalized title appears more than once.
// Mismatch and duplicate errors report the original (un-normalized, trimmed)
// reviewer title so the caller can correlate with the raw response.
// Returns a descriptive error on any mismatch — the prompt template instructs
// the reviewer to emit tasks "in the same order", so positional drift is a
// reviewer-side error worth retrying.
func validateChunkIdentity(parsed verdict.TasksOnly, chunkTasks []planparser.RawTask) error {
	if len(parsed.Tasks) != len(chunkTasks) {
		return fmt.Errorf("chunk identity: got %d tasks, expected %d", len(parsed.Tasks), len(chunkTasks))
	}
	// Pre-compute how many times each normalized expected title appears so that
	// plans with intentionally duplicate normalized titles (e.g. "Add tests" for
	// two different tasks) are not incorrectly rejected.
	wantCounts := make(map[string]int, len(chunkTasks))
	for _, ct := range chunkTasks {
		wantCounts[normalizeTaskTitle(strings.TrimSpace(ct.Title))]++
	}

	seen := make(map[string]int, len(chunkTasks))
	for i, t := range parsed.Tasks {
		gotOriginal := strings.TrimSpace(t.TaskTitle)
		wantOriginal := strings.TrimSpace(chunkTasks[i].Title)
		got := normalizeTaskTitle(gotOriginal)
		want := normalizeTaskTitle(wantOriginal)
		if got != want {
			return fmt.Errorf("chunk identity: tasks[%d].task_title %q, expected %q", i, gotOriginal, wantOriginal)
		}
		seen[got]++
		if seen[got] > wantCounts[got] {
			return fmt.Errorf("chunk identity: tasks[%d].task_title %q duplicated within chunk", i, gotOriginal)
		}
	}
	return nil
}

// PlanRunReportArgs is the input schema for the plan-run report.
type PlanRunReportArgs struct {
	PlanRunID string `json:"plan_run_id" jsonschema:"The plan_run_id returned by the final passing validate_plan call of the run."`
}

// PlanRunReportResult is what plan_run_report returns. Deterministic: no
// reviewer call, no provider round-trip, no cost.
type PlanRunReportResult struct {
	PlanRunID    string            `json:"plan_run_id"`
	PlanVerdict  string            `json:"plan_verdict,omitempty"`
	PlanQuality  string            `json:"plan_quality,omitempty"`
	Tasks        []planrun.TaskRow `json:"tasks"`
	Totals       planrun.RunTotals `json:"totals"`
	Findings     []verdict.Finding `json:"findings,omitempty"`
	SummaryBlock string            `json:"summary_block"`
}

func planRunReportTool() *mcp.Tool {
	return &mcp.Tool{
		Name: "plan_run_report",
		Description: "Report the per-task outcome of a finished multi-task plan run: the anti-tangent verdict and the CodeScene result for each task, " +
			"how many findings controller rulings waived, and which tasks escalated. " +
			"Call once after the last task reports DONE, with the plan_run_id returned by validate_plan. " +
			"Deterministic and free — no reviewer model is called.",
	}
}

func (h *handlers) PlanRunReport(_ context.Context, _ *mcp.CallToolRequest, args PlanRunReportArgs) (*mcp.CallToolResult, PlanRunReportResult, error) {
	if args.PlanRunID == "" {
		return nil, PlanRunReportResult{}, errors.New("plan_run_id is required")
	}

	// Snapshot, not Get: this walks run.Rows after the lock is released, and
	// other subagents under the same plan run may be appending concurrently.
	run, ok := h.deps.PlanRuns.Snapshot(args.PlanRunID)
	fromLedger := !ok
	if !ok {
		// Fall back to the durable ledger (nil-safe: PlanLedger is nil unless
		// both ANTI_TANGENT_STATS_DIR and ANTI_TANGENT_PLAN_LEDGER are set).
		// This is what lets a report survive a server restart.
		run, ok = h.deps.PlanLedger.Load(args.PlanRunID)
	}
	if !ok {
		res := PlanRunReportResult{
			PlanRunID: args.PlanRunID,
			Tasks:     []planrun.TaskRow{},
			Findings: []verdict.Finding{{
				Severity:  verdict.SeverityMajor,
				Category:  verdict.CategorySessionMissing,
				Criterion: "plan_run_id",
				Evidence: fmt.Sprintf("No plan run %q is known to this server. The usual cause is that no validate_task_spec "+
					"call passed it as plan_run_id: nothing then keeps a run alive, so it expired %s after validate_plan minted it. "+
					"A run is also unknown to a different or restarted server unless the plan ledger recorded it.",
					args.PlanRunID, h.deps.PlanRuns.TTL()),
				Suggestion: "Nothing to recover — report from the per-task DONE envelopes instead. " +
					"Pass plan_run_id on every validate_task_spec call, and set ANTI_TANGENT_STATS_DIR and " +
					"ANTI_TANGENT_PLAN_LEDGER=1 so a run survives a restart.",
			}},
			SummaryBlock: formatUnknownPlanRunSummary(args.PlanRunID),
		}
		return planRunReportResult(res)
	}

	res := PlanRunReportResult{
		PlanRunID:    run.ID,
		PlanVerdict:  run.PlanVerdict,
		PlanQuality:  run.PlanQuality,
		Tasks:        planrun.ReportRows(run.Rows),
		Totals:       planrun.Totals(run),
		SummaryBlock: planrun.Render(run),
	}
	if res.Tasks == nil {
		res.Tasks = []planrun.TaskRow{}
	}
	if len(run.Rows) == 0 {
		res.Findings = append(res.Findings, unattachedPlanRunFinding(run, fromLedger))
	}
	return planRunReportResult(res)
}

// formatUnknownPlanRunSummary renders plan_run_report's summary_block for a
// plan_run_id this server does not know. planRunID is caller-supplied and the
// schema requires it but constrains nothing else about its content, so it is
// folded through escapeBlockValue for the same reason every other free-text
// value in a summary block is: a newline in it would put the next physical
// line at column 0, where plugin/anti-tangent-guard's line-based transcript
// scan can read it as block grammar. Hygiene, not a security boundary — see
// blocktext.EscapeContinuationLines.
//
// It is a named function rather than an expression inline in PlanRunReport so
// summary_forgery_test.go's producer scan can see it and drive a forged
// payload through it.
func formatUnknownPlanRunSummary(planRunID string) string {
	return "anti-tangent plan run report\n  plan_run_id:  " + escapeBlockValue(planRunID) +
		"\n  (unknown or expired — no rows)\n"
}

func planRunReportResult(res PlanRunReportResult) (*mcp.CallToolResult, PlanRunReportResult, error) {
	body, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return nil, PlanRunReportResult{}, err
	}
	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: string(body)}},
	}, res, nil
}

// sessionImplementerModel is the model the session's implementer reported, or
// "" for a lightweight call, which has no session.
func sessionImplementerModel(sess *session.Session) string {
	if sess == nil {
		return ""
	}
	return sess.ImplementerModel
}

func sessionDispatchTier(sess *session.Session) string {
	if sess == nil {
		return ""
	}
	return sess.DispatchTier
}
