package crawl

import (
	"context"
	"errors"
	"slices"
	"strings"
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

func TestMacroRename(t *testing.T) {
	const host = "company.atlassian.net"
	cs := NewCrawlSession(confluence.NewClientSet(), &config.Config{}, "")
	ref := confluence.PageRef{Host: host, ID: 7}
	page := &confluence.Page{Host: host, MacroCQLs: []string{"label=x"}}
	page.Links.Macro = []confluence.PageRef{ref}
	res := &confluence.Result{Pages: map[string]*confluence.Page{ref.Key(): {Title: "Old"}}}
	before := cs.resolveMacros(t.Context(), res, page, store.PageRecord{})
	res.Pages[ref.Key()].Title = "New"
	after := cs.resolveMacros(t.Context(), res, page, store.PageRecord{})
	if before.fingerprint == after.fingerprint || !strings.Contains(after.markdown, "[New]") {
		t.Fatal("rename must invalidate the rendered section")
	}
}

func TestPartialMacroRefresh(t *testing.T) {
	page := &confluence.Page{Host: "company.atlassian.net", MacroCQLs: []string{"a", "b"}}
	prev := store.PageRecord{MacroResults: map[string][]int64{"a": {1}, "b": {2}}}
	m, failures := queryMacros(t.Context(), page, prev, func(_ context.Context, q string) ([]int64, error) {
		if q == "b" {
			return nil, errors.New("offline")
		}
		return []int64{3}, nil
	})
	if len(failures) != 1 || !slices.Equal(refIDs(m.refs, page.Host), []int64{3, 2}) || !slices.Equal(m.results["b"], []int64{2}) {
		t.Fatalf("partial refresh: %+v %v", m, failures)
	}
}

func TestRetriedCommentLinks(t *testing.T) {
	const host = "company.atlassian.net"
	p := CrawledPage{Host: host, LinkHosts: []string{host}, BodyLinks: []store.PageRef{{Host: host, ID: 1}}, MacroLinks: []store.PageRef{{Host: host, ID: 3}}, ContentLinks: []store.PageRef{{Host: host, ID: 9}}}
	comments := []confluence.CommentData{{Body: `{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"link","marks":[{"type":"link","attrs":{"href":"https://company.atlassian.net/wiki/spaces/A/pages/2/Page"}}]}]}]}`}}
	p.setCommentLinks(comments, []store.PageRef{{Host: host, ID: 4}})
	if !slices.Equal(refIDs(p.ContentLinks, host), []int64{1, 2, 3}) || !slices.Equal(refIDs(p.OutgoingLinks, host), []int64{1, 2, 3, 4}) {
		t.Fatalf("content=%v outgoing=%v", p.ContentLinks, p.OutgoingLinks)
	}
}
