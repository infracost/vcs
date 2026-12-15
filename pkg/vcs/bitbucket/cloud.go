package bitbucket

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/infracost/vcs/pkg/vcs"
)

// cloudMaxPages bounds the comment listing: the next link comes from the
// response, so a misbehaving API must not be able to loop us forever.
const cloudMaxPages = 100

// cloudAPI talks to Bitbucket Cloud's REST 2.0 API.
type cloudAPI struct {
	httpClient    *http.Client
	baseURL       string
	pinCollection bool
	revision      *CloudPullRequestRevision
	identityURL   string
	verifyAuthor  bool
	prNumber      int
	tag           string
}

func (c *cloudAPI) revisionCurrent(ctx context.Context) (bool, error) {
	get := func(endpoint string, out any) error {
		req, err := jsonRequest(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return err
		}
		body, err := doJSON(c.httpClient, req, "checking pull request revision", http.StatusOK)
		if err != nil {
			return err
		}
		return json.Unmarshal(body, out)
	}
	var pr struct {
		State               string
		Source, Destination struct {
			Branch struct{ Name string }
			Commit struct{ Hash string }
		}
	}
	err := get(fmt.Sprintf("%s/pullrequests/%d", c.baseURL, c.prNumber), &pr)
	if err != nil {
		return false, err
	}
	// Bitbucket returns abbreviated commit hashes in nested PR references.
	matches := func(full, revision string) bool {
		return len(full) == 40 && len(revision) >= 12 && strings.HasPrefix(full, revision)
	}
	expected := c.revision
	if pr.State != "OPEN" || pr.Source.Branch.Name != expected.SourceBranch || pr.Destination.Branch.Name != expected.DestinationBranch || !matches(expected.HeadSHA, pr.Source.Commit.Hash) {
		return false, nil
	}
	if matches(expected.DestinationSHA, pr.Destination.Commit.Hash) {
		return true, nil
	}
	if len(expected.MergeBaseSHA) != 40 || len(pr.Destination.Commit.Hash) < 12 {
		return false, nil
	}
	var base struct{ Hash string }
	endpoint := fmt.Sprintf("%s/merge-base/%s..%s", c.baseURL, url.PathEscape(pr.Destination.Commit.Hash), url.PathEscape(expected.HeadSHA))
	if err := get(endpoint, &base); err != nil {
		return false, err
	}
	return matches(expected.MergeBaseSHA, base.Hash), nil
}

// cloudComment is the wire shape of a Cloud pull request comment.
type cloudComment struct {
	User    struct{ UUID string } `json:"user"`
	ID      int64                 `json:"id"`
	Deleted bool                  `json:"deleted"`
	Content struct {
		Raw string `json:"raw"`
	} `json:"content"`
	// Inline is set on file comments and Parent on replies; ours are top-level.
	Inline *struct{} `json:"inline"`
	Parent *struct{} `json:"parent"`
}

func (c *cloudAPI) findMatchingComments(ctx context.Context) ([]bitbucketComment, error) {
	collection := fmt.Sprintf("%s/pullrequests/%d/comments", c.baseURL, c.prNumber)
	pageURL := collection + "?pagelen=100"

	var author string
	var matching []bitbucketComment
	for page := 0; pageURL != ""; page++ {
		if page >= cloudMaxPages {
			return nil, fmt.Errorf("getting comments: more than %d pages", cloudMaxPages)
		}

		req, err := jsonRequest(ctx, http.MethodGet, pageURL, nil)
		if err != nil {
			return nil, err
		}

		body, err := doJSON(c.httpClient, req, "getting comments", http.StatusOK)
		if err != nil {
			return nil, err
		}

		var resData struct {
			Values []cloudComment `json:"values"`
			Next   string         `json:"next"`
		}
		if err := json.Unmarshal(body, &resData); err != nil {
			return nil, fmt.Errorf("unmarshaling response body: %w", err)
		}

		for _, comment := range resData.Values {
			if comment.Deleted || comment.Inline != nil || comment.Parent != nil {
				continue
			}
			if !vcs.HasFooterTagKey(comment.Content.Raw, c.tag) {
				continue
			}
			if c.verifyAuthor {
				if author == "" {
					author, err = c.authenticatedAuthor(ctx)
					if err != nil {
						return nil, err
					}
				}
				if comment.User.UUID != author {
					continue
				}
			}
			matching = append(matching, bitbucketComment{
				id:   comment.ID,
				body: comment.Content.Raw,
				url:  c.commentURL(comment.ID),
			})
		}

		pageURL = ""
		if resData.Next != "" {
			pageURL, err = c.nextPageURL(collection, resData.Next)
			if err != nil {
				return nil, err
			}
		}
	}

	sortByID(matching)
	return matching, nil
}

