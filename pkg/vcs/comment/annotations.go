package comment

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/infracost/go-proto/pkg/rat"
	"github.com/infracost/go-proto/pkg/tree/ai/code"
	"github.com/infracost/proto/gen/go/infracost/provider"
)

// AnnotationKind is what an annotation reports.
type AnnotationKind int

const (
	// AnnotationPolicyFailure is a new policy failure. It is the zero value.
	AnnotationPolicyFailure AnnotationKind = iota
	// AnnotationLLMCallSite is an LLM call site the PR adds or changes. It
	// reports no failure: AI policy failures on the call are policy failures.
	AnnotationLLMCallSite
)

// Reopens reports whether PostAnnotations reopens the annotation's thread
// after someone resolves it. Policy failures reopen; LLM call sites report no
// failure, so they don't. PostAnnotations still reopens a call site's thread
// that it resolved itself, when the call site is listed again.
func (a Annotation) Reopens() bool {
	return a.Kind != AnnotationLLMCallSite
}

// Annotation is a policy failure, or an LLM call site the PR adds or changes,
// pinned to one line of a file in the PR.
type Annotation struct {
	Kind AnnotationKind

	// Path is relative to the repository root.
	Path string
	Line int

	// FallbackPath and FallbackLine are a second place to pin the annotation,
	// for when Line isn't in the PR diff: where an LLM call site's model is
	// set, such as a .env file, when the PR changed the model but not the
	// call. Empty when there is none. PlaceAnnotations uses them, and merges
	// the call sites that land on one line.
	FallbackPath string
	FallbackLine int

	// Title and Lines are an LLM call-site annotation's heading and body, as
	// markdown. The policy fields below are empty for one.
	Title string
	Lines []string

	// PolicyType is "FinOps", "Security", "AI" or "Tagging".
	PolicyType string
	PolicyName string
	// Address is the failing resource.
	Address string
	// Fixes are the suggested fixes, one per issue, as markdown.
	Fixes []string
	// YearlySavings is nil when the fixes save nothing worth showing.
	YearlySavings *rat.Rat
	Currency      string
	// Description is the policy's message, as markdown.
	Description string

	// Blocking is true when the policy blocks the pull request.
	Blocking bool
	// Key identifies the policy + resource pair across runs.
	Key string
}

// Heading is the annotation's first line, e.g. "❌ FinOps issue found (blocking)".
func (a Annotation) Heading() string {
	if a.Kind == AnnotationLLMCallSite {
		return a.Title
	}
	if a.Blocking {
		return fmt.Sprintf("❌ %s issue found (blocking)", a.PolicyType)
	}
	return fmt.Sprintf("⚠️ %s issue found", a.PolicyType)
}

// Savings is e.g. "$1,200/yr", or "" when there are none.
func (a Annotation) Savings() string {
	if a.YearlySavings == nil {
		return ""
	}
	return formatCost(a.YearlySavings, a.Currency) + "/yr"
}

// Markdown renders the annotation for providers that show markdown threads.
func (a Annotation) Markdown() string {
	var b strings.Builder
	fmt.Fprintf(&b, "### %s\n\n", a.Heading())
	if a.Kind == AnnotationLLMCallSite {
		b.WriteString(strings.Join(a.Lines, "\n\n"))
		return strings.TrimRight(b.String(), "\n")
	}
	fmt.Fprintf(&b, ":information_source:&nbsp;%s\n\n", a.PolicyName)
	for _, fix := range a.Fixes {
		fmt.Fprintf(&b, ":bulb:&nbsp;%s\n\n", fix)
	}
	if s := a.Savings(); s != "" {
		fmt.Fprintf(&b, ":moneybag:&nbsp;Saves **%s**\n\n", s)
	}
	if a.Description != "" {
		fmt.Fprintf(&b, "<details><summary>View details</summary><br />\n\n%s\n</details>\n", a.Description)
	}
	return strings.TrimRight(b.String(), "\n")
}

