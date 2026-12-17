package crawl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/gkoos/confluence2md/internal/config"
	"github.com/gkoos/confluence2md/internal/confluence"
	"github.com/gkoos/confluence2md/internal/store"
)

const testHost = "test.example"

func testSeeds(ids ...int64) []store.PageRef {
	out := make([]store.PageRef, 0, len(ids))
	for _, id := range ids {
		out = append(out, store.PageRef{Host: testHost, ID: id})
	}
	return out
}

func newTestClientSet(c *confluence.Client) *confluence.ClientSet {
	cs := confluence.NewClientSet()
	cs.Add(c)
	return cs
}

// newChildrenTestSession starts a test server for mux and returns a session
// with follow_children enabled, together with the client's host.
func newChildrenTestSession(t *testing.T, mux *http.ServeMux, maxDepth int) (*CrawlSession, string) {
	t.Helper()
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	cfg := &config.Config{
		Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
		Crawl: config.CrawlConfig{
			Seeds:          []string{server.URL + "/wiki/spaces/S/pages/1"},
			MaxDepth:       maxDepth,
			Concurrency:    1,
			RateLimitRPM:   60000,
			QueueSize:      10,
			FollowChildren: true,
		},
		Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1},
	}
	client, err := confluence.NewClient(cfg.SiteURL(), cfg.SiteURL(), "user", "token", cfg.Retry, cfg.Crawl.RateLimitRPM, cfg.Crawl.Concurrency)
	if err != nil {
		t.Fatal(err)
	}
	return NewCrawlSession(newTestClientSet(client), cfg, ""), client.Host()
}

func writeTestPage(w http.ResponseWriter, id, version int) {
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"id": fmt.Sprint(id), "title": fmt.Sprintf("Page %d", id), "version": map[string]interface{}{"number": version},
		"body": map[string]interface{}{"atlas_doc_format": map[string]interface{}{"value": `{"version":1,"type":"doc","content":[]}`}},
	})
}

func writeEmptyResults(w http.ResponseWriter, r *http.Request) {
	_, _ = w.Write([]byte(`{"results":[],"_links":{}}`))
}

func refIDs(refs []store.PageRef) []int64 {
	ids := make([]int64, 0, len(refs))
	for _, ref := range refs {
		ids = append(ids, ref.ID)
	}
	return ids
}

func TestFullCrawlFollowsPagesInsideFolders(t *testing.T) {
	mux := http.NewServeMux()
	for _, id := range []int{1, 2, 3} {
		mux.HandleFunc(fmt.Sprintf("/wiki/api/v2/pages/%d", id), func(w http.ResponseWriter, r *http.Request) {
			writeTestPage(w, id, 1)
		})
		mux.HandleFunc(fmt.Sprintf("/wiki/api/v2/pages/%d/footer-comments", id), writeEmptyResults)
		mux.HandleFunc(fmt.Sprintf("/wiki/api/v2/pages/%d/direct-children", id), func(w http.ResponseWriter, r *http.Request) {
			switch id {
			case 1:
				_, _ = w.Write([]byte(`{"results":[{"id":"8","type":"folder"}],"_links":{}}`))
			case 2:
				_, _ = w.Write([]byte(`{"results":[{"id":"3","type":"page"}],"_links":{}}`))
			default:
				writeEmptyResults(w, r)
			}
		})
	}
	mux.HandleFunc("/wiki/api/v2/folders/8/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"2","type":"page"}],"_links":{}}`))
	})
	cs, host := newChildrenTestSession(t, mux, 2)

	results, err := cs.Run(context.Background(), []store.PageRef{{Host: host, ID: 1}})
	if err != nil {
		t.Fatal(err)
	}
	p1, p2, p3 := results[store.PageKey(host, 1)], results[store.PageKey(host, 2)], results[store.PageKey(host, 3)]
	if len(results) != 3 || p1 == nil || p2 == nil || p3 == nil || p2.Depth != 1 || p3.Depth != 2 {
		t.Fatalf("expected all three pages at page depths 0, 1 and 2, got %+v", results)
	}
}

