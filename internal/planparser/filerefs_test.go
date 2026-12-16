package planparser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFileRefs_Basic(t *testing.T) {
	body := "### Task 1: t\n\n**Files:**\n" +
		"- Create: `internal/a/a.go`\n" +
		"- Modify: `internal/b/b.go` (lines 10-20)\n" +
		"- Delete: internal/c/c.go\n\n" +
		"**Acceptance Criteria:**\n- [ ] x\n"

	refs := FileRefs(body)
	assert.Equal(t, []string{"internal/a/a.go"}, refs.Create)
	assert.Equal(t, []string{"internal/b/b.go"}, refs.Modify)
	assert.Equal(t, []string{"internal/c/c.go"}, refs.Delete)
}

func TestFileRefs_CreateOrModifyCountsAsBoth(t *testing.T) {
	refs := FileRefs("**Files:**\n- Create/Modify: `x.go`\n")
	assert.Equal(t, []string{"x.go"}, refs.Create)
	assert.Equal(t, []string{"x.go"}, refs.Modify)
}

func TestFileRefs_CaseAndBulletTolerance(t *testing.T) {
	refs := FileRefs("**Files:**\n* modify: `x.go`\n-   MODIFY:   `y.go`\n")
	assert.Equal(t, []string{"x.go", "y.go"}, refs.Modify)
}

func TestFileRefs_NoFilesSection(t *testing.T) {
	refs := FileRefs("### Task 1: t\n\n**Goal:** g\n\n- Modify: `x.go`\n")
	assert.Empty(t, refs.Create)
	assert.Empty(t, refs.Modify)
	assert.Empty(t, refs.Delete)
}

func TestFileRefs_StopsAtSectionEnd(t *testing.T) {
	body := "**Files:**\n- Modify: `a.go`\n\n**Steps:**\n- Modify: `b.go`\n"
	refs := FileRefs(body)
	assert.Equal(t, []string{"a.go"}, refs.Modify, "bullets under a later section are not file refs")
}

func TestFileRefs_TestPrefixIgnored(t *testing.T) {
	refs := FileRefs("**Files:**\n- Test: `a_test.go`\n- Modify: `a.go`\n")
	assert.Equal(t, []string{"a.go"}, refs.Modify)
	assert.Empty(t, refs.Create)
}

// Regression test for panic on empty tail after colon.
func TestFileRefs_EmptyPathAfterColon(t *testing.T) {
	// A bullet with only whitespace after the colon should not panic.
	refs := FileRefs("**Files:**\n- Modify:   \n")
	assert.Empty(t, refs.Create)
	assert.Empty(t, refs.Modify)
	assert.Empty(t, refs.Delete)
}

// Regression test for unterminated backtick.
func TestFileRefs_UnterminatedBacktick(t *testing.T) {
	// A path with an opening backtick but no closing backtick should
	// extract the content after the opening backtick as the first token.
	refs := FileRefs("**Files:**\n- Modify: `abc.go\n")
	assert.Equal(t, []string{"abc.go"}, refs.Modify, "unterminated backtick should be stripped")
}

// Regression test for bare path first-token behavior.
func TestFileRefs_BarePathFirstToken(t *testing.T) {
	// A bare path with multiple whitespace-delimited tokens should
	// take only the first token.
	refs := FileRefs("**Files:**\n- Delete: foo bar.go\n")
	assert.Equal(t, []string{"foo"}, refs.Delete, "bare path should be first whitespace-delimited token")
}

