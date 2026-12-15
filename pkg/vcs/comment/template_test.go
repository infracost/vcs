package comment

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"text/template"
	"time"
	"unicode/utf8"

	"github.com/google/go-cmp/cmp"
	"github.com/infracost/go-proto/pkg/diagnostic"
	"github.com/infracost/go-proto/pkg/event"
	"github.com/infracost/go-proto/pkg/rat"
	"github.com/infracost/go-proto/pkg/tree/ai/code"
	parserpb "github.com/infracost/proto/gen/go/infracost/parser"
	protoevent "github.com/infracost/proto/gen/go/infracost/parser/event"
	"github.com/infracost/proto/gen/go/infracost/provider"
)

var update = flag.Bool("update", false, "update golden files")

// githubSourceLink matches the github provider's SourceLink, kept here so the
// golden files don't have to move when providers are introduced.
func githubSourceLink(repoURL, commitSHA, path string, startLine int) string {
	if repoURL == "" || commitSHA == "" || path == "" {
		return ""
	}
	cleanURL := strings.TrimSuffix(repoURL, ".git")
	link := fmt.Sprintf("%s/blob/%s/%s", cleanURL, commitSHA, path)
	if startLine > 0 {
		link = fmt.Sprintf("%s#L%d", link, startLine)
	}
	return link
}

type renderTestCase struct {
	name           string
	maxCommentSize int
	data           Data
	goldenFile     string
}

