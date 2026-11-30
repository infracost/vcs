package comment

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/infracost/go-proto/pkg/tree/ai/code"
	"github.com/infracost/proto/gen/go/infracost/provider"
)

// equal fails the test, without stopping it, when got differs from want.
func equal[T any](t *testing.T, want, got T, what string) {
	t.Helper()
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("%s mismatch (-want +got):\n%s", what, diff)
	}
}

func callSite(address, file string, line int, model string) LLMCallSite {
	return LLMCallSite{
		ProjectName: "app",
		CallSite: code.CallSite{
			Address:        address,
			Filename:       file,
			StartLine:      int64(line),
			Provider:       "openai",
			Channel:        code.ChannelDirect,
			Model:          model,
			ModelFilename:  file,
			ModelStartLine: int64(line),
			ModelSource:    "literal",
			Resolved:       model != "",
		},
	}
}

func unresolvedCallSite(address, file string, line int, expr, source string) LLMCallSite {
	s := callSite(address, file, line, "")
	s.ModelExpression = expr
	s.ModelSource = source
	return s
}

func addresses(changes []llmCallSiteChange) []string {
	out := make([]string, 0, len(changes))
	for _, c := range changes {
		out = append(out, c.Site.Address)
	}
	return out
}

func TestChangedLLMCallSites(t *testing.T) {
	moved := callSite("moved", "app/a.py", 30, "gpt-4o")
	movedBefore := moved
	movedBefore.StartLine = 10

	modelChanged := callSite("model", "app/a.py", 20, "gpt-4.1")
	modelBefore := callSite("model", "app/a.py", 20, "gpt-4o")

	channelChanged := callSite("channel", "app/b.py", 1, "gpt-4o")
	channelChanged.Channel, channelChanged.Provider = code.ChannelProxy, "openrouter"
	channelBefore := callSite("channel", "app/b.py", 1, "gpt-4o")

	nowUnresolved := unresolvedCallSite("lost", "app/c.py", 5, "settings.model", "unresolved")
	wasResolved := callSite("lost", "app/c.py", 5, "gpt-4o")

	sameUnresolved := unresolvedCallSite("env", "app/c.py", 9, `os.environ["M"]`, "env:M")

	otherProject := callSite("model", "app/a.py", 20, "gpt-4.1")
	otherProject.ProjectName = "other"

	data := Data{
		LLMCallSites: []LLMCallSite{
			callSite("added", "app/a.py", 5, "gpt-4o"),
			moved, modelChanged, channelChanged, nowUnresolved, sameUnresolved,
			// The same address in another project is its own call site.
			otherProject,
			// A duplicate is listed once.
			callSite("added", "app/a.py", 5, "gpt-4o"),
		},
		PreviousLLMCallSites: []LLMCallSite{
			movedBefore, modelBefore, channelBefore, wasResolved, sameUnresolved,
			callSite("removed", "app/gone.py", 1, "gpt-4o"),
		},
	}

	resolved, unresolved := data.changedLLMCallSites()

	// Sorted by file and line; the moved and removed call sites are left out.
	equal(t, []string{"added", "model", "model", "channel"}, addresses(resolved), "addresses(resolved)")
	if resolved[0].Past != nil {
		t.Errorf("resolved[0].Past = %v, want nil", resolved[0].Past)
	}
	if resolved[1].Past == nil {
		t.Fatalf("resolved[1].Past is nil")
	}
	equal(t, "gpt-4o", resolved[1].Past.Model, "resolved[1].Past.Model")
	equal(t, "app", resolved[1].Site.ProjectName, "resolved[1].Site.ProjectName")
	if resolved[2].Past != nil {
		t.Errorf("resolved[2].Past = %v, want nil", resolved[2].Past)
	}
	equal(t, "other", resolved[2].Site.ProjectName, "resolved[2].Site.ProjectName")

	equal(t, []string{"lost"}, addresses(unresolved), "addresses(unresolved)")
	if unresolved[0].Past == nil {
		t.Fatalf("unresolved[0].Past is nil")
	}
	if !unresolved[0].Past.Resolved {
		t.Errorf("unresolved[0].Past.Resolved is false")
	}
}

