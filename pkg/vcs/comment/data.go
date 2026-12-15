package comment

import (
	"time"

	"github.com/infracost/go-proto/pkg/diagnostic"
	"github.com/infracost/go-proto/pkg/event"
	"github.com/infracost/go-proto/pkg/rat"
	"github.com/infracost/go-proto/pkg/tree/ai/code"
	"github.com/infracost/proto/gen/go/infracost/provider"
)

// Data contains all the data needed to render a PR comment.
// Callers construct this directly by mapping from their own types.
type Data struct {
	// DashboardURL is the browser-facing Infracost Dashboard base URL. Empty uses the hosted Dashboard.
	DashboardURL string

	// CostEstimateOnly suppresses governance and environmental sections when a
	// customer is entitled only to the cost estimate.
	CostEstimateOnly bool

	EnableEnvironmentalMetrics bool

	// RunQuotaMessage is the pricing API's run-limit message. When set it
	// replaces the whole report: the run produced no costs to show.
	RunQuotaMessage string

	// NeverShowCostEstimate suppresses the cost details section entirely.
	NeverShowCostEstimate bool

	// HideDashboardLinks drops everything that links to Infracost Cloud, for
	// organizations whose engineers have no dashboard access.
	HideDashboardLinks bool

	// KeepGuardrailLink keeps the "Unblock in Infracost" link on blocking
	// guardrails when HideDashboardLinks is set. Every other link stays hidden.
	// It does nothing when HideDashboardLinks is false.
	KeepGuardrailLink bool

	// UsedUsageFile is true when an infracost-usage.yml was used or configured.
	// Available from runner's RunMetadata.UsageFilePath != "" || RunMetadata.ConfigFileHasUsageFile.
	UsedUsageFile bool

	// UsageAPIEnabled is true when Infracost Cloud usage API estimates are enabled.
	// Available from runner's RunMetadata.UsageAPIEnabled.
	UsageAPIEnabled bool

	// SupportsBotCommands should be true when the repository is Github and the Github app (eg. the runner) is installed
	// for this repository. It makes the comment include suggestions about using @infracost help which only works
	// with the app in Github.
	SupportsBotCommands bool

	// OrgSlug is the organization slug, used to build links to Infracost Cloud settings.
	OrgSlug string

	// RepoID is the repository ID, used to build repo links in Infracost Cloud.
	RepoID string

	// RepoName is the repository name, used as the label in the budget cost row.
	RepoName string

	// BaseBranchName is the name of the default/base branch (e.g. "main").
	// Empty when there is no base branch context available.
	BaseBranchName string

	// Currency is the ISO 4217 currency code (e.g. "USD", "EUR").
	Currency string

	// TotalMonthlyCost is the current total monthly cost across all projects.
	TotalMonthlyCost *rat.Rat

	// PastTotalMonthlyCost is the previous total monthly cost (from the base branch).
	// Nil when there is no previous run to compare against.
	PastTotalMonthlyCost *rat.Rat

	// DiffTotalMonthlyCarbonGramsCo2e is the change in monthly carbon emissions
	// in grams of CO2e between this run and the previous run. Available from
	// the runner's Root.DiffTotalMonthlyCarbonGramsCo2e.
	DiffTotalMonthlyCarbonGramsCo2e *rat.Rat

	// RunID is the ID of the run in the infracost dashboard, if available
	RunID string

	// PullRequestID is the ID of the pull request in the infracost dashboard, if
	// available. Used to link blocking guardrails to the PR page, which is where
	// they can be unblocked.
	PullRequestID string

	// Whether the cloud is enabled for the upload of results
	CloudEnabled bool

	// RepoURL is the VCS repository URL (e.g. "https://github.com/org/repo"),
	// used to construct source links in governance tables.
	RepoURL string

	// CommitSHA is the head commit SHA for this run, used together with
	// RepoURL to construct clickable source links in governance tables.
	CommitSHA string

	// Summary contains aggregated resource counts across all projects.
	// Available from the runner's aggregated Summary.
	Summary ResourceSummary

	// Projects contains per-project cost and resource data.
	Projects []ProjectResult

	// FinOpsPolicyResults and PreviousFinOpsPolicyResults contains the aggregated
	// FinOps policy evaluation results (non-security) between this run and the previous run.
	FinOpsPolicyResults         []*provider.FinopsPolicyResult
	PreviousFinOpsPolicyResults []*provider.FinopsPolicyResult

	// SecurityPolicyResults and PreviousSecurityPolicyResults contains the aggregated
	// cloud security policy evaluation results between this run and the previous run.
	// These are split from FinOps results upstream by the caller based on the policy group.
	SecurityPolicyResults         []*provider.FinopsPolicyResult
	PreviousSecurityPolicyResults []*provider.FinopsPolicyResult

	// AIPolicyResults and PreviousAIPolicyResults are the AI policy results, split
	// out the same way.
	AIPolicyResults         []*provider.FinopsPolicyResult
	PreviousAIPolicyResults []*provider.FinopsPolicyResult

	// TaggingPolicyResults contains the aggregated tagging evaluation results across
	// all projects.
	TaggingPolicyResults         []event.TaggingPolicyResult
	PreviousTaggingPolicyResults []event.TaggingPolicyResult

	// ExternalPreExistingCount is the number of base-branch pre-existing
	// FinOps/tagging issues (PR-comment policies) for projects that were NOT
	// re-run in this PR, supplied by the dashboard. The runner only computes
	// Previous*PolicyResults for the projects it re-ran, so without this term the
	// pre-existing total would only reflect the changed projects rather than the
	// whole repo. It is added to the pre-existing total alongside the re-run
	// projects' counts.
	//
	// The count matches the dashboard's pre-existing definition (newIssues +
	// ignoredIssues): currently-failing, NON-dismissed resources on the base
	// branch's latest run. Dismissed (excluded) issues are not counted on either
	// side, so the totals reconcile.
	//
	// IMPORTANT: this must be summed over the NOT-re-run projects only. The
	// re-run projects are already counted via Previous*PolicyResults, so
	// including their dashboard counts here would double-count them.
	ExternalPreExistingCount int

	// GuardrailResults contains the aggregated guardrail results.
	GuardrailResults         []event.GuardrailResult
	PreviousGuardrailResults []event.GuardrailResult

	// BudgetResults contains pre-computed budget evaluation results.
	// Each entry represents a budget with its current cost derived from scan resources.
	// Produced by go-proto's Budgets.Evaluate.
	BudgetResults []BudgetResult

	// LLMCallSites and PreviousLLMCallSites are the LLM call sites in the
	// projects this run compares, on head and on the base branch. The comment
	// lists the ones the PR adds or changes, and LLMCallSiteNotices pins them
	// to their lines. Pass both sides for the same projects: a project left out
	// of PreviousLLMCallSites makes every call site in it look added.
	LLMCallSites         []LLMCallSite
	PreviousLLMCallSites []LLMCallSite

	// ChangedLine optionally reports whether the PR diff adds or changes a
	// line on head. With it, inserting or removing an LLM call above another
	// of the same operation in a scope lists only the call the PR adds, not
	// the one whose index shifted, and LLMCallSiteNotices uses it to place
	// each note. Without it, call sites are matched by address alone, and
	// each note goes on its call's line. It should cover the files the call
	// sites' models are set in, as well as the calls'.
	//
	// The comment can still list the wrong call when a PR inserts or removes
	// a call above another and edits that one too.
	ChangedLine func(path string, line int) bool
}

