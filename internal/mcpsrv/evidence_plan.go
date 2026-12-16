package mcpsrv

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/patiently/anti-tangent-mcp/internal/prompts"
	"github.com/patiently/anti-tangent-mcp/internal/session"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

const (
	maxPlanEvidenceRunes = 500
	maxACEvidenceEntries = 50
	maxACEvidenceRunes   = 500
	acEvidenceUnmatched  = "ac_evidence_unmatched"
)

// nextTier is the tier a task escalates to from each tier below frontier.
var nextTier = map[string]string{"cheap": "standard", "standard": "frontier"}

// normalizeDispatchTier trims and lower-cases tier. Unlike task_kind, an
// unknown value is an argument error: a tier the server cannot place would
// silently turn off the tier rule and escalation.
func normalizeDispatchTier(tier string) (string, error) {
	tier = strings.ToLower(strings.TrimSpace(tier))
	switch tier {
	case "", "cheap", "standard", "frontier":
		return tier, nil
	default:
		return "", errors.New(`dispatch_tier must be "cheap", "standard" or "frontier"`)
	}
}

// normalizeEvidencePlan keeps the reviewer's plan entries that name a criterion
// of criteria, the first entry for each index, with evidence trimmed, non-empty
// and cut to maxPlanEvidenceRunes, and fills each entry's criterion text.
func normalizeEvidencePlan(in []verdict.EvidencePlanEntry, criteria []string) []verdict.EvidencePlanEntry {
	seen := map[int]bool{}
	var out []verdict.EvidencePlanEntry
	for _, e := range in {
		if e.CriterionIndex < 1 || e.CriterionIndex > len(criteria) || seen[e.CriterionIndex] {
			continue
		}
		seen[e.CriterionIndex] = true
		e.Evidence = strings.TrimSpace(e.Evidence)
		if e.Evidence == "" {
			continue
		}
		if utf8.RuneCountInString(e.Evidence) > maxPlanEvidenceRunes {
			e.Evidence = string([]rune(e.Evidence)[:maxPlanEvidenceRunes])
		}
		e.Criterion = criteria[e.CriterionIndex-1]
		out = append(out, e)
	}
	return out
}

// warnDegradedEvidencePlan logs one warning when parsing or normalization
// dropped entries from the reviewer's plan, or left none for a spec with
// criteria. returned counts every item the reviewer sent, malformed ones
// included.
func warnDegradedEvidencePlan(sessionID string, returned, kept, criteria int) {
	if kept == returned && (kept > 0 || criteria == 0) {
		return
	}
	slog.Warn("validate_task_spec: evidence plan degraded",
		slog.String("tool", "validate_task_spec"),
		slog.String("session_id", sessionID),
		slog.Int("plan_entries_returned", returned),
		slog.Int("plan_entries_kept", kept),
		slog.Int("acceptance_criteria", criteria))
}

// withPreSchema makes call ask for validate_task_spec's evidence plan. The
// returned pointer holds the plan the last parsed response carried.
func withPreSchema(call reviewCall) (reviewCall, *verdict.EvidencePlan) {
	plan := new(verdict.EvidencePlan)
	call.Schema = verdict.PreSchema()
	call.Parse = func(raw []byte) (verdict.Result, error) {
		r, parsed, err := verdict.ParsePre(raw)
		*plan = parsed
		return r, err
	}
	return call, plan
}

// notProvableByDiff counts the plan entries no diff or test output can show.
func notProvableByDiff(plan []verdict.EvidencePlanEntry) int {
	n := 0
	for _, e := range plan {
		if !e.ProvableByDiff {
			n++
		}
	}
	return n
}

// ACEvidenceArg is one validate_completion pointer to the evidence for an
// acceptance criterion.
type ACEvidenceArg struct {
	CriterionIndex int    `json:"criterion_index" jsonschema:"The criterion's 1-based position in acceptance_criteria, as in validate_task_spec's evidence_plan. At least 1."`
	Where          string `json:"where" jsonschema:"Where the evidence for the criterion is, such as a test name and its path in the diff, or the test_evidence run. At most 500 characters, with no control, format or line-separator character."`
}