func TestChangedLLMCallSitesUnresolvedExpression(t *testing.T) {
	before := unresolvedCallSite("env", "app/c.py", 9, "settings.model", "unresolved")
	after := unresolvedCallSite("env", "app/c.py", 9, "settings.other_model", "unresolved")

	data := Data{LLMCallSites: []LLMCallSite{after}, PreviousLLMCallSites: []LLMCallSite{before}}
	resolved, unresolved := data.changedLLMCallSites()
	if len(resolved) != 0 {
		t.Errorf("resolved = %v, want empty", resolved)
	}
	equal(t, []string{"env"}, addresses(unresolved), "addresses(unresolved)")
}

func TestProcessLLMCallSitesTruncates(t *testing.T) {
	var data Data
	for i := range LLMCallSiteLimit + 3 {
		data.LLMCallSites = append(data.LLMCallSites, callSite(string(rune('a'+i)), "app/a.py", i+1, "gpt-4o"))
	}

	inputs := new(Inputs)
	data.processLLMCallSites(inputs, nil)
	equal(t, "🤖 This pull request adds or changes 13 LLM call sites", inputs.LLMCallSitesSentence, "inputs.LLMCallSitesSentence")
	equal(t, LLMCallSiteLimit, len(inputs.LLMCallSiteRows), "len(inputs.LLMCallSiteRows)")
	equal(t, 3, inputs.LLMCallSitesTruncated, "inputs.LLMCallSitesTruncated")
	if len(inputs.UnresolvedLLMCallSitesSentence) != 0 {
		t.Errorf("inputs.UnresolvedLLMCallSitesSentence = %v, want empty", inputs.UnresolvedLLMCallSitesSentence)
	}
}

func TestProcessLLMCallSitesEscapes(t *testing.T) {
	site := callSite("x", "app/a|b.py", 3, "gpt|`4`")
	site.Provider = "evil|<b>"

	inputs := new(Inputs)
	(&Data{LLMCallSites: []LLMCallSite{site}}).processLLMCallSites(inputs, nil)

	if len(inputs.LLMCallSiteRows) != 1 {
		t.Fatalf("len(inputs.LLMCallSiteRows) = %d, want %d", len(inputs.LLMCallSiteRows), 1)
	}
	row := inputs.LLMCallSiteRows[0]
	equal(t, "`app/a\\|b.py:3`", row.Location, "row.Location")
	equal(t, "`` gpt\\|`4` ``", row.Model, "row.Model")
	equal(t, "`evil\\|<b>`", row.Provider, "row.Provider")
}

func TestLLMCallSiteAnnotations(t *testing.T) {
	added := callSite("added", "app/a.py", 5, "gpt-4o")

	changed := callSite("changed", "app/a.py", 20, "gpt-4.1")
	changed.ModelFilename, changed.ModelStartLine = "app/.env", 3
	changedBefore := callSite("changed", "app/a.py", 20, "gpt-4o")
	changedBefore.ModelFilename, changedBefore.ModelStartLine = "app/.env", 3

	unresolved := unresolvedCallSite("env", "app/b.py", 7, `os.environ["CHAT_MODEL"]`, "env:CHAT_MODEL")

	// A deprecated-models failure on this call's line takes its place.
	failing := callSite("failing", "app/chat.py", 12, "gpt-4-0613")

	data := Data{
		AIPolicyResults: []*provider.FinopsPolicyResult{{
			PolicyName:                  "Deprecated models",
			PolicySlug:                  "deprecated-models",
			IncludeInPullRequestComment: true,
			FailingResources: []*provider.FinopsPolicyFailingResource{{
				Id: "failing", CauseAddress: "app/chat.py:12", Path: "app/chat.py", StartLine: 12,
				Issues: []*provider.FinopsResourceIssue{{Description: "`gpt-4-0613` is retired."}},
			}},
		}},
		LLMCallSites:         []LLMCallSite{failing, unresolved, changed, added},
		PreviousLLMCallSites: []LLMCallSite{changedBefore},
	}

	got := BuildAnnotations(data)
	if len(got) != 4 {
		t.Fatalf("len(got) = %d, want %d", len(got), 4)
	}

	// The policy failure comes first, then the call sites by file and line.
	equal(t, AnnotationPolicyFailure, got[0].Kind, "got[0].Kind")
	equal(t, "app/chat.py", got[0].Path, "got[0].Path")

	equal(t, AnnotationLLMCallSite, got[1].Kind, "got[1].Kind")
	equal(t, "🤖 LLM call site added", got[1].Heading(), "got[1].Heading()")
	equal(t, 5, got[1].Line, "got[1].Line")
	if len(got[1].FallbackPath) != 0 {
		t.Errorf("got[1].FallbackPath = %v, want empty", got[1].FallbackPath)
	}
	equal(t, "### 🤖 LLM call site added\n\n"+
		"**Model:** `gpt-4o`\n\n"+
		"**Provider:** `openai`\n\n"+
		"**Channel:** direct", got[1].Markdown(), "got[1].Markdown()")

	equal(t, "🤖 LLM call site changed", got[2].Heading(), "got[2].Heading()")
	equal(t, "app/.env", got[2].FallbackPath, "got[2].FallbackPath")
	equal(t, 3, got[2].FallbackLine, "got[2].FallbackLine")
	equal(t, []string{
		"**Model:** `gpt-4.1` (was `gpt-4o`)",
		"**Provider:** `openai`",
		"**Channel:** direct",
	}, got[2].Lines, "got[2].Lines")

	equal(t, "⚠️ LLM call site added, model unresolved", got[3].Heading(), "got[3].Heading()")
	equal(t, "app/b.py", got[3].Path, "got[3].Path")
	equal(t, []string{
		"**Model expression:** `os.environ[\"CHAT_MODEL\"]`",
		"**Model source:** `env:CHAT_MODEL`",
		"**Provider:** `openai`",
		"**Channel:** direct",
		"Infracost couldn't resolve this call's model, so it couldn't check the call against your AI policies.",
	}, got[3].Lines, "got[3].Lines")

	keys := map[string]bool{}
	for _, a := range got {
		if len(a.Key) == 0 {
			t.Errorf("a.Key is empty")
		}
		if keys[a.Key] {
			t.Errorf("keys are unique")
		}
		keys[a.Key] = true
	}
}