// renderCases are the report scenarios both templates are rendered against.
func renderCases() []renderTestCase {
	return []renderTestCase{
		{
			name:           "minimal_empty",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.Zero,
			},
			goldenFile: "minimal_empty.md",
		},
		{
			name:           "cost_increase",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands:  true,
				Currency:             "USD",
				TotalMonthlyCost:     rat.New(250),
				PastTotalMonthlyCost: rat.New(200),
				Summary: ResourceSummary{
					TotalDetectedResources:  3,
					TotalSupportedResources: 3,
				},
				Projects: []ProjectResult{
					{
						Name:                      "my-project",
						TotalMonthlyCost:          rat.New(250),
						PastTotalMonthlyCost:      rat.New(200),
						TotalMonthlyUsageCost:     rat.New(10),
						PastTotalMonthlyUsageCost: rat.New(5),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(250),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(250),
									CostComponents: []BreakdownCostComponent{
										{
											Name:            "Linux/UNIX usage (on-demand, m5.xlarge)",
											Unit:            "hours",
											Price:           rat.New(192).Div(rat.New(1000)),
											MonthlyQuantity: rat.New(730),
											MonthlyCost:     rat.New(140),
										},
									},
								},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(200),
									CostComponents: []BreakdownCostComponent{
										{
											Name:            "Linux/UNIX usage (on-demand, m5.large)",
											Unit:            "hours",
											Price:           rat.New(96).Div(rat.New(1000)),
											MonthlyQuantity: rat.New(730),
											MonthlyCost:     rat.New(70),
										},
									},
								},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(50),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(50),
									CostComponents: []BreakdownCostComponent{
										{
											Name:            "Linux/UNIX usage (on-demand, m5.xlarge)",
											Unit:            "hours",
											MonthlyQuantity: rat.New(730),
											MonthlyCost:     rat.New(50),
										},
									},
								},
							},
						},
					},
				},
			},
			goldenFile: "cost_increase.md",
		},
		{
			name:           "project_errors",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.Zero,
				Projects: []ProjectResult{
					{
						Name: "broken-project",
						Diagnostics: []*diagnostic.Diagnostic{
							{Critical: true, Type: parserpb.DiagnosticType_DIAGNOSTIC_TYPE_HCL_PARSE_ERROR, Error: "Failed to parse: invalid HCL"},
						},
					},
					{
						Name: "another-broken-project",
						Diagnostics: []*diagnostic.Diagnostic{
							{Critical: true, Type: parserpb.DiagnosticType_DIAGNOSTIC_TYPE_MODULE_FETCH_ERROR, Error: "Module not found: ./modules/vpc"},
							{Critical: true, Type: parserpb.DiagnosticType_DIAGNOSTIC_TYPE_INVALID_TERRAFORM_CONFIGURATION, Error: "Provider error: timeout"},
						},
					},
				},
			},
			goldenFile: "project_errors.md",
		},
		{
			name:           "governance_finops",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "def456",
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use reserved instances",
						PolicySlug:                  "use-reserved-instances",
						PolicyMessage:               "Consider using reserved instances for long-running workloads.",
						BlockPullRequest:            false,
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "aws_instance.web",
								CauseAddress: "aws_instance.web",
								Path:         "main.tf",
								StartLine:    15,
								ProjectNames: []string{"my-project"},
								Issues: []*provider.FinopsResourceIssue{
									{Description: "This instance runs 24/7 and could benefit from a reserved instance"},
								},
							},
						},
					},
				},
			},
			goldenFile: "governance_finops.md",
		},
		{
			// AI policy results get their own table, after cloud security.
			name:           "governance_ai",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "def456",
				AIPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Deprecated models",
						PolicySlug:                  "ai-deprecated-models",
						PolicyMessage:               "Flags LLM calls to a model that's deprecated or retired.",
						BlockPullRequest:            true,
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "app/chat.py:12",
								CauseAddress: "app/chat.py:12",
								Path:         "app/chat.py",
								StartLine:    12,
								ProjectNames: []string{"app"},
								Issues: []*provider.FinopsResourceIssue{
									{Description: "`gpt-4-0613` is retired. Use `gpt-4.1` instead."},
								},
							},
						},
					},
				},
			},
			goldenFile: "governance_ai.md",
		},
		{
			// The call-site section right after the governance table, with a
			// deprecated-models failure on one of the calls.
			name:           "governance_ai_llm_call_sites",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "def456",
				AIPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Deprecated models",
						PolicySlug:                  "ai-deprecated-models",
						PolicyMessage:               "Flags LLM calls to a model that's deprecated or retired.",
						BlockPullRequest:            true,
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "app/chat.py:12",
								CauseAddress: "app/chat.py:12",
								Path:         "app/chat.py",
								StartLine:    12,
								ProjectNames: []string{"app"},
								Issues: []*provider.FinopsResourceIssue{
									{Description: "`gpt-4-0613` is retired. Use `gpt-4.1` instead."},
								},
							},
						},
					},
				},
				LLMCallSites: []LLMCallSite{
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/chat.py"]["<module>"]["chat.completions.create"][0]`, Filename: "app/chat.py", StartLine: 12, Provider: "openai", Channel: code.ChannelDirect, Model: "gpt-4-0613", ModelSource: "literal", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/jobs.py"]["<module>"]["messages.create"][0]`, Filename: "app/jobs.py", StartLine: 7, Provider: "anthropic", Channel: code.ChannelDirect, ModelExpression: `os.environ["CHAT_MODEL"]`, ModelSource: "env:CHAT_MODEL"}},
				},
			},
			goldenFile: "governance_ai_llm_call_sites.md",
		},
		{
			// Added, changed and unresolved call sites. A call that only moved
			// and one the PR removed are left out.
			name:           "llm_call_sites",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.Zero,
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "def456",
				LLMCallSites: []LLMCallSite{
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/chat.py"]["<module>"]["messages.create"][0]`, Filename: "app/chat.py", StartLine: 12, Provider: "anthropic", Channel: code.ChannelDirect, Model: "claude-sonnet-4-5", ModelSource: "literal", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/chat.py"]["Chat.run"]["chat.completions.create"][0]`, Filename: "app/chat.py", StartLine: 40, Provider: "openrouter", Channel: code.ChannelProxy, Model: "gpt-4.1", ModelFilename: "app/.env", ModelStartLine: 3, ModelSource: "env:OPENAI_MODEL", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/jobs.py"]["<module>"]["messages.create"][0]`, Filename: "app/jobs.py", StartLine: 7, Provider: "anthropic", Channel: code.ChannelDirect, ModelExpression: `os.environ["CHAT_MODEL"]`, ModelSource: "env:CHAT_MODEL"}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["lib/llm.py"]["ask"]["invoke_model"][0]`, Filename: "lib/llm.py", StartLine: 30, Provider: "bedrock", Channel: code.ChannelProxy, ModelExpression: "settings.model", ModelSource: "unresolved"}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/moved.py"]["<module>"]["messages.create"][0]`, Filename: "app/moved.py", StartLine: 90, Provider: "anthropic", Channel: code.ChannelDirect, Model: "claude-haiku-4-5", ModelSource: "literal", Resolved: true}},
				},
				PreviousLLMCallSites: []LLMCallSite{
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/chat.py"]["Chat.run"]["chat.completions.create"][0]`, Filename: "app/chat.py", StartLine: 40, Channel: code.ChannelDirect, Provider: "openai", Model: "gpt-4o", ModelFilename: "app/.env", ModelStartLine: 3, ModelSource: "env:OPENAI_MODEL", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["lib/llm.py"]["ask"]["invoke_model"][0]`, Filename: "lib/llm.py", StartLine: 30, Provider: "bedrock", Channel: code.ChannelProxy, Model: "amazon.nova-lite-v1:0", ModelSource: "literal", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/moved.py"]["<module>"]["messages.create"][0]`, Filename: "app/moved.py", StartLine: 12, Provider: "anthropic", Channel: code.ChannelDirect, Model: "claude-haiku-4-5", ModelSource: "literal", Resolved: true}},
					{ProjectName: "app", CallSite: code.CallSite{Address: `model_call["app/gone.py"]["<module>"]["messages.create"][0]`, Filename: "app/gone.py", StartLine: 1, Provider: "anthropic", Channel: code.ChannelDirect, Model: "claude-haiku-4-5", ModelSource: "literal", Resolved: true}},
				},
			},
			goldenFile: "llm_call_sites.md",
		},
		{
			// Only a moved call site: nothing to list, so no section.
			name:           "llm_call_sites_moved_only",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.Zero,
				LLMCallSites: []LLMCallSite{
					{ProjectName: "app", CallSite: code.CallSite{Address: "a", Filename: "app/a.py", StartLine: 90, Model: "gpt-4o", Resolved: true}},
				},
				PreviousLLMCallSites: []LLMCallSite{
					{ProjectName: "app", CallSite: code.CallSite{Address: "a", Filename: "app/a.py", StartLine: 12, Model: "gpt-4o", Resolved: true}},
				},
			},
			goldenFile: "minimal_empty.md",
		},
		{
			name:           "llm_call_sites_truncated",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.Zero,
				LLMCallSites:        manyLLMCallSites(2*LLMCallSiteLimit + 3),
			},
			goldenFile: "llm_call_sites_truncated.md",
		},
		{
			// Same resource address failing the same policy with two distinct
			// issue-sets across different projects. Should render one resource
			// header with a per-issue-set "in projects" sub-group (matching the
			// dashboard), not two separate headers.
			name:           "governance_finops_grouped",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "def456",
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use reserved instances",
						PolicySlug:                  "use-reserved-instances",
						PolicyMessage:               "Consider using reserved instances for long-running workloads.",
						BlockPullRequest:            false,
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "aws_instance.web",
								CauseAddress: "aws_instance.web",
								Path:         "main.tf",
								StartLine:    15,
								ProjectNames: []string{"prod", "staging"},
								Issues: []*provider.FinopsResourceIssue{
									{Description: "This instance runs 24/7 and could benefit from a reserved instance"},
								},
							},
							{
								Id:           "aws_instance.web",
								CauseAddress: "aws_instance.web",
								Path:         "main.tf",
								StartLine:    15,
								ProjectNames: []string{"dev"},
								Issues: []*provider.FinopsResourceIssue{
									{Description: "This instance is oversized for its workload"},
								},
							},
						},
					},
				},
			},
			goldenFile: "governance_finops_grouped.md",
		},
		{
			name:           "fixed_issues",
			maxCommentSize: 140000,
			data: Data{
				Currency:         "USD",
				TotalMonthlyCost: rat.New(100),
				PreviousFinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use GP3 volumes",
						PolicySlug:                  "use-gp3",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "aws_ebs_volume.old"},
							{Id: "aws_ebs_volume.also_old"},
						},
					},
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use GP3 volumes",
						PolicySlug:                  "use-gp3",
						IncludeInPullRequestComment: true,
						FailingResources:            []*provider.FinopsPolicyFailingResource{},
						PassingResourceIds:          []string{"aws_ebs_volume.old", "aws_ebs_volume.also_old"},
					},
				},
			},
			goldenFile: "fixed_issues.md",
		},
		{
			name:           "deleted_resources_not_counted_as_fixed",
			maxCommentSize: 140000,
			data: Data{
				Currency:         "USD",
				TotalMonthlyCost: rat.New(100),
				PreviousFinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use GP3 volumes",
						PolicySlug:                  "use-gp3",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "aws_ebs_volume.kept"},
							{Id: "aws_ebs_volume.deleted"},
						},
					},
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use GP3 volumes",
						PolicySlug:                  "use-gp3",
						IncludeInPullRequestComment: true,
						FailingResources:            []*provider.FinopsPolicyFailingResource{},
						PassingResourceIds:          []string{"aws_ebs_volume.kept"},
					},
				},
			},
			goldenFile: "deleted_resources_not_counted_as_fixed.md",
		},
		{
			name:           "preexisting_issues",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				CloudEnabled:        true,
				OrgSlug:             "my-org",
				RepoID:              "repo-123",
				BaseBranchName:      "main",
				PreviousFinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicySlug:                  "use-reserved",
						PolicyName:                  "Use reserved instances",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "r1"},
							{Id: "r2"},
							{Id: "r3"},
						},
					},
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicySlug:                  "use-reserved",
						PolicyName:                  "Use reserved instances",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "r1"},
							{Id: "r2"},
							{Id: "r3"},
						},
					},
				},
			},
			goldenFile: "preexisting_issues.md",
		},
		{
			name:           "mixed_preexisting_and_new_issues",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(200),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "abc123",
				PreviousFinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicySlug:                  "use-gp3",
						PolicyName:                  "Use GP3 volumes",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "aws_ebs_volume.old"},
						},
					},
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicySlug:                  "use-gp3",
						PolicyName:                  "Use GP3 volumes",
						PolicyMessage:               "Use GP3 volumes instead of GP2 for better performance.",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "aws_ebs_volume.old",
								CauseAddress: "aws_ebs_volume.old",
								Issues: []*provider.FinopsResourceIssue{
									{Description: "This volume uses GP2, consider upgrading to GP3"},
								},
							},
							{
								Id:           "aws_ebs_volume.new",
								CauseAddress: "aws_ebs_volume.new",
								Issues: []*provider.FinopsResourceIssue{
									{Description: "This volume uses GP2, consider upgrading to GP3"},
								},
							},
						},
					},
				},
			},
			goldenFile: "mixed_preexisting_and_new_issues.md",
		},
		{
			name:           "guardrail_blocks",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands:  true,
				Currency:             "USD",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(100),
				GuardrailResults: []event.GuardrailResult{
					{
						GuardrailID:            "guardrail-1",
						GuardrailName:          "Cost increase > $100",
						Triggered:              true,
						PRComment:              true,
						BlockPR:                true,
						Increase:               rat.New(400),
						PercentIncrease:        rat.New(400),
						TriggeringProjectNames: []string{"my-project"},
						Scope:                  protoevent.Guardrail_PROJECT,
						IncreaseThreshold:      rat.New(100),
					},
				},
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(100),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(500),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(500)},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(100)},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(400),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(400)},
							},
						},
					},
				},
			},
			goldenFile: "guardrail_blocks.md",
		},
		{
			name:           "guardrail_unblock_link",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands:  true,
				Currency:             "USD",
				CloudEnabled:         true,
				OrgSlug:              "my-org",
				RepoID:               "repo-123",
				RunID:                "run-456",
				PullRequestID:        "pr-789",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(100),
				GuardrailResults: []event.GuardrailResult{
					{
						GuardrailID:            "guardrail-1",
						GuardrailName:          "Cost increase > $100",
						Triggered:              true,
						PRComment:              true,
						BlockPR:                true,
						Increase:               rat.New(400),
						PercentIncrease:        rat.New(400),
						TriggeringProjectNames: []string{"my-project"},
						Scope:                  protoevent.Guardrail_PROJECT,
						IncreaseThreshold:      rat.New(100),
					},
					{
						GuardrailID:            "guardrail-2",
						GuardrailName:          "Cost increase > $50",
						Triggered:              true,
						PRComment:              true,
						BlockPR:                false,
						Increase:               rat.New(400),
						PercentIncrease:        rat.New(400),
						TriggeringProjectNames: []string{"my-project"},
						Scope:                  protoevent.Guardrail_PROJECT,
						IncreaseThreshold:      rat.New(50),
					},
				},
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(100),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(500),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(500)},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(100)},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(400),
							Resources: []BreakdownResource{
								{Name: "aws_instance.big", MonthlyCost: rat.New(400)},
							},
						},
					},
				},
			},
			goldenFile: "guardrail_unblock_link.md",
		},
		{
			name:           "environmental_metrics",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands:             true,
				EnableEnvironmentalMetrics:      true,
				Currency:                        "USD",
				TotalMonthlyCost:                rat.New(300),
				PastTotalMonthlyCost:            rat.New(200),
				DiffTotalMonthlyCarbonGramsCo2e: rat.New(500000),
				Summary: ResourceSummary{
					TotalDetectedResources:  1,
					TotalSupportedResources: 1,
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use Graviton instances",
						PolicySlug:                  "use-graviton",
						PolicyMessage:               "Graviton instances are more energy efficient.",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "aws_instance.web",
								CauseAddress: "aws_instance.web",
								Issues: []*provider.FinopsResourceIssue{
									{
										Description:                   "Switch to Graviton instance type",
										MonthlySavings:                rat.New(50).Proto(),
										MonthlyCarbonSavingsGramsCo2E: rat.New(200000).Proto(),
									},
								},
							},
						},
					},
				},
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(300),
						PastTotalMonthlyCost: rat.New(200),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(300)},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(200)},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100)},
							},
						},
					},
				},
			},
			goldenFile: "environmental_metrics.md",
		},
		{
			name:           "hide_dashboard_links",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands:        true,
				HideDashboardLinks:         true,
				EnableEnvironmentalMetrics: true,
				Currency:                   "USD",
				TotalMonthlyCost:           rat.New(300),
				PastTotalMonthlyCost:       rat.New(200),
				CloudEnabled:               true,
				OrgSlug:                    "my-org",
				RepoID:                     "repo-123",
				BaseBranchName:             "main",
				Summary: ResourceSummary{
					TotalDetectedResources:  1,
					TotalSupportedResources: 1,
				},
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use Graviton instances",
						PolicySlug:                  "use-graviton",
						PolicyMessage:               "Graviton instances are more energy efficient.",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{
								Id:           "aws_instance.web",
								CauseAddress: "aws_instance.web",
								Issues: []*provider.FinopsResourceIssue{
									{
										Description:                   "Switch to Graviton instance type",
										MonthlySavings:                rat.New(50).Proto(),
										MonthlyCarbonSavingsGramsCo2E: rat.New(200000).Proto(),
									},
								},
							},
						},
					},
				},
				PreviousFinOpsPolicyResults: []*provider.FinopsPolicyResult{
					{
						PolicyName:                  "Use reserved instances",
						PolicySlug:                  "use-reserved",
						IncludeInPullRequestComment: true,
						FailingResources: []*provider.FinopsPolicyFailingResource{
							{Id: "aws_instance.db"},
						},
					},
				},
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(300),
						PastTotalMonthlyCost: rat.New(200),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(300)},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(200)},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100)},
							},
						},
					},
				},
			},
			goldenFile: "hide_dashboard_links.md",
		},
		{
			// Six policies against the table's limit of five, so the truncated
			// table would carry its "view all issues" run link.
			name:           "hide_dashboard_links_truncated",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				HideDashboardLinks:  true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(300),
				CloudEnabled:        true,
				OrgSlug:             "my-org",
				RepoID:              "repo-123",
				RunID:               "run-456",
				BaseBranchName:      "main",
				FinOpsPolicyResults: []*provider.FinopsPolicyResult{
					failingPolicy("use-graviton", "aws_instance.a"),
					failingPolicy("use-reserved", "aws_instance.b"),
					failingPolicy("use-gp3", "aws_instance.c"),
					failingPolicy("right-size", "aws_instance.d"),
					failingPolicy("drop-idle", "aws_instance.e"),
					failingPolicy("use-spot", "aws_instance.f"),
				},
			},
			goldenFile: "hide_dashboard_links_truncated.md",
		},
		{
			name:           "governance_tagging",
			maxCommentSize: 65000,
			data: Data{
				SupportsBotCommands: true,
				Currency:            "USD",
				TotalMonthlyCost:    rat.New(100),
				RepoURL:             "https://github.com/my-org/my-repo",
				CommitSHA:           "abc123",
				TaggingPolicyResults: []event.TaggingPolicyResult{
					{
						Name:        "Require env tag",
						TagPolicyID: "tp-1",
						Message:     "All resources must have an env tag.",
						BlockPR:     true,
						PRComment:   true,
						FailingResources: []event.TagPolicyResultResource{
							{
								Address:              "aws_instance.web",
								Path:                 "main.tf",
								Line:                 10,
								ProjectNames:         []string{"my-project"},
								MissingMandatoryTags: []string{"Service", "Environment", "Team"},
								SupportsDefaultTags:  true,
								HasDefaultTags:       true,
							},
							{
								Address:      "aws_s3_bucket.data",
								Path:         "storage.tf",
								Line:         5,
								ProjectNames: []string{"my-project", "other-project"},
								InvalidTags: []event.InvalidTag{
									{Key: "env", Value: "prod", ValidRegex: "/^(production|staging|dev)$/", Message: ""},
									{Key: "tier", Value: "gold", ValidValues: []string{"standard", "premium"}, ValidValueCount: 2},
								},
							},
							{
								Address:      "aws_ecs_service.api",
								Path:         "ecs.tf",
								Line:         20,
								ProjectNames: []string{"my-project"},
								PropagationProblems: []event.PropagationProblem{
									{
										Attribute:    "propagate_tags",
										To:           "aws_ecs_task",
										ValidSources: []string{"SERVICE", "TASK_DEFINITION"},
										AffectedTags: []string{"Service", "Environment"},
									},
								},
							},
						},
					},
				},
			},
			goldenFile: "governance_tagging.md",
		},
		{
			name:           "rich_cost_details",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "EUR",
				TotalMonthlyCost:     rat.New(800),
				PastTotalMonthlyCost: rat.New(500),
				Summary: ResourceSummary{
					TotalDetectedResources:    5,
					TotalSupportedResources:   3,
					TotalUnsupportedResources: 1,
					TotalNoPriceResources:     1,
					UnsupportedResourceCounts: map[string]int{
						"aws_acm_certificate": 1,
					},
				},
				Projects: []ProjectResult{
					{
						Name:                      "my-project",
						ModulePath:                "modules/compute",
						Workspace:                 "prod",
						TotalMonthlyCost:          rat.New(500),
						PastTotalMonthlyCost:      rat.New(300),
						TotalMonthlyUsageCost:     rat.New(20),
						PastTotalMonthlyUsageCost: rat.New(10),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(500),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(480),
									CostComponents: []BreakdownCostComponent{
										{Name: "Compute (on-demand, m5.xlarge)", Unit: "hours", Price: rat.New(192).Div(rat.New(1000)), MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(140)},
									},
									SubResources: []BreakdownResource{
										{
											Name:        "root_block_device",
											MonthlyCost: rat.New(10),
											CostComponents: []BreakdownCostComponent{
												{Name: "Storage (gp3)", Unit: "GB", Price: rat.New(8).Div(rat.New(100)), MonthlyQuantity: rat.New(100), MonthlyCost: rat.New(8)},
											},
										},
									},
								},
								{
									Name:        "aws_s3_bucket.logs",
									MonthlyCost: rat.New(20),
									CostComponents: []BreakdownCostComponent{
										{Name: "Storage (S3)", Unit: "GB", Price: rat.New(23).Div(rat.New(1000)), MonthlyQuantity: rat.New(1000), MonthlyCost: rat.New(23), UsageBased: true},
									},
								},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(300),
									CostComponents: []BreakdownCostComponent{
										{Name: "Compute (on-demand, m5.large)", Unit: "hours", Price: rat.New(96).Div(rat.New(1000)), MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(70)},
									},
									SubResources: []BreakdownResource{
										{
											Name:        "root_block_device",
											MonthlyCost: rat.New(8),
											CostComponents: []BreakdownCostComponent{
												{Name: "Storage (gp3)", Unit: "GB", Price: rat.New(8).Div(rat.New(100)), MonthlyQuantity: rat.New(50), MonthlyCost: rat.New(4)},
											},
										},
									},
								},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{
									Name:        "aws_instance.web",
									MonthlyCost: rat.New(180),
									CostComponents: []BreakdownCostComponent{
										{Name: "Compute (on-demand, m5.xlarge)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(70)},
									},
									SubResources: []BreakdownResource{
										{
											Name:        "root_block_device",
											MonthlyCost: rat.New(4),
											CostComponents: []BreakdownCostComponent{
												{Name: "Storage (gp3)", Unit: "GB", MonthlyQuantity: rat.New(50), MonthlyCost: rat.New(4)},
											},
										},
									},
								},
								{
									Name:        "aws_s3_bucket.logs",
									MonthlyCost: rat.New(20),
									CostComponents: []BreakdownCostComponent{
										{Name: "Storage (S3)", Unit: "GB", MonthlyQuantity: rat.New(1000), MonthlyCost: rat.New(23), UsageBased: true},
									},
								},
							},
						},
					},
					{
						Name:                 "my-project",
						ModulePath:           "modules/network",
						Workspace:            "prod",
						TotalMonthlyCost:     rat.New(300),
						PastTotalMonthlyCost: rat.New(200),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{Name: "aws_nat_gateway.main", MonthlyCost: rat.New(300)},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_nat_gateway.main", MonthlyCost: rat.New(100)},
							},
						},
					},
				},
			},
			goldenFile: "rich_cost_details.md",
		},
		{
			name:           "truncated_cost_details",
			maxCommentSize: 2800,
			data: Data{
				SupportsBotCommands:  true,
				Currency:             "USD",
				TotalMonthlyCost:     rat.New(1000),
				PastTotalMonthlyCost: rat.New(500),
				Summary: ResourceSummary{
					TotalDetectedResources:  5,
					TotalSupportedResources: 5,
				},
				Projects: []ProjectResult{
					{
						Name:                 "project-a",
						TotalMonthlyCost:     rat.New(600),
						PastTotalMonthlyCost: rat.New(300),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(600),
							Resources: []BreakdownResource{
								{Name: "aws_instance.a", MonthlyCost: rat.New(600), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(600)},
								}},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{Name: "aws_instance.a", MonthlyCost: rat.New(300), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(300)},
								}},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(300),
							Resources: []BreakdownResource{
								{Name: "aws_instance.a", MonthlyCost: rat.New(300), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(300)},
								}},
							},
						},
					},
					{
						Name:                 "project-b",
						TotalMonthlyCost:     rat.New(400),
						PastTotalMonthlyCost: rat.New(200),
						Breakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(400),
							Resources: []BreakdownResource{
								{Name: "aws_instance.b", MonthlyCost: rat.New(400), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(400)},
								}},
							},
						},
						PastBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{Name: "aws_instance.b", MonthlyCost: rat.New(200), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(200)},
								}},
							},
						},
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{Name: "aws_instance.b", MonthlyCost: rat.New(200), CostComponents: []BreakdownCostComponent{
									{Name: "Compute (on-demand)", Unit: "hours", MonthlyQuantity: rat.New(730), MonthlyCost: rat.New(200)},
								}},
							},
						},
					},
				},
			},
			goldenFile: "truncated_cost_details.md",
		},
		{
			name:           "budget_under",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(400),
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(400),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "production"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:        []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:      rat.New(1000),
						CurrentCost: rat.New(500),
					},
				},
			},
			goldenFile: "budget_under.md",
		},
		{
			name:           "budget_over",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(400),
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(400),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "production"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:        []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:      rat.New(400),
						CurrentCost: rat.New(500),
					},
				},
			},
			goldenFile: "budget_over.md",
		},
		{
			name:           "budget_over_custom_message",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(400),
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(400),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "production"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:                 []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:            time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:              time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:               rat.New(400),
						CurrentCost:          rat.New(500),
						CustomOverrunMessage: "Contact the FinOps team before proceeding",
					},
				},
			},
			goldenFile: "budget_over_custom_message.md",
		},
		{
			name:           "budget_guardrail_triggered",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(100),
				GuardrailResults: []event.GuardrailResult{
					{
						GuardrailID:   "g-1",
						GuardrailName: "Cost increase > $100",
						Triggered:     true,
						PRComment:     true,
						BlockPR:       true,
						Increase:      rat.New(400),
						Scope:         protoevent.Guardrail_REPO,
					},
				},
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(100),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(400),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(400), Tags: map[string]string{"env": "production"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:        []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:      rat.New(1000),
						CurrentCost: rat.New(500),
					},
				},
			},
			goldenFile: "budget_guardrail_triggered.md",
		},
		{
			name:           "budget_no_matching_tags",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(500),
				PastTotalMonthlyCost: rat.New(400),
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(500),
						PastTotalMonthlyCost: rat.New(400),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(100),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "staging"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:        []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:      rat.New(1000),
						CurrentCost: rat.New(500),
					},
				},
			},
			goldenFile: "budget_no_matching_tags.md",
		},
		{
			name:           "budget_multiple",
			maxCommentSize: 65000,
			data: Data{
				Currency:             "USD",
				RepoName:             "my-repo",
				TotalMonthlyCost:     rat.New(800),
				PastTotalMonthlyCost: rat.New(600),
				Projects: []ProjectResult{
					{
						Name:                 "my-project",
						TotalMonthlyCost:     rat.New(800),
						PastTotalMonthlyCost: rat.New(600),
						DiffBreakdown: &CostBreakdown{
							TotalMonthlyCost: rat.New(200),
							Resources: []BreakdownResource{
								{Name: "aws_instance.web", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "production", "team": "frontend"}},
								{Name: "aws_instance.api", MonthlyCost: rat.New(100), Tags: map[string]string{"env": "production", "team": "backend"}},
							},
						},
					},
				},
				BudgetResults: []BudgetResult{
					{
						Tags:        []BudgetTag{{Key: "env", Value: "production"}},
						StartDate:   time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
						EndDate:     time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC),
						Amount:      rat.New(2000),
						CurrentCost: rat.New(800),
					},
					{
						Tags:                 []BudgetTag{{Key: "team", Value: "frontend"}},
						StartDate:            time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC),
						EndDate:              time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC),
						Amount:               rat.New(300),
						CurrentCost:          rat.New(400),
						CustomOverrunMessage: "Notify #frontend-costs",
					},
				},
			},
			goldenFile: "budget_multiple.md",
		},
	}
}

// failingPolicy is one policy with one failing resource, for cases needing more
// policies than the table shows.
func failingPolicy(slug, address string) *provider.FinopsPolicyResult {
	return &provider.FinopsPolicyResult{
		PolicyName:                  slug,
		PolicySlug:                  slug,
		IncludeInPullRequestComment: true,
		FailingResources: []*provider.FinopsPolicyFailingResource{
			{
				Id:           address,
				CauseAddress: address,
				Issues: []*provider.FinopsResourceIssue{
					{Description: "Switch to Graviton instance type", MonthlySavings: rat.New(50).Proto()},
				},
			},
		},
	}
}

// manyLLMCallSites returns n added call sites with no repo to link to: half
// resolved, half not.
func manyLLMCallSites(n int) []LLMCallSite {
	sites := make([]LLMCallSite, 0, n)
	for i := range n {
		site := LLMCallSite{
			ProjectName: "app",
			CallSite: code.CallSite{
				Address:     fmt.Sprintf("call-%02d", i),
				Filename:    "app/calls.py",
				StartLine:   int64(i + 1),
				Provider:    "openai",
				Channel:     code.ChannelDirect,
				ModelSource: "literal",
			},
		}
		if i%2 == 0 {
			site.Model, site.Resolved = "gpt-4o", true
		} else {
			site.ModelExpression, site.ModelSource = "settings.model", "unresolved"
		}
		sites = append(sites, site)
	}
	return sites
}

func TestRender(t *testing.T) {
	for _, tt := range renderCases() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Render(DefaultTemplate, tt.maxCommentSize, SizeUnitBytes, githubSourceLink, tt.data)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}

			goldenPath := filepath.Join("testdata", tt.goldenFile)

			if *update {
				if err := os.WriteFile(goldenPath, []byte(got), 0o644); err != nil {
					t.Fatalf("failed to update golden file: %v", err)
				}
				return
			}

			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatalf("failed to read golden file %s (run with -update to create): %v", goldenPath, err)
			}

			if diff := cmp.Diff(string(want), got); diff != "" {
				t.Errorf("Render() mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// rawHTMLTags are the tags the default template uses. FlatTemplate exists
// because providers like Bitbucket show them as literal text.
var rawHTMLTags = []string{"<details", "<summary", "<table", "<td", "<tr", "<thead", "<tbody",
	"<h3", "<h4", "<sub", "<span", "<p>", "<b", "<code", "<ul", "<li", "<pre", "<hr"}

func TestRenderFlat(t *testing.T) {
	for _, tt := range renderCases() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Render(FlatTemplate, tt.maxCommentSize, SizeUnitBytes, githubSourceLink, tt.data)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}

			for _, tag := range rawHTMLTags {
				if strings.Contains(got, tag) {
					t.Errorf("Render(FlatTemplate) contains raw HTML %q:\n%s", tag, got)
				}
			}

			// Render was given SizeUnitBytes, so the assertion has to measure
			// bytes: a multibyte body is longer than its rune count.
			if n := measureLen(got, SizeUnitBytes); n > tt.maxCommentSize {
				t.Errorf("Render(FlatTemplate) = %d bytes, over the %d limit", n, tt.maxCommentSize)
			}

			// The flat tree has no golden of its own, so the flag is asserted here.
			if tt.data.HideDashboardLinks && strings.Contains(got, "dashboard.infracost.io") {
				t.Errorf("Render(FlatTemplate) contains a dashboard link:\n%s", got)
			}
		})
	}
}

// FlatDetailsTemplate prints the details FlatTemplate omits, so it must clear
// the same raw-HTML bar: a copy-pasted <details> would reach a Bitbucket
// comment as literal text.
func TestRenderFlatDetails(t *testing.T) {
	for _, tt := range renderCases() {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Render(FlatDetailsTemplate, tt.maxCommentSize, SizeUnitBytes, githubSourceLink, tt.data)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}

			for _, tag := range rawHTMLTags {
				if strings.Contains(got, tag) {
					t.Errorf("Render(FlatDetailsTemplate) contains raw HTML %q:\n%s", tag, got)
				}
			}

			// Render was given SizeUnitBytes, so the assertion has to measure
			// bytes: a multibyte body is longer than its rune count.
			if n := measureLen(got, SizeUnitBytes); n > tt.maxCommentSize {
				t.Errorf("Render(FlatDetailsTemplate) = %d bytes, over the %d limit", n, tt.maxCommentSize)
			}

			// This template prints the details block, which carries the usage
			// costs footnote the other flat template leaves out.
			if tt.data.HideDashboardLinks && strings.Contains(got, "dashboard.infracost.io") {
				t.Errorf("Render(FlatDetailsTemplate) contains a dashboard link:\n%s", got)
			}
		})
	}
}

// The table marks its usage-cost column with an asterisk pointing at a
// footnote. HideDashboardLinks removes that footnote, so the marker goes too.
func TestRenderDropsUsageAsteriskWithTheFootnote(t *testing.T) {
	var data Data
	for _, tt := range renderCases() {
		if tt.name == "hide_dashboard_links" {
			data = tt.data
		}
	}

	for _, tmpl := range []struct {
		name string
		tmpl *template.Template
	}{{"default", DefaultTemplate}, {"flat", FlatTemplate}, {"flatDetails", FlatDetailsTemplate}} {
		t.Run(tmpl.name, func(t *testing.T) {
			got, err := Render(tmpl.tmpl, 65000, SizeUnitRunes, githubSourceLink, data)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}

			for _, marker := range []string{"Usage cost</span>*", "Usage cost*"} {
				if strings.Contains(got, marker) {
					t.Errorf("Render() kept %q with no footnote below it:\n%s", marker, got)
				}
			}
		})
	}
}

// Without this the no-raw-HTML test above would pass on a template that prints
// nothing at all.
func TestRenderFlatDetailsPrintsBreakdown(t *testing.T) {
	data := Data{
		Currency:             "USD",
		TotalMonthlyCost:     rat.New(100),
		PastTotalMonthlyCost: rat.New(50),
		Projects: []ProjectResult{{
			Name:                 "my-project",
			TotalMonthlyCost:     rat.New(100),
			PastTotalMonthlyCost: rat.New(50),
			DiffBreakdown: &CostBreakdown{
				TotalMonthlyCost: rat.New(50),
				Resources:        []BreakdownResource{{Name: "aws_instance.web", MonthlyCost: rat.New(50)}},
			},
		}},
	}

	got, err := Render(FlatDetailsTemplate, 65000, SizeUnitRunes, githubSourceLink, data)
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if !strings.Contains(got, "aws_instance.web") {
		t.Errorf("Render(FlatDetailsTemplate) left the breakdown out:\n%s", got)
	}
	if strings.Contains(got, "were left out") {
		t.Errorf("Render(FlatDetailsTemplate) said the details were left out:\n%s", got)
	}

	flat, err := Render(FlatTemplate, 65000, SizeUnitRunes, githubSourceLink, data)
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if strings.Contains(flat, "aws_instance.web") {
		t.Errorf("Render(FlatTemplate) printed the breakdown:\n%s", flat)
	}
}

// A resource name is customer-authored and lands inside the details block, so a
// fixed ``` fence would let it close the block and render as Markdown.
func TestRenderFlatDetailsWidensTheFence(t *testing.T) {
	data := Data{
		Currency:             "USD",
		TotalMonthlyCost:     rat.New(100),
		PastTotalMonthlyCost: rat.New(50),
		Projects: []ProjectResult{{
			Name:                 "my-project",
			TotalMonthlyCost:     rat.New(100),
			PastTotalMonthlyCost: rat.New(50),
			DiffBreakdown: &CostBreakdown{
				TotalMonthlyCost: rat.New(50),
				Resources:        []BreakdownResource{{Name: "aws_instance.```web", MonthlyCost: rat.New(50)}},
			},
		}},
	}

	got, err := Render(FlatDetailsTemplate, 65000, SizeUnitRunes, githubSourceLink, data)
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if !strings.Contains(got, "````") {
		t.Errorf("Render(FlatDetailsTemplate) did not widen the fence past the content:\n%s", got)
	}
}

