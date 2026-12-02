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

	// A deprecated-models failure is on this call's line. Both are built:
	// PlaceAnnotations decides which is posted.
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
	if len(got) != 5 {
		t.Fatalf("len(got) = %d, want %d", len(got), 5)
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

	equal(t, AnnotationLLMCallSite, got[4].Kind, "got[4].Kind")
	equal(t, "app/chat.py", got[4].Path, "got[4].Path")
	equal(t, 12, got[4].Line, "got[4].Line")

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

	got, failingKeys := PlaceAnnotations([]Annotation{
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
	// The merged members' and the held one's own keys aren't failing, so an
	// earlier thread of theirs is resolved. Annotations off the diff keep
	// theirs.
	equal(t, []string{"policy", "policy-off", "own", "env-alone", "dropped", "no-fallback", merged}, failingKeys, "failingKeys")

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

	got, _ := PlaceAnnotations([]Annotation{resolved, unresolved}, inDiff)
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

func TestChangedLLMCallSitesInsertedAbove(t *testing.T) {
	const scope = `model_call["app/a.py"]["run"]["chat.completions.create"]`
	at := func(index, line int, model string) LLMCallSite {
		return callSite(fmt.Sprintf("%s[%d]", scope, index), "app/a.py", line, model)
	}
	onLines := func(lines ...int) func(string, int) bool {
		return func(path string, line int) bool {
			for _, l := range lines {
				if path == "app/a.py" && line == l {
					return true
				}
			}
			return false
		}
	}
	type row struct {
		Line  int64
		Added bool
	}
	rows := func(changes []llmCallSiteChange) []row {
		out := make([]row, 0, len(changes))
		for _, c := range changes {
			out = append(out, row{c.Site.StartLine, c.added()})
		}
		return out
	}

	tests := []struct {
		name    string
		head    []LLMCallSite
		base    []LLMCallSite
		changed func(string, int) bool
		want    []row
	}{
		{
			// The new call takes the old one's index, and the old one moves to
			// line 25 at index 1.
			name:    "same model above",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(20, 21, 22, 23, 24),
			want:    []row{{20, true}},
		},
		{
			name:    "other model above",
			head:    []LLMCallSite{at(0, 20, "gpt-4.1"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(20, 21, 22, 23, 24),
			want:    []row{{20, true}},
		},
		{
			name:    "below, as before",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4.1")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(25),
			want:    []row{{25, true}},
		},
		{
			// A call inserted at the top, and the next one's arguments edited
			// on its line. The last call is unchanged, so address matching
			// is wrong. Taking the new call leaves nothing differing.
			name:    "fewest differences",
			head:    []LLMCallSite{at(0, 10, "claude-sonnet-4"), at(1, 15, "gpt-4o"), at(2, 20, "claude-sonnet-4")},
			base:    []LLMCallSite{at(0, 15, "gpt-4o"), at(1, 20, "claude-sonnet-4")},
			changed: onLines(10, 15),
			want:    []row{{10, true}},
		},
		{
			// A call appended below, and the existing one's model changed.
			// Address matching is right, so it is kept.
			name:    "append below and edit",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1"), at(1, 20, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o")},
			changed: onLines(10, 20),
			want:    []row{{10, false}, {20, true}},
		},
		{
			name:    "append below and edit, without the diff",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1"), at(1, 20, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o")},
			changed: nil,
			want:    []row{{10, false}, {20, true}},
		},
		{
			name:    "without the diff, by address",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: nil,
			want:    []row{{25, true}},
		},
		{
			// Too few calls on changed lines for the extra one: by address.
			name:    "diff doesn't cover it",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(),
			want:    []row{{25, true}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			data := Data{LLMCallSites: tt.head, PreviousLLMCallSites: tt.base, ChangedLine: tt.changed}
			resolved, unresolved := data.changedLLMCallSites()
			equal(t, tt.want, rows(append(resolved, unresolved...)), "rows")
		})
	}
}

func TestChangedLLMCallSitesGroupsByScopeAndProject(t *testing.T) {
	// The other scope's and the other project's calls don't count towards
	// this group, and an address without an index is matched by address.
	a := callSite(`model_call["app/a.py"]["run"]["create"][0]`, "app/a.py", 20, "gpt-4o")
	inserted := callSite(`model_call["app/a.py"]["run"]["create"][0]`, "app/a.py", 10, "gpt-4o")
	shifted := callSite(`model_call["app/a.py"]["run"]["create"][1]`, "app/a.py", 20, "gpt-4o")
	other := callSite(`model_call["app/a.py"]["other"]["create"][0]`, "app/a.py", 40, "gpt-4o")
	otherProject := shifted
	otherProject.ProjectName = "api"
	noIndex := callSite("custom", "app/b.py", 3, "gpt-4o")

	data := Data{
		LLMCallSites:         []LLMCallSite{inserted, shifted, other, otherProject, noIndex},
		PreviousLLMCallSites: []LLMCallSite{a, other, noIndex},
		ChangedLine:          func(path string, line int) bool { return path == "app/a.py" && line == 10 },
	}
	resolved, _ := data.changedLLMCallSites()
	var got []string
	for _, c := range resolved {
		got = append(got, fmt.Sprintf("%s %s:%d", c.Site.ProjectName, c.Site.Filename, c.Site.StartLine))
	}
	equal(t, []string{"app app/a.py:10", "api app/a.py:20"}, got, "listed")
}

func TestLLMCallSiteGroup(t *testing.T) {
	for address, want := range map[string]struct {
		group string
		index int
		ok    bool
	}{
		`model_call["a.py"]["run"]["create"][2]`:   {"app\x00" + `model_call["a.py"]["run"]["create"]`, 2, true},
		`model_call["a.py"]["run"]["create"]["x"]`: {"", 0, false},
		`model_call["a.py"]["run"]["create"][-1]`:  {"", 0, false},
		"custom": {"", 0, false},
	} {
		group, index, ok := llmCallSiteGroup(LLMCallSite{ProjectName: "app", CallSite: code.CallSite{Address: address}})
		equal(t, want.group, group, address+" group")
		equal(t, want.index, index, address+" index")
		equal(t, want.ok, ok, address+" ok")
	}
}

func TestChoicesCaps(t *testing.T) {
	equal(t, 10, choices(5, 2), "choices(5, 2)")
	equal(t, 1, choices(3, 0), "choices(3, 0)")
	if c := choices(40, 20); c <= maxLLMCallSiteChoices {
		t.Errorf("choices(40, 20) = %d, want more than %d", c, maxLLMCallSiteChoices)
	}
}

func TestPlaceAnnotationsPolicyOnCallLine(t *testing.T) {
	// The PR changes only the model in .env, to a deprecated one. The new AI
	// failure is on the call's line, which the PR didn't touch.
	site := callSite("x", "app/chat.py", 40, "gpt-4-0613")
	site.ModelFilename, site.ModelStartLine, site.ModelSource = "app/.env", 3, "env:CHAT_MODEL"
	before := site
	before.Model = "gpt-4o"
	data := Data{
		AIPolicyResults: []*provider.FinopsPolicyResult{{
			PolicyName:                  "Deprecated models",
			PolicySlug:                  "deprecated-models",
			IncludeInPullRequestComment: true,
			FailingResources: []*provider.FinopsPolicyFailingResource{{
				Id: "x", CauseAddress: "app/chat.py:40", Path: "app/chat.py", StartLine: 40,
				Issues: []*provider.FinopsResourceIssue{{Description: "`gpt-4-0613` is retired."}},
			}},
		}},
		LLMCallSites:         []LLMCallSite{site},
		PreviousLLMCallSites: []LLMCallSite{before},
	}
	all := BuildAnnotations(data)

	// The failure's line isn't in the diff, so the call site goes to .env.
	got, _ := PlaceAnnotations(all, func(path string, line int) bool { return path == "app/.env" && line == 3 })
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	equal(t, AnnotationLLMCallSite, got[0].Kind, "got[0].Kind")
	equal(t, "app/.env", got[0].Path, "got[0].Path")

	// When the call's line is in the diff, the failure is posted there and
	// the call site isn't. Its key isn't failing, so its thread on .env from
	// an earlier push is resolved.
	got, failingKeys := PlaceAnnotations(all, func(path string, line int) bool {
		return (path == "app/.env" && line == 3) || (path == "app/chat.py" && line == 40)
	})
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	equal(t, AnnotationPolicyFailure, got[0].Kind, "got[0].Kind")
	equal(t, []string{all[0].Key}, failingKeys, "failingKeys")
}
