package crawl

import (
	"testing"
	"time"

	"github.com/gkoos/eris-connectors/confluence"
)

func TestCommentsFingerprint(t *testing.T) {
	body := func(text string) string {
		return `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"` + text + `"}]}]}`
	}
	a := []confluence.CommentData{
		{ID: "1", Author: "Ada", CreatedAt: time.Date(2026, 1, 7, 8, 0, 0, 0, time.UTC), Body: body("first")},
		{ID: "2", ParentID: "1", Author: "Grace", CreatedAt: time.Date(2026, 1, 7, 9, 0, 0, 0, time.UTC), Body: body("second")},
	}
	b := []confluence.CommentData{a[1], a[0]}
	if commentsFingerprint(a) == "" {
		t.Fatal("want a fingerprint for comments")
	}
	if commentsFingerprint(a) != commentsFingerprint(b) {
		t.Fatal("comment order must not change the fingerprint")
	}
	edited := []confluence.CommentData{a[0], a[1]}
	edited[0].Body = body("first, edited")
	if commentsFingerprint(a) == commentsFingerprint(edited) {
		t.Fatal("an edited comment must change the fingerprint")
	}
	whitespace := []confluence.CommentData{a[0], a[1]}
	whitespace[0].Body = "{\n  \"type\": \"doc\",\n  \"content\": [{\"type\": \"paragraph\", \"content\": [{\"type\": \"text\", \"text\": \"first\"}]}]\n}"
	if commentsFingerprint(a) != commentsFingerprint(whitespace) {
		t.Fatal("JSON formatting must not change the fingerprint")
	}
	if commentsFingerprint(nil) != "" {
		t.Fatal("no comments must mean an empty fingerprint")
	}
}
