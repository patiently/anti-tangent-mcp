package planparser

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Tiers a task's **Tier:** header may name.
const (
	TierCheap    = "cheap"
	TierStandard = "standard"
	TierFrontier = "frontier"
)

// The header patterns accept the colon on either side of the closing bold
// marker.
var (
	dependsOnHeaderRe = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?\*\*depends on(?::\*\*|\*\*:)(.*)$`)
	tierHeaderRe      = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?\*\*tier(?::\*\*|\*\*:)(.*)$`)
	// dispatchHeaderRe captures the label itself, so headerValue reports a
	// header that is present with an empty value.
	dispatchHeaderRe = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?(\*\*(?:depends on|tier)(?::\*\*|\*\*:))`)
	// dependsOnLabelRe captures the label for the same reason.
	dependsOnLabelRe = regexp.MustCompile(`(?i)^\s*(?:[-*]\s+)?(\*\*depends on(?::\*\*|\*\*:))`)
	dependsOnItemRe  = regexp.MustCompile(`^(?:task\s+)?(\d+)$`)
)

// hasDispatchHeader reports whether body has a **Depends on:** or **Tier:**
// line, with or without a value.
func hasDispatchHeader(body string) bool {
	_, ok := headerValue(body, dispatchHeaderRe)
	return ok
}

// HasDependsOnHeader reports whether any task of the plan has a
// **Depends on:** line, with or without a value.
func HasDependsOnHeader(planText string) bool {
	tasks, _ := SplitTasks(planText)
	return slices.ContainsFunc(tasks, func(t RawTask) bool {
		_, ok := headerValue(t.Body, dependsOnLabelRe)
		return ok
	})
}

// dependsOn reads a task body's **Depends on:** header: the task numbers it
// lists, and the items that are not a task number, lower-cased. Each appears
// once, in order. Blank items are skipped.
func dependsOn(body string) (numbers []int, unresolved []string) {
	v, _ := headerValue(body, dependsOnHeaderRe)
	items := dependsOnItems(v)
	if len(items) == 1 && items[0] == "none" {
		return nil, nil
	}
	for _, item := range items {
		n, ok := dependsOnNumber(item)
		switch {
		case !ok:
			unresolved = append(unresolved, item)
		case !slices.Contains(numbers, n):
			numbers = append(numbers, n)
		}
	}
	return numbers, unresolved
}

// dependsOnItems splits a header value on commas into its distinct non-blank
// items, without surrounding backticks.
func dependsOnItems(v string) []string {
	var items []string
	for _, item := range strings.Split(v, ",") {
		item = strings.TrimSpace(strings.Trim(strings.TrimSpace(item), "`"))
		if item != "" && !slices.Contains(items, item) {
			items = append(items, item)
		}
	}
	return items
}

func dependsOnNumber(item string) (int, bool) {
	m := dependsOnItemRe.FindStringSubmatch(item)
	if m == nil {
		return 0, false
	}
	n, err := strconv.Atoi(m[1])
	return n, err == nil
}

// taskTier reads a task body's **Tier:** header. tier is TierFrontier unless
// the header's first word names another tier; unknown is a first word that
// names none.
func taskTier(body string) (tier, unknown string) {
	v, ok := headerValue(body, tierHeaderRe)
	if !ok {
		return TierFrontier, ""
	}
	switch word := firstWord(v); word {
	case TierCheap, TierStandard, TierFrontier:
		return word, ""
	default:
		return TierFrontier, word
	}
}

// firstWord returns v's first word without the punctuation around it. A dash
// or an opening parenthesis ends the word even with no space before it, while
// a slash does not, so "cheap/standard" is not read as "cheap". A v with no
// word in it is returned whole.
func firstWord(v string) string {
	for _, field := range strings.FieldsFunc(v, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune("—–(", r)
	}) {
		if word := strings.TrimFunc(field, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSymbol(r)
		}); word != "" {
			return word
		}
	}
	return v
}
