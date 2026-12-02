package vcs

import (
	"errors"
	"strings"
	"testing"

	"github.com/infracost/vcs/pkg/vcs/comment"
)

func TestAnnotationTag(t *testing.T) {
	body := AddAnnotationTag("hello", "infracost-comment", "abc123")

	if key, ok := ExtractAnnotationKey(body, "infracost-comment"); !ok || key != "abc123" {
		t.Errorf("ExtractAnnotationKey() = %q, %v", key, ok)
	}
	if _, ok := ExtractAnnotationKey(body, "other"); ok {
		t.Error("matched another tag")
	}
	if HasTagKey(body, "infracost-comment") {
		t.Error("annotation matched the main comment tag")
	}
	if _, ok := ExtractAnnotationKey(AddMarkdownTags("x", "infracost-comment", nil), "infracost-comment"); ok {
		t.Error("main comment matched as an annotation")
	}
	if _, ok := ExtractAnnotationKey("quoting the bot:\n"+body, "infracost-comment"); ok {
		t.Error("matched a tag that is not on the first line")
	}
	if _, ok := ExtractAnnotationKey("> "+body, "infracost-comment"); ok {
		t.Error("matched a quoted tag")
	}
}

func TestAnnotationThreadBody(t *testing.T) {
	const tag = "infracost-comment"
	site := comment.Annotation{Key: "abc123", Kind: comment.AnnotationLLMCallSite, Lines: []string{"Call site"}}
	body := AnnotationThreadBody(site, tag)
	if key, ok := ExtractAnnotationKey(body, tag); !ok || key != "abc123" {
		t.Errorf("ExtractAnnotationKey() = %q, %v", key, ok)
	}
	if kind := ExtractAnnotationKind(body, tag); kind != comment.AnnotationLLMCallSite {
		t.Errorf("ExtractAnnotationKind() = %v", kind)
	}
	if !strings.HasSuffix(body, site.Markdown()) {
		t.Errorf("body = %q", body)
	}

	policy := comment.Annotation{Key: "def456", PolicyName: "P"}
	if got, want := AnnotationThreadBody(policy, tag), AddAnnotationTag(policy.Markdown(), tag, "def456"); got != want {
		t.Errorf("policy body = %q, want %q", got, want)
	}
	if kind := ExtractAnnotationKind(AnnotationThreadBody(policy, tag), tag); kind != comment.AnnotationPolicyFailure {
		t.Errorf("policy kind = %v", kind)
	}
	// Only our tag on the first line counts.
	if kind := ExtractAnnotationKind("quoting the bot:\n"+body, tag); kind != comment.AnnotationPolicyFailure {
		t.Errorf("quoted kind = %v", kind)
	}
}

func TestAllRejected(t *testing.T) {
	rejection := HTTPPostError(422, nil, errors.New("bad line"))
	if err := AllRejected(AnnotationResult{Posted: 1, Rejected: 1}, rejection); err != nil {
		t.Errorf("one posted: %v", err)
	}
	if err := AllRejected(AnnotationResult{}, nil); err != nil {
		t.Errorf("nothing tried: %v", err)
	}
	if err := AllRejected(AnnotationResult{Rejected: 2}, rejection); err == nil || !errors.Is(err, rejection) {
		t.Errorf("all rejected: %v", err)
	}
}
