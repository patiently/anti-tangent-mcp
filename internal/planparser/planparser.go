// Package planparser splits an implementation-plan markdown string into a
// preamble and an ordered list of tasks. It is intentionally minimal: each
// task's body is returned verbatim including its heading line so the reviewer
// LLM sees the same text the human wrote.
package planparser

import (
	"regexp"
	"strings"
)

// RawTask is one task carved out of a plan markdown document.
type RawTask struct {
	// Title is the heading text after the leading "#"s — for example, "Task 4: Add /healthz endpoint".
	Title string
	// Body is the full task content including the task heading line at its source level (e.g. "### Task N: …").
	Body string
	// HasStructuredHeader is true iff the body contains both **Goal:** and
	// **Acceptance criteria:** markers, matched case-insensitively. Reported
	// as plan-header adoption telemetry by validate_plan; never sent to the
	// reviewer.
	HasStructuredHeader bool
	// Kind is the task's **Kind:** header: TaskKindExperiment, or
	// TaskKindBuild when the header is absent or unknown. Rung is its
	// **Rung:** header, one of Rungs, or "". UnknownKind and UnknownRung hold
	// a header value that is present and not recognised.
	Kind        string
	Rung        string
	UnknownKind string
	UnknownRung string
	// DependsOn lists the task numbers the **Depends on:** header names, and
	// UnresolvedDependsOn its items that are not a task number. The parser
	// does not check that a number names a task in the plan.
	DependsOn           []int
	UnresolvedDependsOn []string
	// Tier is the **Tier:** header: TierCheap, TierStandard or TierFrontier,
	// the last also when the header is absent, empty or unknown. UnknownTier
	// holds a first word that names no tier.
	Tier        string
	UnknownTier string
	// HasDispatchHeader is true when the body has a **Depends on:** or
	// **Tier:** line, even an empty one.
	HasDispatchHeader bool
}

// taskHeadingRe matches task heading lines at heading levels h2–h4, e.g.
// "### Task 4: Add /healthz endpoint" (canonical, per the writing-plans
// template) as well as "## Task 4: …" / "#### Task 4: …". Tolerating the
// level keeps a one-character heading drift from parsing to zero tasks and
// failing the first validate_plan call.
var taskHeadingRe = regexp.MustCompile(`(?m)^#{2,4} Task \d+:.*$`)

// SplitTasks carves planText into a preamble and an ordered list of RawTask.
// The preamble is everything before the first task heading (empty if the plan
// starts with a heading). If no headings match, tasks is nil and preamble is
// the full input.
func SplitTasks(planText string) ([]RawTask, string) {
	if planText == "" {
		return nil, ""
	}
	matches := taskHeadingRe.FindAllStringIndex(planText, -1)
	if len(matches) == 0 {
		return nil, planText
	}

	// Filter out matches that are inside fenced code blocks.
	matches = filterFencedMatches(planText, matches)
	if len(matches) == 0 {
		return nil, planText
	}

	preamble := planText[:matches[0][0]]
	tasks := make([]RawTask, 0, len(matches))
	for i, m := range matches {
		end := len(planText)
		if i+1 < len(matches) {
			end = matches[i+1][0]
		}
		body := planText[m[0]:end]
		// Title: heading line minus the leading "#"s, trimmed (level-agnostic).
		headingLine := planText[m[0]:m[1]]
		title := strings.TrimSpace(strings.TrimLeft(headingLine, "#"))
		kind, unknownKind, rung, unknownRung := taskKinds(body)
		deps, unresolvedDeps := dependsOn(body)
		tier, unknownTier := taskTier(body)
		tasks = append(tasks, RawTask{
			Title:               title,
			Body:                body,
			HasStructuredHeader: hasStructuredHeader(body),
			Kind:                kind,
			Rung:                rung,
			UnknownKind:         unknownKind,
			UnknownRung:         unknownRung,
			DependsOn:           deps,
			UnresolvedDependsOn: unresolvedDeps,
			Tier:                tier,
			UnknownTier:         unknownTier,
			HasDispatchHeader:   hasDispatchHeader(body),
		})
	}
	return tasks, preamble
}

// filterFencedMatches removes any match indices that fall inside fenced code blocks.
func filterFencedMatches(planText string, matches [][]int) [][]int {
	lines := strings.Split(planText, "\n")
	inFence := false
	lineFences := make(map[int]bool) // lineNumber -> isInsideFence

	// Build a map of which lines are inside fences.
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
		}
		lineFences[i] = inFence
	}

	// Filter matches: keep only those on lines outside fences.
	var filtered [][]int
	for _, m := range matches {
		// Find which line this match is on.
		lineNum := 0
		pos := 0
		for i, line := range lines {
			if pos <= m[0] && m[0] < pos+len(line)+1 {
				lineNum = i
				break
			}
			pos += len(line) + 1
		}
		if !lineFences[lineNum] {
			filtered = append(filtered, m)
		}
	}
	return filtered
}

// structuredGoalRE and structuredACRE match the two header markers
// case-insensitively. Case matters here: superpowers' writing-plans skill —
// the dominant plan generator — emits "**Acceptance Criteria:**" with a
// capital C and grep-enforces it, so a case-sensitive match scored every
// plan it produced as headerless.
var (
	structuredGoalRE = regexp.MustCompile(`(?i)\*\*Goal:\*\*`)
	structuredACRE   = regexp.MustCompile(`(?i)\*\*Acceptance criteria:\*\*`)
)

func hasStructuredHeader(body string) bool {
	return structuredGoalRE.MatchString(body) && structuredACRE.MatchString(body)
}
