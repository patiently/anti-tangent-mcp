// Package prompts renders hook-specific prompts for the reviewer LLM.
package prompts

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"hash"
	"html"
	"regexp"
	"strconv"
	"strings"
	"text/template"

	"github.com/patiently/anti-tangent-mcp/internal/codescene"
	"github.com/patiently/anti-tangent-mcp/internal/planparser"
	"github.com/patiently/anti-tangent-mcp/internal/ratedigest"
	"github.com/patiently/anti-tangent-mcp/internal/session"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

//go:embed templates/*.tmpl
var templatesFS embed.FS

type Output struct {
	System string
	// User is the full user prompt — always UserPrefix + UserSuffix.
	User string
	// UserPrefix is the cacheable shared head (reviewer ground rules, project
	// knowledge, and the plan itself), populated only for the chunked
	// validate_plan templates where several calls share it byte-for-byte.
	// Empty everywhere else, which is what keeps single-call renders from
	// paying a cache-write premium against zero reads.
	UserPrefix string
	// UserSuffix is the per-call remainder. Equal to User when UserPrefix is
	// empty.
	UserSuffix string
}

// planSuffixMarker is the first line of the per-call section in both chunked
// plan templates. Everything before it — ground rules, project knowledge, and
// the plan under review — is byte-identical across the findings-only call and
// every chunk call, which is exactly the prefix worth caching.
const planSuffixMarker = "## What to evaluate"

// splitPlanPrompt divides a rendered chunked-plan prompt at planSuffixMarker.
// If the marker is absent the whole body becomes the suffix, so a template
// edit that removes it degrades to today's uncached behavior rather than
// silently caching the wrong span.
func splitPlanPrompt(body string) Output {
	return splitPlanPromptAt(body, planSuffixIndex(body))
}

// splitPlanPromptAt divides body at idx, the offset planSuffixIndex found. A
// negative idx makes the whole body the suffix.
func splitPlanPromptAt(body string, idx int) Output {
	if idx < 0 {
		return Output{System: systemPrompt, User: body, UserSuffix: body}
	}
	return Output{
		System:     systemPrompt,
		User:       body,
		UserPrefix: body[:idx],
		UserSuffix: body[idx:],
	}
}

// planSuffixIndex returns the byte offset of the LAST occurrence of
// planSuffixMarker that begins a LINE, not any mid-line occurrence. PlanText
// — arbitrary user-supplied markdown — is interpolated into the shared
// region before the real "## What to evaluate" heading, so an unanchored
// substring search would match a plan that merely discusses that heading
// text inside a paragraph and silently shrink the cacheable prefix.
// Line-anchoring alone only rejects a MID-LINE hit, though: a plan that
// itself contains a "## What to evaluate" heading at the START of a line
// (plausible for a plan about prompt templates, this repo's own included)
// would still split at that embedded heading instead of the real one.
// Both chunked plan templates (plan_findings_only.tmpl, plan_tasks_chunk.tmpl)
// contain exactly one occurrence of the marker, and the interpolated plan
// text always precedes it, so the real heading is always the LAST line-start
// occurrence in the body — hence LastIndex here, not Index. Returns -1 if
// the marker never starts a line.
func planSuffixIndex(body string) int {
	if i := strings.LastIndex(body, "\n"+planSuffixMarker); i >= 0 {
		return i + 1 // skip the newline itself; suffix starts at "##..."
	}
	if strings.HasPrefix(body, planSuffixMarker) {
		return 0
	}
	return -1
}

type File struct {
	Path    string
	Content string
}

// ContextFile is one source file attached to validate_plan via context_paths.
// Path is the symlink-resolved path actually read, and SHA256Short is the
// first 8 hex digits — the same provenance the summary block shows — so the
// reviewer can cite a file by the identity the human will see. Content is the
// COMPLETE file: the ground rules promise the reviewer that absence within an
// attached file is evidence, which is only true if nothing was truncated.
type ContextFile struct {
	Path        string
	Bytes       int
	SHA256Short string
	Content     string
}

type PreInput struct {
	Spec             session.TaskSpec
	ProjectKnowledge string
	// ContextFiles are files the controller attached to the call, rendered
	// whole. ContextFilesNonce pairs their BEGIN/END delimiters; left empty it
	// is derived from the files, so the same attachment set always renders
	// identically. See PlanInput's fields of the same names.
	ContextFiles      []ContextFile
	ContextFilesNonce string
	// DispatchTier is the implementer's tier: cheap, standard, frontier or
	// empty.
	DispatchTier string
	// AgentCode is the caller's agent_code argument, nil when it sent none.
	// Only nil asks the reviewer to judge whether the task is agent code.
	AgentCode *bool
}

