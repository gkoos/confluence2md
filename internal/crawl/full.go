package crawl

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/eris-connectors/confluence"

	"github.com/gkoos/confluence2md/internal/config"
	"github.com/gkoos/confluence2md/internal/convert"
	"github.com/gkoos/confluence2md/internal/events"
	"github.com/gkoos/confluence2md/internal/store"
)

// CrawledPage represents a page after conversion and link extraction
type CrawledPage struct {
	ID                   int64
	Host                 string // lower-cased tenant host this page was fetched from
	Title                string
	Markdown             string
	Reused               bool
	Deleted              bool
	Comments             []confluence.CommentData
	CommentCount         int
	CommentFetchError    string
	CanonicalURL         string
	SpaceKey             string
	OutgoingLinks        []store.PageRef // host-scoped refs of all linked pages
	ContentLinks         []store.PageRef // links from page content, comments and macros, without child pages
	ExternalLinksSkipped int
	Version              int
	SourceURL            string
	CrawledAt            time.Time
	Depth                int
	FetchError           string // non-empty if fetch/convert failed

	Attachments          []confluence.AttachmentData
	AttachmentSignature  string
	AttachmentFetchError string

	// Temporal metadata
	CreatedAt      string
	LastModifiedAt string

	// Author metadata
	CreatedByID        string
	CreatedByName      string
	LastModifiedByID   string
	LastModifiedByName string

	// Hierarchy metadata
	ParentID *int64
}

// CrawlStats is the typed snapshot of a crawl's counters and depth spread.
type CrawlStats struct {
	TotalPages            int
	TotalLinks            int
	UniqueInternalTargets int
	ExternalLinksSkipped  int
	QueueDrops            int
	QueueDropSampleCount  int
	DepthDistribution     map[int]int
}

// CrawlSession runs the shared Confluence crawler and adapts its pages for the exporter.
type CrawlSession struct {
	clients       *confluence.ClientSet
	config        *config.Config
	dryRun        bool
	seedSpaceKey  string
	previousPages map[string]store.PageRecord
	stats         CrawlStats
}

// NewCrawlSession creates a new BFS crawler session
func NewCrawlSession(clients *confluence.ClientSet, cfg *config.Config, seedSpaceKey string) *CrawlSession {
	return &CrawlSession{
		clients:      clients,
		config:       cfg,
		seedSpaceKey: seedSpaceKey,
	}
}

// SetDryRun enables or disables dry-run traversal behavior.
func (cs *CrawlSession) SetDryRun(dryRun bool) {
	cs.dryRun = dryRun
}

// EnableUpdatesMode switches traversal to updates-mode node handling.
func (cs *CrawlSession) EnableUpdatesMode(previousPages map[string]store.PageRecord) {
	cs.previousPages = previousPages
}

// Stats returns crawl statistics
func (cs *CrawlSession) Stats() CrawlStats {
	return cs.stats
}

// Run crawls from the seeds through the shared crawler and adapts every page for export.
func (cs *CrawlSession) Run(ctx context.Context, seeds []store.PageRef) (map[string]*CrawledPage, error) {
	opts := confluence.Options{
		Clients:        cs.clients,
		Seeds:          toSharedRefs(seeds),
		SpaceKey:       cs.seedSpaceKey,
		MaxDepth:       cs.config.Crawl.MaxDepth,
		Concurrency:    cs.config.Crawl.Concurrency,
		QueueSize:      cs.config.Crawl.QueueSize,
		FollowChildren: cs.config.Crawl.FollowChildren,
		Attachments:    cs.config.Attachments.Download,
		OnEvent:        cs.onEvent,
	}
	if cs.previousPages != nil {
		opts.Previous = cs.previousForShared()
	}

	res, err := confluence.Crawl(ctx, opts)
	results := cs.adapt(ctx, res)
	cs.stats = statsOf(results)

	return results, err
}

func (cs *CrawlSession) onEvent(event confluence.Event) {
	if event.Kind == "warning" {
		fmt.Printf("  [D%d] WARN  %d — %s\n", event.Depth, event.PageID, event.Message)
		events.Emit("warning", map[string]any{"host": event.Host, "page_id": event.PageID, "depth": event.Depth, "message": event.Message})

		return
	}

	depthPrefix := fmt.Sprintf("D%d", event.Depth)
	pageEvent := map[string]any{"host": event.Host, "page_id": event.PageID, "depth": event.Depth, "title": event.Title}
	switch event.Status {
	case confluence.PageFailed:
		fmt.Printf("  [%s] ERR  %d — %s: %s\n", depthPrefix, event.PageID, event.Title, event.Message)
		pageEvent["status"] = "error"
		pageEvent["error"] = event.Message
	case confluence.PageDeleted:
		fmt.Printf("  [%s] DEL  %d — %s\n", depthPrefix, event.PageID, event.Title)
		pageEvent["status"] = "deleted"
	default:
		fmt.Printf("  [%s] %d — %s\n", depthPrefix, event.PageID, event.Title)
		pageEvent["status"] = "fetched"
	}
	events.Emit("crawl_page", pageEvent)
}