// Plans anchor Modify: bullets to the lines being edited — superpowers'
// task-format reference asks for "line ranges for modifications", and this
// repo's own plans write "- Modify: `internal/verdict/parser.go:57-70`".
// The anchor is not part of the path: leaving it on makes the disk tier stat
// a path that can never exist, and stops the anchored form from matching its
// unanchored Create: twin.
func TestFileRefs_StripsTrailingLineAnchor(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"single line, backticked", "**Files:**\n- Modify: `a/b.go:57`\n", "a/b.go"},
		{"line range, backticked", "**Files:**\n- Modify: `a/b.go:57-70`\n", "a/b.go"},
		{"comma pair, backticked", "**Files:**\n- Modify: `a/b.go:57,70`\n", "a/b.go"},
		{"bare path", "**Files:**\n- Modify: a/b.go:15-23\n", "a/b.go"},
		{"anchor plus parenthetical", "**Files:**\n- Modify: `a/b.go:15-23` (the render func)\n", "a/b.go"},
		// line:column is what an editor and most greps emit. A single
		// non-repeating anchor group stripped only the trailing ":12",
		// leaving the phantom path "a/b.go:57" — which stats as missing and
		// never matches its unanchored Create: twin, i.e. exactly the bug
		// the anchor strip exists to prevent, one colon deeper.
		{"line and column", "**Files:**\n- Modify: `a/b.go:57:12`\n", "a/b.go"},
		{"range then column", "**Files:**\n- Modify: `a/b.go:57-70:12`\n", "a/b.go"},
		{"bare line and column", "**Files:**\n- Modify: a/b.go:57:12\n", "a/b.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, FileRefs(tc.body).Modify)
		})
	}
}

// The anchor strip must not eat anything that merely contains a colon. A
// Windows drive letter has no digits after its colon and is not at the end
// of the string; a URL scheme is followed by slashes; a filename that ends
// in digits has no colon before them.
func TestFileRefs_LineAnchorStripLeavesOtherColonsAlone(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"windows drive letter", "**Files:**\n- Modify: `C:\\repo\\a.go`\n", `C:\repo\a.go`},
		{"url", "**Files:**\n- Modify: `https://example.com/a.go`\n", "https://example.com/a.go"},
		{"filename ending in digits", "**Files:**\n- Modify: `migrations/0042.sql`\n", "migrations/0042.sql"},
		{"colon then non-digits", "**Files:**\n- Modify: `a/b.go:head`\n", "a/b.go:head"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, []string{tc.want}, FileRefs(tc.body).Modify)
		})
	}
}

// A bullet whose path is nothing but an anchor names no file, so it must
// drop out rather than register ":15" as a path.
func TestFileRefs_AnchorOnlyPathIsDropped(t *testing.T) {
	refs := FileRefs("**Files:**\n- Modify: `:15-23`\n")
	assert.Empty(t, refs.Modify)
}

