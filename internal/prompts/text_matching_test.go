package prompts

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const matcherDiff = "--- a/bot/reply.py\n+++ b/bot/reply.py\n@@ -1,0 +2,2 @@\n+def is_opt_out(reply):\n+    return \"stop\" in reply.lower()\n"

func TestRenderPre_AgentCode_Golden(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name      string
		agentCode *bool
		asks      bool
	}{
		{"pre_agent_code_absent", nil, true},
		{"pre_agent_code_false", &no, false},
		{"pre_agent_code_true", &yes, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, err := RenderPre(PreInput{Spec: sampleSpec(), AgentCode: c.agentCode})
			require.NoError(t, err)
			assert.Equal(t, c.asks, strings.Contains(out.User, "`criterion: agent_code_undeclared`"))
			golden(t, c.name, out.System+"\n---USER---\n"+out.User)
		})
	}
}

func TestRenderMid_TextMatching(t *testing.T) {
	in := MidInput{Spec: boundarySpec(), WorkingOn: "routing the reply", Diff: matcherDiff, AgentCode: true}
	out, err := RenderMid(in)
	require.NoError(t, err)
	golden(t, "mid_with_text_matching", out.System+"\n---USER---\n"+out.User)

	in.AgentCode = false
	diffOnly, err := RenderMid(in)
	require.NoError(t, err)
	assert.NotContains(t, diffOnly.User, "### Matching on free-form text")
	assert.Contains(t, diffOnly.User, matcherDiff, "a diff that was sent renders whatever agent_code is")

	in.Diff = ""
	plain, err := RenderMid(in)
	require.NoError(t, err)
	in.AgentCode = true
	noDiff, err := RenderMid(in)
	require.NoError(t, err)
	assert.Equal(t, plain.User, noDiff.User, "without a diff there are no added lines to judge")
}

func TestRenderPost_TextMatching(t *testing.T) {
	in := PostInput{Spec: boundarySpec(), Summary: "Added the opt-out check.", FinalDiff: matcherDiff, AgentCode: true}
	out, err := RenderPost(in)
	require.NoError(t, err)
	golden(t, "post_with_text_matching", out.System+"\n---USER---\n"+out.User)
	const severityRule = "OR for any `text_matching` finding"
	assert.Contains(t, out.User, severityRule)

	notAgentCode := in
	notAgentCode.AgentCode = false
	other, err := RenderPost(notAgentCode)
	require.NoError(t, err)
	assert.NotContains(t, other.User, severityRule)

	in.FinalDiff, in.Files = "", []File{{Path: "bot/reply.py", Content: "x"}}
	noDiff, err := RenderPost(in)
	require.NoError(t, err)
	in.AgentCode = false
	plain, err := RenderPost(in)
	require.NoError(t, err)
	assert.Equal(t, plain.User, noDiff.User)
}

func TestMidDiff_FenceOutrunsABacktickRun(t *testing.T) {
	out, err := RenderMid(MidInput{Spec: sampleSpec(), WorkingOn: "w", Diff: "+a ````` b\n"})
	require.NoError(t, err)
	assert.Contains(t, out.User, "``````text\n+a ````` b\n\n``````")
}

func TestImplementationGuidance_AgentCodeRule(t *testing.T) {
	plain, err := ImplementationGuidance(false)
	require.NoError(t, err)
	assert.NotContains(t, plain, "Never match on free-form text")
	agent, err := ImplementationGuidance(true)
	require.NoError(t, err)
	rule, ok := strings.CutPrefix(agent, strings.TrimRight(plain, "\n"))
	require.True(t, ok, "the rule is appended to the shared guidance")
	golden(t, "implementation_guidance_agent_code", rule)
}
