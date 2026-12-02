package azure

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/infracost/vcs/pkg/vcs"
	"github.com/infracost/vcs/pkg/vcs/comment"
)

type annotationThread struct {
	id     int64
	key    string
	kind   comment.AnnotationKind
	status string
}

// Azure doesn't say who resolved a thread, so an LLM call site's thread is
// resolved as closed, apart from the "Resolve" button's fixed: only closed
// call-site threads are reopened.
const (
	statusFixed  = "fixed"
	statusClosed = "closed"
)

func (t annotationThread) resolved() bool {
	return t.status == statusFixed || t.status == statusClosed
}

// resolveStatus is the status PostAnnotations resolves the thread with.
func (t annotationThread) resolveStatus() string {
	if t.kind == comment.AnnotationLLMCallSite {
		return statusClosed
	}
	return statusFixed
}

// resolvedByUs reports whether PostAnnotations, rather than a person, most
// likely resolved the thread.
func (t annotationThread) resolvedByUs() bool {
	return t.status == t.resolveStatus()
}

// PostAnnotations opens one file thread per annotation. A key that already
// has a thread is not posted again. Threads whose failure is gone are set
// to "fixed", or "closed" for an LLM call site. A resolved thread is reopened
// if the annotation reopens, or if this resolved it.
func (a *Azure) PostAnnotations(ctx context.Context, annotations []comment.Annotation, failingKeys []string) (vcs.AnnotationResult, error) {
	threads, err := a.findAnnotationThreads(ctx)
	if err != nil {
		return vcs.AnnotationResult{}, err
	}

	existing := map[string]annotationThread{}
	for _, t := range threads {
		existing[t.key] = t
	}

	var res vcs.AnnotationResult
	var lastRejection error
	failing := vcs.StillFailing(annotations, failingKeys)
	iteration := 0

	for _, an := range annotations {
		if t, ok := existing[an.Key]; ok {
			if t.resolved() && (an.Reopens() || t.resolvedByUs()) {
				if err := a.callSetThreadStatus(ctx, t.id, "active"); err != nil {
					return res, err
				}
			}
			continue
		}
		if iteration == 0 {
			if iteration, err = a.latestIteration(ctx); err != nil {
				return res, err
			}
		}
		if err := a.callCreateFileThread(ctx, iteration, an); err != nil {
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
		if failing[t.key] || t.resolved() {
			continue
		}
		if err := a.callSetThreadStatus(ctx, t.id, t.resolveStatus()); err != nil {
			return res, err
		}
		res.Resolved++
	}

	return res, nil
}

func (a *Azure) findAnnotationThreads(ctx context.Context) ([]annotationThread, error) {
	userID, err := a.authenticatedUserID(ctx)
	if err != nil {
		return nil, err
	}

	var resData struct {
		Value []struct {
			ID        int64        `json:"id"`
			Status    string       `json:"status"`
			IsDeleted bool         `json:"isDeleted"`
			Comments  []apiComment `json:"comments"`
		} `json:"value"`
	}
	apiURL := fmt.Sprintf("%spullRequests/%d/threads?api-version=7.1", a.repoAPIURL, a.prNumber)
	if err := a.doJSON(ctx, http.MethodGet, apiURL, nil, &resData, vcs.OpList, "listing threads"); err != nil {
		return nil, err
	}

	var threads []annotationThread
	for _, t := range resData.Value {
		// Only threads we started: anyone can write our tag.
		if t.IsDeleted || len(t.Comments) == 0 || !strings.EqualFold(t.Comments[0].Author.ID, userID) {
			continue
		}
		key, ok := vcs.ExtractAnnotationKey(t.Comments[0].Content, a.tag)
		if !ok {
			continue
		}
		kind := vcs.ExtractAnnotationKind(t.Comments[0].Content, a.tag)
		threads = append(threads, annotationThread{id: t.ID, key: key, kind: kind, status: t.Status})
	}
	return threads, nil
}

// authenticatedUserID returns the identity the token acts as. connectionData
// lives on the organization (or collection), one level above the project.
func (a *Azure) authenticatedUserID(ctx context.Context) (string, error) {
	u, err := url.Parse(a.repoAPIURL)
	if err != nil {
		return "", fmt.Errorf("parsing repo API URL: %w", err)
	}
	projectPath, _, ok := strings.Cut(u.Path, "/_apis/")
	if !ok {
		return "", fmt.Errorf("unexpected repo API URL %q", a.repoAPIURL)
	}
	u.Path = path.Dir(projectPath) + "/_apis/connectionData"
	u.Path = strings.Replace(u.Path, "//", "/", 1)

	var resData struct {
		AuthenticatedUser struct {
			ID string `json:"id"`
		} `json:"authenticatedUser"`
	}
	if err := a.doJSON(ctx, http.MethodGet, u.String(), nil, &resData, vcs.OpList, "getting current user"); err != nil {
		return "", err
	}
	if resData.AuthenticatedUser.ID == "" {
		return "", fmt.Errorf("getting current user: no id in connectionData")
	}
	return resData.AuthenticatedUser.ID, nil
}

func (a *Azure) latestIteration(ctx context.Context) (int, error) {
	var resData struct {
		Value []struct {
			ID int `json:"id"`
		} `json:"value"`
	}
	apiURL := fmt.Sprintf("%spullRequests/%d/iterations?api-version=7.1", a.repoAPIURL, a.prNumber)
	if err := a.doJSON(ctx, http.MethodGet, apiURL, nil, &resData, vcs.OpList, "listing iterations"); err != nil {
		return 0, err
	}
	latest := 1
	for _, it := range resData.Value {
		latest = max(latest, it.ID)
	}
	return latest, nil
}

func (a *Azure) callCreateFileThread(ctx context.Context, iteration int, an comment.Annotation) error {
	body := vcs.AnnotationThreadBody(an, a.tag)
	reqData := map[string]any{
		"comments": []map[string]any{
			{"content": body, "parentCommentId": 0, "commentType": 1},
		},
		"status": "active",
		"threadContext": map[string]any{
			"filePath":       "/" + an.Path,
			"rightFileStart": map[string]int{"line": an.Line, "offset": 1},
			"rightFileEnd":   map[string]int{"line": an.Line, "offset": 1},
		},
		"pullRequestThreadContext": map[string]any{
			"iterationContext": map[string]int{
				"firstComparingIteration":  1,
				"secondComparingIteration": iteration,
			},
		},
	}
	apiURL := fmt.Sprintf("%spullRequests/%d/threads?api-version=7.1", a.repoAPIURL, a.prNumber)
	return a.doJSON(ctx, http.MethodPost, apiURL, reqData, nil, vcs.OpCreate, "creating thread")
}

func (a *Azure) callSetThreadStatus(ctx context.Context, id int64, status string) error {
	apiURL := fmt.Sprintf("%spullRequests/%d/threads/%d?api-version=7.1", a.repoAPIURL, a.prNumber, id)
	return a.doJSON(ctx, http.MethodPatch, apiURL, map[string]any{"status": status}, nil, vcs.OpUpdate, "updating thread")
}

// doJSON sends reqData as JSON and decodes the response into out. Either may
// be nil. Only 200 counts as success: see callCreateComment.
func (a *Azure) doJSON(ctx context.Context, method, apiURL string, reqData, out any, op, action string) error {
	var reqBody io.Reader
	if reqData != nil {
		b, err := json.Marshal(reqData)
		if err != nil {
			return fmt.Errorf("marshaling request: %w", err)
		}
		reqBody = bytes.NewBuffer(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, apiURL, reqBody)
	if err != nil {
		return fmt.Errorf("creating request: %w", err)
	}
	if reqData != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := a.httpClient.Do(req)
	if err != nil {
		return withOp(op, vcs.RetryablePostError(fmt.Errorf("%s: %w", action, err)))
	}
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		return responseError(op, action, res)
	}

	if out != nil {
		if err := json.NewDecoder(res.Body).Decode(out); err != nil {
			return fmt.Errorf("decoding response: %w", err)
		}
	}
	return nil
}