// normalizeACEvidence trims each pointer, drops one with an empty where, and
// keeps the first pointer for each index. Too many entries, an index below 1,
// or a where that is too long or could break out of its prompt line is an
// argument error.
func normalizeACEvidence(in []ACEvidenceArg) ([]ACEvidenceArg, error) {
	if len(in) > maxACEvidenceEntries {
		return nil, fmt.Errorf("ac_evidence has %d entries; at most %d are accepted", len(in), maxACEvidenceEntries)
	}
	seen := map[int]bool{}
	var out []ACEvidenceArg
	for i, e := range in {
		if e.CriterionIndex < 1 {
			return nil, fmt.Errorf("ac_evidence[%d].criterion_index must be at least 1", i)
		}
		where := strings.TrimSpace(e.Where)
		if utf8.RuneCountInString(where) > maxACEvidenceRunes || strings.IndexFunc(where, forgesLedgerLine) >= 0 {
			return nil, fmt.Errorf("ac_evidence[%d].where must be at most %d characters with no control, format or line-separator character", i, maxACEvidenceRunes)
		}
		if where == "" || seen[e.CriterionIndex] {
			continue
		}
		seen[e.CriterionIndex] = true
		out = append(out, ACEvidenceArg{CriterionIndex: e.CriterionIndex, Where: where})
	}
	return out, nil
}

// completionEvidence is what the completion prompt shows of the evidence plan
// and the ac_evidence pointers, the pointers whose index a session criterion
// has (inRange), and the pointer indexes no criterion has.
type completionEvidence struct {
	plan      []prompts.EvidencePlanRow
	pointers  []prompts.EvidencePointer
	unbound   bool
	inRange   []ACEvidenceArg
	unmatched []int
}

// buildCompletionEvidence matches pointers to the session's plan and criteria.
// A plan entry takes the pointer with its index; a pointer for a criterion the
// plan does not cover is shown without binding; a pointer past the last
// criterion is left out and reported. With no session there is nothing to
// match, so every pointer is shown unbound.
func buildCompletionEvidence(sess *session.Session, criteria []string, pointers []ACEvidenceArg) completionEvidence {
	var ce completionEvidence
	if sess == nil {
		ce.unbound = true
		for _, p := range pointers {
			ce.pointers = append(ce.pointers, prompts.EvidencePointer{CriterionIndex: p.CriterionIndex, Where: p.Where})
		}
		return ce
	}
	where := map[int]string{}
	for _, p := range pointers {
		where[p.CriterionIndex] = p.Where
	}
	planned := map[int]bool{}
	for _, e := range sess.EvidencePlan {
		if e.CriterionIndex > len(criteria) {
			continue
		}
		planned[e.CriterionIndex] = true
		ce.plan = append(ce.plan, prompts.EvidencePlanRow{EvidencePlanEntry: e, Pointer: where[e.CriterionIndex]})
	}
	for _, p := range pointers {
		if p.CriterionIndex > len(criteria) {
			ce.unmatched = append(ce.unmatched, p.CriterionIndex)
			continue
		}
		ce.inRange = append(ce.inRange, p)
		if !planned[p.CriterionIndex] {
			ce.pointers = append(ce.pointers, prompts.EvidencePointer{
				CriterionIndex: p.CriterionIndex, Criterion: criteria[p.CriterionIndex-1], Where: p.Where,
			})
		}
	}
	return ce
}