// BuildAnnotations returns one annotation per resource the comment reports as
// a new policy failure: failing on head, not on base, and shown in the
// comment. Resources with no in-repo file and line are skipped. After them
// comes one per LLM call site the comment lists, so a cap on the number posted
// keeps the failures; see llmCallSiteAnnotations. A call site can share a line
// with a policy failure: pass the result to PlaceAnnotations, which drops the
// call site when the failure is posted there.
func BuildAnnotations(data Data) []Annotation {
	finops := finopsAnnotations(data, "FinOps", data.FinOpsPolicyResults, data.PreviousFinOpsPolicyResults)
	security := finopsAnnotations(data, "Security", data.SecurityPolicyResults, data.PreviousSecurityPolicyResults)
	ai := finopsAnnotations(data, "AI", data.AIPolicyResults, data.PreviousAIPolicyResults)
	tagging := taggingAnnotations(data)

	out := make([]Annotation, 0, len(finops)+len(security)+len(ai)+len(tagging))
	out = append(out, finops...)
	out = append(out, security...)
	out = append(out, ai...)
	out = append(out, tagging...)

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Blocking != out[j].Blocking {
			return out[i].Blocking
		}
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Line < out[j].Line
	})
	return append(out, llmCallSiteAnnotations(data)...)
}

// PlaceAnnotations returns the annotations to post, given which lines the PR
// diff adds or changes, in input order:
//   - A policy annotation is kept when its line changed.
//   - An LLM call-site annotation goes on its line when that changed, else on
//     its fallback when that changed, else it is dropped.
//   - A call-site annotation is dropped on a line a kept policy annotation
//     holds.
//   - Call-site annotations that land on one line, such as several calls that
//     read a model from the same .env line, merge into one that lists them,
//     where the first of them was. Its title starts with ⚠️ when any of them
//     has an unresolved model, else 🤖.
//
// A merged annotation's key comes from its members' keys, so it changes when
// they do. PlaceAnnotations doesn't cap the number returned.
//
// failingKeys is for PostAnnotations: every key given, plus the merged keys,
// except call sites merged into another annotation or dropped for a policy
// annotation's line. Their earlier threads are then resolved.
func PlaceAnnotations(annotations []Annotation, changed func(path string, line int) bool) (placed []Annotation, failingKeys []string) {
	type location struct {
		path string
		line int
	}
	held := map[location]bool{}
	for _, a := range annotations {
		if a.Kind != AnnotationLLMCallSite && changed(a.Path, a.Line) {
			held[location{a.Path, a.Line}] = true
		}
	}

	// gone holds the keys of call sites merged or dropped for a policy line.
	gone := map[string]bool{}
	var out []Annotation
	// members holds the call-site annotations placed at each location, and
	// index where that location's annotation is in out.
	members := map[location][]Annotation{}
	index := map[location]int{}
	for _, a := range annotations {
		if a.Kind != AnnotationLLMCallSite {
			if held[location{a.Path, a.Line}] {
				out = append(out, a)
			}
			continue
		}

		at := location{a.Path, a.Line}
		if !changed(at.path, at.line) {
			if a.FallbackPath == "" || !changed(a.FallbackPath, a.FallbackLine) {
				continue
			}
			at = location{a.FallbackPath, a.FallbackLine}
		}
		if held[at] {
			gone[a.Key] = true
			continue
		}

		members[at] = append(members[at], a)
		if i, ok := index[at]; ok {
			out[i] = mergeLLMCallSiteAnnotations(at.path, at.line, members[at])
			continue
		}
		index[at] = len(out)
		p := a
		if at != (location{a.Path, a.Line}) {
			// On the model's line, say which call it is about.
			p.Path, p.Line = at.path, at.line
			p.Lines = append([]string{"**Call site:** " + llmCallSiteWhere(a)}, a.Lines...)
		}
		out = append(out, p)
	}

	for _, m := range members {
		if len(m) > 1 {
			for _, a := range m {
				gone[a.Key] = true
			}
		}
	}
	failingKeys = make([]string, 0, len(annotations))
	for _, a := range annotations {
		if !gone[a.Key] {
			failingKeys = append(failingKeys, a.Key)
		}
	}
	for _, a := range out {
		if len(members[location{a.Path, a.Line}]) > 1 {
			failingKeys = append(failingKeys, a.Key)
		}
	}
	return out, failingKeys
}