func (cs *CrawlSession) adapt(ctx context.Context, res *confluence.Result) map[string]*CrawledPage {
	results := make(map[string]*CrawledPage, len(res.Pages))
	for key, page := range res.Pages {
		if page == nil {
			continue
		}
		if adapted := cs.adaptPage(ctx, key, page); adapted != nil {
			results[key] = adapted
		}
	}

	return results
}

func (cs *CrawlSession) adaptPage(ctx context.Context, key string, page *confluence.Page) *CrawledPage {
	switch page.Status {
	case confluence.PageDeleted:
		title := page.Title
		if title == "" && cs.previousPages != nil {
			if previous, ok := cs.previousPages[key]; ok {
				title = previous.Title
			}
		}

		return &CrawledPage{
			ID: page.ID, Host: page.Host, Title: title, Deleted: true,
			CrawledAt: time.Now(), Depth: page.Depth,
		}
	case confluence.PageFailed:
		adapted := &CrawledPage{
			ID: page.ID, Host: page.Host, Title: page.Title,
			CrawledAt: page.CrawledAt, Depth: page.Depth,
		}
		if page.Err != nil {
			adapted.FetchError = page.Err.Error()
		}

		return adapted
	case confluence.PageUnchanged:
		return cs.reusedPage(key, page)
	default:
		return cs.fetchedPage(ctx, page)
	}
}

func (cs *CrawlSession) reusedPage(key string, page *confluence.Page) *CrawledPage {
	previous, ok := cs.previousPages[key]
	if !ok {
		return nil
	}

	content := parseOutgoingLinkRefs(previous.ContentLinks, page.Host)
	outgoing := parseOutgoingLinkRefs(previous.OutgoingLinks, page.Host)
	if cs.config.Crawl.FollowChildren {
		childRefs := fromSharedRefs(page.Links.Children)
		outgoing = dedupRefs(append(append([]store.PageRef{}, content...), childRefs...))
	}

	reused := &CrawledPage{
		ID:                  page.ID,
		Host:                page.Host,
		Title:               previous.Title,
		Markdown:            previous.StorageFormat,
		Reused:              true,
		CanonicalURL:        previous.CanonicalURL,
		SpaceKey:            previous.SpaceKey,
		OutgoingLinks:       outgoing,
		ContentLinks:        content,
		Version:             previous.Version,
		SourceURL:           previous.SourceURL,
		CrawledAt:           previous.CrawledAt,
		Depth:               page.Depth,
		AttachmentSignature: previous.AttachmentSignature,
		CreatedByID:         previous.CreatedByID,
		CreatedByName:       previous.CreatedByName,
		LastModifiedByID:    previous.LastModifiedByID,
		LastModifiedByName:  previous.LastModifiedByName,
		ParentID:            previous.ConfluenceParentID,
	}
	if !previous.CreatedAt.IsZero() {
		reused.CreatedAt = previous.CreatedAt.Format(time.RFC3339)
	}
	if !previous.LastModifiedAt.IsZero() {
		reused.LastModifiedAt = previous.LastModifiedAt.Format(time.RFC3339)
	}
	if cs.config.Attachments.Download && strings.TrimSpace(page.AttachmentSignature) != "" {
		reused.AttachmentSignature = page.AttachmentSignature
	}

	return reused
}

func (cs *CrawlSession) fetchedPage(ctx context.Context, page *confluence.Page) *CrawledPage {
	adapted := &CrawledPage{
		ID:                  page.ID,
		Host:                page.Host,
		Title:               page.Title,
		Version:             page.Version,
		SourceURL:           page.SourceURL,
		CanonicalURL:        page.CanonicalURL,
		SpaceKey:            page.SpaceKey,
		Depth:               page.Depth,
		CrawledAt:           page.CrawledAt,
		Comments:            page.Comments,
		CommentCount:        page.CommentCount,
		Attachments:         page.Attachments,
		AttachmentSignature: page.AttachmentSignature,
		CreatedAt:           page.CreatedAt,
		LastModifiedAt:      page.LastModifiedAt,
		CreatedByID:         page.AuthorID,
		CreatedByName:       page.AuthorName,
		LastModifiedByID:    page.VersionAuthorID,
		LastModifiedByName:  page.VersionAuthorName,
		ParentID:            page.ParentID,
		OutgoingLinks:       fromSharedRefs(page.Links.All()),
		ContentLinks:        contentLinks(page.Links),
	}
	for _, warning := range page.Warnings {
		switch {
		case strings.HasPrefix(warning, "comments fetch failed"):
			adapted.CommentFetchError = warning
		case strings.HasPrefix(warning, "attachments fetch failed"):
			adapted.AttachmentFetchError = warning
		}
	}

	if cs.dryRun {
		return adapted
	}

	markdown, err := convert.ToMarkdown(page.Body)
	if err != nil {
		adapted.FetchError = fmt.Sprintf("convert failed: %v", err)

		return adapted
	}
	if !hasLeadingTitleH1(markdown, adapted.Title) {
		markdown = fmt.Sprintf("# %s\n\n%s", adapted.Title, markdown)
	}
	adapted.Markdown = markdown
	cs.appendRelatedPages(ctx, adapted, page)

	return adapted
}