func TestLineAnchorStripsCommaLists(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"docs/SomeDoc.md:60,166,174,419", "docs/SomeDoc.md"},
		{"F.kt:27-30,40-50", "F.kt"},
		{"File.kt:27", "File.kt"},
		{"F.kt:27-30", "F.kt"},
		{"F.kt:27,30", "F.kt"},
		{"F.kt:12:3", "F.kt"},
		{"plain.go", "plain.go"},
		{`C:\x`, `C:\x`},
		{"https://example.com/a", "https://example.com/a"},
	} {
		if got := stripLineAnchor(tc.in); got != tc.want {
			t.Errorf("stripLineAnchor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A line list is written with and without a space after each comma, and may
// end in an ellipsis that elides the rest of it. Left on the path, the suffix
// is statted as part of the file name and the file reported missing.
func TestLineAnchorStripsSpacedAndElidedLists(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"a.go:6-22, 29", "a.go"},
		{"a.go:51-54, 748-753, 1394", "a.go"},
		{"a.go:1-2, 5, …", "a.go"},
		{"a.go:1-2, 5, ...", "a.go"},
		{"a.go:14-15,  64", "a.go"},
	} {
		if got := stripLineAnchor(tc.in); got != tc.want {
			t.Errorf("stripLineAnchor(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// A Files bullet can list several paths. Each must be read, or a Modify: of a
// file a later task creates goes unreported whenever it is not first on its
// line. Prose after the list must not be read as more paths.
func TestFileRefs_EveryPathOnABullet(t *testing.T) {
	cases := []struct {
		name   string
		bullet string
		want   []string
	}{
		{"backticked list with spaced anchors", "- Modify: `a/x.go:6-22, 29`, `b/y.go:1-6`, `c/z.go:1-18, 165-222`",
			[]string{"a/x.go", "b/y.go", "c/z.go"}},
		{"and and semicolon separators", "- Modify: `a.go` and `b.go`; `c.go`", []string{"a.go", "b.go", "c.go"}},
		{"prose after the first span", "- Modify: `README.md` — add a row under `## Configure`", []string{"README.md"}},
		{"code span in a sentence", "- Modify: `a.go` to call `Helper` from `b.go`", []string{"a.go"}},
		{"unquoted list", "- Modify: a.go, b.go", []string{"a.go", "b.go"}},
		{"unquoted anchor continuation", "- Modify: a.go:6-22, 29, b.go", []string{"a.go", "b.go"}},
		{"unquoted prose ends the list", "- Modify: a.go — edit it, then b.go", []string{"a.go"}},
		{"repeated path counts once", "- Modify: `a.go:1-3`, `a.go:9`", []string{"a.go"}},
		{"glob dropped", "- Modify: `testdata/pre_*.golden`, `testdata/b.golden`", []string{"testdata/b.golden"}},
		{"brace pattern dropped", "- Modify: `tmpl/{pre,post}.tmpl`", nil},
		{"unquoted brace pattern dropped whole", "- Modify: main.go, {pre,post}.tmpl", []string{"main.go"}},
		{"unquoted brace pattern with directory prefix drops a later bare name as its sibling", "- Modify: a.go, tmpl/{x,y,z}.tmpl, b.go", []string{"a.go"}},
		{"unquoted brace pattern with no directory keeps a later bare name", "- Modify: a.go, {x,y}.tmpl, b.go", []string{"a.go", "b.go"}},
		{"sibling shorthand dropped", "- Modify: `testdata/pre.golden`, `post.golden`", []string{"testdata/pre.golden"}},
		{"sibling after a dropped pattern", "- Modify: `testdata/*.golden`, `post.golden`", nil},
		{"slash-free list kept", "- Modify: `go.mod`, `go.sum`", []string{"go.mod", "go.sum"}},
		{"stray word after the first path dropped", "- Modify: `main.go` and `Run`", []string{"main.go"}},
		{"symbol after the first path dropped", "- Modify: `main.go`, `run()`", []string{"main.go"}},
		{"etc. dropped", "- Modify: a.go, b.go, etc.", []string{"a.go", "b.go"}},
		{"bare stray word dropped", "- Modify: README.md, twice", []string{"README.md"}},
		{"later dotted path kept", "- Modify: `Makefile`, `go.mod`", []string{"Makefile", "go.mod"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := FileRefs("**Files:**\n" + tc.bullet + "\n").Modify
			if len(tc.want) == 0 {
				assert.Empty(t, got)
				return
			}
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestFileRefs_VerbsApplyToEveryPath(t *testing.T) {
	refs := FileRefs("**Files:**\n- Create/Modify: `a.go`, `b.go`\n")
	assert.Equal(t, []string{"a.go", "b.go"}, refs.Create)
	assert.Equal(t, []string{"a.go", "b.go"}, refs.Modify)
}

func TestListedPaths_EveryLabelledBulletOfTheFilesSection(t *testing.T) {
	body := "### Task 1: x\n\n**Goal:** g\n\n**Files:**\n" +
		"- Create: `pkg/new.go`\n" +
		"- Modify: `pkg/old.go:10-20`, `pkg/other.go`\n" +
		"- Test: `pkg/new_test.go`\n" +
		"* Test (create): `pkg/old_test.go`\n" +
		"- Modify: `pkg/new.go`\n" +
		"- no label here\n" +
		"\n**Steps:**\n- Create: `pkg/not_listed.go`\n"
	assert.Equal(t,
		[]string{"pkg/new.go", "pkg/old.go", "pkg/other.go", "pkg/new_test.go", "pkg/old_test.go"},
		ListedPaths(body))
	assert.Nil(t, ListedPaths("**Files:**\n- `pkg/unlabelled.go`\n- no label here\n"),
		"a bullet with no `label:` contributes nothing, even when it names a path")
	for _, header := range []string{
		"- **Depends on**: none",
		"- **Depends on:** `pkg/dep.go`",
		"* **Tier:** standard - follows `pkg/tier.go`",
		"- **Tier**: cheap, see `pkg/tier.go`",
	} {
		assert.Equal(t, []string{"a.go", "b.go"},
			ListedPaths("**Files:**\n- Create: `a.go`\n"+header+"\n- Modify: `b.go`\n"),
			"header %q is not a file bullet and does not end the section", header)
	}
	assert.Nil(t, ListedPaths("### Task 2: y\n\n**Goal:** g\n"), "no Files section lists nothing")
}