// acEvidenceUnmatchedFinding reports, in one finding, the ac_evidence pointers
// whose index no acceptance criterion has.
func acEvidenceUnmatchedFinding(unmatched []int, criteria int) verdict.Finding {
	idx := make([]string, len(unmatched))
	for i, n := range unmatched {
		idx[i] = strconv.Itoa(n)
	}
	return verdict.Finding{
		Severity:  verdict.SeverityMinor,
		Category:  verdict.CategoryOther,
		Criterion: acEvidenceUnmatched,
		Evidence: fmt.Sprintf("ac_evidence criterion_index %s exceeds the task's %d acceptance criteria, so the reviewer was not shown it.",
			strings.Join(idx, ", "), criteria),
		Suggestion: "Number each pointer by its criterion's 1-based position in acceptance_criteria, and drop pointers that match no criterion.",
	}
}

// redispatchTier is the tier a task should be redispatched on, and the ids of
// the findings that call for it: set when the task's tier is below frontier
// and a critical or major finding raises again an answered finding
// (escalateIDs) about the code rather than the submission. Otherwise empty.
// findings must already carry their display ids.
func redispatchTier(tier string, findings []verdict.Finding, escalateIDs []string) (string, []string) {
	next := nextTier[tier]
	if next == "" {
		return "", nil
	}
	triggers := redispatchTriggers(findings, escalateIDs)
	if len(triggers) == 0 {
		return "", nil
	}
	return next, triggers
}

// redispatchTriggers lists the ids of the critical or major code findings
// that raise again an answered finding named in escalateIDs.
func redispatchTriggers(findings []verdict.Finding, escalateIDs []string) []string {
	escalating := map[string]bool{}
	for _, id := range escalateIDs {
		escalating[id] = true
	}
	var triggers []string
	for _, f := range findings {
		if f.Severity != verdict.SeverityCritical && f.Severity != verdict.SeverityMajor {
			continue
		}
		if f.Category == verdict.CategoryTextMatching {
			continue
		}
		if escalating[f.RepeatOf] && !submissionDefectCategories[f.Category] {
			triggers = append(triggers, f.ID)
		}
	}
	return triggers
}

// redispatchNextAction is prefixed onto next_action in place of the
// escalation prefix when the task needs a higher tier. It names the findings
// that triggered it, which the controller quotes in the fresh brief.
func redispatchNextAction(tier string, triggers []string) string {
	noun := "finding"
	if len(triggers) > 1 {
		noun = "findings"
	}
	return "Stop: this task needs a higher tier. Report back and ask to be redispatched on `" + tier + "`. " +
		"Name the " + noun + " that triggered it in your report: " + strings.Join(triggers, ", ") + ". Then: "
}

// keyUnresolvedPointers gives each insufficient_evidence finding whose
// evidence quotes the where of its own criterion's pointer the criterion
// pointerKey builds. Rulings and repeats key a finding on its category and
// criterion, so without this an unresolved pointer would share its identity
// with every other insufficient_evidence finding on the criterion. The
// finding's own criterion text picks the pointer: a finding that names no
// acceptance criterion, or names more than one once normalized, is left alone,
// so a pointer past the last criterion never keys anything. A where counts as
// quoted only as a whole value (see quotesWhole). A same_as naming a shown
// finding with a different criterion is cleared, so it cannot carry a ruling or
// repeat across that identity.
//
// A finding that quotes no pointer keeps its criterion, but a same_as of its
// naming a shown finding keyed on a pointer survives only when that key is the
// one its own criterion's current pointer would get. Otherwise a ruling on a
// pointer since replaced or withdrawn would waive the new gap. A same_as naming
// a finding with an ordinary criterion is left alone.
func keyUnresolvedPointers(fs []verdict.Finding, criteria []string, pointers []ACEvidenceArg, cr completionReview) {
	where := make(map[int]string, len(pointers))
	for _, p := range pointers {
		where[p.CriterionIndex] = p.Where
	}
	for i := range fs {
		f := &fs[i]
		if f.Category != verdict.CategoryInsufficientEvidence {
			continue
		}
		n := criterionIndex(f.Criterion, criteria)
		if w, ok := where[n]; ok && quotesWhole(f.Evidence, w) {
			keyOnPointer(f, n, w, cr)
		} else if !quotesAnyPointer(f.Evidence, pointers) {
			dropStalePointerSameAs(f, n, where, cr)
		}
	}
}