// The flat template drops the estimate details the truncation pass shrinks, so
// the body itself has to be capped. The default template keeps its collapsible
// section, and capping it would cut the middle out of the HTML.
func TestRenderCapsOversizeBody(t *testing.T) {
	data := Data{Currency: "USD", TotalMonthlyCost: rat.New(1000), PastTotalMonthlyCost: rat.New(500)}
	// Enough projects that the cost table alone runs past the limit: the cap is
	// only exercised when the body is oversize before CostDetails is added.
	for i := 0; i < 5000; i++ {
		data.Projects = append(data.Projects, ProjectResult{
			Name:                 fmt.Sprintf("project-%d", i),
			TotalMonthlyCost:     rat.New(2),
			PastTotalMonthlyCost: rat.New(1),
			DiffBreakdown: &CostBreakdown{
				TotalMonthlyCost: rat.New(1),
				Resources:        []BreakdownResource{{Name: "aws_instance.web", MonthlyCost: rat.New(1)}},
			},
		})
	}

	const maxSize = 32768
	t.Run("flat", func(t *testing.T) {
		got, err := Render(FlatTemplate, maxSize, SizeUnitRunes, githubSourceLink, data)
		if err != nil {
			t.Fatalf("Render() error: %v", err)
		}
		if n := utf8.RuneCountInString(got); n > maxSize {
			t.Errorf("Render() = %d runes, over the %d limit", n, maxSize)
		}
		if !strings.Contains(got, "...") {
			t.Error("Render() was not truncated")
		}
	})

	// Cutting the middle out of the HTML body would leave an unbalanced tag and
	// break the rest of the comment's rendering, so it is left oversize.
	t.Run("default", func(t *testing.T) {
		got, err := Render(DefaultTemplate, maxSize, SizeUnitRunes, githubSourceLink, data)
		if err != nil {
			t.Fatalf("Render() error: %v", err)
		}
		if !strings.HasSuffix(strings.TrimSpace(got), "</sub>") {
			t.Error("Render() did not end with a closed tag, so the body was cut mid-HTML")
		}
	})
}

