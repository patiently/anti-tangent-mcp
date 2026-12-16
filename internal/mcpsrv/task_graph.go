package mcpsrv

import (
	"fmt"
	"strings"

	"github.com/patiently/anti-tangent-mcp/internal/planparser"
	"github.com/patiently/anti-tangent-mcp/internal/verdict"
)

// taskGraph holds a plan's **Depends on:** edges between positions in its task
// slice. Positions, not heading numbers: several headings can carry one number.
type taskGraph struct {
	tasks []planparser.RawTask
	// deps[i] are the positions task i depends on directly. A reference that
	// does not resolve to one other task adds no edge and is in unknown, one
	// evidence line each.
	deps    [][]int
	unknown []string
	// reached caches reach per position.
	reached map[int]map[int]bool
}

func newTaskGraph(tasks []planparser.RawTask) *taskGraph {
	g := &taskGraph{tasks: tasks, deps: make([][]int, len(tasks)), reached: map[int]map[int]bool{}}
	byNumber := map[int][]int{}
	for i := range tasks {
		n := taskNumber(tasks, i)
		byNumber[n] = append(byNumber[n], i)
	}
	for i, t := range tasks {
		for _, n := range t.DependsOn {
			switch at := byNumber[n]; {
			case len(at) == 0:
				g.addUnknown(i, "Task %d, which is not in the plan", n)
			case len(at) > 1:
				g.addUnknown(i, "Task %d, a number %d headings carry", n, len(at))
			case at[0] == i:
				g.addUnknown(i, "itself")
			default:
				g.deps[i] = append(g.deps[i], at[0])
			}
		}
		for _, item := range t.UnresolvedDependsOn {
			g.addUnknown(i, "%s, which is not a task number", quoteValue(item))
		}
	}
	return g
}

func (g *taskGraph) addUnknown(i int, format string, args ...any) {
	g.unknown = append(g.unknown, fmt.Sprintf("Task %d depends on ", taskNumber(g.tasks, i))+fmt.Sprintf(format, args...))
}

// reach returns every position task i depends on, directly or transitively.
// It contains i itself only when i is in a cycle.
func (g *taskGraph) reach(i int) map[int]bool {
	if r, ok := g.reached[i]; ok {
		return r
	}
	r := map[int]bool{}
	stack := append([]int(nil), g.deps[i]...)
	for len(stack) > 0 {
		j := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if !r[j] {
			r[j] = true
			stack = append(stack, g.deps[j]...)
		}
	}
	g.reached[i] = r
	return r
}

// dependsOnAny reports whether task i depends on any of the positions in on.
func (g *taskGraph) dependsOnAny(i int, on []int) bool {
	for _, j := range on {
		if g.reach(i)[j] {
			return true
		}
	}
	return false
}

// cycles returns one evidence line per group of tasks that all depend on each
// other, leaving out a task that only leads into the group.
func (g *taskGraph) cycles() []string {
	var lines []string
	grouped := map[int]bool{}
	for i := range g.tasks {
		if grouped[i] || !g.reach(i)[i] {
			continue
		}
		var names []string
		for _, j := range g.cycleOf(i) {
			grouped[j] = true
			names = append(names, fmt.Sprintf("Task %d", taskNumber(g.tasks, j)))
		}
		lines = append(lines, strings.Join(names, ", ")+" depend on each other")
	}
	return lines
}

// cycleOf returns the positions that depend on task i and that task i depends
// on, i included when it is in a cycle.
func (g *taskGraph) cycleOf(i int) []int {
	var out []int
	for j := range g.tasks {
		if g.reach(i)[j] && g.reach(j)[i] {
			out = append(out, j)
		}
	}
	return out
}

// overlaps returns one evidence line per path that two tasks list when neither
// depends on the other. A plan in which no task has a **Depends on:** or
// **Tier:** header makes no claim that its tasks run in parallel, so it has
// none.
func (g *taskGraph) overlaps() []string {
	if !g.hasDispatchHeader() {
		return nil
	}
	var lines []string
	listedBy := map[string][]int{}
	for j, t := range g.tasks {
		for _, p := range planparser.ListedPaths(t.Body) {
			lines = append(lines, g.overlapsWith(j, p, listedBy[p])...)
			listedBy[p] = append(listedBy[p], j)
		}
	}
	return lines
}

// overlapsWith returns an evidence line for each of the earlier tasks listing
// path that has no dependency on task j in either direction.
func (g *taskGraph) overlapsWith(j int, path string, earlier []int) []string {
	var lines []string
	for _, i := range earlier {
		if !g.reach(i)[j] && !g.reach(j)[i] {
			lines = append(lines, fmt.Sprintf("Task %d and Task %d both list `%s`, and neither depends on the other",
				taskNumber(g.tasks, i), taskNumber(g.tasks, j), path))
		}
	}
	return lines
}

func (g *taskGraph) hasDispatchHeader() bool {
	for _, t := range g.tasks {
		if t.HasDispatchHeader {
			return true
		}
	}
	return false
}

// checkTaskGraph reports what makes a plan's **Depends on:** and **Tier:**
// headers unsafe to dispatch from, at most one finding per criterion. It needs
// no reviewer and reads nothing but the plan.
func checkTaskGraph(tasks []planparser.RawTask) []verdict.Finding {
	g := newTaskGraph(tasks)
	var badTiers []string
	for i, t := range tasks {
		if t.UnknownTier != "" {
			badTiers = append(badTiers, fmt.Sprintf("Task %d has tier %s", taskNumber(tasks, i), quoteValue(t.UnknownTier)))
		}
	}
	var out []verdict.Finding
	add := func(criterion string, lines []string, suggestion string) {
		if len(lines) == 0 {
			return
		}
		out = append(out, verdict.Finding{
			Severity:   verdict.SeverityMajor,
			Category:   verdict.CategoryOther,
			Criterion:  criterion,
			Evidence:   strings.Join(lines, "\n"),
			Suggestion: suggestion,
		})
	}
	add("depends_on_unknown", g.unknown,
		"Write `**Depends on:** none`, or a comma-separated list of other tasks in the plan, such as `Task 1, Task 3`.")
	add("depends_on_cycle", g.cycles(),
		"Remove a dependency from each cycle, or merge its tasks.")
	add("parallel_file_overlap", g.overlaps(),
		"Add a dependency between the two tasks, or merge them.")
	add("tier_invalid", badTiers,
		"Start the `**Tier:**` value with cheap, standard or frontier.")
	return out
}
