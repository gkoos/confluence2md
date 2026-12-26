package crawl

import (
	"testing"
	"time"

	"github.com/gkoos/eris-connectors/confluence"

	"github.com/gkoos/confluence2md/internal/config"
	"github.com/gkoos/confluence2md/internal/store"
)

func TestReusedChildrenFallback(t *testing.T) {
	const host = "company.atlassian.net"
	previous := store.PageRecord{ChildrenMacro: false}
	previousContent := []store.PageRef{{Host: host, ID: 1}}
	previousOutgoing := []store.PageRef{{Host: host, ID: 1}, {Host: host, ID: 5}}
	page := &confluence.Page{Host: host}

	enabled := &CrawlSession{config: &config.Config{Crawl: config.CrawlConfig{FollowChildren: true}}}
	children := enabled.reusedChildren(previous, previousContent, previousOutgoing, page, false)
	if got := refIDs(children, host); len(got) != 1 || got[0] != 5 {
		t.Fatalf("children = %v, want the previous child kept when child discovery failed", got)
	}

	disabled := &CrawlSession{config: &config.Config{Crawl: config.CrawlConfig{FollowChildren: false}}}
	children = disabled.reusedChildren(previous, previousContent, previousOutgoing, page, false)
	if got := refIDs(children, host); len(got) != 0 {
		t.Fatalf("children = %v, want no child edges when follow_children is disabled", got)
	}
}

func refIDs(refs []store.PageRef, host string) []int64 {
	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		if ref.Host == host {
			ids = append(ids, ref.ID)
		}
	}

	return ids
}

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