// AgentCodeUnset reports whether the caller left agent_code out.
func (in PreInput) AgentCodeUnset() bool { return in.AgentCode == nil }

// TierRuleOn reports whether the prompt shows the tier rule: only a tier below
// frontier can be underprovisioned.
func (in PreInput) TierRuleOn() bool {
	return in.DispatchTier == "cheap" || in.DispatchTier == "standard"
}

// RigidityOn lets the shared plan_lean_rules partial ask a task-spec render
// the same question it asks a plan render.
func (in PreInput) RigidityOn() bool { return in.Spec.RigidityOn() }

type MidInput struct {
	Spec              session.TaskSpec
	PriorFindings     []verdict.Finding
	ControllerRulings []session.Ruling
	WorkingOn         string
	Files             []File
	Questions         []string
	// Diff is the task's changes so far, as a unified diff. With AgentCode it
	// also renders the text-matching section, which judges added lines only.
	Diff      string
	AgentCode bool
}

// PriorFinding is a finding from the task's previous validate_completion
// review, with the implementer's answer to it on this call, if any.
type PriorFinding struct {
	verdict.Finding
	Response string
}

// fenceMinRun is the shortest backtick fence a prompt block may use. Four
// rather than three, so ordinary fenced code inside an untrusted value does
// not end the block that quotes it.
const fenceMinRun = 4

// fence returns the delimiter to open and close a block quoting parts: a run
// of backticks one longer than the longest run anywhere in them, and never
// shorter than fenceMinRun.
//
// A fixed delimiter is ended by any line of the quoted value carrying a run
// at least as long, and everything after that line reaches the reviewer as
// prompt rather than as quoted data. Every value fenced this way is
// caller-supplied — file contents, a unified diff, test output — so nothing
// stops one carrying such a line, by accident or by design; this
// repository's own templates and golden files contain them.
func fence(parts ...string) string {
	longest, run := 0, 0
	for _, s := range parts {
		run = 0
		for _, r := range s {
			if r != '`' {
				run = 0
				continue
			}
			run++
			if run > longest {
				longest = run
			}
		}
	}
	if longest < fenceMinRun {
		return strings.Repeat("`", fenceMinRun)
	}
	return strings.Repeat("`", longest+1)
}

// fenceFiles returns one delimiter safe for every block in a section that
// quotes several files under one heading, so the section's prose can name a
// single run of backticks. A path is quoted inside the block alongside the
// body, and can carry a backtick as readily as one.
func fenceFiles(files []File) string {
	parts := make([]string, 0, 2*len(files))
	for _, f := range files {
		parts = append(parts, f.Path, f.Content)
	}
	return fence(parts...)
}

// newlineRun matches one or more consecutive CR/LF characters, collapsed to a
// single space by oneLine.
var newlineRun = regexp.MustCompile(`[\r\n]+`)

// oneLine collapses a reviewer-generated free-text field — a finding's
// Criterion, Evidence, or Suggestion, or a ruling's Criterion — to a single
// line. These fields are rendered raw (not behind a fence) alongside prompt
// structure such as "Criterion: " labels and "## " headings, so a value
// carrying its own newlines could open a fake heading or code fence and have
// the rest of its own text read as prompt rather than as quoted reviewer
// output. Collapsing every run of newlines to one space removes that
// capability regardless of where in the value it appears.
func oneLine(s string) string {
	return strings.TrimSpace(newlineRun.ReplaceAllString(s, " "))
}

// StaleCommentHint is the server's lead for the stale-comment check: the names
// declared on a diff's removed lines that no added line declares again, and the
// comment lines of the post-change files that contain one, each written
// "path:line: text".
type StaleCommentHint struct {
	Names []string
	Hits  []string
}

// Fence returns one delimiter safe for a block quoting every hit line.
func (h *StaleCommentHint) Fence() string {
	return fence(h.Hits...)
}

// TestLedgerEntry and TestDeclined are the implementer's caller-attested test
// accounting, rendered to the reviewer as data.
type TestLedgerEntry struct{ Test, Protects, FailedWhen string }
type TestDeclined struct{ Test, Reason string }

