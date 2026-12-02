package gitlab

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/infracost/vcs/pkg/vcs"
	"github.com/infracost/vcs/pkg/vcs/comment"
)

func TestPostAnnotations(t *testing.T) {
	const tag = "infracost-comment"
	note := func(key string, author int) []map[string]any {
		return []map[string]any{{"body": vcs.AddAnnotationTag("x", tag, key), "resolved": false, "author": map[string]int{"id": author}}}
	}
	resolvedBy := func(notes []map[string]any, user int) []map[string]any {
		notes[0]["resolved"] = true
		notes[0]["resolved_by"] = map[string]int{"id": user}
		return notes
	}
	discussions := []map[string]any{
		{"id": "keep", "notes": note("k1", 42)},
		{"id": "stale", "notes": note("gone", 42)},
		// An LLM call site's thread someone resolved stays resolved.
		{"id": "note", "notes": resolvedBy(note("k3", 42), 7)},
		// One this resolved is reopened: the call site was listed again, say
		// after a revert was undone.
		{"id": "note-ours", "notes": resolvedBy(note("k4", 42), 42)},
		{"id": "capped", "notes": note("capped", 42)},
		{"id": "planted", "notes": note("k2", 7)},
		{"id": "other", "notes": []map[string]any{{"body": "a human comment"}}},
	}

	var created []map[string]any
	var resolved []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/api/v4/projects/g/r/merge_requests/3")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/user":
			_ = json.NewEncoder(w).Encode(map[string]int{"id": 42})
		case r.Method == http.MethodGet && path == "/discussions":
			_ = json.NewEncoder(w).Encode(discussions)
		case r.Method == http.MethodGet && path == "":
			_ = json.NewEncoder(w).Encode(map[string]any{"diff_refs": map[string]string{"base_sha": "b", "head_sha": "h", "start_sha": "s"}})
		case r.Method == http.MethodPost && path == "/discussions":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			created = append(created, body)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodPut && strings.HasPrefix(path, "/discussions/"):
			resolved = append(resolved, strings.TrimPrefix(path, "/discussions/")+"?"+r.URL.RawQuery)
			_, _ = w.Write([]byte("{}"))
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	g, err := New(context.Background(), "g/r", "token", 3, Options{ServerURL: srv.URL, Tag: tag})
	if err != nil {
		t.Fatal(err)
	}

	res, err := g.PostAnnotations(context.Background(), []comment.Annotation{
		{Key: "k1", Path: "main.tf", Line: 1},
		{Key: "k3", Kind: comment.AnnotationLLMCallSite, Path: "app.py", Line: 4},
		{Key: "k4", Kind: comment.AnnotationLLMCallSite, Path: "app.py", Line: 5},
		{Key: "k2", Path: "main.tf", Line: 9, PolicyType: "FinOps", PolicyName: "Use GP3", Address: "aws_ebs_volume.a"},
	}, []string{"capped"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Posted != 1 || res.Resolved != 1 {
		t.Errorf("result = %+v", res)
	}
	if len(created) != 1 {
		t.Fatalf("created %d discussions", len(created))
	}
	pos := created[0]["position"].(map[string]any)
	if pos["new_path"] != "main.tf" || pos["new_line"] != float64(9) || pos["head_sha"] != "h" {
		t.Errorf("position = %v", pos)
	}
	if body := created[0]["body"].(string); !strings.Contains(body, "### ⚠️ FinOps issue found") {
		t.Errorf("body = %q", body)
	}
	if key, _ := vcs.ExtractAnnotationKey(created[0]["body"].(string), tag); key != "k2" {
		t.Errorf("body = %q", created[0]["body"])
	}
	if len(resolved) != 2 || resolved[0] != "note-ours?resolved=false" || resolved[1] != "stale?resolved=true" {
		t.Errorf("resolved = %v", resolved)
	}
}
