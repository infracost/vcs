package comment

import (
	"testing"
)

func TestLLMCallSiteNotices(t *testing.T) {
	added := callSite("added", "app/a.py", 5, "gpt-4o")

	changed := callSite("changed", "app/a.py", 20, "gpt-4.1")
	changed.ModelFilename, changed.ModelStartLine = "app/.env", 3
	changedBefore := callSite("changed", "app/a.py", 20, "gpt-4o")
	changedBefore.ModelFilename, changedBefore.ModelStartLine = "app/.env", 3

	unresolved := unresolvedCallSite("env", "app/b.py", 7, `os.environ["CHAT_MODEL"]`, "env:CHAT_MODEL")

	noFile := callSite("no-file", "", 0, "gpt-4o")

	data := Data{
		LLMCallSites:         []LLMCallSite{unresolved, changed, added, noFile},
		PreviousLLMCallSites: []LLMCallSite{changedBefore},
	}

	// With no diff, each notice goes on its call's line, in the comment's
	// order. A call site with no file is left out.
	equal(t, []LLMCallSiteNotice{
		{
			Path: "app/a.py", Line: 5, Title: "LLM call site added",
			Message: "Model: gpt-4o\nProvider: openai\nChannel: direct",
		},
		{
			Path: "app/a.py", Line: 20, Title: "LLM call site changed",
			Message: "Model: gpt-4.1 (was gpt-4o)\nProvider: openai\nChannel: direct",
		},
		{
			Path: "app/b.py", Line: 7, Title: "LLM call site added, model unresolved",
			Message: "Model expression: os.environ[\"CHAT_MODEL\"]\n" +
				"Model source: env:CHAT_MODEL\n" +
				"Provider: openai\n" +
				"Channel: direct\n" +
				"Infracost couldn't resolve this call's model, so it couldn't check the call against your AI policies.",
		},
	}, LLMCallSiteNotices(data), "LLMCallSiteNotices() with no ChangedLine")

	// The PR changed a.py:5 and only the model in .env for a.py:20. b.py:7
	// isn't in the diff, and its model has no line of its own, so it's left
	// out.
	data.ChangedLine = func(path string, line int) bool {
		return (path == "app/a.py" && line == 5) || (path == "app/.env" && line == 3)
	}
	equal(t, []LLMCallSiteNotice{
		{
			Path: "app/a.py", Line: 5, Title: "LLM call site added",
			Message: "Model: gpt-4o\nProvider: openai\nChannel: direct",
		},
		{
			Path: "app/.env", Line: 3, Title: "LLM call site changed",
			Message: "Call site: app/a.py:20\nModel: gpt-4.1 (was gpt-4o)\nProvider: openai\nChannel: direct",
		},
	}, LLMCallSiteNotices(data), "LLMCallSiteNotices() with ChangedLine")
}

func TestLLMCallSiteNoticesShareALine(t *testing.T) {
	// Two calls read the model from one .env line, and the PR changes only
	// that line: both notices go there, each naming its call.
	a := callSite("a", "app/a.py", 1, "gpt-4.1")
	b := callSite("b", "app/b.py", 1, "gpt-4.1")
	for _, s := range []*LLMCallSite{&a, &b} {
		s.ModelFilename, s.ModelStartLine, s.ModelSource = "app/.env", 3, "env:CHAT_MODEL"
	}
	aBefore, bBefore := a, b
	aBefore.Model, bBefore.Model = "gpt-4o", "gpt-4o"

	got := LLMCallSiteNotices(Data{
		LLMCallSites:         []LLMCallSite{a, b},
		PreviousLLMCallSites: []LLMCallSite{aBefore, bBefore},
		ChangedLine:          func(path string, line int) bool { return path == "app/.env" && line == 3 },
	})
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	for i, call := range []string{"app/a.py:1", "app/b.py:1"} {
		equal(t, "app/.env", got[i].Path, "got[i].Path")
		equal(t, 3, got[i].Line, "got[i].Line")
		equal(t, "Call site: "+call+"\nModel: gpt-4.1 (was gpt-4o)\nProvider: openai\nChannel: direct", got[i].Message, "got[i].Message")
	}
}

func TestLLMCallSiteNoticesUnknownValues(t *testing.T) {
	// A call whose provider, channel and source are unknown, and whose model
	// expression is empty, was resolved before.
	site := unresolvedCallSite("x", "app/a.py", 5, "", "")
	site.Provider = ""
	site.Channel = 0
	before := callSite("x", "app/a.py", 5, "gpt-4o")

	got := LLMCallSiteNotices(Data{LLMCallSites: []LLMCallSite{site}, PreviousLLMCallSites: []LLMCallSite{before}})
	if len(got) != 1 {
		t.Fatalf("len(got) = %d, want 1", len(got))
	}
	equal(t, "LLM call site changed, model unresolved", got[0].Title, "got[0].Title")
	equal(t, "Model expression: unresolved (was gpt-4o)\n"+
		"Model source: unknown (was literal)\n"+
		"Provider: unknown (was openai)\n"+
		"Channel: unknown (was direct)\n"+
		"Infracost couldn't resolve this call's model, so it couldn't check the call against your AI policies.", got[0].Message, "got[0].Message")
}
