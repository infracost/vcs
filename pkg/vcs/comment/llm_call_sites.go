package comment

import (
	"fmt"
	"sort"

	"github.com/infracost/go-proto/pkg/tree/ai/code"
)

// LLMCallSiteLimit caps the rows in each LLM call-site list. Truncation never
// shrinks this section, so it caps itself.
const LLMCallSiteLimit = 10

// llmCallSiteChange is a call site the PR adds or changes.
type llmCallSiteChange struct {
	Site LLMCallSite
	// Past is the base branch's call site when the PR changes it, and nil
	// when the PR adds it.
	Past *LLMCallSite
}

func (c llmCallSiteChange) added() bool { return c.Past == nil }

// LLMCallSiteRow is one row of an LLM call-site list. Every field is
// formatted Markdown, escaped for a table cell.
type LLMCallSiteRow struct {
	// Location is the call's file and line, linked to the source when the
	// provider can link to it.
	Location string
	// Change is "Added" or "Changed".
	Change   string
	Model    string
	Provider string
	Channel  string
	// ModelSource is how the model was resolved, e.g. `env:CHAT_MODEL`. Only
	// the unresolved list shows it.
	ModelSource string
}

// changedLLMCallSites returns the call sites the PR adds or changes, split by
// whether their model was resolved, each sorted by file, line and address. A
// call site changes when what the comment shows about it changes: its model
// (or, when unresolved, its model expression and model source), provider,
// channel, or whether its model was resolved. A resolved model that is only
// set somewhere else now, such as moved from a literal into .env with the same
// value, is not a change. A call that only shifts to another line keeps its
// address, as long as it doesn't pass another same-operation call in its
// scope, and is not listed. Call sites the PR removes are not listed either.
func (data *Data) changedLLMCallSites() (resolved, unresolved []llmCallSiteChange) {
	previous := make(map[string]LLMCallSite, len(data.PreviousLLMCallSites))
	for _, site := range data.PreviousLLMCallSites {
		// Like head below, a duplicate keeps the first entry.
		if key := llmCallSiteKey(site); !hasKey(previous, key) {
			previous[key] = site
		}
	}

	seen := make(map[string]bool, len(data.LLMCallSites))
	for _, site := range data.LLMCallSites {
		key := llmCallSiteKey(site)
		if seen[key] {
			continue
		}
		seen[key] = true

		change := llmCallSiteChange{Site: site}
		if past, ok := previous[key]; ok {
			if !llmCallSiteDiffers(past, site) {
				continue
			}
			change.Past = &past
		}

		if site.Resolved {
			resolved = append(resolved, change)
		} else {
			unresolved = append(unresolved, change)
		}
	}

	sortLLMCallSiteChanges(resolved)
	sortLLMCallSiteChanges(unresolved)
	return resolved, unresolved
}

// llmCallSiteKey identifies a call site across commits. A call site with no
// address, which the parser never emits, falls back to its file and line.
func llmCallSiteKey(site LLMCallSite) string {
	if site.Address == "" {
		return fmt.Sprintf("%s\x00%s:%d", site.ProjectName, site.Filename, site.StartLine)
	}
	return site.ProjectName + "\x00" + site.Address
}

func hasKey(m map[string]LLMCallSite, key string) bool {
	_, ok := m[key]
	return ok
}

func llmCallSiteDiffers(past, current LLMCallSite) bool {
	if past.Resolved != current.Resolved ||
		past.Provider != current.Provider ||
		past.Channel != current.Channel {
		return true
	}
	if current.Resolved {
		return past.Model != current.Model
	}
	return past.ModelExpression != current.ModelExpression || past.ModelSource != current.ModelSource
}

func sortLLMCallSiteChanges(changes []llmCallSiteChange) {
	sort.SliceStable(changes, func(i, j int) bool {
		a, b := changes[i].Site, changes[j].Site
		if a.Filename != b.Filename {
			return a.Filename < b.Filename
		}
		if a.StartLine != b.StartLine {
			return a.StartLine < b.StartLine
		}
		if a.Address != b.Address {
			return a.Address < b.Address
		}
		return a.ProjectName < b.ProjectName
	})
}