type PostInput struct {
	Spec                           session.TaskSpec
	Summary                        string
	Files                          []File
	FinalDiff                      string
	TestEvidence                   string
	PreFindingsToVerify            []verdict.Finding
	ReferencedPathsMissingEvidence []string
	ExitContracts                  []string
	ExitContractsInferred          bool
	Codescene                      *codescene.Digest
	RateDigest                     *ratedigest.Digest
	PriorFindings                  []PriorFinding
	ControllerRulings              []session.Ruling
	StaleComments                  *StaleCommentHint
	TestLedger                     []TestLedgerEntry
	TestsDeclined                  []TestDeclined
	// ContextFiles are related files the caller attached that the change does
	// not touch. ContextFilesNonce pairs their BEGIN/END delimiters; left
	// empty, RenderPost derives it from the files.
	ContextFiles      []ContextFile
	ContextFilesNonce string
	// EvidencePlan is the session's evidence plan with each entry's pointer;
	// it renders the binding section. EvidencePointers are the pointers no
	// plan entry took, rendered under a non-binding heading that
	// EvidencePointersUnbound picks: unbound for a call with no session, so no
	// criteria to match, caller-attested otherwise.
	EvidencePlan            []EvidencePlanRow
	EvidencePointers        []EvidencePointer
	EvidencePointersUnbound bool
	// AgentCode renders the text-matching section when FinalDiff is also set.
	AgentCode bool
}

// EvidencePlanRow is one evidence plan entry as the completion prompt shows
// it. Pointer is the implementer's ac_evidence for the criterion, or empty.
type EvidencePlanRow struct {
	verdict.EvidencePlanEntry
	Pointer string
}

// EvidencePointer is one ac_evidence entry: the implementer's pointer to the
// evidence for a criterion, caller-attested. Criterion is the criterion's text,
// empty when no criterion has that index.
type EvidencePointer struct {
	CriterionIndex int
	Criterion      string
	Where          string
}

type PlanInput struct {
	PlanText         string
	ProjectKnowledge string
	Mode             string
	ContextFiles     []ContextFile
	// ContextFilesNonce pairs the BEGIN/END FILE delimiters around each
	// attached file so a decoy delimiter-shaped line inside attached content
	// (this repo's own templates, golden files, and docs all contain literal
	// "--- END FILE: ... ---" lines) cannot be mistaken for the real
	// terminator. Left empty, RenderPlan/RenderPlanFindingsOnly derive one
	// DETERMINISTICALLY from ContextFiles (see DeriveContextFilesNonce), so
	// two renders of the SAME attachment set produce byte-identical
	// output — required for mcpsrv's plan-pass cache to ever hit on a
	// context_paths call, the calls that cost the most. An explicitly-set
	// value always wins over the derived one, which is how tests pin a
	// stable golden or exercise a nonce that deliberately does not match
	// content (see NewContextFilesNonce).
	ContextFilesNonce string
	// ControllerRulings are rendered as authoritative in every plan prompt,
	// inside the shared prefix.
	ControllerRulings []session.Ruling
	// ControllerVerifiedReferences name references the controller already
	// checked against the codebase.
	ControllerVerifiedReferences []string
	// PriorPlanFindings are the plan-level findings an earlier round of the
	// same plan run raised. Only the findings-only prompt shows them, in its
	// per-call section, so the prefix it shares with the chunk prompts stays
	// byte-identical.
	PriorPlanFindings []verdict.Finding
	// PlanKind is the plan's **Plan kind:** header, "agent-network" or "".
	// BoundaryRules are the caller's boundary rules, rendered in the shared
	// prefix. ExperimentTitles names the plan's experiment tasks, for the
	// single-call prompt, which reviews every task.
	PlanKind         string
	BoundaryRules    []string
	ExperimentTitles []string
	// TierTasks are the plan's tasks declared below frontier; empty renders no
	// tier section. SpecPath and SpecText are the spec the plan implements;
	// an empty SpecText renders no spec section. Both render after the
	// "## What to evaluate" heading, so they never enter the shared prefix.
	TierTasks []TierTask
	SpecPath  string
	SpecText  string
}

// HasDependsOn reports whether a task of the plan has a **Depends on:**
// header. Only the plan-level sections after the shared prefix read it.
func (in PlanInput) HasDependsOn() bool {
	return planparser.HasDependsOnHeader(in.PlanText)
}

// TierTask is a plan task the controller declared on a tier below frontier.
type TierTask struct {
	Title string
	Tier  string
}

// AgentNetwork reports whether the plan declared itself agent-network work.
func (in PlanInput) AgentNetwork() bool { return in.PlanKind == planparser.PlanKindAgentNetwork }

