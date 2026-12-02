package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/infracost/vcs/pkg/vcs"
	"github.com/infracost/vcs/pkg/vcs/comment"
	"github.com/shurcooL/githubv4"
)

// maxErrBodySize caps how much of an error response is quoted.
const maxErrBodySize = 1024

type annotationThread struct {
	id       string
	key      string
	resolved bool
	// resolvedByUs is set when whoever posted the thread resolved it.
	resolvedByUs bool
	outdated     bool
}

// PostAnnotations posts one review comment per annotation. A key that already
// has a current thread is not posted again. Threads whose failure is gone are
// resolved. Outdated threads, whose line has since changed, are resolved and
// posted again on the new line. A resolved thread is reopened if the
// annotation reopens, or if this resolved it.
func (g *GitHub) PostAnnotations(ctx context.Context, annotations []comment.Annotation, failingKeys []string) (vcs.AnnotationResult, error) {
	if g.headSHA == "" {
		return vcs.AnnotationResult{SkipReason: "no head commit to comment on"}, nil
	}

	threads, err := g.findAnnotationThreads(ctx)
	if err != nil {
		return vcs.AnnotationResult{}, err
	}

	existing := map[string]annotationThread{}
	for _, t := range threads {
		if !t.outdated {
			existing[t.key] = t
		}
	}

	var res vcs.AnnotationResult
	var lastRejection error
	posting := map[string]bool{}
	failing := vcs.StillFailing(annotations, failingKeys)

	for _, a := range annotations {
		posting[a.Key] = true
		if t, ok := existing[a.Key]; ok {
			if t.resolved && (a.Reopens() || t.resolvedByUs) {
				if err := g.callResolveThread(ctx, t.id, false); err != nil {
					return res, err
				}
			}
			continue
		}
		if err := g.callCreateReviewComment(ctx, a); err != nil {
			if vcs.IsRejected(err) {
				res.Rejected++
				lastRejection = err
				continue
			}
			return res, err
		}
		res.Posted++
	}
	if err := vcs.AllRejected(res, lastRejection); err != nil {
		return res, err
	}

	for _, t := range threads {
		if t.resolved {
			continue
		}
		// An outdated thread is replaced only when it was posted again.
		if failing[t.key] && (!t.outdated || !posting[t.key]) {
			continue
		}
		if err := g.callResolveThread(ctx, t.id, true); err != nil {
			return res, err
		}
		if !failing[t.key] {
			res.Resolved++
		}
	}

	return res, nil
}

func (g *GitHub) findAnnotationThreads(ctx context.Context) ([]annotationThread, error) {
	var q struct {
		Repository struct {
			PullRequest struct {
				ReviewThreads struct {
					Nodes []struct {
						ID         githubv4.String
						IsResolved githubv4.Boolean
						IsOutdated githubv4.Boolean
						// A User, so null when an app resolved the thread.
						ResolvedBy *struct {
							Login githubv4.String
						}
						Comments struct {
							Nodes []struct {
								Body            githubv4.String
								ViewerDidAuthor githubv4.Boolean
								Author          struct {
									Login githubv4.String
								}
							}
						} `graphql:"comments(first: 1)"`
					}
					PageInfo struct {
						EndCursor   githubv4.String
						HasNextPage bool
					}
				} `graphql:"reviewThreads(first: 100, after: $after)"`
			} `graphql:"pullRequest(number: $prNumber)"`
		} `graphql:"repository(owner: $owner, name: $repo)"`
	}
	variables := map[string]interface{}{
		"owner":    githubv4.String(g.owner),
		"repo":     githubv4.String(g.repo),
		"prNumber": githubv4.Int(g.prNumber),
		"after":    (*githubv4.String)(nil),
	}

	var threads []annotationThread
	for {
		if err := g.client.Query(ctx, &q, variables); err != nil {
			return nil, g.recorder.WrapError(err)
		}
		for _, node := range q.Repository.PullRequest.ReviewThreads.Nodes {
			// Only threads we started: anyone can write our tag.
			if len(node.Comments.Nodes) == 0 || !node.Comments.Nodes[0].ViewerDidAuthor {
				continue
			}
			key, ok := vcs.ExtractAnnotationKey(string(node.Comments.Nodes[0].Body), g.tag)
			if !ok {
				continue
			}
			threads = append(threads, annotationThread{
				id:       string(node.ID),
				key:      key,
				resolved: bool(node.IsResolved),
				// An app, such as ours, or the user who posted it, which is
				// the token's.
				resolvedByUs: bool(node.IsResolved) && (node.ResolvedBy == nil || node.ResolvedBy.Login == node.Comments.Nodes[0].Author.Login),
				outdated:     bool(node.IsOutdated),
			})
		}
		if !q.Repository.PullRequest.ReviewThreads.PageInfo.HasNextPage {
			break
		}
		variables["after"] = githubv4.NewString(q.Repository.PullRequest.ReviewThreads.PageInfo.EndCursor)
	}
	return threads, nil
}

func (g *GitHub) callCreateReviewComment(ctx context.Context, a comment.Annotation) error {
	reqData, err := json.Marshal(map[string]any{
		"body":      vcs.AnnotationThreadBody(a, g.tag),
		"commit_id": g.headSHA,
		"path":      a.Path,
		"line":      a.Line,
		"side":      "RIGHT",
	})
	if err != nil {
		return fmt.Errorf("marshaling review comment: %w", err)
	}

	apiURL := fmt.Sprintf("%s/repos/%s/%s/pulls/%d/comments", g.restURL, g.owner, g.repo, g.prNumber)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiURL, bytes.NewBuffer(reqData))
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/vnd.github+json")

	res, err := g.restClient.Do(req)
	if err != nil {
		return vcs.RetryablePostError(fmt.Errorf("creating review comment: %w", err))
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusCreated {
		msg := res.Status
		// GitHub names the cause in the body: line not in the diff, unknown
		// commit, body too long.
		if body, err := io.ReadAll(io.LimitReader(res.Body, maxErrBodySize)); err == nil && len(body) > 0 {
			msg = fmt.Sprintf("%s\n%s", res.Status, body)
		}
		return vcs.HTTPPostError(res.StatusCode, res.Header, fmt.Errorf("creating review comment: %s", msg))
	}
	return nil
}

func (g *GitHub) callResolveThread(ctx context.Context, id string, resolve bool) error {
	if resolve {
		var m struct {
			ResolveReviewThread struct {
				ClientMutationId githubv4.String //nolint
			} `graphql:"resolveReviewThread(input: $input)"`
		}
		return g.recorder.WrapError(g.client.Mutate(ctx, &m, githubv4.ResolveReviewThreadInput{ThreadID: githubv4.ID(id)}, nil))
	}
	var m struct {
		UnresolveReviewThread struct {
			ClientMutationId githubv4.String //nolint
		} `graphql:"unresolveReviewThread(input: $input)"`
	}
	return g.recorder.WrapError(g.client.Mutate(ctx, &m, githubv4.UnresolveReviewThreadInput{ThreadID: githubv4.ID(id)}, nil))
}