// processLLMCallSites fills the LLM call-site lists: the call sites the PR
// adds or changes, and separately those whose model couldn't be resolved.
func (data *Data) processLLMCallSites(inputs *Inputs, srcLink SourceLinker) {
	resolved, unresolved := data.changedLLMCallSites()

	if n := len(resolved); n > 0 {
		inputs.LLMCallSitesSentence = fmt.Sprintf("🤖 This pull request adds or changes %s", pluralLLMCallSites(n))
		inputs.LLMCallSiteRows, inputs.LLMCallSitesTruncated = data.llmCallSiteRows(resolved, srcLink)
	}

	if n := len(unresolved); n > 0 {
		pronoun := "it"
		if n > 1 {
			pronoun = "them"
		}
		inputs.UnresolvedLLMCallSitesSentence = fmt.Sprintf(
			"⚠️ Infracost couldn't resolve the model of %s this pull request adds or changes, so it couldn't check %s against your AI policies",
			pluralLLMCallSites(n), pronoun)
		inputs.UnresolvedLLMCallSiteRows, inputs.UnresolvedLLMCallSitesTruncated = data.llmCallSiteRows(unresolved, srcLink)
	}
}

func pluralLLMCallSites(n int) string {
	if n == 1 {
		return "1 LLM call site"
	}
	return fmt.Sprintf("%d LLM call sites", n)
}

// llmCallSiteRows formats up to LLMCallSiteLimit rows, and returns how many
// were left out.
func (data *Data) llmCallSiteRows(changes []llmCallSiteChange, srcLink SourceLinker) ([]LLMCallSiteRow, int) {
	shown := changes
	if len(shown) > LLMCallSiteLimit {
		shown = shown[:LLMCallSiteLimit]
	}

	rows := make([]LLMCallSiteRow, 0, len(shown))
	for _, c := range shown {
		site := c.Site
		row := LLMCallSiteRow{
			Location:    escapePipes(data.llmCallSiteLocation(site, srcLink)),
			Change:      "Added",
			Model:       escapePipes(llmCallSiteModel(site)),
			Provider:    escapePipes(llmCallSiteProvider(site.Provider)),
			Channel:     escapePipes(llmCallSiteChannel(site.Channel)),
			ModelSource: escapePipes(llmCallSiteModelSource(site.ModelSource)),
		}
		if past := c.Past; past != nil {
			row.Change = "Changed"
			if llmCallSiteModel(*past) != llmCallSiteModel(site) {
				row.Model = escapePipes(llmCallSiteModel(site) + " (was " + llmCallSiteModel(*past) + ")")
			}
			if past.Provider != site.Provider {
				row.Provider = escapePipes(llmCallSiteProvider(site.Provider) + " (was " + llmCallSiteProvider(past.Provider) + ")")
			}
			if past.Channel != site.Channel {
				row.Channel = escapePipes(llmCallSiteChannel(site.Channel) + " (was " + llmCallSiteChannel(past.Channel) + ")")
			}
			if past.ModelSource != site.ModelSource {
				row.ModelSource = escapePipes(llmCallSiteModelSource(site.ModelSource) + " (was " + llmCallSiteModelSource(past.ModelSource) + ")")
			}
		}
		rows = append(rows, row)
	}
	return rows, len(changes) - len(shown)
}

// llmCallSiteLocation is the call's file and line, linked to the source when
// the provider can link to it.
func (data *Data) llmCallSiteLocation(site LLMCallSite, srcLink SourceLinker) string {
	if site.Filename == "" {
		return escapeAndFormatCode(site.Address)
	}
	text := site.Filename
	line := int(site.StartLine)
	if line > 0 {
		text = fmt.Sprintf("%s:%d", site.Filename, line)
	}
	if !annotatable(site.Filename, max(line, 1)) {
		return escapeAndFormatCode(text)
	}
	return formatMarkdownLink(text, buildSourceLink(srcLink, data.RepoURL, data.CommitSHA, site.Filename, line))
}

// llmCallSiteModel is the model as code, or for an unresolved model the
// expression it is passed as.
func llmCallSiteModel(site LLMCallSite) string {
	if site.Resolved {
		return escapeAndFormatCode(site.Model)
	}
	if site.ModelExpression != "" {
		return escapeAndFormatCode(site.ModelExpression)
	}
	return "unresolved"
}

func llmCallSiteProvider(provider string) string {
	if provider == "" {
		return "unknown"
	}
	return escapeAndFormatCode(provider)
}

func llmCallSiteChannel(channel code.Channel) string {
	name := channel.String()
	if name == "" {
		return "unknown"
	}
	return escapeAndFormatText(name)
}

func llmCallSiteModelSource(source string) string {
	if source == "" {
		return "unknown"
	}
	return escapeAndFormatCode(source)
}