// LLMCallSite is one place in application code that calls an LLM, in a
// project. go-proto's code.CallSite carries everything about the call, from
// tree.CallSitesFromProto; ProjectName says which project it is in.
type LLMCallSite struct {
	// ProjectName and the call site's Address identify it across commits. The
	// address leaves out the line but includes the call's index among
	// same-operation calls in its scope; see Data.ChangedLine.
	ProjectName string
	code.CallSite
}

// ResourceSummary contains aggregated resource counts across all projects.
// Available from the runner's Root.Summary via per-project Summary aggregation.
type ResourceSummary struct {
	TotalDetectedResources    int
	TotalSupportedResources   int
	TotalUnsupportedResources int
	TotalNoPriceResources     int

	// UnsupportedResourceCounts maps resource type to count.
	UnsupportedResourceCounts map[string]int
}

// CostBreakdown holds resource-level cost data for a project.
// Corresponds to the runner's Breakdown type.
type CostBreakdown struct {
	TotalMonthlyCost *rat.Rat
	Resources        []BreakdownResource
}

// BreakdownResource represents a resource with its cost breakdown.
// Corresponds to the runner's Resource type in breakdown.go.
type BreakdownResource struct {
	Name           string
	MonthlyCost    *rat.Rat
	Tags           map[string]string
	CostComponents []BreakdownCostComponent
	SubResources   []BreakdownResource
}