func (c *cloudAPI) authenticatedAuthor(ctx context.Context) (string, error) {
	req, err := jsonRequest(ctx, http.MethodGet, c.identityURL, nil)
	if err != nil {
		return "", err
	}
	body, err := doJSON(c.httpClient, req, "looking up comment author", http.StatusOK)
	if err != nil {
		return "", err
	}
	var user struct{ UUID string }
	if err := json.Unmarshal(body, &user); err != nil {
		return "", err
	}
	if user.UUID == "" {
		return "", fmt.Errorf("Bitbucket returned no account UUID for the comment author")
	}
	return user.UUID, nil
}

// commentURL addresses a comment by id rather than trusting the self link
// Cloud hands back, which may be absent or off-host.
func (c *cloudAPI) commentURL(id int64) string {
	return fmt.Sprintf("%s/pullrequests/%d/comments/%d", c.baseURL, c.prNumber, id)
}

func (c *cloudAPI) nextPageURL(collection, raw string) (string, error) {
	base, err := url.Parse(collection)
	if err != nil {
		return "", err
	}
	next, err := url.Parse(raw)
	if err != nil || next.User != nil || next.Fragment != "" {
		return "", fmt.Errorf("invalid Bitbucket comment page")
	}
	sameOrigin := next.Scheme == base.Scheme && next.Host == base.Host
	// Keep following opaque same-origin links for the standard Cloud client.
	if !c.pinCollection {
		if !sameOrigin {
			return "", fmt.Errorf("comment URL is not on %s", base.Host)
		}
		return raw, nil
	}

	// Forge can return public REST links using slugs instead of the requested
	// UUIDs. Keep the original gateway and repository. Only copy the query.
	sameCollection := sameOrigin && next.Path == base.Path
	parts := strings.Split(strings.Trim(next.Path, "/"), "/")
	canonical := next.Scheme == "https" && next.Host == "api.bitbucket.org" &&
		len(parts) == 7 && parts[0] == "2.0" && parts[1] == "repositories" && parts[2] != "" && parts[3] != "" &&
		strings.HasSuffix(next.Path, fmt.Sprintf("/pullrequests/%d/comments", c.prNumber))
	if next.RawQuery == "" || (!sameCollection && !canonical) {
		return "", fmt.Errorf("invalid Bitbucket comment collection")
	}
	base.RawQuery = next.RawQuery
	return base.String(), nil
}

func (c *cloudAPI) createComment(ctx context.Context, body string) (bitbucketComment, error) {
	createURL := fmt.Sprintf("%s/pullrequests/%d/comments", c.baseURL, c.prNumber)

	req, err := jsonRequest(ctx, http.MethodPost, createURL, cloudBody(body))
	if err != nil {
		return bitbucketComment{}, err
	}

	resBody, err := doJSON(c.httpClient, req, "creating comment", http.StatusCreated, http.StatusOK)
	if err != nil {
		return bitbucketComment{}, err
	}

	var resData cloudComment
	if err := json.Unmarshal(resBody, &resData); err != nil {
		return bitbucketComment{}, fmt.Errorf("unmarshaling response body: %w", err)
	}

	return bitbucketComment{
		id:   resData.ID,
		body: resData.Content.Raw,
		url:  c.commentURL(resData.ID),
	}, nil
}

func (c *cloudAPI) updateComment(ctx context.Context, comment bitbucketComment, body string) error {
	req, err := jsonRequest(ctx, http.MethodPut, comment.url, cloudBody(body))
	if err != nil {
		return err
	}

	_, err = doJSON(c.httpClient, req, "updating comment", http.StatusOK, http.StatusCreated)
	return err
}

func (c *cloudAPI) deleteComment(ctx context.Context, comment bitbucketComment) error {
	req, err := jsonRequest(ctx, http.MethodDelete, comment.url, nil)
	if err != nil {
		return err
	}

	_, err = doJSON(c.httpClient, req, "deleting comment", http.StatusNoContent, http.StatusOK)
	return err
}

func cloudBody(body string) map[string]any {
	return map[string]any{"content": map[string]string{"raw": body}}
}
