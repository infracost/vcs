package comment

import (
	"fmt"

	"github.com/infracost/go-proto/pkg/tree/ai/code"
)

// LLMCallSiteNotice is a note about an LLM call site the comment lists, pinned
// to one line of a file in the PR. It reports nothing to fix, so it suits
// notes that aren't review threads, such as GitHub check run annotations at
// the "notice" level. Title and Message are plain text.
type LLMCallSiteNotice struct {
	// Path is relative to the repository root.
	Path    string
	Line    int
	Title   string
	Message string
}

// LLMCallSiteNotices returns one notice per call site the comment lists, in
// the comment's order. It places them with data.ChangedLine, the same diff
// the comparison uses: a notice goes on the call's line when that changed,
// else on the line its model is set when that changed, such as a .env line
// when the PR changed only the model, else it is left out. With no
// ChangedLine, every notice goes on the call's line. Call sites with no
// in-repo file and line are left out. LLMCallSiteNotices doesn't cap the
// number returned.
func LLMCallSiteNotices(data Data) []LLMCallSiteNotice {
	changed := data.ChangedLine
	if changed == nil {
		changed = func(string, int) bool { return true }
	}

	resolved, unresolved := data.changedLLMCallSites()
	changes := make([]llmCallSiteChange, 0, len(resolved)+len(unresolved))
	changes = append(changes, resolved...)
	changes = append(changes, unresolved...)
	sortLLMCallSiteChanges(changes)

	var out []LLMCallSiteNotice
	for _, c := range changes {
		site := c.Site
		line, modelLine := int(site.StartLine), int(site.ModelStartLine)
		if !annotatable(site.Filename, line) {
			continue
		}
		n := LLMCallSiteNotice{
			Path:    site.Filename,
			Line:    line,
			Title:   llmCallSiteNoticeTitle(c),
			Message: llmCallSiteNoticeMessage(c),
		}
		if !changed(n.Path, n.Line) {
			if !annotatable(site.ModelFilename, modelLine) || !changed(site.ModelFilename, modelLine) {
				continue
			}
			// On the model's line, say which call it is about.
			n.Message = fmt.Sprintf("Call site: %s:%d\n%s", n.Path, n.Line, n.Message)
			n.Path, n.Line = site.ModelFilename, modelLine
		}
		out = append(out, n)
	}
	return out
}

func llmCallSiteNoticeTitle(c llmCallSiteChange) string {
	switch {
	case !c.Site.Resolved && c.added():
		return "LLM call site added, model unresolved"
	case !c.Site.Resolved:
		return "LLM call site changed, model unresolved"
	case c.added():
		return "LLM call site added"
	default:
		return "LLM call site changed"
	}
}

// llmCallSiteNoticeMessage is what the comment's row says, one line per
// column, with the base branch's value where the PR changed it.
func llmCallSiteNoticeMessage(c llmCallSiteChange) string {
	site := c.Site
	var msg string
	line := func(label, value, past string) {
		msg += label + ": " + value
		if c.Past != nil && past != value {
			msg += " (was " + past + ")"
		}
		msg += "\n"
	}

	var past LLMCallSite
	if c.Past != nil {
		past = *c.Past
	}
	if site.Resolved {
		line("Model", plainLLMCallSiteModel(site), plainLLMCallSiteModel(past))
	} else {
		line("Model expression", plainLLMCallSiteModel(site), plainLLMCallSiteModel(past))
		line("Model source", orUnknown(site.ModelSource), orUnknown(past.ModelSource))
	}
	line("Provider", orUnknown(site.Provider), orUnknown(past.Provider))
	line("Channel", plainLLMCallSiteChannel(site.Channel), plainLLMCallSiteChannel(past.Channel))

	if !site.Resolved {
		msg += "Infracost couldn't resolve this call's model, so it couldn't check the call against your AI policies.\n"
	}
	return msg[:len(msg)-1]
}

func plainLLMCallSiteModel(site LLMCallSite) string {
	if site.Resolved {
		return site.Model
	}
	if site.ModelExpression != "" {
		return site.ModelExpression
	}
	return "unresolved"
}

func plainLLMCallSiteChannel(channel code.Channel) string {
	return orUnknown(channel.String())
}

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