// BreakdownCostComponent represents a single cost line item.
// Corresponds to the runner's CostComponent type in breakdown.go.
type BreakdownCostComponent struct {
	Name            string
	Unit            string
	Price           *rat.Rat
	MonthlyQuantity *rat.Rat
	MonthlyCost     *rat.Rat
	UsageBased      bool
}

// ProjectResult contains the provider output and metadata for a single project.
type ProjectResult struct {
	// Name is the project name from configuration.
	Name string

	// ModulePath is the Terraform module path, if applicable.
	// Available from runner's Project.Metadata.TerraformModulePath.
	ModulePath string

	// Workspace is the Terraform workspace name, if applicable.
	// Available from runner's Project.Metadata.TerraformWorkspace.
	Workspace string

	// TotalMonthlyCost is the current total monthly cost for this project.
	// Available from runner's Project.Breakdown.TotalMonthlyCost.
	TotalMonthlyCost *rat.Rat

	// PastTotalMonthlyCost is the previous total monthly cost for this project.
	// Available from runner's Project.PastBreakdown.TotalMonthlyCost.
	PastTotalMonthlyCost *rat.Rat

	// TotalMonthlyUsageCost is the current usage-based monthly cost for this project.
	// Available from runner's Project.Breakdown.TotalMonthlyUsageCost.
	TotalMonthlyUsageCost *rat.Rat

	// PastTotalMonthlyUsageCost is the previous usage-based monthly cost for this project.
	// Available from runner's Project.PastBreakdown.TotalMonthlyUsageCost.
	PastTotalMonthlyUsageCost *rat.Rat

	// Breakdown is the current resource-level cost breakdown for this project.
	// Available from runner's Project.Breakdown.
	Breakdown *CostBreakdown

	// PastBreakdown is the previous resource-level cost breakdown.
	// Available from runner's Project.PastBreakdown.
	PastBreakdown *CostBreakdown

	// DiffBreakdown contains only the resources that changed between runs.
	// Available from runner's Project.Diff.
	DiffBreakdown *CostBreakdown

	// Diagnostics contains any parsing errors or warnings for this project.
	Diagnostics []*diagnostic.Diagnostic

	// PastDiagnostics contains any parsing errors or warnings for this project before the current changes.
	PastDiagnostics []*diagnostic.Diagnostic
}

// BudgetTag is a key-value pair defining a budget's tag scope.
type BudgetTag struct {
	Key   string
	Value string
}

// BudgetResult is the result of evaluating a single budget against scan data.
// Produced by go-proto's budget evaluation: it matches scan resources by tag
// and sums their costs to compute CurrentCost.
type BudgetResult struct {
	// Tags defines the budget scope (e.g. environment=production).
	Tags []BudgetTag

	// StartDate is the budget period start.
	StartDate time.Time

	// EndDate is the budget period end.
	EndDate time.Time

	// Amount is the budget limit.
	Amount *rat.Rat

	// CurrentCost is the total monthly cost of scan resources matching this
	// budget's tags. Computed by go-proto from the scan results.
	CurrentCost *rat.Rat

	// CustomOverrunMessage is an optional message shown when the budget is exceeded.
	CustomOverrunMessage string
}