func TestLLMCallSiteAnnotationKeyFollowsWhatItShows(t *testing.T) {
	a := callSite("x", "app/a.py", 5, "gpt-4o")
	moved := a
	moved.StartLine = 50
	changed := a
	changed.Model = "gpt-4.1"

	equal(t, llmCallSiteAnnotationKey(a), llmCallSiteAnnotationKey(moved), "a move keeps the thread")
	if llmCallSiteAnnotationKey(a) == llmCallSiteAnnotationKey(changed) {
		t.Errorf("a new model posts a fresh one")
	}
}

func TestChangedLLMCallSitesModelSource(t *testing.T) {
	// The same model moved from a literal into .env: the resolved list doesn't
	// show the source, so nothing changed.
	moved := callSite("x", "app/a.py", 5, "gpt-4o")
	moved.ModelSource, moved.ModelFilename, moved.ModelStartLine = "env:OPENAI_MODEL", "app/.env", 3
	data := Data{LLMCallSites: []LLMCallSite{moved}, PreviousLLMCallSites: []LLMCallSite{callSite("x", "app/a.py", 5, "gpt-4o")}}
	resolved, unresolved := data.changedLLMCallSites()
	if len(resolved)+len(unresolved) != 0 {
		t.Errorf("changedLLMCallSites() = %v, %v, want none", resolved, unresolved)
	}
	equal(t, llmCallSiteAnnotationKey(callSite("x", "app/a.py", 5, "gpt-4o")), llmCallSiteAnnotationKey(moved), "key ignores a resolved model's source")

	// An unresolved one shows its source, so a new source is a change.
	before := unresolvedCallSite("y", "app/b.py", 7, `os.environ["M"]`, "env:M")
	after := unresolvedCallSite("y", "app/b.py", 7, `os.environ["M"]`, "env:N")
	data = Data{LLMCallSites: []LLMCallSite{after}, PreviousLLMCallSites: []LLMCallSite{before}}
	_, unresolved = data.changedLLMCallSites()
	equal(t, []string{"y"}, addresses(unresolved), "addresses(unresolved)")
}

func TestChangedLLMCallSitesDuplicatesKeepFirst(t *testing.T) {
	first := callSite("x", "app/a.py", 5, "gpt-4o")
	second := callSite("x", "app/a.py", 5, "gpt-4.1")
	data := Data{
		LLMCallSites:         []LLMCallSite{first, second},
		PreviousLLMCallSites: []LLMCallSite{first, second},
	}
	resolved, unresolved := data.changedLLMCallSites()
	if len(resolved)+len(unresolved) != 0 {
		t.Errorf("changedLLMCallSites() = %v, %v, want none", resolved, unresolved)
	}
}