func TestUpdatesRefreshChildrenOfUnchangedPage(t *testing.T) {
	failed := false
	mux := http.NewServeMux()
	mux.HandleFunc("/wiki/api/v2/pages/1", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"id":"1","title":"Parent","version":{"number":1}}`))
	})
	mux.HandleFunc("/wiki/api/v2/pages/1/direct-children", func(w http.ResponseWriter, r *http.Request) {
		if failed {
			http.Error(w, "unavailable", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"results":[{"id":"8","type":"folder"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/folders/8/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"4","type":"page"}],"_links":{}}`))
	})
	cs, host := newChildrenTestSession(t, mux, 3)
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		store.PageKey(host, 1): {Title: "Parent", Version: 1, ContentLinks: []string{"2"}, OutgoingLinks: []string{"2", "3"}},
	})

	result := cs.processUpdatesNode(context.Background(), host, 1, 0)
	if result.FetchError != "" || !result.Page.Reused || !reflect.DeepEqual(refIDs(result.Page.OutgoingLinks), []int64{2, 4}) {
		t.Fatalf("expected new child and content link, without removed child: %+v", result.Page)
	}
	if !reflect.DeepEqual(refIDs(result.Page.ContentLinks), []int64{2}) {
		t.Fatalf("expected content links kept, got %v", result.Page.ContentLinks)
	}
	failed = true
	result = cs.processUpdatesNode(context.Background(), host, 1, 0)
	if !reflect.DeepEqual(refIDs(result.Page.OutgoingLinks), []int64{2, 3}) {
		t.Fatalf("expected old links preserved on child fetch failure, got %v", result.Page.OutgoingLinks)
	}
}