// keyOnPointer gives f the key of criterion n's pointer to where and clears a
// same_as naming a shown finding with any other criterion.
func keyOnPointer(f *verdict.Finding, n int, where string, cr completionReview) {
	f.Criterion = pointerKey(n, where)
	if id := sameAsID(*f, cr.shown); id != "" && cr.criterionOf(id) != f.Criterion {
		f.SameAs = nil
	}
}

// dropStalePointerSameAs clears f's same_as when it names a shown finding keyed
// on a pointer other than the one criterion n points at now, or when n has no
// pointer on this call.
func dropStalePointerSameAs(f *verdict.Finding, n int, where map[int]string, cr completionReview) {
	id := sameAsID(*f, cr.shown)
	if id == "" || !isPointerKey(cr.criterionOf(id)) {
		return
	}
	if w, ok := where[n]; !ok || cr.criterionOf(id) != pointerKey(n, w) {
		f.SameAs = nil
	}
}

// pointerKey is the criterion an unresolved-pointer finding is keyed on:
// "ac_evidence <criterion_index>: <where> [<digest>]", the digest being the
// first eight bytes of the SHA-256 of the exact where, in lower-case hex. The
// digest keeps pointers apart that the fingerprint's normalization would
// merge, such as two differing only in case.
func pointerKey(n int, where string) string {
	sum := sha256.Sum256([]byte(where))
	return fmt.Sprintf("ac_evidence %d: %s [%x]", n, where, sum[:8])
}

// pointerKeyShape matches pointerKey's output; isPointerKey also checks the
// digest, so an ordinary criterion that merely starts "ac_evidence " is not
// taken for one.
var pointerKeyShape = regexp.MustCompile(`^ac_evidence ([1-9][0-9]*): (.*) \[[0-9a-f]{16}\]$`)

// isPointerKey reports whether criterion is a key pointerKey built.
func isPointerKey(criterion string) bool {
	m := pointerKeyShape.FindStringSubmatch(criterion)
	if m == nil {
		return false
	}
	n, err := strconv.Atoi(m[1])
	return err == nil && pointerKey(n, m[2]) == criterion
}

// quotesAnyPointer reports whether evidence quotes the where of any pointer.
func quotesAnyPointer(evidence string, pointers []ACEvidenceArg) bool {
	for _, p := range pointers {
		if quotesWhole(evidence, p.Where) {
			return true
		}
	}
	return false
}

// quotesWhole reports whether where occurs in evidence with no path character
// (letter, digit, '.', '/', '\', '-', '_') directly before or after it, so
// "missing-a.txt" does not quote "a.txt". Any one such occurrence counts.
func quotesWhole(evidence, where string) bool {
	if where == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(evidence[from:], where)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(where)
		before, _ := utf8.DecodeLastRuneInString(evidence[:start])
		after, _ := utf8.DecodeRuneInString(evidence[end:])
		if !isPointerPathRune(before) && !isPointerPathRune(after) {
			return true
		}
		_, size := utf8.DecodeRuneInString(evidence[start:])
		from = start + size
	}
}

// isPointerPathRune is a path character for quotesWhole. Unlike isPathRune it
// takes any Unicode letter or digit and the backslash of a Windows path.
func isPointerPathRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(`./\-_`, r)
}

// criterionIndex is the 1-based position of the one acceptance criterion text
// names once both are normalized as fingerprints normalize them, or 0 when it
// names none or several.
func criterionIndex(text string, criteria []string) int {
	key := verdict.NormalizeKey(text)
	n := 0
	for i, c := range criteria {
		if verdict.NormalizeKey(c) != key {
			continue
		}
		if n != 0 {
			return 0
		}
		n = i + 1
	}
	return n
}