// A provider's rewrite can grow the body, so the growth has to be counted
// before the body is measured: taken out of the cost details budget, or capped
// when there are none.
func TestRenderWithCountsRewriteGrowth(t *testing.T) {
	data := Data{Currency: "USD", TotalMonthlyCost: rat.New(1000), PastTotalMonthlyCost: rat.New(500)}
	var resources []BreakdownResource
	for i := 0; i < 2000; i++ {
		resources = append(resources, BreakdownResource{Name: fmt.Sprintf("aws_instance.web_%d", i), MonthlyCost: rat.New(1)})
	}
	data.Projects = []ProjectResult{{
		Name:                 "my-project",
		TotalMonthlyCost:     rat.New(1000),
		PastTotalMonthlyCost: rat.New(500),
		DiffBreakdown:        &CostBreakdown{TotalMonthlyCost: rat.New(500), Resources: resources},
	}}

	const maxSize = 32768
	t.Run("default", func(t *testing.T) {
		padding := strings.Repeat("x", 5000)
		rewrite := func(s string) string { return s + padding }

		got, err := RenderWith(DefaultTemplate, maxSize, SizeUnitBytes, githubSourceLink, rewrite, data)
		if err != nil {
			t.Fatalf("RenderWith() error: %v", err)
		}
		if !strings.HasSuffix(got, padding) {
			t.Error("RenderWith() did not apply rewrite to the final body")
		}
		if n := len(got); n > maxSize {
			t.Errorf("RenderWith() = %d bytes, over the %d limit", n, maxSize)
		}
	})

	// The flat template has no cost details to shrink, so the rewritten body
	// itself has to be capped.
	t.Run("flat", func(t *testing.T) {
		rewrite := func(s string) string { return s + strings.Repeat("x", maxSize) }

		got, err := RenderWith(FlatTemplate, maxSize, SizeUnitBytes, githubSourceLink, rewrite, data)
		if err != nil {
			t.Fatalf("RenderWith() error: %v", err)
		}
		if n := len(got); n > maxSize {
			t.Errorf("RenderWith() = %d bytes, over the %d limit", n, maxSize)
		}
		if !strings.Contains(got, "...") {
			t.Error("RenderWith() was not truncated")
		}
	})
}