func TestUpdatesMigrateLegacyMetadataAndDiscoverFolderChildren(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/wiki/api/v2/pages/1", func(w http.ResponseWriter, r *http.Request) {
		writeTestPage(w, 1, 1)
	})
	mux.HandleFunc("/wiki/api/v2/pages/1/footer-comments", writeEmptyResults)
	mux.HandleFunc("/wiki/api/v2/pages/1/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"8","type":"folder"}],"_links":{}}`))
	})
	mux.HandleFunc("/wiki/api/v2/folders/8/direct-children", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"results":[{"id":"4","type":"page"}],"_links":{}}`))
	})
	cs, host := newChildrenTestSession(t, mux, 3)
	cs.EnableUpdatesMode(map[string]store.PageRecord{store.PageKey(host, 1): {Title: "Page 1", Version: 1}})

	result := cs.processUpdatesNode(context.Background(), host, 1, 0)
	if result.FetchError != "" || result.Page.Reused || !reflect.DeepEqual(refIDs(result.Page.OutgoingLinks), []int64{4}) || result.Page.ContentLinks == nil {
		t.Fatalf("expected full migration with discovered child: %+v", result.Page)
	}
}

func TestUpdatesChildFetchFailureOnChangedPageKeepsOnlyOldChildren(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/wiki/api/v2/pages/1", func(w http.ResponseWriter, r *http.Request) {
		writeTestPage(w, 1, 2)
	})
	mux.HandleFunc("/wiki/api/v2/pages/1/footer-comments", writeEmptyResults)
	mux.HandleFunc("/wiki/api/v2/pages/1/direct-children", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusForbidden)
	})
	cs, host := newChildrenTestSession(t, mux, 3)
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		store.PageKey(host, 1): {Title: "Page 1", Version: 1, ContentLinks: []string{"7"}, OutgoingLinks: []string{"7", "3"}},
	})

	result := cs.processUpdatesNode(context.Background(), host, 1, 0)
	if result.FetchError != "" || result.Page.Reused || !reflect.DeepEqual(refIDs(result.Page.OutgoingLinks), []int64{3}) {
		t.Fatalf("expected removed content link dropped and old child kept, got %+v", result.Page)
	}
}

func TestPreviousChildRefs(t *testing.T) {
	tests := []struct {
		name   string
		record store.PageRecord
		want   []int64
	}{
		{"separates content links", store.PageRecord{ContentLinks: []string{"7", "8"}, OutgoingLinks: []string{"7", "3", "8", "4"}}, []int64{3, 4}},
		{"matches host-qualified keys", store.PageRecord{ContentLinks: []string{testHost + "/7"}, OutgoingLinks: []string{"7", "3"}}, []int64{3}},
		{"empty content links", store.PageRecord{ContentLinks: []string{}, OutgoingLinks: []string{"3"}}, []int64{3}},
		{"legacy metadata", store.PageRecord{OutgoingLinks: []string{"7", "3"}}, []int64{7, 3}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := refIDs(previousChildRefs(tt.record, testHost)); !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestSetNodeHandlerRejectsNil(t *testing.T) {
	cfg := &config.Config{Crawl: config.CrawlConfig{MaxDepth: 1, Concurrency: 1, RateLimitRPM: 60000, QueueSize: 10000}}
	cs := NewCrawlSession(nil, cfg, "")

	if err := cs.SetNodeHandler(nil); err == nil {
		t.Fatalf("expected error when setting nil node handler")
	}
}

func TestSetDryRun(t *testing.T) {
	cfg := &config.Config{Crawl: config.CrawlConfig{MaxDepth: 1, Concurrency: 1, RateLimitRPM: 60000, QueueSize: 10000}}
	cs := NewCrawlSession(nil, cfg, "")

	if cs.dryRun {
		t.Fatalf("expected dryRun to default to false")
	}

	cs.SetDryRun(true)
	if !cs.dryRun {
		t.Fatalf("expected dryRun to be true after SetDryRun(true)")
	}

	cs.SetDryRun(false)
	if cs.dryRun {
		t.Fatalf("expected dryRun to be false after SetDryRun(false)")
	}
}

func TestRunUsesSharedTraversalWithCustomNodeHandler(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     2,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    10000,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	graph := map[int64][]int64{
		1: {2, 3},
		2: {4},
		3: {4},
		4: {},
	}

	visitedByHandler := make(map[int64]int)
	var mu sync.Mutex

	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		mu.Lock()
		visitedByHandler[pageID]++
		mu.Unlock()

		return &NodeHandlerResult{
			Page: &CrawledPage{
				ID:            pageID,
				Host:          host,
				Depth:         depth,
				Title:         "test",
				OutgoingLinks: refsForHost(host, graph[pageID]),
			},
		}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	results, runErr := cs.Run(context.Background(), testSeeds(1))
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}

	// The engine reads child links from the page payload, so a handler must emit a
	// page; traversal still deduplicates visits across branches.
	if len(results) != 4 {
		t.Fatalf("expected 4 page results from the custom handler, got %d", len(results))
	}

	expected := []int64{1, 2, 3, 4}
	for _, id := range expected {
		if visitedByHandler[id] != 1 {
			t.Fatalf("expected page %d to be visited once, got %d", id, visitedByHandler[id])
		}
	}
}

// TestCrawlSessionStats_ReportsTypedCounters pins the typed counters the CLI
// summary and the observability docs rely on for a known traversal.
func TestCrawlSessionStats_ReportsTypedCounters(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     2,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    16,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	graph := map[int64][]int64{1: {2, 3}, 2: {3}, 3: {}}

	err := cs.SetNodeHandler(func(_ context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		return &NodeHandlerResult{Page: &CrawledPage{
			ID:                   pageID,
			Host:                 host,
			Depth:                depth,
			Title:                fmt.Sprintf("Page %d", pageID),
			OutgoingLinks:        refsForHost(host, graph[pageID]),
			ExternalLinksSkipped: 2,
		}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	if _, runErr := cs.Run(context.Background(), testSeeds(1)); runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}

	stats := cs.Stats()
	if stats.TotalPages != 3 {
		t.Fatalf("TotalPages = %d, want 3", stats.TotalPages)
	}
	if stats.TotalLinks != 3 { // 1 -> {2, 3} plus 2 -> {3}
		t.Fatalf("TotalLinks = %d, want 3", stats.TotalLinks)
	}
	if stats.UniqueInternalTargets != 2 {
		t.Fatalf("UniqueInternalTargets = %d, want 2", stats.UniqueInternalTargets)
	}
	if stats.ExternalLinksSkipped != 6 {
		t.Fatalf("ExternalLinksSkipped = %d, want 6", stats.ExternalLinksSkipped)
	}
	if stats.QueueDrops != 0 || stats.QueueDropSampleCount != 0 {
		t.Fatalf("expected no queue drops, got %d (samples: %d)", stats.QueueDrops, stats.QueueDropSampleCount)
	}
	wantDepth := map[int]int{0: 1, 1: 2}
	if len(stats.DepthDistribution) != len(wantDepth) {
		t.Fatalf("DepthDistribution = %v, want %v", stats.DepthDistribution, wantDepth)
	}
	for depth, want := range wantDepth {
		if got := stats.DepthDistribution[depth]; got != want {
			t.Fatalf("DepthDistribution[%d] = %d, want %d", depth, got, want)
		}
	}
}

func TestRun_HandlerWithoutPageStillTraverses(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     1,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    16,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	visited := make(map[int64]int)
	err := cs.SetNodeHandler(func(_ context.Context, _ string, pageID int64, _ int) *NodeHandlerResult {
		visited[pageID]++
		// A handler that emits no page payload contributes no links either: the
		// engine reads child links from Page, so traversal stops at the seed.
		return &NodeHandlerResult{}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	results, runErr := cs.Run(context.Background(), testSeeds(1))
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if len(results) != 0 {
		t.Fatalf("expected no page results from a page-less handler, got %d", len(results))
	}
	if visited[1] != 1 {
		t.Fatalf("expected the seed to be visited once, got %d", visited[1])
	}
}

func TestTraversalUsesMinimalDepthAcrossBranches(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     4,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    10000,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	graph := map[int64][]int64{
		1: {2, 3},
		2: {4}, // shortest path to 4 => depth 2
		3: {5},
		5: {4}, // longer path to 4 => depth 3
		4: {},
	}

	depthByNode := make(map[int64]int)
	var mu sync.Mutex

	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		mu.Lock()
		depthByNode[pageID] = depth
		mu.Unlock()
		return &NodeHandlerResult{Page: &CrawledPage{
			ID:            pageID,
			Host:          host,
			Depth:         depth,
			Title:         "test",
			OutgoingLinks: refsForHost(host, graph[pageID]),
		}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	if _, runErr := cs.Run(context.Background(), testSeeds(1)); runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}

	if got := depthByNode[4]; got != 2 {
		t.Fatalf("expected node 4 at minimal depth 2, got %d", got)
	}
}

func TestRunStoresDeletedNodeWithoutEnqueuingChildren(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     2,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    100,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	visited := make(map[int64]int)
	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		visited[pageID]++
		switch pageID {
		case 1:
			page := &CrawledPage{ID: pageID, Host: host, Depth: depth, OutgoingLinks: refsForHost(host, []int64{2})}
			return &NodeHandlerResult{Page: page}
		case 2:
			// Include an outgoing link deliberately: deletion must take precedence.
			deletedPage := &CrawledPage{ID: pageID, Host: host, Depth: depth, Title: "Gone", OutgoingLinks: refsForHost(host, []int64{3})}
			return &NodeHandlerResult{Page: deletedPage, Deleted: true}
		default:
			return &NodeHandlerResult{Page: &CrawledPage{ID: pageID, Host: host, Depth: depth}}
		}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	results, runErr := cs.Run(context.Background(), testSeeds(1))
	if runErr != nil {
		t.Fatalf("Run returned error: %v", runErr)
	}
	if visited[2] != 1 {
		t.Fatalf("expected deleted node 2 to be visited once, got %d", visited[2])
	}
	if visited[3] != 0 {
		t.Fatalf("expected child of deleted node not to be visited, got %d visits", visited[3])
	}
	deletedPage, ok := results[store.PageKey(testHost, 2)]
	if !ok || deletedPage == nil || !deletedPage.Deleted {
		t.Fatalf("expected deleted node in crawl results, got %#v", deletedPage)
	}
	if deletedPage.ID != 2 || deletedPage.Depth != 1 {
		t.Fatalf("unexpected synthesized deleted page: %#v", deletedPage)
	}
}

func TestIsDirtyComparedToPrevious(t *testing.T) {
	prev := store.PageRecord{
		Title:               "Page A",
		Version:             7,
		AttachmentSignature: "sig123",
	}
	state := &confluence.PageStateData{Title: "Page A", Version: 7, AttachmentSignature: "sig123"}

	if isDirtyComparedToPrevious(prev, state, true) {
		t.Fatalf("expected clean when fingerprint matches")
	}

	state.Version = 8
	if !isDirtyComparedToPrevious(prev, state, true) {
		t.Fatalf("expected dirty on version change")
	}

	state.Version = 7
	state.Title = "Page B"
	if !isDirtyComparedToPrevious(prev, state, true) {
		t.Fatalf("expected dirty on title change")
	}

	state.Title = "Page A"
	state.AttachmentSignature = "other"
	if !isDirtyComparedToPrevious(prev, state, true) {
		t.Fatalf("expected dirty on attachment signature change")
	}

	state.AttachmentSignature = "sig123"
	prev.AttachmentSignature = ""
	if !isDirtyComparedToPrevious(prev, state, true) {
		t.Fatalf("expected conservative dirty when previous attachment signature missing")
	}

	prev.AttachmentSignature = ""
	state.AttachmentSignature = "different"
	if isDirtyComparedToPrevious(prev, state, false) {
		t.Fatalf("expected clean when only attachment signature differs and attachment checks are disabled")
	}
}

func TestParseOutgoingLinkRefs(t *testing.T) {
	refs := parseOutgoingLinkRefs([]string{"123", "456", "123", "abc", "", "company2.atlassian.net/789"}, testHost)
	if len(refs) != 3 {
		t.Fatalf("expected 3 parsed refs, got %d", len(refs))
	}
	if refs[0].ID != 123 || refs[0].Host != testHost {
		t.Fatalf("unexpected parsed ref 0: %#v", refs[0])
	}
	if refs[1].ID != 456 || refs[1].Host != testHost {
		t.Fatalf("unexpected parsed ref 1: %#v", refs[1])
	}
	if refs[2].ID != 789 || refs[2].Host != "company2.atlassian.net" {
		t.Fatalf("unexpected parsed ref 2: %#v", refs[2])
	}
}

func TestProcessUpdatesNodeTreatsNotFoundAsDeleted(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		http.Error(w, `{"message":"page not found"}`, http.StatusNotFound)
	}))
	defer server.Close()

	cfg := &config.Config{
		Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
		Crawl: config.CrawlConfig{
			Seeds:        []string{server.URL + "/wiki/spaces/SPACE/pages/42/Page"},
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    100,
		},
		Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1},
	}
	client, err := confluence.NewClient(cfg.SiteURL(), cfg.SiteURL(), cfg.Confluence.Username, cfg.Confluence.Token, cfg.Retry, cfg.Crawl.RateLimitRPM, cfg.Crawl.Concurrency)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	pageKey := store.PageKey(client.Host(), 42)
	cs := NewCrawlSession(newTestClientSet(client), cfg, "SPACE")
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		pageKey: {ID: pageKey, Title: "Deleted page"},
	})

	result := cs.processUpdatesNode(context.Background(), client.Host(), 42, 3)
	if result == nil || !result.Deleted {
		t.Fatalf("expected deleted node result, got %#v", result)
	}
	if result.FetchError != "" {
		t.Fatalf("expected deletion not to be a fetch error, got %q", result.FetchError)
	}
	if result.Page == nil || !result.Page.Deleted {
		t.Fatalf("expected deleted page payload, got %#v", result.Page)
	}
	if result.Page.ID != 42 || result.Page.Depth != 3 || result.Page.Title != "Deleted page" {
		t.Fatalf("unexpected deleted page payload: %#v", result.Page)
	}
	if requestCount != 1 {
		t.Fatalf("expected only the state request and no full-fetch fallback, got %d requests", requestCount)
	}
}

func TestProcessUpdatesNodeTreatsTrashedStatusAsDeleted(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"42","status":"trashed","title":"Page To Be Deleted","version":{"number":1}}`))
	}))
	defer server.Close()

	cfg := &config.Config{
		Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
		Crawl: config.CrawlConfig{
			Seeds:        []string{server.URL + "/wiki/spaces/SPACE/pages/42/Page"},
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    100,
		},
		Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1},
	}
	client, err := confluence.NewClient(cfg.SiteURL(), cfg.SiteURL(), cfg.Confluence.Username, cfg.Confluence.Token, cfg.Retry, cfg.Crawl.RateLimitRPM, cfg.Crawl.Concurrency)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	pageKey := store.PageKey(client.Host(), 42)
	cs := NewCrawlSession(newTestClientSet(client), cfg, "SPACE")
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		pageKey: {ID: pageKey, Title: "Page To Be Deleted"},
	})

	result := cs.processUpdatesNode(context.Background(), client.Host(), 42, 1)
	if result == nil || !result.Deleted {
		t.Fatalf("expected trashed page to produce a deleted result, got %#v", result)
	}
	if result.FetchError != "" {
		t.Fatalf("expected trashed page not to be a fetch error, got %q", result.FetchError)
	}
	if result.Page == nil || !result.Page.Deleted || result.Page.Title != "Page To Be Deleted" {
		t.Fatalf("unexpected deleted page payload: %#v", result.Page)
	}
	if requestCount != 1 {
		t.Fatalf("expected only the state request and no full-fetch fallback, got %d requests", requestCount)
	}
}

