package main

// Crawler fixtures: a recorded Confluence site and the exported output of a full, an
// updates and a dry run. The fixtures pin the exporter's behaviour before any code moves,
// so the shared crawler can be compared against them.

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

var updateFixtures = flag.Bool("update", false, "rewrite the crawler fixture goldens")

const (
	fixtureDir  = "testdata/crawler-fixtures/site"
	fixtureHost = "fixture.atlassian.net"
	// fixtureClockWindow is how close to now a timestamp must be to count as one the run wrote.
	fixtureClockWindow = time.Hour
)

// fixtureTimePattern matches an RFC3339 timestamp, with Z or a numeric offset.
var fixtureTimePattern = regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})`)

type fixtureAttachment struct {
	ID        string `json:"id"`
	PageID    string `json:"pageId"`
	Title     string `json:"title"`
	MediaType string `json:"mediaType"`
	FileSize  int64  `json:"fileSize"`
	FileID    string `json:"fileId"`
	Content   string `json:"content"`
}

type fixtureComment struct {
	PageID    string          `json:"pageId"`
	ParentID  string          `json:"parentId"`
	AuthorID  string          `json:"authorId"`
	CreatedAt string          `json:"createdAt"`
	Body      json.RawMessage `json:"body"`
}

type fixturePage struct {
	Title            string          `json:"title"`
	Version          int             `json:"version"`
	Status           string          `json:"status"`
	ParentID         string          `json:"parentId"`
	AuthorID         string          `json:"authorId"`
	VersionAuthorID  string          `json:"versionAuthorId"`
	CreatedAt        string          `json:"createdAt"`
	VersionCreatedAt string          `json:"versionCreatedAt"`
	Body             json.RawMessage `json:"body"`
}

type fixtureOverlay struct {
	Pages    map[string]fixturePage    `json:"pages"`
	Removed  []string                  `json:"removed"`
	Comments map[string]fixtureComment `json:"comments"`
	Search   map[string][]string       `json:"search"`
	Children map[string][]string       `json:"children"`
}

type fixtureSite struct {
	Space       string                         `json:"space"`
	Seeds       []string                       `json:"seeds"`
	Pages       map[string]fixturePage         `json:"pages"`
	Updates     fixtureOverlay                 `json:"updates"`
	Dynamic     fixtureOverlay                 `json:"dynamic"`
	Comments    map[string]fixtureComment      `json:"comments"`
	Children    map[string][]string            `json:"children"`
	Attachments map[string][]fixtureAttachment `json:"attachments"`
	Users       map[string]string              `json:"users"`
	Search      map[string][]string            `json:"search"`
	// Failures maps a scenario to the status it answers for a "kind:id" key.
	Failures map[string]map[string]int `json:"failures"`
}

type fixtureMetrics struct {
	Success               int `json:"success"`
	Errors                int `json:"errors"`
	Reused                int `json:"reused"`
	Rerendered            int `json:"rerendered"`
	Deleted               int `json:"deleted"`
	FilesAdded            int `json:"filesAdded"`
	FilesUpdated          int `json:"filesUpdated"`
	AttachmentsDownloaded int `json:"attachmentsDownloaded"`
	AttachmentsReused     int `json:"attachmentsReused"`
	PagesWithComments     int `json:"pagesWithComments"`
	TotalCommentsFetched  int `json:"totalCommentsFetched"`
	CommentFetchFailures  int `json:"commentFetchFailures"`
}

type fixtureSnapshot struct {
	Files              map[string]string `json:"files"`
	Requests           []string          `json:"requests"`
	Metrics            fixtureMetrics    `json:"metrics"`
	CheckpointAdvanced bool              `json:"checkpointAdvanced"`
}

func loadFixtureSite(t *testing.T) fixtureSite {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(fixtureDir, "site.json"))
	if err != nil {
		t.Fatalf("read fixture site: %v", err)
	}
	var site fixtureSite
	if err := json.Unmarshal(data, &site); err != nil {
		t.Fatalf("parse fixture site: %v", err)
	}

	return site
}

// normalise replaces what changes between runs: the test server's address and the timestamps
// the run wrote. The dates recorded in site.json stay as they are, so the goldens check them.
func normalise(text string, authority string) string {
	flat := strings.ReplaceAll(authority, ":", "_")
	text = strings.ReplaceAll(text, "http://"+authority, "https://"+fixtureHost)
	text = strings.ReplaceAll(text, authority, fixtureHost)
	text = strings.ReplaceAll(text, flat, fixtureHost)

	return normaliseClock(text)
}

// normaliseClock replaces timestamps close to now with <time>.
func normaliseClock(text string) string {
	now := time.Now()

	return fixtureTimePattern.ReplaceAllStringFunc(text, func(match string) string {
		stamp, err := time.Parse(time.RFC3339Nano, match)
		if err != nil {
			return match
		}
		if stamp.Before(now.Add(-fixtureClockWindow)) || stamp.After(now.Add(fixtureClockWindow)) {
			return match
		}

		return "<time>"
	})
}

func TestNormaliseClock(t *testing.T) {
	now := time.Now()
	utc := now.Format(time.RFC3339)
	offset := now.In(time.FixedZone("CET", 3600)).Format(time.RFC3339Nano)
	fixtureDate := "2026-01-05T09:00:00Z"

	got := normaliseClock(utc + " " + offset + " " + fixtureDate)
	want := "<time> <time> " + fixtureDate
	if got != want {
		t.Fatalf("normaliseClock = %q, want %q", got, want)
	}
}

func snapshotDir(t *testing.T, dir string, authority string) map[string]string {
	t.Helper()

	files := map[string]string{}
	err := filepath.WalkDir(dir, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[normalise(filepath.ToSlash(rel), authority)] = normalise(string(data), authority)

		return nil
	})
	if err != nil {
		t.Fatalf("snapshot %s: %v", dir, err)
	}

	return files
}

func compareFixtureGolden(t *testing.T, name string, snapshot fixtureSnapshot) {
	t.Helper()

	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Fatalf("encode %s snapshot: %v", name, err)
	}
	encoded = append(encoded, '\n')

	goldenPath := filepath.Join(fixtureDir, "golden", name+".json")
	if *updateFixtures {
		if err := os.MkdirAll(filepath.Dir(goldenPath), 0o755); err != nil {
			t.Fatalf("create golden dir: %v", err)
		}
		if err := os.WriteFile(goldenPath, encoded, 0o644); err != nil {
			t.Fatalf("write golden %s: %v", goldenPath, err)
		}

		return
	}

	golden, err := os.ReadFile(goldenPath)
	if err != nil {
		t.Fatalf("read golden %s: %v", goldenPath, err)
	}
	want := normaliseNewlines(string(golden))
	got := normaliseNewlines(string(encoded))
	if want != got {
		t.Fatalf("%s output differs from %s; rerun with -update after checking the change\n%s",
			name, goldenPath, firstDiff(want, got))
	}
}

// normaliseNewlines keeps a golden written on one platform comparable on another.
func normaliseNewlines(text string) string {
	return strings.ReplaceAll(text, "\r\n", "\n")
}

// firstDiff returns the first line of a and b that differs, with its neighbours.
func firstDiff(a, b string) string {
	aLines, bLines := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(aLines) || i < len(bLines); i++ {
		var aLine, bLine string
		if i < len(aLines) {
			aLine = aLines[i]
		}
		if i < len(bLines) {
			bLine = bLines[i]
		}
		if aLine != bLine {
			return fmt.Sprintf("line %d:\n  golden: %s\n  actual: %s", i+1, aLine, bLine)
		}
	}

	return "no line differs"
}

// quiet discards the crawler's progress output while a fixture run drives the pipeline.
func quiet(t *testing.T, run func()) {
	t.Helper()

	stdout := os.Stdout
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open %s: %v", os.DevNull, err)
	}
	os.Stdout = devNull
	defer func() {
		os.Stdout = stdout
		_ = devNull.Close()
	}()

	run()
}

// fixtureServer answers the Confluence endpoints the crawler calls from the recorded site.
// One server serves every scenario, so the host stays the same across runs.
type fixtureServer struct {
	site     fixtureSite
	mu       sync.Mutex
	scenario string
	requests []string
}

// begin selects the scenario and starts a fresh request log.
func (f *fixtureServer) begin(scenario string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.scenario = scenario
	f.requests = nil
}

func (f *fixtureServer) currentScenario() string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.scenario
}

func newFixtureServer(t *testing.T, site fixtureSite) (*fixtureServer, *httptest.Server) {
	t.Helper()

	fs := &fixtureServer{site: site}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}", fs.page)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/footer-comments", fs.pageComments)
	mux.HandleFunc("GET /wiki/api/v2/footer-comments/{id}/children", fs.commentChildren)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/attachments", fs.pageAttachments)
	mux.HandleFunc("GET /wiki/api/v2/pages/{id}/direct-children", fs.pageChildren)
	mux.HandleFunc("GET /wiki/rest/api/content/{pageID}/child/attachment/{attID}/download", fs.attachmentRedirect)
	mux.HandleFunc("GET /files/{attID}", fs.attachmentFile)
	mux.HandleFunc("GET /wiki/rest/api/user", fs.user)
	mux.HandleFunc("GET /wiki/rest/api/search", fs.search)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry := r.URL.Path
		if strings.Contains(r.URL.RawQuery, "body-format=atlas_doc_format") {
			entry += " body"
		}
		fs.mu.Lock()
		fs.requests = append(fs.requests, entry)
		fs.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)

	return fs, server
}

// uniqueRequests is the sorted set of requests the run made.
func (f *fixtureServer) uniqueRequests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	seen := map[string]bool{}
	out := []string{}
	for _, request := range f.requests {
		if !seen[request] {
			seen[request] = true
			out = append(out, request)
		}
	}
	sort.Strings(out)

	return out
}

func (f *fixtureServer) failure(key string) (int, bool) {
	scenario := f.currentScenario()
	statuses, ok := f.site.Failures[scenario]
	if !ok && (scenario == "repeat" || scenario == "dynamic") {
		statuses, ok = f.site.Failures["updates"]
	}
	if !ok {
		return 0, false
	}
	status, ok := statuses[key]

	return status, ok
}

// overlay returns the site overlay for the current scenario: the updates overlay is part of
// every scenario after the first full run, and the dynamic overlay is part of the scenarios
// after it.
func (f *fixtureServer) overlay() fixtureOverlay {
	scenario := f.currentScenario()
	if scenario == "updates" || scenario == "repeat" {
		return f.site.Updates
	}
	if scenario == "dynamic" || scenario == "partial" {
		merged := f.site.Updates
		if merged.Pages == nil {
			merged.Pages = map[string]fixturePage{}
		}
		for id, page := range f.site.Dynamic.Pages {
			(merged.Pages)[id] = page
		}
		merged.Removed = append(append([]string{}, merged.Removed...), f.site.Dynamic.Removed...)
		merged.Comments = mergeComments(f.site.Updates.Comments, f.site.Dynamic.Comments)
		merged.Search = mergeSearch(f.site.Updates.Search, f.site.Dynamic.Search)
		merged.Children = mergeChildren(f.site.Updates.Children, f.site.Dynamic.Children)

		return merged
	}

	return fixtureOverlay{}
}

func (f *fixtureServer) pages() map[string]fixturePage {
	overlay := f.overlay()
	if overlay.Pages == nil && len(overlay.Removed) == 0 {
		return f.site.Pages
	}
	out := make(map[string]fixturePage, len(f.site.Pages))
	for id, page := range f.site.Pages {
		out[id] = page
	}
	for id, page := range overlay.Pages {
		out[id] = page
	}
	for _, id := range overlay.Removed {
		delete(out, id)
	}

	return out
}

func (f *fixtureServer) comments() map[string]fixtureComment {
	overlay := f.overlay()
	if len(overlay.Comments) == 0 {
		return f.site.Comments
	}

	return mergeComments(f.site.Comments, overlay.Comments)
}

func (f *fixtureServer) searchResults() map[string][]string {
	return mergeSearch(f.site.Search, f.overlay().Search)
}

func (f *fixtureServer) children() map[string][]string {
	return mergeChildren(f.site.Children, f.overlay().Children)
}

func mergeChildren(base, overlay map[string][]string) map[string][]string {
	out := make(map[string][]string, len(base)+len(overlay))
	for id, children := range base {
		out[id] = children
	}
	for id, children := range overlay {
		out[id] = children
	}

	return out
}

func mergeComments(base, overlay map[string]fixtureComment) map[string]fixtureComment {
	out := make(map[string]fixtureComment, len(base)+len(overlay))
	for id, comment := range base {
		out[id] = comment
	}
	for id, comment := range overlay {
		out[id] = comment
	}

	return out
}

func mergeSearch(base, overlay map[string][]string) map[string][]string {
	out := make(map[string][]string, len(base)+len(overlay))
	for cql, ids := range base {
		out[cql] = ids
	}
	for cql, ids := range overlay {
		out[cql] = ids
	}

	return out
}

func writeFixtureJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (f *fixtureServer) page(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	page, ok := f.pages()[id]
	if !ok {
		writeFixtureJSON(w, http.StatusNotFound, map[string]any{"message": "Page not found"})

		return
	}
	if status, failed := f.failure("page:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Page request failed"})

		return
	}

	status := page.Status
	if status == "" {
		status = "current"
	}
	payload := map[string]any{"id": id, "title": page.Title, "status": status, "authorId": page.AuthorID, "createdAt": page.CreatedAt}
	if page.ParentID != "" {
		payload["parentId"] = page.ParentID
	}
	if page.Version > 0 {
		payload["version"] = map[string]any{"number": page.Version, "createdAt": page.VersionCreatedAt, "authorId": page.VersionAuthorID}
	}
	if len(page.Body) > 0 {
		payload["body"] = map[string]any{"atlas_doc_format": map[string]any{"value": compactJSON(page.Body)}}
	}
	writeFixtureJSON(w, http.StatusOK, payload)
}

// compactJSON flattens a raw JSON value so the fixture answers the same on every platform,
// whatever line endings the checkout has.
func compactJSON(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}

	return buf.String()
}

func commentJSON(id string, comment fixtureComment) map[string]any {
	return map[string]any{
		"id":              id,
		"parentCommentId": comment.ParentID,
		"version":         map[string]any{"createdAt": comment.CreatedAt, "authorId": comment.AuthorID},
		"body":            map[string]any{"atlas_doc_format": map[string]any{"value": compactJSON(comment.Body)}},
	}
}

func (f *fixtureServer) commentsWhere(match func(fixtureComment) bool) []map[string]any {
	comments := f.comments()
	ids := make([]string, 0, len(comments))
	for id := range comments {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	results := []map[string]any{}
	for _, id := range ids {
		if comment := comments[id]; match(comment) {
			results = append(results, commentJSON(id, comment))
		}
	}

	return results
}

func (f *fixtureServer) pageComments(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if status, failed := f.failure("comments:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Comments request failed"})

		return
	}
	results := f.commentsWhere(func(c fixtureComment) bool { return c.PageID == id && c.ParentID == "" })
	writeFixtureJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fixtureServer) commentChildren(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	results := f.commentsWhere(func(c fixtureComment) bool { return c.ParentID == id })
	writeFixtureJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fixtureServer) pageAttachments(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if status, failed := f.failure("attachments:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Attachments request failed"})

		return
	}
	results := []map[string]any{}
	for _, a := range f.site.Attachments[id] {
		results = append(results, map[string]any{
			"id": a.ID, "pageId": a.PageID, "title": a.Title, "mediaType": a.MediaType,
			"fileSize": a.FileSize, "fileId": a.FileID,
		})
	}
	writeFixtureJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fixtureServer) pageChildren(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if status, failed := f.failure("children:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Children request failed"})

		return
	}
	results := []map[string]any{}
	for _, child := range f.children()[id] {
		results = append(results, map[string]any{"id": child, "type": "page"})
	}
	writeFixtureJSON(w, http.StatusOK, map[string]any{"results": results, "_links": map[string]any{}})
}

func (f *fixtureServer) attachmentRedirect(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("attID")
	if status, failed := f.failure("redirect:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Attachment request failed"})

		return
	}
	http.Redirect(w, r, "/files/"+id, http.StatusFound)
}

func (f *fixtureServer) attachmentFile(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("attID")
	if status, failed := f.failure("file:" + id); failed {
		writeFixtureJSON(w, status, map[string]any{"message": "Attachment download failed"})

		return
	}
	for _, attachments := range f.site.Attachments {
		for _, a := range attachments {
			if a.ID == id {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(a.Content))

				return
			}
		}
	}
	writeFixtureJSON(w, http.StatusNotFound, map[string]any{"message": "Attachment not found"})
}

func (f *fixtureServer) user(w http.ResponseWriter, r *http.Request) {
	accountID := r.URL.Query().Get("accountId")
	if name, ok := f.site.Users[accountID]; ok {
		writeFixtureJSON(w, http.StatusOK, map[string]any{"accountId": accountID, "displayName": name})

		return
	}
	writeFixtureJSON(w, http.StatusNotFound, map[string]any{"message": "User not found"})
}

func (f *fixtureServer) search(w http.ResponseWriter, r *http.Request) {
	results := []map[string]any{}
	for _, id := range f.searchResults()[r.URL.Query().Get("cql")] {
		results = append(results, map[string]any{"content": map[string]any{"id": id, "type": "page"}})
	}
	writeFixtureJSON(w, http.StatusOK, map[string]any{"results": results, "totalSize": len(results)})
}

func writeFixtureConfig(t *testing.T, site fixtureSite, serverURL string, outDir string) string {
	t.Helper()

	seeds := make([]string, 0, len(site.Seeds))
	for _, seed := range site.Seeds {
		seeds = append(seeds, "    - "+serverURL+seed)
	}
	body := fmt.Sprintf(`confluence:
  username: fixture-user
  token: fixture-token
  auth_mode: classic