// mergeLLMCallSiteAnnotations is one annotation at path:line listing the call
// sites in members, each under its own title and location.
func mergeLLMCallSiteAnnotations(path string, line int, members []Annotation) Annotation {
	keys := make([]string, 0, len(members))
	var lines []string
	icon := "🤖"
	for _, m := range members {
		keys = append(keys, m.Key)
		if strings.HasPrefix(m.Title, unresolvedIcon) {
			icon = unresolvedIcon
		}
		lines = append(lines, fmt.Sprintf("#### %s: %s", m.Title, llmCallSiteWhere(m)))
		lines = append(lines, m.Lines...)
	}
	return Annotation{
		Kind:  AnnotationLLMCallSite,
		Path:  path,
		Line:  line,
		Title: fmt.Sprintf("%s %d LLM call sites added or changed", icon, len(members)),
		Lines: lines,
		Key:   annotationKey("llm-call-sites", strings.Join(keys, "\x00"), path),
	}
}

// llmCallSiteWhere is a call-site annotation's own file and line, as code.
func llmCallSiteWhere(a Annotation) string {
	return escapeAndFormatCode(fmt.Sprintf("%s:%d", a.Path, a.Line))
}

// llmCallSiteAnnotations returns one annotation per call site the comment
// lists, in the comment's order.
func llmCallSiteAnnotations(data Data) []Annotation {
	resolved, unresolved := data.changedLLMCallSites()
	changes := make([]llmCallSiteChange, 0, len(resolved)+len(unresolved))
	changes = append(changes, resolved...)
	changes = append(changes, unresolved...)
	sortLLMCallSiteChanges(changes)

	var out []Annotation
	for _, c := range changes {
		site := c.Site
		line, modelLine := int(site.StartLine), int(site.ModelStartLine)
		if !annotatable(site.Filename, line) {
			continue
		}
		a := Annotation{
			Kind:  AnnotationLLMCallSite,
			Path:  site.Filename,
			Line:  line,
			Title: llmCallSiteTitle(c),
			Lines: llmCallSiteLines(c),
			Key:   llmCallSiteAnnotationKey(site),
		}
		if annotatable(site.ModelFilename, modelLine) &&
			(site.ModelFilename != site.Filename || modelLine != line) {
			a.FallbackPath = site.ModelFilename
			a.FallbackLine = modelLine
		}
		out = append(out, a)
	}
	return out
}

// unresolvedIcon starts the title of a call-site annotation whose model is
// unresolved, and of a merged one with any such call site.
const unresolvedIcon = "⚠️"

func llmCallSiteTitle(c llmCallSiteChange) string {
	switch {
	case !c.Site.Resolved && c.added():
		return unresolvedIcon + " LLM call site added, model unresolved"
	case !c.Site.Resolved:
		return unresolvedIcon + " LLM call site changed, model unresolved"
	case c.added():
		return "🤖 LLM call site added"
	default:
		return "🤖 LLM call site changed"
	}
}

// llmCallSiteLines is the annotation's body: what the comment's row says, one
// line per column, with the base branch's value where the PR changed it.
func llmCallSiteLines(c llmCallSiteChange) []string {
	site := c.Site
	was := func(changed bool, past string) string {
		if c.Past == nil || !changed {
			return ""
		}
		return " (was " + past + ")"
	}

	var lines []string
	model := llmCallSiteModel(site)
	var pastModel string
	if c.Past != nil {
		pastModel = llmCallSiteModel(*c.Past)
	}
	if site.Resolved {
		lines = append(lines, "**Model:** "+model+was(pastModel != model, pastModel))
	} else {
		lines = append(lines, "**Model expression:** "+model+was(pastModel != model, pastModel))
		source := llmCallSiteModelSource(site.ModelSource)
		var pastSource string
		if c.Past != nil {
			pastSource = llmCallSiteModelSource(c.Past.ModelSource)
		}
		lines = append(lines, "**Model source:** "+source+was(pastSource != source, pastSource))
	}

	var pastProvider string
	var pastChannel code.Channel
	if c.Past != nil {
		pastProvider, pastChannel = c.Past.Provider, c.Past.Channel
	}
	lines = append(lines,
		"**Provider:** "+llmCallSiteProvider(site.Provider)+was(pastProvider != site.Provider, llmCallSiteProvider(pastProvider)),
		"**Channel:** "+llmCallSiteChannel(site.Channel)+was(pastChannel != site.Channel, llmCallSiteChannel(pastChannel)),
	)

	if !site.Resolved {
		lines = append(lines, "Infracost couldn't resolve this call's model, so it couldn't check the call against your AI policies.")
	}
	return lines
}

