package crawl

import (
	"testing"

	"github.com/gkoos/eris-connectors/confluence"
)

func TestCommentsFingerprint(t *testing.T) {
	a := []confluence.CommentData{{ID: "1", Body: "first"}, {ID: "2", Body: "second"}}
	b := []confluence.CommentData{{ID: "2", Body: "second"}, {ID: "1", Body: "first"}}
	if commentsFingerprint(a) == "" {
		t.Fatal("want a fingerprint for comments")
	}
	if commentsFingerprint(a) != commentsFingerprint(b) {
		t.Fatal("comment order must not change the fingerprint")
	}
	edited := []confluence.CommentData{{ID: "1", Body: "first, edited"}, {ID: "2", Body: "second"}}
	if commentsFingerprint(a) == commentsFingerprint(edited) {
		t.Fatal("an edited comment must change the fingerprint")
	}
	if commentsFingerprint(nil) != "" {
		t.Fatal("no comments must mean an empty fingerprint")
	}
}