func TestProcessUpdatesNodeFallsBackToFullFetchForTransientError(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		http.Error(w, `{"message":"temporary failure"}`, http.StatusInternalServerError)
	}))
	defer server.Close()

	cfg := &config.Config{
		Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
		Crawl: config.CrawlConfig{
			Seeds:        []string{server.URL + "/wiki/spaces/SPACE/pages/42/Page"},
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    100,
		},
		Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1},
	}
	client, err := confluence.NewClient(cfg.SiteURL(), cfg.SiteURL(), cfg.Confluence.Username, cfg.Confluence.Token, cfg.Retry, cfg.Crawl.RateLimitRPM, cfg.Crawl.Concurrency)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}

	pageKey := store.PageKey(client.Host(), 42)
	cs := NewCrawlSession(newTestClientSet(client), cfg, "SPACE")
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		pageKey: {ID: pageKey, Title: "Existing page"},
	})

	result := cs.processUpdatesNode(context.Background(), client.Host(), 42, 1)
	if result == nil || result.Deleted {
		t.Fatalf("expected non-deleted fallback result, got %#v", result)
	}
	if result.FetchError == "" || result.Page == nil || result.Page.FetchError == "" {
		t.Fatalf("expected the failed full-fetch fallback to be reported, got %#v", result)
	}
	if requestCount != 2 {
		t.Fatalf("expected state request followed by full-fetch fallback, got %d requests", requestCount)
	}
}