// llmCallSiteAnnotationKey hashes what the annotation shows as well as the
// call site, unlike a policy annotation's key: a later push that changes the
// call site again posts a fresh annotation and resolves the stale one. It
// hashes the same values llmCallSiteDiffers compares.
func llmCallSiteAnnotationKey(site LLMCallSite) string {
	// The channel's number, not its name: a channel newer than this go-proto
	// has no name, but llmCallSiteDiffers still tells it apart.
	shown := []string{llmCallSiteKey(site), site.Provider, fmt.Sprint(uint32(site.Channel)), fmt.Sprint(site.Resolved)}
	if site.Resolved {
		shown = append(shown, site.Model)
	} else {
		shown = append(shown, site.ModelExpression, site.ModelSource)
	}
	return annotationKey("llm-call-site", strings.Join(shown, "\x00"), site.Filename)
}

func finopsAnnotations(data Data, policyType string, results, previous []*provider.FinopsPolicyResult) []Annotation {
	index := buildPolicyFailureIndex(results, previous)

	var out []Annotation
	monthly := map[string]*rat.Rat{}
	seen := map[string]int{}
	for _, result := range results {
		if !result.IncludeInPullRequestComment {
			continue
		}
		prevFailing := index.previous[result.PolicySlug]

		for _, resource := range result.FailingResources {
			if prevFailing[resource.Id] || !annotatable(resource.Path, int(resource.StartLine)) {
				continue
			}
			address := resource.CauseAddress
			if address == "" {
				address = resource.Id
			}
			key := annotationKey(result.PolicySlug, address, resource.Path)

			i, ok := seen[key]
			if !ok {
				i = len(out)
				seen[key] = i
				monthly[key] = rat.New(0)
				out = append(out, Annotation{
					Path:        resource.Path,
					Line:        int(resource.StartLine),
					PolicyType:  policyType,
					PolicyName:  result.PolicyName,
					Address:     address,
					Currency:    data.Currency,
					Description: result.PolicyMessage,
					Blocking:    result.BlockPullRequest,
					Key:         key,
				})
			}
			for _, issue := range resource.Issues {
				out[i].Fixes = append(out[i].Fixes, issue.Description)
				if s := rat.FromProto(issue.MonthlySavings); s != nil {
					monthly[key] = monthly[key].Add(s)
				}
			}
		}
	}

	for i := range out {
		yearly := monthly[out[i].Key].Mul(rat.New(12))
		if !yearly.LessThan(rat.New(100)) {
			out[i].YearlySavings = yearly
		}
	}
	return out
}

func taggingAnnotations(data Data) []Annotation {
	index := buildTaggingFailureIndex(data.TaggingPolicyResults, data.PreviousTaggingPolicyResults)

	var out []Annotation
	seen := map[string]int{}
	for _, result := range data.TaggingPolicyResults {
		if !result.PRComment {
			continue
		}
		prevFailing := index.previous[result.TagPolicyID]

		for _, resource := range result.FailingResources {
			if prevFailing[resource.Address] || !annotatable(resource.Path, resource.Line) {
				continue
			}
			key := annotationKey(result.TagPolicyID, resource.Address, resource.Path)
			fixes := data.formatTagIssues(nil, resource)

			if i, ok := seen[key]; ok {
				out[i].Fixes = append(out[i].Fixes, fixes...)
				continue
			}
			seen[key] = len(out)
			out = append(out, Annotation{
				Path:        resource.Path,
				Line:        resource.Line,
				PolicyType:  "Tagging",
				PolicyName:  result.Name,
				Address:     resource.Address,
				Fixes:       fixes,
				Description: result.Message,
				Blocking:    result.BlockPR,
				Key:         key,
			})
		}
	}
	return out
}

// annotatable reports whether path is a file in the repository that a PR
// line comment can point at.
func annotatable(path string, line int) bool {
	if path == "" || line <= 0 {
		return false
	}
	return !strings.Contains(path, "://") &&
		!strings.HasPrefix(path, ".infracost") &&
		!strings.HasPrefix(path, "/tmp")
}

// annotationKey is a short hash, safe to embed in a markdown tag. The path is
// part of it: one address can be defined in a different file per project, and
// each file needs its own annotation. The line is not, so a thread survives
// edits above it.
func annotationKey(policyID, address, path string) string {
	sum := sha256.Sum256([]byte(policyID + "\x00" + address + "\x00" + path))
	return hex.EncodeToString(sum[:8])
}