crawl:
  seeds:
%s
  max_depth: 4
  concurrency: 1
  queue_size: 100
  rate_limit_rpm: 60000
  follow_children: true
retry:
  max_attempts: 1
  initial_backoff_ms: 1
attachments:
  download: true
  max_size_mb: 10
output:
  dir: %q
`, strings.Join(seeds, "\n"), outDir)

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatalf("write fixture config: %v", err)
	}

	return cfgPath
}

func runFixtureScenario(t *testing.T, fs *fixtureServer, serverURL string, scenario, mode string, dryRun bool, outDir string) fixtureSnapshot {
	t.Helper()

	fs.begin(scenario)
	cfgPath := writeFixtureConfig(t, fs.site, serverURL, outDir)
	authority := strings.TrimPrefix(serverURL, "http://")

	var snapshot fixtureSnapshot
	quiet(t, func() {
		ctx := context.Background()
		rc, err := bootstrapRun(ctx, mode, cfgPath, dryRun)
		if err != nil {
			t.Fatalf("%s: bootstrap: %v", scenario, err)
		}
		if err := executeTraversal(ctx, rc); err != nil {
			t.Fatalf("%s: traversal: %v", scenario, err)
		}

		metrics := &runMetrics{}
		if err := processTraversalResults(ctx, rc, metrics); err != nil {
			t.Fatalf("%s: process: %v", scenario, err)
		}
		final, err := finalizeRun(rc, metrics)
		if err != nil {
			t.Fatalf("%s: finalize: %v", scenario, err)
		}

		snapshot = fixtureSnapshot{
			Files:    snapshotDir(t, outDir, authority),
			Requests: fs.uniqueRequests(),
			Metrics: fixtureMetrics{
				Success:               metrics.successCount,
				Errors:                metrics.errorCount,
				Reused:                metrics.reusedCount,
				Rerendered:            metrics.rerenderedCount,
				Deleted:               metrics.deletedCount,
				FilesAdded:            metrics.fileAddedCount,
				FilesUpdated:          metrics.fileUpdatedCount,
				AttachmentsDownloaded: metrics.attachmentsDownloaded,
				AttachmentsReused:     metrics.attachmentsReused,
				PagesWithComments:     metrics.pagesWithComments,
				TotalCommentsFetched:  metrics.totalCommentsFetched,
				CommentFetchFailures:  metrics.commentFetchFailures,
			},
			CheckpointAdvanced: final.checkpointAdvanced,
		}
	})

	return snapshot
}

// TestCrawlerFixtures replays the recorded site through the exporter six times over one
// host: a full crawl, an updates crawl of the same output, an unchanged repeat of the updates
// crawl, an updates crawl with only a comment and a macro result changed, an updates crawl
// whose discovery fails while every reached page succeeds, and a dry run.
func TestCrawlerFixtures(t *testing.T) {
	site := loadFixtureSite(t)
	fs, server := newFixtureServer(t, site)

	outDir := t.TempDir()
	compareFixtureGolden(t, "full", runFixtureScenario(t, fs, server.URL, "full", "full", false, outDir))
	compareFixtureGolden(t, "updates", runFixtureScenario(t, fs, server.URL, "updates", "updates", false, outDir))
	compareFixtureGolden(t, "repeat", runFixtureScenario(t, fs, server.URL, "repeat", "updates", false, outDir))
	compareFixtureGolden(t, "dynamic", runFixtureScenario(t, fs, server.URL, "dynamic", "updates", false, outDir))
	compareFixtureGolden(t, "partial", runFixtureScenario(t, fs, server.URL, "partial", "updates", false, outDir))
	compareFixtureGolden(t, "dry", runFixtureScenario(t, fs, server.URL, "full", "full", true, t.TempDir()))
}

// A full export must keep escaped fragments valid when converting crawl links
// to relative Markdown destinations.
func TestCrawlerExportPreservesEscapedFragment(t *testing.T) {
	site := loadFixtureSite(t)
	page := site.Pages["1001"]
	page.Body = bytes.Replace(page.Body,
		[]byte("/wiki/spaces/DOCS/pages/1002/Install"),
		[]byte("/wiki/spaces/DOCS/pages/1002/Install#Release%20notes%29"), 1)
	site.Pages["1001"] = page
	fs, server := newFixtureServer(t, site)

	snapshot := runFixtureScenario(t, fs, server.URL, "full", "full", false, t.TempDir())
	got := snapshot.Files["getting-started_fixture.atlassian.net_1001.md"]
	want := "[install guide](install_fixture.atlassian.net_1002.md#Release%20notes%29)"
	if !strings.Contains(got, want) {
		t.Fatalf("exported page missing %q:\n%s", want, got)
	}
}