func TestProcessFullNodeTreatsTrashedStatusAsDeleted(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"42","status":"trashed","title":"Deleted page","version":{"number":1}}`))
	}))
	defer server.Close()

	cs := newTestCrawlSession(t, server.URL)
	result := cs.processFullNode(context.Background(), cs.clients.Hosts()[0], 42, 2)

	assertDeletedNodeResult(t, result, 42, 2, "Deleted page")
	if requestCount != 1 {
		t.Fatalf("expected only the full page request, got %d requests", requestCount)
	}
}

func TestProcessFullNodeTreatsNotFoundAsDeleted(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		http.Error(w, `{"message":"page not found"}`, http.StatusNotFound)
	}))
	defer server.Close()

	cs := newTestCrawlSession(t, server.URL)
	result := cs.processFullNode(context.Background(), cs.clients.Hosts()[0], 42, 2)

	assertDeletedNodeResult(t, result, 42, 2, "")
	if requestCount != 1 {
		t.Fatalf("expected only the full page request, got %d requests", requestCount)
	}
}

func TestProcessFullNodeKeepsTransientFailureAsError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"temporary failure"}`, http.StatusInternalServerError)
	}))
	defer server.Close()

	cs := newTestCrawlSession(t, server.URL)
	result := cs.processFullNode(context.Background(), cs.clients.Hosts()[0], 42, 2)

	if result == nil || result.Deleted {
		t.Fatalf("expected non-deleted error result, got %#v", result)
	}
	if result.FetchError == "" || result.Page == nil || result.Page.FetchError == "" {
		t.Fatalf("expected transient failure to remain a fetch error, got %#v", result)
	}
}