// A pipe in a project name would split the row of a Markdown table.
func TestRenderFlatEscapesPipesInTableCells(t *testing.T) {
	data := Data{
		Currency:             "USD",
		TotalMonthlyCost:     rat.New(150),
		PastTotalMonthlyCost: rat.New(100),
		Projects: []ProjectResult{{
			Name:                 "my|project",
			TotalMonthlyCost:     rat.New(150),
			PastTotalMonthlyCost: rat.New(100),
			DiffBreakdown: &CostBreakdown{
				TotalMonthlyCost: rat.New(50),
				Resources:        []BreakdownResource{{Name: "aws_instance.web", MonthlyCost: rat.New(50)}},
			},
		}},
	}

	got, err := Render(FlatTemplate, 32768, SizeUnitRunes, githubSourceLink, data)
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if !strings.Contains(got, `my\|project`) {
		t.Errorf("Render(FlatTemplate) left the pipe unescaped:\n%s", got)
	}
}

func TestRunURL(t *testing.T) {
	tests := []struct {
		name string
		data Data
		want string
	}{
		{
			name: "cloud enabled with all identifiers",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", RunID: "run-456"},
			want: "https://dashboard.infracost.io/org/my-org/repos/repo-123/runs/run-456",
		},
		{
			name: "cloud disabled returns empty",
			data: Data{CloudEnabled: false, OrgSlug: "my-org", RepoID: "repo-123", RunID: "run-456"},
			want: "",
		},
		{
			name: "missing run id returns empty",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123"},
			want: "",
		},
		{
			name: "missing org slug returns empty",
			data: Data{CloudEnabled: true, RepoID: "repo-123", RunID: "run-456"},
			want: "",
		},
		{
			name: "missing repo id returns empty",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RunID: "run-456"},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.data.RunURL(); got != tt.want {
				t.Errorf("runURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestDashboardURLOverride(t *testing.T) {
	data := Data{DashboardURL: "http://localhost:3000/", CloudEnabled: true, OrgSlug: "org", RepoID: "repo", RunID: "run", PullRequestID: "pr"}
	if got, want := data.RunURL(), "http://localhost:3000/org/org/repos/repo/runs/run"; got != want {
		t.Errorf("RunURL() = %q, want %q", got, want)
	}
	if got, want := data.pullRequestURL("unblock_guardrail"), "http://localhost:3000/org/org/pulls/pr?utm_source=pr_comment&utm_content=unblock_guardrail"; got != want {
		t.Errorf("pullRequestURL() = %q, want %q", got, want)
	}
}

func TestPullRequestURL(t *testing.T) {
	tests := []struct {
		name string
		data Data
		want string
	}{
		{
			name: "cloud enabled with all identifiers",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", PullRequestID: "pr-789"},
			want: "https://dashboard.infracost.io/org/my-org/pulls/pr-789?utm_source=pr_comment&utm_content=unblock_guardrail",
		},
		{
			name: "repo id is not needed",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", PullRequestID: "pr-789"},
			want: "https://dashboard.infracost.io/org/my-org/pulls/pr-789?utm_source=pr_comment&utm_content=unblock_guardrail",
		},
		{
			name: "cloud disabled returns empty",
			data: Data{CloudEnabled: false, OrgSlug: "my-org", RepoID: "repo-123", PullRequestID: "pr-789"},
			want: "",
		},
		{
			name: "missing pull request id returns empty",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", RunID: "run-456"},
			want: "",
		},
		{
			name: "missing org slug returns empty",
			data: Data{CloudEnabled: true, RepoID: "repo-123", PullRequestID: "pr-789"},
			want: "",
		},
		{
			name: "hidden dashboard links returns empty",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", PullRequestID: "pr-789", HideDashboardLinks: true},
			want: "",
		},
		{
			name: "hidden dashboard links keeps the link when KeepGuardrailLink is set",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", PullRequestID: "pr-789", HideDashboardLinks: true, KeepGuardrailLink: true},
			want: "https://dashboard.infracost.io/org/my-org/pulls/pr-789?utm_source=pr_comment&utm_content=unblock_guardrail",
		},
		{
			name: "KeepGuardrailLink still needs a pull request id",
			data: Data{CloudEnabled: true, OrgSlug: "my-org", RepoID: "repo-123", HideDashboardLinks: true, KeepGuardrailLink: true},
			want: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.data.pullRequestURL("unblock_guardrail"); got != tt.want {
				t.Errorf("pullRequestURL() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestTruncateMiddleStr(t *testing.T) {
	// "─" (U+2500) is 3 bytes in UTF-8. Use it to prove cuts never split a rune.
	multibyte := strings.Repeat("─", 20)

	tests := []struct {
		name   string
		s      string
		maxLen int
		unit   SizeUnit
	}{
		{name: "ascii under byte limit", s: "hello world", maxLen: 100, unit: SizeUnitBytes},
		{name: "ascii over byte limit", s: strings.Repeat("abcd", 50), maxLen: 20, unit: SizeUnitBytes},
		{name: "multibyte byte limit", s: multibyte, maxLen: 20, unit: SizeUnitBytes},
		{name: "multibyte rune limit", s: multibyte, maxLen: 10, unit: SizeUnitRunes},
		{name: "tiny budget", s: multibyte, maxLen: 2, unit: SizeUnitBytes},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := truncateMiddleStr(tt.s, tt.maxLen, tt.unit)

			if !utf8.ValidString(got) {
				t.Fatalf("truncateMiddleStr produced invalid UTF-8: %q", got)
			}
			if measureLen(got, tt.unit) > tt.maxLen {
				t.Errorf("result length %d in unit %d exceeds maxLen %d", measureLen(got, tt.unit), tt.unit, tt.maxLen)
			}
		})
	}
}

func TestProcessFixedIssuesTruncation(t *testing.T) {
	// Seven policies, policy i fixing i issues. After the top-5 cap the section
	// should list 5 policies and roll the remaining 2+1=3 issues into the count.
	var previous, current []*provider.FinopsPolicyResult
	for i := 1; i <= 7; i++ {
		name := fmt.Sprintf("policy-%02d", i)
		var failing []*provider.FinopsPolicyFailingResource
		var passingIDs []string
		for j := 0; j < i; j++ {
			id := fmt.Sprintf("%s.r%d", name, j)
			failing = append(failing, &provider.FinopsPolicyFailingResource{Id: id})
			passingIDs = append(passingIDs, id)
		}
		previous = append(previous, &provider.FinopsPolicyResult{
			PolicyName: name, PolicySlug: name, IncludeInPullRequestComment: true, FailingResources: failing,
		})
		// Current run: same resources now passing, so each counts as fixed.
		current = append(current, &provider.FinopsPolicyResult{
			PolicyName: name, PolicySlug: name, IncludeInPullRequestComment: true, PassingResourceIds: passingIDs,
		})
	}

	data := Data{FinOpsPolicyResults: current, PreviousFinOpsPolicyResults: previous}
	finopsIndex := buildPolicyFailureIndex(data.FinOpsPolicyResults, data.PreviousFinOpsPolicyResults)
	emptyPolicy := buildPolicyFailureIndex(nil, nil)
	emptyTagging := buildTaggingFailureIndex(nil, nil)

	inputs := new(Inputs)
	data.processFixedIssues(inputs, finopsIndex, emptyPolicy, emptyPolicy, emptyTagging)

	if len(inputs.FixedIssueCounts) != FixedIssueLimit {
		t.Errorf("FixedIssueCounts len = %d, want %d", len(inputs.FixedIssueCounts), FixedIssueLimit)
	}
	if inputs.FixedIssuesTruncated != 3 {
		t.Errorf("FixedIssuesTruncated = %d, want 3", inputs.FixedIssuesTruncated)
	}
	// Top entry should be the policy with the most fixes (7).
	if inputs.FixedIssueCounts[0].FixedIssues != 7 {
		t.Errorf("top FixedIssues = %d, want 7", inputs.FixedIssueCounts[0].FixedIssues)
	}
}

func TestProcessFixedIssuesCountsAI(t *testing.T) {
	// A call that failed an AI policy on the base branch and passes now is fixed.
	data := Data{
		PreviousAIPolicyResults: []*provider.FinopsPolicyResult{{
			PolicyName: "Deprecated models", PolicySlug: "ai-deprecated-models", IncludeInPullRequestComment: true,
			FailingResources: []*provider.FinopsPolicyFailingResource{{Id: "call.a"}},
		}},
		AIPolicyResults: []*provider.FinopsPolicyResult{{
			PolicyName: "Deprecated models", PolicySlug: "ai-deprecated-models", IncludeInPullRequestComment: true,
			PassingResourceIds: []string{"call.a"},
		}},
	}
	empty := buildPolicyFailureIndex(nil, nil)
	aiIndex := buildPolicyFailureIndex(data.AIPolicyResults, data.PreviousAIPolicyResults)

	inputs := new(Inputs)
	data.processFixedIssues(inputs, empty, empty, aiIndex, buildTaggingFailureIndex(nil, nil))

	want := []FixedIssueCount{{PolicyName: "Deprecated models", FixedIssues: 1}}
	if !reflect.DeepEqual(inputs.FixedIssueCounts, want) {
		t.Errorf("FixedIssueCounts = %+v, want %+v", inputs.FixedIssueCounts, want)
	}
}

// The flat template tests .CostDetails to say the details were left out, but
// never prints them. Only printing counts, or the whole-body cap is skipped.
func TestEmitsCostDetails(t *testing.T) {
	if !emitsCostDetails(DefaultTemplate) {
		t.Error("emitsCostDetails(DefaultTemplate) = false, want true")
	}
	if emitsCostDetails(FlatTemplate) {
		t.Error("emitsCostDetails(FlatTemplate) = true, want false")
	}
	// Prints them, so it takes the details-truncation path rather than the
	// whole-body cap.
	if !emitsCostDetails(FlatDetailsTemplate) {
		t.Error("emitsCostDetails(FlatDetailsTemplate) = false, want true")
	}
}

// A policy name is customer-authored, so it must not be able to break out of
// the bold span it is rendered in.
func TestRenderFlatEscapesPolicyTitle(t *testing.T) {
	data := Data{
		Currency:         "USD",
		TotalMonthlyCost: rat.New(100),
		FinOpsPolicyResults: []*provider.FinopsPolicyResult{{
			PolicyName:                  "**bad**\n# heading",
			IncludeInPullRequestComment: true,
			FailingResources: []*provider.FinopsPolicyFailingResource{{
				Id:           "aws_instance.web",
				CauseAddress: "aws_instance.web",
				Path:         "main.tf",
				ProjectNames: []string{"my-project"},
				Issues:       []*provider.FinopsResourceIssue{{Description: "runs 24/7"}},
			}},
		}},
	}

	got, err := Render(FlatTemplate, 65000, SizeUnitRunes, githubSourceLink, data)
	if err != nil {
		t.Fatalf("Render() error: %v", err)
	}
	if !strings.Contains(got, `\*\*bad\*\* \# heading`) {
		t.Errorf("Render() did not escape the policy title:\n%s", got)
	}
}

// Every template renders the unblock link once, for the blocking guardrail
// only, on its own line after the guardrail message.
func TestRenderGuardrailUnblockLink(t *testing.T) {
	var data Data
	for _, tt := range renderCases() {
		if tt.name == "guardrail_unblock_link" {
			data = tt.data
		}
	}

	link := "[Unblock in Infracost](https://dashboard.infracost.io/org/my-org/pulls/pr-789?utm_source=pr_comment&utm_content=unblock_guardrail)"
	for _, tmpl := range []struct {
		name string
		tmpl *template.Template
	}{{"default", DefaultTemplate}, {"flat", FlatTemplate}, {"flatDetails", FlatDetailsTemplate}} {
		t.Run(tmpl.name, func(t *testing.T) {
			got, err := Render(tmpl.tmpl, 65000, SizeUnitRunes, githubSourceLink, data)
			if err != nil {
				t.Fatalf("Render() error: %v", err)
			}
			if n := strings.Count(got, link); n != 1 {
				t.Errorf("want the unblock link once, got %d:\n%s", n, got)
			}
			if !strings.Contains(got, "threshold was $100.\n\n"+link) {
				t.Errorf("want the unblock link on its own line after the blocking guardrail's message:\n%s", got)
			}
		})
	}
}

// With links hidden, KeepGuardrailLink leaves the unblock link as the only
// Infracost Cloud link in the comment. Without it, no link remains.
func TestRenderKeepGuardrailLink(t *testing.T) {
	var base Data
	found := false
	for _, tt := range renderCases() {
		if tt.name == "guardrail_unblock_link" {
			base, found = tt.data, true
		}
	}
	if !found {
		t.Fatal("guardrail_unblock_link render case not found")
	}
	base.HideDashboardLinks = true
	// Turn on the other sources of Infracost Cloud links so they are exercised.
	base.BaseBranchName = "main"
	base.UsageAPIEnabled = true
	base.UsedUsageFile = true
	base.PreviousFinOpsPolicyResults = []*provider.FinopsPolicyResult{finopsResult("use", "r1", "r2")}
	base.FinOpsPolicyResults = []*provider.FinopsPolicyResult{finopsResult("use", "r1", "r2")}

	link := "[Unblock in Infracost](https://dashboard.infracost.io/org/my-org/pulls/pr-789?utm_source=pr_comment&utm_content=unblock_guardrail)"
	for _, keep := range []bool{false, true} {
		data := base
		data.KeepGuardrailLink = keep
		for _, tmpl := range []struct {
			name string
			tmpl *template.Template
		}{{"default", DefaultTemplate}, {"flat", FlatTemplate}, {"flatDetails", FlatDetailsTemplate}} {
			t.Run(fmt.Sprintf("%s/keep=%v", tmpl.name, keep), func(t *testing.T) {
				got, err := Render(tmpl.tmpl, 65000, SizeUnitRunes, githubSourceLink, data)
				if err != nil {
					t.Fatalf("Render() error: %v", err)
				}
				wantLinks := 0
				if keep {
					wantLinks = 1
				}
				if n := strings.Count(got, link); n != wantLinks {
					t.Errorf("want %d unblock links, got %d:\n%s", wantLinks, n, got)
				}
				// Anything else pointing at Infracost Cloud must stay hidden.
				rest := strings.ReplaceAll(got, link, "")
				if strings.Contains(rest, "dashboard.infracost.io") {
					t.Errorf("a dashboard link other than the unblock link is present:\n%s", rest)
				}
			})
		}
	}
}

// KeepGuardrailLink must not re-enable any link other than the unblock link.
func TestKeepGuardrailLink_OtherLinksStayHidden(t *testing.T) {
	d := baseData()
	d.HideDashboardLinks = true
	d.KeepGuardrailLink = true
	d.RunID = "run"
	d.UsageAPIEnabled = true
	d.UsedUsageFile = true
	d.PreviousFinOpsPolicyResults = []*provider.FinopsPolicyResult{finopsResult("finops", "x", "y")}
	d.FinOpsPolicyResults = []*provider.FinopsPolicyResult{finopsResult("finops", "x", "y")}

	if got := d.RunURL(); got != "" {
		t.Errorf("runURL() = %q, want empty", got)
	}
	if got := d.usageCostsMessage(); got != "" {
		t.Errorf("usageCostsMessage() = %q, want empty", got)
	}
	if got := d.repoCostsMessage(); strings.Contains(got, "dashboard.infracost.io") {
		t.Errorf("repoCostsMessage() has a dashboard link: %q", got)
	}
	if got := preexistingSentence(d); got != "" {
		t.Errorf("preexistingSentence() = %q, want empty", got)
	}
}