// RigidityOn reports whether over-building findings count rigidity.
func (in PlanInput) RigidityOn() bool { return in.AgentNetwork() || len(in.BoundaryRules) > 0 }

type KBIndexEntry struct {
	Permalink string
	Type      string
	Title     string
	Summary   string
	Tags      []string
}

type PrimeInput struct {
	TaskTitle            string
	Goal                 string
	AcceptanceCriteria   []string
	NonGoals             []string
	Context              string
	KBIndex              []KBIndexEntry
	EpicPermalink        string
	MaxPicks             int
	KBStoreIsBasicMemory bool
}

// CompletionEnvelopeForExtract is one completion-stage envelope the caller
// has accumulated for extract review. The reviewer treats every field as
// caller-attested evidence; evidence_refs on emitted Proposals must point
// at fields visible in one of these envelopes (or at the optional PlanText).
type CompletionEnvelopeForExtract struct {
	TaskTitle    string
	Summary      string
	Verdict      string
	Findings     []verdict.Finding
	FinalDiff    string
	FinalFiles   []File
	TestEvidence string
}

// ExtractInput is the rendering input for extract.tmpl. The reviewer is
// asked to propose KB writes (decisions/modules/features/glossary/epic
// ledger entries) grounded in CompletionEnvelopes and PlanText.
type ExtractInput struct {
	CompletionEnvelopes  []CompletionEnvelopeForExtract
	PlanText             string
	KBIndex              []KBIndexEntry
	CurrentKBExcerpts    map[string]string
	EpicPermalink        string
	KBStoreIsBasicMemory bool
}

const systemPrompt = `You are an exacting reviewer. You return ONLY a JSON object matching the provided schema. You give specific, evidence-backed findings. You never invent facts about code that wasn't shown to you.`

const workerSystemPrompt = `You return ONLY a JSON object matching the provided schema. You never invent facts about code that wasn't shown to you.`

