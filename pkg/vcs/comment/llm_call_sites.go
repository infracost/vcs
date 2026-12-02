package comment

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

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
// value, is not a change. Call sites the PR removes are not listed.
func (data *Data) changedLLMCallSites() (resolved, unresolved []llmCallSiteChange) {
	head := uniqueLLMCallSites(data.LLMCallSites)
	base := uniqueLLMCallSites(data.PreviousLLMCallSites)
	past := matchLLMCallSites(head, base, data.ChangedLine)

	for i, site := range head {
		change := llmCallSiteChange{Site: site}
		if p := past[i]; p != nil {
			if !llmCallSiteDiffers(*p, site) {
				continue
			}
			change.Past = p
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

// uniqueLLMCallSites keeps the first call site for each key.
func uniqueLLMCallSites(sites []LLMCallSite) []LLMCallSite {
	seen := make(map[string]bool, len(sites))
	out := make([]LLMCallSite, 0, len(sites))
	for _, site := range sites {
		key := llmCallSiteKey(site)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, site)
	}
	return out
}

// matchLLMCallSites returns, for each head call site, the base call site it
// is, or nil when the PR adds it. Call sites are matched by address.
//
// Inserting a call above another of the same operation shifts the other's
// index. So when changed is set and a call that would be added by address is
// on an unchanged line, the group is re-paired with insertedLLMCallSites.
func matchLLMCallSites(head, base []LLMCallSite, changed func(path string, line int) bool) []*LLMCallSite {
	byKey := make(map[string]*LLMCallSite, len(base))
	for i := range base {
		byKey[llmCallSiteKey(base[i])] = &base[i]
	}
	past := make([]*LLMCallSite, len(head))
	for i, site := range head {
		past[i] = byKey[llmCallSiteKey(site)]
	}
	if changed == nil {
		return past
	}

	headGroups, baseGroups := llmCallSiteGroups(head), llmCallSiteGroups(base)
	for group, h := range headGroups {
		b := baseGroups[group]
		if len(b) == 0 || len(h) <= len(b) {
			continue
		}
		headSites := make([]LLMCallSite, len(h))
		for k, i := range h {
			headSites[k] = head[i]
		}
		if !anyUnchanged(headSites[len(b):], changed) {
			continue
		}
		baseSites := make([]LLMCallSite, len(b))
		for k, i := range b {
			baseSites[k] = base[i]
		}
		added, ok := insertedLLMCallSites(headSites, baseSites, changed)
		if !ok {
			continue
		}
		next := 0
		for k, i := range h {
			if added[k] {
				past[i] = nil
				continue
			}
			past[i] = &base[b[next]]
			next++
		}
	}
	return past
}

// anyUnchanged reports whether any of sites is on an unchanged line.
func anyUnchanged(sites []LLMCallSite, changed func(path string, line int) bool) bool {
	for _, site := range sites {
		if !changed(site.Filename, int(site.StartLine)) {
			return true
		}
	}
	return false
}

// maxLLMCallSiteChoices caps the picks insertedLLMCallSites tries.
const maxLLMCallSiteChoices = 1000

// insertedLLMCallSites picks which of a group's head calls the PR adds, from
// those on changed lines. It takes the pick that leaves the fewest differences
// when the rest are matched to base in order, earliest first on a tie. ok is
// false when there are too few candidates or too many picks.
func insertedLLMCallSites(head, base []LLMCallSite, changed func(path string, line int) bool) (added []bool, ok bool) {
	var candidates []int
	for k, site := range head {
		if changed(site.Filename, int(site.StartLine)) {
			candidates = append(candidates, k)
		}
	}
	extra := len(head) - len(base)
	if len(candidates) < extra || choices(len(candidates), extra) > maxLLMCallSiteChoices {
		return nil, false
	}

	best, bestCost := []bool(nil), -1
	pick := make([]bool, len(head))
	var try func(from, left int)
	try = func(from, left int) {
		if left == 0 {
			cost, next := 0, 0
			for k, site := range head {
				if pick[k] {
					continue
				}
				if llmCallSiteDiffers(base[next], site) {
					cost++
				}
				next++
			}
			if bestCost < 0 || cost < bestCost {
				best, bestCost = append([]bool(nil), pick...), cost
			}
			return
		}
		for c := from; c <= len(candidates)-left; c++ {
			pick[candidates[c]] = true
			try(c+1, left-1)
			pick[candidates[c]] = false
		}
	}
	try(0, extra)
	return best, true
}

// choices is n choose k, stopping once it passes maxLLMCallSiteChoices.
func choices(n, k int) int {
	c := 1
	for i := 0; i < k; i++ {
		c = c * (n - i) / (i + 1)
		if c > maxLLMCallSiteChoices {
			return c
		}
	}
	return c
}

// llmCallSiteGroups returns sites' positions by group, in index order.
func llmCallSiteGroups(sites []LLMCallSite) map[string][]int {
	type member struct{ pos, index int }
	members := map[string][]member{}
	for i, site := range sites {
		if group, index, ok := llmCallSiteGroup(site); ok {
			members[group] = append(members[group], member{i, index})
		}
	}
	groups := make(map[string][]int, len(members))
	for group, m := range members {
		sort.SliceStable(m, func(a, b int) bool { return m[a].index < m[b].index })
		positions := make([]int, len(m))
		for k := range m {
			positions[k] = m[k].pos
		}
		groups[group] = positions
	}
	return groups
}

// llmCallSiteGroup splits an address such as
// model_call["app/main.py"]["Service.run"]["messages.create"][2] into its
// group (project, scope and operation) and index.
func llmCallSiteGroup(site LLMCallSite) (group string, index int, ok bool) {
	address := site.Address
	open := strings.LastIndex(address, "[")
	if open < 0 || !strings.HasSuffix(address, "]") {
		return "", 0, false
	}
	index, err := strconv.Atoi(address[open+1 : len(address)-1])
	if err != nil || index < 0 {
		return "", 0, false
	}
	return site.ProjectName + "\x00" + address[:open], index, true
}

// llmCallSiteKey identifies a call site across commits. A call site with no
// address, which the parser never emits, falls back to its file and line.
func llmCallSiteKey(site LLMCallSite) string {
	if site.Address == "" {
		return fmt.Sprintf("%s\x00%s:%d", site.ProjectName, site.Filename, site.StartLine)
	}
	return site.ProjectName + "\x00" + site.Address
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