func TestPlaceAnnotations(t *testing.T) {
	changed := map[string]bool{"app/a.py:5": true, "app/.env:3": true, "app/chat.py:12": true, "app/.env:9": true}
	inDiff := func(path string, line int) bool { return changed[fmt.Sprintf("%s:%d", path, line)] }

	policy := Annotation{Path: "app/chat.py", Line: 12, PolicyType: "AI", Key: "policy"}
	offDiffPolicy := Annotation{Path: "app/x.py", Line: 1, PolicyType: "AI", Key: "policy-off"}
	site := func(key, path string, line int, fallbackPath string, fallbackLine int) Annotation {
		return Annotation{
			Kind: AnnotationLLMCallSite, Path: path, Line: line,
			FallbackPath: fallbackPath, FallbackLine: fallbackLine,
			Title: "🤖 LLM call site changed", Lines: []string{"**Model:** `gpt-4.1` (was `gpt-4o`)"}, Key: key,
		}
	}

	got := PlaceAnnotations([]Annotation{
		policy,
		offDiffPolicy,
		// On its own changed line, though its model line changed too.
		site("own", "app/a.py", 5, "app/.env", 3),
		// Off the diff: two move to .env:3 and merge.
		site("env-1", "app/b.py", 20, "app/.env", 3),
		site("env-2", "app/c.py", 40, "app/.env", 3),
		// Off the diff, alone on its fallback.
		site("env-alone", "app/d.py", 8, "app/.env", 9),
		// Off the diff, fallback off the diff too.
		site("dropped", "app/e.py", 1, "app/.env", 99),
		// No fallback.
		site("no-fallback", "app/f.py", 1, "", 0),
		// Its fallback is the policy's line.
		site("held", "app/g.py", 2, "app/chat.py", 12),
	}, inDiff)

	keys := make([]string, 0, len(got))
	for _, a := range got {
		keys = append(keys, a.Key)
	}
	merged := annotationKey("llm-call-sites", "env-1\x00env-2", "app/.env")
	equal(t, []string{"policy", "own", merged, "env-alone"}, keys, "keys")

	equal(t, "app/a.py", got[1].Path, "got[1].Path")
	equal(t, []string{"**Model:** `gpt-4.1` (was `gpt-4o`)"}, got[1].Lines, "got[1].Lines")

	equal(t, "app/.env", got[2].Path, "got[2].Path")
	equal(t, 3, got[2].Line, "got[2].Line")
	equal(t, "### 🤖 2 LLM call sites added or changed\n\n"+
		"#### 🤖 LLM call site changed: `app/b.py:20`\n\n"+
		"**Model:** `gpt-4.1` (was `gpt-4o`)\n\n"+
		"#### 🤖 LLM call site changed: `app/c.py:40`\n\n"+
		"**Model:** `gpt-4.1` (was `gpt-4o`)", got[2].Markdown(), "got[2].Markdown()")

	equal(t, "app/.env", got[3].Path, "got[3].Path")
	equal(t, 9, got[3].Line, "got[3].Line")
	equal(t, []string{"**Call site:** `app/d.py:8`", "**Model:** `gpt-4.1` (was `gpt-4o`)"}, got[3].Lines, "got[3].Lines")
}

func TestPlaceAnnotationsMergedUnresolvedTitle(t *testing.T) {
	inDiff := func(path string, _ int) bool { return path == "app/.env" }
	resolved := Annotation{Kind: AnnotationLLMCallSite, Path: "app/a.py", Line: 1, FallbackPath: "app/.env", FallbackLine: 3, Title: "🤖 LLM call site changed", Key: "a"}
	unresolved := Annotation{Kind: AnnotationLLMCallSite, Path: "app/b.py", Line: 1, FallbackPath: "app/.env", FallbackLine: 3, Title: unresolvedIcon + " LLM call site changed, model unresolved", Key: "b"}

	got := PlaceAnnotations([]Annotation{resolved, unresolved}, inDiff)
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	equal(t, "⚠️ 2 LLM call sites added or changed", got[0].Heading(), "got[0].Heading()")
}

func TestLLMCallSiteAnnotationKeyUnnamedChannel(t *testing.T) {
	unknown := callSite("x", "app/a.py", 5, "gpt-4o")
	unknown.Channel = code.ChannelUnknown
	newer := unknown
	newer.Channel = code.Channel(99)

	if !llmCallSiteDiffers(unknown, newer) {
		t.Fatalf("llmCallSiteDiffers() = false, want true")
	}
	if llmCallSiteAnnotationKey(unknown) == llmCallSiteAnnotationKey(newer) {
		t.Errorf("the key should change with the channel, as the comparison does")
	}
}
