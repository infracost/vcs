package comment

import (
	"fmt"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/infracost/go-proto/pkg/tree/ai/code"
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

func TestLLMCallSiteDiffersUnnamedChannel(t *testing.T) {
	unknown := callSite("x", "app/a.py", 5, "gpt-4o")
	unknown.Channel = code.ChannelUnknown
	newer := unknown
	newer.Channel = code.Channel(99)

	if !llmCallSiteDiffers(unknown, newer) {
		t.Fatalf("llmCallSiteDiffers() = false, want true")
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
	// Was is the base model a changed row shows.
	type row struct {
		Line int64
		Was  string
	}
	rows := func(changes []llmCallSiteChange) []row {
		out := make([]row, 0, len(changes))
		for _, c := range changes {
			r := row{Line: c.Site.StartLine}
			if c.Past != nil {
				r.Was = c.Past.Model
			}
			out = append(out, r)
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
			want:    []row{{20, ""}},
		},
		{
			name:    "other model above",
			head:    []LLMCallSite{at(0, 20, "gpt-4.1"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(20, 21, 22, 23, 24),
			want:    []row{{20, ""}},
		},
		{
			name:    "below, as before",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4.1")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(25),
			want:    []row{{25, ""}},
		},
		{
			// A call inserted at the top, and the next one's arguments edited
			// on its line. The last call is unchanged, so address matching
			// is wrong. Taking the new call leaves nothing differing.
			name:    "fewest differences",
			head:    []LLMCallSite{at(0, 10, "claude-sonnet-4"), at(1, 15, "gpt-4o"), at(2, 20, "claude-sonnet-4")},
			base:    []LLMCallSite{at(0, 15, "gpt-4o"), at(1, 20, "claude-sonnet-4")},
			changed: onLines(10, 15),
			want:    []row{{10, ""}},
		},
		{
			// A call appended below, and the existing one's model changed.
			// Address matching is right, so it is kept.
			name:    "append below and edit",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1"), at(1, 20, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o")},
			changed: onLines(10, 20),
			want:    []row{{10, "gpt-4o"}, {20, ""}},
		},
		{
			name:    "append below and edit, without the diff",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1"), at(1, 20, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o")},
			changed: nil,
			want:    []row{{10, "gpt-4o"}, {20, ""}},
		},
		{
			name:    "without the diff, by address",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: nil,
			want:    []row{{25, ""}},
		},
		{
			// Too few calls on changed lines for the extra one: by address.
			name:    "diff doesn't cover it",
			head:    []LLMCallSite{at(0, 20, "gpt-4o"), at(1, 25, "gpt-4o")},
			base:    []LLMCallSite{at(0, 20, "gpt-4o")},
			changed: onLines(),
			want:    []row{{25, ""}},
		},
		{
			// The first call is deleted, and the second takes its index. A
			// deletion adds no lines, so nothing on head changed.
			name:    "removed above",
			head:    []LLMCallSite{at(0, 10, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o-mini"), at(1, 15, "gpt-4o")},
			changed: onLines(),
			want:    []row{},
		},
		{
			// Without the diff, this can't be told from the next case, so
			// it's matched by address.
			name:    "removed above, without the diff",
			head:    []LLMCallSite{at(0, 10, "gpt-4o")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o-mini"), at(1, 15, "gpt-4o")},
			changed: nil,
			want:    []row{{10, "gpt-4o-mini"}},
		},
		{
			// The second call is deleted and the first switched to its
			// model. The first call's line changed, so it is the same call:
			// matched by address, and listed.
			name:    "removed below and switched to its model",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o"), at(1, 15, "gpt-4.1")},
			changed: onLines(10),
			want:    []row{{10, "gpt-4o"}},
		},
		{
			name:    "removed below and switched to its model, without the diff",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o"), at(1, 15, "gpt-4.1")},
			changed: nil,
			want:    []row{{10, "gpt-4o"}},
		},
		{
			name:    "removed in the middle",
			head:    []LLMCallSite{at(0, 10, "gpt-4o"), at(1, 15, "claude-sonnet-4")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o"), at(1, 15, "gpt-4o-mini"), at(2, 20, "claude-sonnet-4")},
			changed: onLines(),
			want:    []row{},
		},
		{
			// The last call is deleted and the first one's model changed.
			// Removing either leaves one difference, so address matching is
			// kept.
			name:    "removed below and edit",
			head:    []LLMCallSite{at(0, 10, "gpt-4.1")},
			base:    []LLMCallSite{at(0, 10, "gpt-4o"), at(1, 15, "gpt-4o-mini")},
			changed: onLines(10),
			want:    []row{{10, "gpt-4o"}},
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