func (cs *CrawlSession) appendRelatedPages(ctx context.Context, adapted *CrawledPage, page *confluence.Page) {
	if len(page.MacroCQLs) == 0 {
		return
	}
	client := cs.clients.ForHost(page.Host)
	if client == nil {
		return
	}

	var buf strings.Builder
	buf.WriteString("\n\n## Related pages\n\n")
	siteBase := "https://" + page.Host
	for _, ref := range page.Links.Macro {
		title, err := client.GetPageTitleByID(ctx, int(ref.ID))
		if err != nil || title == "" {
			title = strconv.FormatInt(ref.ID, 10)
		}
		fmt.Fprintf(&buf, "- [%s](%s/wiki/pages/viewpage.action?pageId=%d)\n", title, siteBase, ref.ID)
	}
	adapted.Markdown += buf.String()
}

// contentLinks is the page's outgoing links without child pages: body, comment and macro links.
func contentLinks(set confluence.LinkSet) []store.PageRef {
	all := make([]confluence.PageRef, 0, len(set.Content)+len(set.Comments)+len(set.Macro))
	all = append(all, set.Content...)
	all = append(all, set.Comments...)
	all = append(all, set.Macro...)

	return fromSharedRefs(confluence.DedupPageRefs(all))
}

func (cs *CrawlSession) previousForShared() map[string]confluence.Previous {
	hosts := cs.clients.AllowedHosts()
	out := make(map[string]confluence.Previous, len(cs.previousPages))
	for key, record := range cs.previousPages {
		// Legacy metadata cannot separate content links from discovered children.
		if cs.config.Crawl.FollowChildren && record.ContentLinks == nil {
			continue
		}
		host := record.Host
		if host == "" {
			if idx := strings.LastIndex(key, "/"); idx > 0 {
				host = key[:idx]
			}
		}
		out[key] = confluence.Previous{
			Title:               record.Title,
			Version:             record.Version,
			AttachmentSignature: record.AttachmentSignature,
			ContentLinks:        toSharedRefs(parseOutgoingLinkRefs(record.ContentLinks, host)),
			LinkHosts:           hosts,
		}
	}

	return out
}

func statsOf(results map[string]*CrawledPage) CrawlStats {
	depthDist := make(map[int]int)
	linkCount := 0
	targets := make(map[string]struct{})
	for _, page := range results {
		depthDist[page.Depth]++
		linkCount += len(page.OutgoingLinks)
		for _, target := range page.OutgoingLinks {
			targets[target.Key()] = struct{}{}
		}
	}

	return CrawlStats{
		TotalPages:            len(results),
		TotalLinks:            linkCount,
		UniqueInternalTargets: len(targets),
		DepthDistribution:     depthDist,
	}
}

func toSharedRefs(refs []store.PageRef) []confluence.PageRef {
	out := make([]confluence.PageRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, confluence.PageRef{Host: ref.Host, ID: ref.ID})
	}

	return out
}

func fromSharedRefs(refs []confluence.PageRef) []store.PageRef {
	out := make([]store.PageRef, 0, len(refs))
	for _, ref := range refs {
		out = append(out, store.PageRef{Host: ref.Host, ID: ref.ID})
	}

	return out
}

func parseOutgoingLinkRefs(ids []string, defaultHost string) []store.PageRef {
	out := make([]store.PageRef, 0, len(ids))
	for _, raw := range ids {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		host := defaultHost
		idStr := raw
		// Host-qualified form is "host/id"; bare numeric form uses defaultHost.
		if idx := strings.LastIndex(raw, "/"); idx > 0 {
			if _, err := strconv.ParseInt(raw[idx+1:], 10, 64); err == nil {
				host = raw[:idx]
				idStr = raw[idx+1:]
			}
		}
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		out = append(out, store.PageRef{Host: host, ID: id})
	}

	return dedupRefs(out)
}

func dedupRefs(refs []store.PageRef) []store.PageRef {
	seen := make(map[string]bool, len(refs))
	out := make([]store.PageRef, 0, len(refs))
	for _, ref := range refs {
		key := ref.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ref)
	}

	return out
}

func hasLeadingTitleH1(markdown, title string) bool {
	md := strings.TrimSpace(strings.TrimPrefix(markdown, "\ufeff"))
	title = strings.TrimSpace(title)
	if md == "" || title == "" {
		return false
	}

	lines := strings.Split(md, "\n")
	if len(lines) == 0 {
		return false
	}

	first := strings.TrimSpace(lines[0])
	if !strings.HasPrefix(first, "# ") {
		return false
	}

	firstTitle := strings.TrimSpace(strings.TrimPrefix(first, "# "))

	return strings.EqualFold(firstTitle, title)
}