// TestProcessFullNodeReportsPermissionDeniedAsNonAbortingError covers
// FR-011 (US2 acceptance scenario 3): a page the token cannot read must be
// reported as permission-denied and counted like any other per-page
// failure, without aborting the crawl. It must also carry the FR-009/FR-010
// classification message, not a generic failure string.
func TestProcessFullNodeReportsPermissionDeniedAsNonAbortingError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"insufficient permissions"}`, http.StatusForbidden)
	}))
	defer server.Close()

	cs := newTestCrawlSession(t, server.URL)
	cs.clients.ForHost(cs.clients.Hosts()[0]).SetMode("scoped") // exercise the missing-scope classification path (FR-009/FR-010)
	result := cs.processFullNode(context.Background(), cs.clients.Hosts()[0], 42, 2)

	if result == nil || result.Deleted {
		t.Fatalf("expected a non-deleted error result for a 403, got %#v", result)
	}
	if result.FetchError == "" || result.Page == nil || result.Page.FetchError == "" {
		t.Fatalf("expected the 403 to be reported as a page fetch error, got %#v", result)
	}
	if !strings.Contains(result.FetchError, "permission") {
		t.Fatalf("expected the failure message to describe a permission problem, got: %s", result.FetchError)
	}
}

func TestProcessUpdatesNodeHandlesDeletionBetweenStateAndFullFetch(t *testing.T) {
	requestCount := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		w.Header().Set("Content-Type", "application/json")
		if requestCount == 1 {
			_, _ = w.Write([]byte(`{"id":"42","status":"current","title":"Page","version":{"number":2}}`))
			return
		}
		http.Error(w, `{"message":"page not found"}`, http.StatusNotFound)
	}))
	defer server.Close()

	cs := newTestCrawlSession(t, server.URL)
	host := cs.clients.Hosts()[0]
	pageKey := store.PageKey(host, 42)
	cs.EnableUpdatesMode(map[string]store.PageRecord{
		pageKey: {ID: pageKey, Title: "Page", Version: 1},
	})
	result := cs.processUpdatesNode(context.Background(), host, 42, 1)

	assertDeletedNodeResult(t, result, 42, 1, "")
	if requestCount != 2 {
		t.Fatalf("expected state request followed by full page request, got %d requests", requestCount)
	}
}

func newTestCrawlSession(t *testing.T, serverURL string) *CrawlSession {
	t.Helper()
	cfg := &config.Config{
		Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
		Crawl: config.CrawlConfig{
			Seeds:        []string{serverURL + "/wiki/spaces/SPACE/pages/42/Page"},
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    100,
		},
		Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1},
	}
	client, err := confluence.NewClient(cfg.SiteURL(), cfg.SiteURL(), cfg.Confluence.Username, cfg.Confluence.Token, cfg.Retry, cfg.Crawl.RateLimitRPM, cfg.Crawl.Concurrency)
	if err != nil {
		t.Fatalf("NewClient returned error: %v", err)
	}
	return NewCrawlSession(newTestClientSet(client), cfg, "SPACE")
}

func assertDeletedNodeResult(t *testing.T, result *NodeHandlerResult, pageID int64, depth int, title string) {
	t.Helper()
	if result == nil || !result.Deleted || result.FetchError != "" {
		t.Fatalf("expected deletion without fetch error, got %#v", result)
	}
	if result.Page == nil || !result.Page.Deleted {
		t.Fatalf("expected deleted page payload, got %#v", result.Page)
	}
	if result.Page.ID != pageID || result.Page.Depth != depth || result.Page.Title != title {
		t.Fatalf("unexpected deleted page payload: %#v", result.Page)
	}
	if result.Page.CrawledAt.IsZero() {
		t.Fatal("expected deleted page crawl timestamp")
	}
}

func TestRun_FailsLoudlyWhenQueueSaturates(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     1,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    1,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	graph := map[int64][]int64{
		1: {2, 3, 4, 5}, // queue can only hold one child while worker is enqueuing
		2: {}, 3: {}, 4: {}, 5: {},
	}

	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		return &NodeHandlerResult{Page: &CrawledPage{
			ID:            pageID,
			Host:          host,
			Depth:         depth,
			Title:         "test",
			OutgoingLinks: refsForHost(host, graph[pageID]),
		}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	_, runErr := cs.Run(context.Background(), testSeeds(1))
	if runErr == nil {
		t.Fatal("expected queue saturation error, got nil")
	}
	if !strings.Contains(runErr.Error(), "crawl queue saturated") {
		t.Fatalf("expected queue saturation error message, got: %v", runErr)
	}
	if cs.enqueueDrops == 0 {
		t.Fatal("expected enqueueDrops > 0 on saturation")
	}
}

func TestRun_ReturnsCancelledErrorWithPreCancelledContext(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     2,
			Concurrency:  2,
			RateLimitRPM: 60000,
			QueueSize:    10000,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	err := cs.SetNodeHandler(func(_ context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		return &NodeHandlerResult{Page: &CrawledPage{ID: pageID, Host: host, Depth: depth, Title: "test"}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancel before Run is called

	_, runErr := cs.Run(ctx, testSeeds(1, 2, 3))
	if runErr == nil {
		t.Fatal("expected cancellation error, got nil")
	}
	if runErr != context.Canceled {
		t.Fatalf("expected context.Canceled, got: %v", runErr)
	}
}

func TestRun_ReturnsCancelledErrorWhenCancelledMidCrawl(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     3,
			Concurrency:  2,
			RateLimitRPM: 60000,
			QueueSize:    10000,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	started := make(chan struct{})
	proceed := make(chan struct{})

	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		// Signal that at least one node started processing, then block until released.
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-proceed:
		case <-ctx.Done():
		}
		return &NodeHandlerResult{Page: &CrawledPage{ID: pageID, Host: host, Depth: depth, Title: "test"}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() {
		_, runErr := cs.Run(ctx, testSeeds(1))
		done <- runErr
	}()

	// Wait until the handler has started, then cancel.
	<-started
	cancel()
	close(proceed)

	runErr := <-done
	if runErr == nil {
		t.Fatal("expected cancellation error, got nil")
	}
	if runErr != context.Canceled {
		t.Fatalf("expected context.Canceled, got: %v", runErr)
	}
}

func TestRun_DoesNotFailWhenQueueHasCapacity(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     1,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    16,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")

	graph := map[int64][]int64{
		1: {2, 3, 4, 5},
		2: {}, 3: {}, 4: {}, 5: {},
	}

	err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		return &NodeHandlerResult{Page: &CrawledPage{
			ID:            pageID,
			Host:          host,
			Depth:         depth,
			Title:         "test",
			OutgoingLinks: refsForHost(host, graph[pageID]),
		}}
	})
	if err != nil {
		t.Fatalf("SetNodeHandler returned error: %v", err)
	}

	_, runErr := cs.Run(context.Background(), testSeeds(1))
	if runErr != nil {
		t.Fatalf("expected no queue saturation error, got: %v", runErr)
	}
	if cs.enqueueDrops != 0 {
		t.Fatalf("expected zero enqueue drops, got %d", cs.enqueueDrops)
	}
}