func RenderPre(in PreInput) (Output, error) {
	if in.ContextFilesNonce == "" {
		nonce, err := DeriveContextFilesNonce(in.ContextFiles)
		if err != nil {
			return Output{}, err
		}
		in.ContextFilesNonce = nonce
	}
	body, err := render("pre.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

func RenderMid(in MidInput) (Output, error) {
	body, err := render("mid.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

// TestLedgerFence returns one delimiter safe for the ledger block: it is longer
// than any backtick run in a value, measured after the one-line collapse the
// template applies.
func (in PostInput) TestLedgerFence() string {
	parts := make([]string, 0, 3*len(in.TestLedger)+2*len(in.TestsDeclined))
	for _, e := range in.TestLedger {
		parts = append(parts, oneLine(e.Test), oneLine(e.Protects), oneLine(e.FailedWhen))
	}
	for _, d := range in.TestsDeclined {
		parts = append(parts, oneLine(d.Test), oneLine(d.Reason))
	}
	return fence(parts...)
}

// PlanRowsWithPointer returns the evidence plan rows the implementer gave a
// pointer for; only these go inside the caller-attested pointer fence.
func (in PostInput) PlanRowsWithPointer() []EvidencePlanRow {
	return planRowsByPointer(in.EvidencePlan, true)
}

// PlanRowsWithoutPointer returns the evidence plan rows with no pointer,
// which the prompt names outside the fence.
func (in PostInput) PlanRowsWithoutPointer() []EvidencePlanRow {
	return planRowsByPointer(in.EvidencePlan, false)
}

func planRowsByPointer(rows []EvidencePlanRow, withPointer bool) []EvidencePlanRow {
	var out []EvidencePlanRow
	for _, r := range rows {
		if (r.Pointer != "") == withPointer {
			out = append(out, r)
		}
	}
	return out
}

// EvidencePointerFence returns one delimiter safe for the evidence pointer
// blocks: it is longer than any backtick run in a value either block renders,
// measured after the one-line collapse the template applies.
func (in PostInput) EvidencePointerFence() string {
	parts := make([]string, 0, len(in.EvidencePlan)+2*len(in.EvidencePointers))
	for _, r := range in.EvidencePlan {
		parts = append(parts, oneLine(r.Pointer))
	}
	for _, p := range in.EvidencePointers {
		parts = append(parts, oneLine(p.Criterion), oneLine(p.Where))
	}
	return fence(parts...)
}

func RenderPost(in PostInput) (Output, error) {
	if in.ContextFilesNonce == "" {
		nonce, err := DeriveContextFilesNonce(in.ContextFiles)
		if err != nil {
			return Output{}, err
		}
		in.ContextFilesNonce = nonce
	}
	body, err := render("post.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

// LeanGuidance renders the build ruleset validate_task_spec hands an
// implementer. mid.tmpl and post.tmpl include the same file, so the reviewer
// judges the diff against the text the implementer was given rather than a
// second copy that could drift.
func LeanGuidance() (string, error) {
	return render("lean.tmpl", nil)
}

// ImplementationGuidance is what validate_task_spec hands an implementer: the
// lean build ruleset, then the working practice, which includes the
// test-value and debugging text post.tmpl judges against. agentCode adds the
// rule against matching on free-form text.
func ImplementationGuidance(agentCode bool) (string, error) {
	lean, err := LeanGuidance()
	if err != nil {
		return "", err
	}
	practice, err := render("practice.tmpl", nil)
	if err != nil {
		return "", err
	}
	guidance := lean + "\n" + practice
	if !agentCode {
		return guidance, nil
	}
	rule, err := render("text_matching_guidance", nil)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(guidance, "\n") + "\n\n" + rule, nil
}

// NewContextFilesNonce returns a fresh random hex token (crypto/rand-backed).
// The production render path does NOT call this: RenderPlan,
// RenderPlanFindingsOnly, and RenderPlanTasksChunk derive a DETERMINISTIC
// nonce from ContextFiles via DeriveContextFilesNonce whenever
// ContextFilesNonce is left unset, so that two separate renders of the same
// attachment set produce byte-identical prompts (mcpsrv's plan-pass cache
// hashes the rendered prompt text; a random per-render nonce would make
// every validate_plan call carrying context_paths a permanent cache miss —
// exactly the calls that cost the most). NewContextFilesNonce stays exported
// for tests that want an explicit override which deliberately does NOT
// match the attached content, e.g. to prove an explicitly-set
// ContextFilesNonce always wins over the derived value.
func NewContextFilesNonce() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand failing is effectively unreachable on supported
		// platforms; a fixed fallback keeps this usable rather than panicking.
		return "00000000"
	}
	return hex.EncodeToString(b)
}

// contextNonceHexLen is the length, in hex characters, of a context-files
// nonce — whether derived (DeriveContextFilesNonce) or random
// (NewContextFilesNonce).
const contextNonceHexLen = 8

// contextNonceMaxAttempts bounds DeriveContextFilesNonce's belt-and-braces
// collision retry loop. Reachable only if a derived token happens to appear,
// verbatim, as a delimiter-shaped line inside the very content it was
// derived from — a hash-preimage problem, not something constructible by
// accident (or, for an attacker, without already knowing the hash they are
// trying to produce). The cap exists so the loop cannot spin forever;
// hitting it is a bug report, not a plan-authoring mistake.
const contextNonceMaxAttempts = 1000

// contextNonceDelimiterCollides reports whether token appears, at the start
// of a line, as either half of the BEGIN/END FILE delimiter shape inside any
// attached file's content — the situation DeriveContextFilesNonce's retry
// loop exists to catch.
//
// The pattern is deliberately LOOSER than the shape context_files.tmpl
// renders. What matters is not whether a line is byte-identical to a real
// delimiter, but whether a model reading the prompt could take it for one —
// and `----BEGIN FILE <tok>:`, a leading-indented `  --- BEGIN FILE <tok>:`,
// or a tab in place of the colon all read as delimiters while failing an
// exact-shape test. The ground rules tell the reviewer that a marker-shaped
// line carrying the WRONG token is content; they say nothing that would
// help against a near-shape carrying the RIGHT one, which is precisely the
// case this detector has to cover.
//
// Widening costs almost nothing. A false positive here re-derives the nonce
// with the attempt counter folded into the hash and tries again — still
// deterministic, so the plan-pass cache key is unaffected — and the retry
// loop is bounded by contextNonceMaxAttempts.
//
// The token itself is still matched verbatim (QuoteMeta), so a line carrying
// any other token is not a collision at any spelling.
//
// What may follow the token is either the `:`/tab the rendered marker uses,
// OR the closing dashes with nothing between — `--- END FILE <tok> ---`.
// That last shape is the rendered END marker minus its path, which is the
// near-shape a model asked to close a block is likeliest to produce, and it
// carries no separator at all. It stays distinct from the deliberate
// non-collision `--- BEGIN FILE <tok> /a.go ---`: that line has CONTENT
// between the token and the dashes, so the alternation's `[ \t]*-{3,}[ \t]*$`
// does not reach.
func contextNonceDelimiterCollides(files []ContextFile, token string) bool {
	re := regexp.MustCompile(`(?m)^[ \t]*-{3,}[ \t]*(?:BEGIN|END)[ \t]+FILE[ \t]+` + regexp.QuoteMeta(token) + `(?:[ \t]*[:\t]|[ \t]*-{3,}[ \t]*$)`)
	for _, f := range files {
		if re.MatchString(f.Content) {
			return true
		}
	}
	return false
}

// deriveNonce computes a DETERMINISTIC collision-free nonce through retry.
// hashFunc writes the bytes to hash for this attempt; collisionFunc reports
// whether token would collide. Attempts are retried with attempt counter
// folded into the hash up to contextNonceMaxAttempts times.
func deriveNonce(hashFunc func(h hash.Hash), collisionFunc func(token string) bool, what string) (string, error) {
	for attempt := 0; attempt < contextNonceMaxAttempts; attempt++ {
		h := sha256.New()
		hashFunc(h)
		if attempt > 0 {
			h.Write([]byte(strconv.Itoa(attempt)))
		}
		token := hex.EncodeToString(h.Sum(nil))[:contextNonceHexLen]
		if !collisionFunc(token) {
			return token, nil
		}
	}
	return "", fmt.Errorf("prompts: could not derive a collision-free %s nonce after %d attempts", what, contextNonceMaxAttempts)
}

// DeriveContextFilesNonce computes a DETERMINISTIC nonce from the attached
// files' identity and content, so that two separate renders of the SAME
// attachment set produce a byte-identical prompt:
//
//	nonce = first contextNonceHexLen hex chars of
//	        sha256(for each file, in order: Path || 0x00 || Content || 0x00)
//
// Determinism matters because mcpsrv's plan-pass cache hashes the fully
// rendered prompt text as its cache key; a nonce that varied per render
// would make every validate_plan call carrying context_paths a permanent
// cache miss even when the caller repeats an identical call inside the
// cache TTL.
//
// Uncollidability is preserved despite determinism: the token is a hash of
// the very content it delimits, so content cannot contain a matching
// delimiter line except via a hash preimage — not constructible by
// accident, and not by an attacker either, since producing a specific token
// requires already knowing the hash of the content they are trying to
// smuggle it into.
//
// Belt-and-braces: after deriving, the content is scanned
// (contextNonceDelimiterCollides) for the token as a delimiter-shaped line.
// On a hit — which should be unreachable — the hash input is re-derived with
// a retry counter folded in and tried again, up to contextNonceMaxAttempts
// times, after which an error is returned rather than looping forever.
func DeriveContextFilesNonce(files []ContextFile) (string, error) {
	return deriveNonce(
		func(h hash.Hash) {
			for _, f := range files {
				h.Write([]byte(f.Path))
				h.Write([]byte{0})
				h.Write([]byte(f.Content))
				h.Write([]byte{0})
			}
		},
		func(token string) bool { return contextNonceDelimiterCollides(files, token) },
		"context files",
	)
}

func ensureContextFilesNonce(in PlanInput) (PlanInput, error) {
	if len(in.ContextFiles) > 0 && in.ContextFilesNonce == "" {
		nonce, err := DeriveContextFilesNonce(in.ContextFiles)
		if err != nil {
			return in, err
		}
		in.ContextFilesNonce = nonce
	}
	return in, nil
}

func ensureContextFilesNonceChunk(in PlanChunkInput) (PlanChunkInput, error) {
	if len(in.ContextFiles) > 0 && in.ContextFilesNonce == "" {
		nonce, err := DeriveContextFilesNonce(in.ContextFiles)
		if err != nil {
			return in, err
		}
		in.ContextFilesNonce = nonce
	}
	return in, nil
}

// DeriveWorkerContentNonce derives a DETERMINISTIC nonce from content strings,
// preventing content from forging delimiters in worker prompts.
func DeriveWorkerContentNonce(contents []string) (string, error) {
	return deriveNonce(
		func(h hash.Hash) {
			for _, content := range contents {
				h.Write([]byte(content))
				h.Write([]byte{0})
			}
		},
		func(token string) bool { return workerContentNonceCollides(contents, token) },
		"worker content",
	)
}

// workerContentNonceCollides reports whether token appears in any content
// in the worker file tag delimiters: either <file path="…" nonce="TOKEN">
// or </file nonce="TOKEN">. These are the shapes that would break prompt structure
// if the token were present in the content.
func workerContentNonceCollides(contents []string, token string) bool {
	// Match both opening <file path="…" nonce="TOKEN"> and closing </file nonce="TOKEN"> tags
	re := regexp.MustCompile(`(?m)(?:^[ \t]*<file\s+path="[^"]*"\s+nonce="|^[ \t]*</file\s+nonce=")` + regexp.QuoteMeta(token) + `"`)
	for _, c := range contents {
		if re.MatchString(c) {
			return true
		}
	}
	return false
}

func RenderPlan(in PlanInput) (Output, error) {
	in, err := ensureContextFilesNonce(in)
	if err != nil {
		return Output{}, err
	}
	body, err := render("plan.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

// PlanChunkInput is the input for one per-task chunk in chunked validate_plan.
// ChunkTasks carries the exact subset of tasks the reviewer should emit
// results for; PlanText carries the full plan for cross-task reasoning.
type PlanChunkInput struct {
	PlanText         string
	ProjectKnowledge string
	ChunkTasks       []planparser.RawTask
	Mode             string
	ContextFiles     []ContextFile
	// ContextFilesNonce: see PlanInput.ContextFilesNonce. The chunked
	// validate_plan path renders one PlanInput (findings-only) plus several
	// of these per plan review, all sharing the same ContextFiles. Because
	// the nonce is derived deterministically from ContextFiles, every one of
	// those calls arrives at the same value on its own — but mcpsrv still
	// derives it once up front and passes it explicitly, to avoid repeating
	// the derivation per chunk and to keep the byte-identical-UserPrefix
	// invariant obvious rather than incidental.
	ContextFilesNonce string
	// ControllerRulings are rendered as authoritative in every plan prompt,
	// inside the shared prefix.
	ControllerRulings []session.Ruling
	// ControllerVerifiedReferences name references the controller already
	// checked against the codebase.
	ControllerVerifiedReferences []string
	// PlanKind and BoundaryRules: see PlanInput. They render in the shared
	// prefix, so every call of one review must carry the same values.
	PlanKind      string
	BoundaryRules []string
	// TierTasks are the chunk's tasks declared below frontier, rendered in the
	// per-call section.
	TierTasks []TierTask
}

// AgentNetwork reports whether the plan declared itself agent-network work.
func (in PlanChunkInput) AgentNetwork() bool { return in.PlanKind == planparser.PlanKindAgentNetwork }

// RigidityOn reports whether over-building findings count rigidity.
func (in PlanChunkInput) RigidityOn() bool { return in.AgentNetwork() || len(in.BoundaryRules) > 0 }

// ExperimentTitles names the chunk's experiment tasks.
func (in PlanChunkInput) ExperimentTitles() []string {
	var out []string
	for _, t := range in.ChunkTasks {
		if t.Kind == planparser.TaskKindExperiment {
			out = append(out, t.Title)
		}
	}
	return out
}

// RenderPlanTasksChunk produces a per-chunk prompt for the chunked validate_plan
// path: full plan as context, but the reviewer is instructed to emit results
// only for the subset of tasks in ChunkTasks.
func RenderPlanTasksChunk(in PlanChunkInput) (Output, error) {
	in, err := ensureContextFilesNonceChunk(in)
	if err != nil {
		return Output{}, err
	}
	body, err := render("plan_tasks_chunk.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return splitPlanPrompt(body), nil
}

// RenderPlanFindingsOnly produces the Pass-1 prompt for the chunked validate_plan
// path: full plan as context, plan-level findings only, no per-task data.
func RenderPlanFindingsOnly(in PlanInput) (Output, error) {
	in, err := ensureContextFilesNonce(in)
	if err != nil {
		return Output{}, err
	}
	body, err := render("plan_findings_only.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	if in.SpecText == "" {
		return splitPlanPrompt(body), nil
	}
	// The spec renders after the real heading and may itself hold a line
	// starting with the marker, which a LastIndex over the full body would
	// take for the heading. Everything before the heading is the same with or
	// without the spec, so find the offset in a render without it.
	in.SpecText = ""
	bare, err := render("plan_findings_only.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return splitPlanPromptAt(body, planSuffixIndex(bare)), nil
}

func RenderPrime(in PrimeInput) (Output, error) {
	body, err := render("prime.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

// WorkerFile is one file attached to a worker call.
type WorkerFile struct {
	Path    string
	Content string
}

type WorkerBulkReadInput struct {
	Question string
	Files    []WorkerFile
	Nonce    string // empty, derived during render if unset
}

// escapeAttr makes a path safe inside a path="…" attribute. text/template
// escapes nothing, so a filename containing a double quote would otherwise
// close the attribute and have the remainder read as prompt structure. Quotes
// and ampersands are legal in Unix filenames and are NOT covered by
// rejectControlChars, which refuses only control and Unicode format characters.
func escapeAttr(p string) string { return html.EscapeString(p) }

type WorkerCodeWriteInput struct {
	Spec             string
	ReferencePath    string
	ReferenceContent string
	Nonce            string // empty, derived during render if unset
}

// RenderWorkerBulkRead renders the bulk_read worker prompt. UserPrefix is
// deliberately left empty: this is a single call, and an Anthropic cache
// breakpoint on a single call is a 1.25x write against zero reads.
func RenderWorkerBulkRead(in WorkerBulkReadInput) (Output, error) {
	esc := make([]WorkerFile, len(in.Files))
	contents := make([]string, len(in.Files))
	for i, f := range in.Files {
		esc[i] = WorkerFile{Path: escapeAttr(f.Path), Content: f.Content}
		contents[i] = f.Content
	}
	in.Files = esc

	// Derive nonce from file contents if not explicitly set
	if in.Nonce == "" {
		nonce, err := DeriveWorkerContentNonce(contents)
		if err != nil {
			return Output{}, err
		}
		in.Nonce = nonce
	}

	body, err := render("worker_bulk_read.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: workerSystemPrompt, User: body, UserSuffix: body}, nil
}

// RenderWorkerCodeWrite renders the code_write worker prompt.
func RenderWorkerCodeWrite(in WorkerCodeWriteInput) (Output, error) {
	in.ReferencePath = escapeAttr(in.ReferencePath)

	// Derive nonce from reference content if not explicitly set
	if in.Nonce == "" {
		nonce, err := DeriveWorkerContentNonce([]string{in.ReferenceContent})
		if err != nil {
			return Output{}, err
		}
		in.Nonce = nonce
	}

	body, err := render("worker_code_write.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: workerSystemPrompt, User: body, UserSuffix: body}, nil
}

func RenderExtract(in ExtractInput) (Output, error) {
	body, err := render("extract.tmpl", in)
	if err != nil {
		return Output{}, err
	}
	return Output{System: systemPrompt, User: body, UserSuffix: body}, nil
}

// templateFuncs are the helpers the templates call. Everything here computes
// prompt STRUCTURE from untrusted content, which is why it lives in Go and
// not in the templates: a template cannot measure the value it interpolates.
var templateFuncs = template.FuncMap{
	"fence":      fence,
	"fenceAll":   func(parts []string) string { return fence(parts...) },
	"fenceFiles": fenceFiles,
	"oneLine":    oneLine,
	"inc":        func(i int) int { return i + 1 },
	"indentCont": indentContinuation,
}

// indentContinuation indents every non-blank line after the first of list
// item n by the width of its "n. " marker, so a multi-line item's later lines
// stay under its text instead of reading as items of their own. A CRLF or a
// bare CR breaks the line as LF does, and is written back as LF.
func indentContinuation(n int, s string) string {
	pad := strings.Repeat(" ", len(strconv.Itoa(n))+len(". "))
	lines := strings.Split(crlfToLF.Replace(s), "\n")
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) != "" {
			lines[i] = pad + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

var crlfToLF = strings.NewReplacer("\r\n", "\n", "\r", "\n")

// render parses the whole embedded template set and executes the named one.
//
// The full set (rather than just the named file) is parsed because the plan
// templates share the "plan_rules" partial, which keeps one copy of the
// reviewer ground rules so no template's posture drifts from the others.
// Parsing eight small templates costs microseconds and always precedes an
// HTTP call to a reviewer LLM, so the waste is unmeasurable next to what it
// prevents.
func render(name string, data any) (string, error) {
	tmpl, err := template.New("prompts").Funcs(templateFuncs).ParseFS(templatesFS, "templates/*.tmpl")
	if err != nil {
		return "", fmt.Errorf("parse templates: %w", err)
	}
	var buf bytes.Buffer
	if err := tmpl.ExecuteTemplate(&buf, name, data); err != nil {
		return "", fmt.Errorf("execute %s: %w", name, err)
	}
	return buf.String(), nil
}
