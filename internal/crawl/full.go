package crawl

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/gkoos/eris/connectors/confluence"
	confluencemarkdown "github.com/gkoos/eris/connectors/confluence/markdown"

	"github.com/gkoos/confluence2md/internal/config"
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
	BodyLinks            []store.PageRef // links from the page body only
	MacroLinks           []store.PageRef // macro targets the page was last rendered with
	LinkHosts            []string        // hosts the body links were extracted for
	MacroResults         map[string][]int64
	MacroFingerprint     string
	MacroCQLs            []string // contentbylabel queries of the body
	ChildrenMacro        bool     // the body lists its child pages
	CommentsFingerprint  string   // digest of the rendered comments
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

	incomplete        bool
	incompleteReasons []string
	titleCache        map[string]string
}

// NewCrawlSession creates a new BFS crawler session
func NewCrawlSession(clients *confluence.ClientSet, cfg *config.Config, seedSpaceKey string) *CrawlSession {
	return &CrawlSession{
		clients:      clients,
		config:       cfg,
		seedSpaceKey: seedSpaceKey,
		titleCache:   map[string]string{},
	}
}

// Incomplete reports that discovery did not finish, so absence proves nothing.
func (cs *CrawlSession) Incomplete() bool {
	return cs != nil && cs.incomplete
}

// IncompleteReasons names the discovery steps that did not finish.
func (cs *CrawlSession) IncompleteReasons() []string {
	if cs == nil {
		return nil
	}

	return cs.incompleteReasons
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
	if err != nil {
		return nil, err
	}
	cs.incomplete = res.Incomplete
	cs.incompleteReasons = append([]string{}, res.IncompleteReasons...)
	results := cs.adapt(ctx, res)
	cs.stats = statsOf(results)

	return results, nil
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
		if adapted := cs.adaptPage(ctx, res, key, page); adapted != nil {
			results[key] = adapted
		}
	}

	return results
}

func (cs *CrawlSession) adaptPage(ctx context.Context, res *confluence.Result, key string, page *confluence.Page) *CrawledPage {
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
		return cs.reusedPage(ctx, res, key, page)
	default:
		return cs.fetchedPage(ctx, res, page)
	}
}

func (cs *CrawlSession) reusedPage(ctx context.Context, res *confluence.Result, key string, page *confluence.Page) *CrawledPage {
	previous, ok := cs.previousPages[key]
	if !ok {
		return nil
	}

	commentWarning := warningWithPrefix(page, "comments fetch failed")
	commentOK := commentWarning == ""
	childOK := warningWithPrefix(page, "child page fetch failed") == ""

	body := parseOutgoingLinkRefs(previous.BodyLinks, page.Host)
	previousContent := parseOutgoingLinkRefs(previous.ContentLinks, page.Host)
	previousOutgoing := parseOutgoingLinkRefs(previous.OutgoingLinks, page.Host)
	previousMacro := parseOutgoingLinkRefs(previous.MacroLinks, page.Host)

	commentEdges := differenceRefs(differenceRefs(previousContent, body), previousMacro)
	macros := cs.resolveMacros(ctx, res, page, previous)
	macroEdges := macros.refs
	macroChanged := macros.fingerprint != previous.MacroFingerprint
	if commentOK {
		commentEdges = fromSharedRefs(page.Links.Comments)
	}

	content := dedupRefs(append(append(append([]store.PageRef{}, body...), commentEdges...), macroEdges...))
	children := cs.reusedChildren(previous, previousContent, previousOutgoing, page, childOK)
	outgoing := dedupRefs(append(append([]store.PageRef{}, content...), children...))

	fingerprint := previous.CommentsFingerprint
	commentCount := previous.CommentCount
	commentError := ""
	if commentOK {
		commentCount = len(page.Comments)
		fingerprint = commentsFingerprint(page.Comments)
	} else {
		commentError = commentWarning
	}
	commentsChanged := commentOK && (fingerprint != previous.CommentsFingerprint || previous.CommentsFetchError != "")
	if commentsChanged || macroChanged {
		// The comments or a dynamic macro result changed since the page was last rendered.
		return cs.rerenderPage(ctx, page, previous, body, children, macros, commentOK)
	}

	reused := &CrawledPage{
		ID:                  page.ID,
		Host:                page.Host,
		Title:               previous.Title,
		Markdown:            previous.StorageFormat,
		Reused:              true,
		CanonicalURL:        previous.CanonicalURL,
		SpaceKey:            previous.SpaceKey,
		BodyLinks:           body,
		MacroLinks:          macros.refs,
		MacroResults:        macros.results,
		MacroFingerprint:    macros.fingerprint,
		LinkHosts:           append([]string{}, cs.clients.AllowedHosts()...),
		OutgoingLinks:       outgoing,
		ContentLinks:        content,
		MacroCQLs:           page.MacroCQLs,
		ChildrenMacro:       page.ChildrenMacro,
		Version:             previous.Version,
		SourceURL:           previous.SourceURL,
		CrawledAt:           previous.CrawledAt,
		Depth:               page.Depth,
		CommentCount:        commentCount,
		CommentFetchError:   commentError,
		CommentsFingerprint: fingerprint,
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

// reusedChildren returns the child edges of an unchanged page: refreshed when the crawl listed
// them, the previous ones when a required listing failed, and none when child following is
// disabled without a children macro.
func (cs *CrawlSession) reusedChildren(previous store.PageRecord, previousContent, previousOutgoing []store.PageRef, page *confluence.Page, childOK bool) []store.PageRef {
	if !cs.config.Crawl.FollowChildren && !previous.ChildrenMacro {
		return nil
	}
	if childOK {
		return fromSharedRefs(page.Links.Children)
	}

	return previousChildRefs(previousOutgoing, previousContent)
}

// rerenderPage classifies an unchanged page whose comments or macro results changed as a
// rerender: the real run fetches the body and renders it, the dry run reports the same
// classification without writing. Comments the crawl could not refresh are fetched here, and a
// failure keeps the previous artifact for the next attempt.
func (cs *CrawlSession) rerenderPage(ctx context.Context, page *confluence.Page, previous store.PageRecord, body, children []store.PageRef, macros macroRender, commentOK bool) *CrawledPage {
	rendered := &CrawledPage{
		ID:                  page.ID,
		Host:                page.Host,
		Title:               previous.Title,
		CanonicalURL:        previous.CanonicalURL,
		SpaceKey:            previous.SpaceKey,
		BodyLinks:           body,
		MacroLinks:          macros.refs,
		MacroResults:        macros.results,
		MacroFingerprint:    macros.fingerprint,
		LinkHosts:           append([]string{}, cs.clients.AllowedHosts()...),
		MacroCQLs:           page.MacroCQLs,
		ChildrenMacro:       page.ChildrenMacro,
		Version:             previous.Version,
		SourceURL:           previous.SourceURL,
		CrawledAt:           time.Now(),
		Depth:               page.Depth,
		CommentCount:        previous.CommentCount,
		CommentsFingerprint: previous.CommentsFingerprint,
		CreatedByID:         previous.CreatedByID,
		CreatedByName:       previous.CreatedByName,
		LastModifiedByID:    previous.LastModifiedByID,
		LastModifiedByName:  previous.LastModifiedByName,
		ParentID:            previous.ConfluenceParentID,
		AttachmentSignature: previous.AttachmentSignature,
	}
	if !previous.CreatedAt.IsZero() {
		rendered.CreatedAt = previous.CreatedAt.Format(time.RFC3339)
	}
	if !previous.LastModifiedAt.IsZero() {
		rendered.LastModifiedAt = previous.LastModifiedAt.Format(time.RFC3339)
	}

	client := cs.clients.ForHost(page.Host)
	if client == nil {
		rendered.FetchError = fmt.Sprintf("no client for host %q", page.Host)

		return rendered
	}
	comments := page.Comments
	if !commentOK {
		fetchedComments, err := client.GetPageComments(ctx, page.ID)
		if err != nil {
			rendered.FetchError = fmt.Sprintf("comments fetch failed: %v", err)

			return rendered
		}
		comments = fetchedComments
	}
	rendered.setCommentLinks(comments, children)
	rendered.Comments = comments
	rendered.CommentCount = len(comments)
	rendered.CommentsFingerprint = commentsFingerprint(comments)
	if cs.config.Attachments.Download {
		attachments, err := client.GetPageAttachments(ctx, page.ID)
		if err != nil {
			if cs.dryRun {
				rendered.AttachmentFetchError = fmt.Sprintf("attachments fetch failed: %v", err)
			} else {
				rendered.FetchError = fmt.Sprintf("attachments fetch failed: %v", err)

				return rendered
			}
		} else {
			rendered.Attachments = attachments
			rendered.AttachmentSignature = confluence.ComputeAttachmentSignature(attachments)
		}
	} else {
		rendered.AttachmentSignature = ""
	}
	if cs.dryRun {
		return rendered
	}

	fetched, err := client.GetPageByID(ctx, page.ID, cs.seedSpaceKey)
	if err != nil {
		rendered.FetchError = fmt.Sprintf("fetch failed: %v", err)

		return rendered
	}
	if fetched.Version.Number != previous.Version || !strings.EqualFold(strings.TrimSpace(fetched.Title), strings.TrimSpace(previous.Title)) {
		rendered.FetchError = "page changed during refresh; retry next run"

		return rendered
	}
	markdown, err := confluencemarkdown.ToMarkdown(fetched.Body.ADF.Value)
	if err != nil {
		rendered.FetchError = fmt.Sprintf("convert failed: %v", err)

		return rendered
	}
	if !hasLeadingTitleH1(markdown, previous.Title) {
		markdown = fmt.Sprintf("# %s\n\n%s", previous.Title, markdown)
	}
	rendered.Markdown = markdown
	rendered.Markdown += macros.markdown

	return rendered
}

func (cs *CrawlSession) fetchedPage(ctx context.Context, res *confluence.Result, page *confluence.Page) *CrawledPage {
	macros := cs.resolveMacros(ctx, res, page, cs.previousPages[store.PageKey(page.Host, page.ID)])
	links := page.Links
	links.Macro = toSharedRefs(macros.refs)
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
		BodyLinks:           fromSharedRefs(page.Links.Content),
		MacroLinks:          macros.refs,
		MacroResults:        macros.results,
		MacroFingerprint:    macros.fingerprint,
		LinkHosts:           append([]string{}, page.LinkHosts...),
		OutgoingLinks:       fromSharedRefs(links.All()),
		ContentLinks:        contentLinks(links),
		MacroCQLs:           page.MacroCQLs,
		ChildrenMacro:       page.ChildrenMacro,
		CommentsFingerprint: commentsFingerprint(page.Comments),
	}
	if warning := warningWithPrefix(page, "comments fetch failed"); warning != "" {
		adapted.CommentFetchError = warning
	}
	if warning := warningWithPrefix(page, "attachments fetch failed"); warning != "" {
		adapted.AttachmentFetchError = warning
	}
	if warningWithPrefix(page, "child page fetch failed") != "" {
		// Keep the child pages the previous run recorded when the listing failed.
		if previous, ok := cs.previousPages[store.PageKey(page.Host, page.ID)]; ok && previous.ContentLinks != nil {
			previousOutgoing := parseOutgoingLinkRefs(previous.OutgoingLinks, page.Host)
			previousContent := parseOutgoingLinkRefs(previous.ContentLinks, page.Host)
			adapted.OutgoingLinks = dedupRefs(append(adapted.OutgoingLinks, previousChildRefs(previousOutgoing, previousContent)...))
		}
	}

	if cs.dryRun {
		return adapted
	}

	markdown, err := confluencemarkdown.ToMarkdown(page.Body)
	if err != nil {
		adapted.FetchError = fmt.Sprintf("convert failed: %v", err)

		return adapted
	}
	if !hasLeadingTitleH1(markdown, adapted.Title) {
		markdown = fmt.Sprintf("# %s\n\n%s", adapted.Title, markdown)
	}
	adapted.Markdown = markdown
	adapted.Markdown += macros.markdown

	return adapted
}

func (p *CrawledPage) setCommentLinks(comments []confluence.CommentData, children []store.PageRef) {
	content := append([]store.PageRef{}, p.BodyLinks...)
	for _, comment := range comments {
		refs, _ := confluence.ExtractPageIDsFromADFWithStats(comment.Body, p.Host, p.LinkHosts)
		content = append(content, fromSharedRefs(refs)...)
	}
	p.ContentLinks = dedupRefs(append(content, p.MacroLinks...))
	p.OutgoingLinks = dedupRefs(append(p.ContentLinks, children...))
}

type macroRender struct {
	refs                  []store.PageRef
	results               map[string][]int64
	markdown, fingerprint string
}

// The connector exposes only the union. Keep separate baselines for multi-query pages.
func queryMacros(ctx context.Context, page *confluence.Page, previous store.PageRecord, search func(context.Context, string) ([]int64, error)) (macroRender, []string) {
	m := macroRender{}
	if len(page.MacroCQLs) == 1 {
		m.refs = fromSharedRefs(page.Links.Macro)
		if warningWithPrefix(page, "contentbylabel query failed") != "" {
			m.refs = previousQueryRefs(page.Host, page.MacroCQLs[0], previous)
		}
		return m, nil
	}
	m.results = make(map[string][]int64)
	var failures []string
	for _, query := range page.MacroCQLs {
		ids, err := search(ctx, query)
		if err != nil {
			failures = append(failures, fmt.Sprintf("contentbylabel query on page %d of %s failed: %v", page.ID, page.Host, err))
			ids = nil
			for _, ref := range previousQueryRefs(page.Host, query, previous) {
				ids = append(ids, ref.ID)
			}
		}
		m.results[query] = ids
		for _, id := range ids {
			m.refs = append(m.refs, store.PageRef{Host: page.Host, ID: id})
		}
	}
	m.refs = dedupRefs(m.refs)
	return m, failures
}

func previousQueryRefs(host, query string, previous store.PageRecord) []store.PageRef {
	if len(previous.MacroCQLs) == 1 && previous.MacroCQLs[0] == query {
		return parseOutgoingLinkRefs(previous.MacroLinks, host)
	}
	var refs []store.PageRef
	for _, id := range previous.MacroResults[query] {
		refs = append(refs, store.PageRef{Host: host, ID: id})
	}
	return refs
}

func (cs *CrawlSession) resolveMacros(ctx context.Context, res *confluence.Result, page *confluence.Page, previous store.PageRecord) macroRender {
	if len(page.MacroCQLs) == 0 {
		return macroRender{}
	}
	client := cs.clients.ForHost(page.Host)
	m, failures := queryMacros(ctx, page, previous, client.SearchPagesByCQL)
	if len(failures) > 0 {
		cs.incomplete = true
		cs.incompleteReasons = append(cs.incompleteReasons, failures...)
	}
	m.refs = withoutDeletedPages(m.refs, res)
	var buf strings.Builder
	buf.WriteString("\n\n## Related pages\n\n")
	digest := sha256.New()
	siteBase := "https://" + page.Host
	for _, ref := range toSharedRefs(m.refs) {
		title := cs.macroTargetTitle(ctx, res, client, ref)
		_, _ = fmt.Fprintf(digest, "%d:%q\n", ref.ID, title)
		fmt.Fprintf(&buf, "- [%s](%s/wiki/pages/viewpage.action?pageId=%d)\n", title, siteBase, ref.ID)
	}
	m.markdown = buf.String()
	m.fingerprint = hex.EncodeToString(digest.Sum(nil))
	return m
}

// macroTargetTitle resolves a Related pages title from the crawl result first, then once per
// run from the API.
func (cs *CrawlSession) macroTargetTitle(ctx context.Context, res *confluence.Result, client *confluence.Client, ref confluence.PageRef) string {
	key := ref.Key()
	if target := res.Pages[key]; target != nil && target.Title != "" {
		return target.Title
	}
	if title := cs.titleCache[key]; title != "" {
		return title
	}
	if title, err := client.GetPageTitleByID(ctx, int(ref.ID)); err == nil && title != "" {
		cs.titleCache[key] = title

		return title
	}

	return strconv.FormatInt(ref.ID, 10)
}

func warningWithPrefix(page *confluence.Page, prefix string) string {
	for _, warning := range page.Warnings {
		if strings.HasPrefix(warning, prefix) {
			return warning
		}
	}

	return ""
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
		// A record without the per-source link fields, or whose body links were extracted for
		// another host scope, cannot be reused: the shared crawler takes the page's outgoing
		// body links from it.
		if record.ContentLinks == nil || record.BodyLinks == nil || record.MacroLinks == nil || record.LinkHosts == nil {
			continue
		}
		if !sameHostSet(record.LinkHosts, hosts) {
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
			ContentLinks:        toSharedRefs(parseOutgoingLinkRefs(record.BodyLinks, host)),
			MacroCQLs:           record.MacroCQLs,
			ChildrenMacro:       record.ChildrenMacro,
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

// previousChildRefs are the outgoing refs that were not content refs: the child pages the
// previous run recorded.
func previousChildRefs(outgoing, content []store.PageRef) []store.PageRef {
	return differenceRefs(outgoing, content)
}

// differenceRefs are the refs of a that are not in b, in a order.
func differenceRefs(refs, exclude []store.PageRef) []store.PageRef {
	if len(refs) == 0 {
		return nil
	}
	excluded := make(map[string]bool, len(exclude))
	for _, ref := range exclude {
		excluded[ref.Key()] = true
	}
	out := make([]store.PageRef, 0, len(refs))
	for _, ref := range refs {
		if !excluded[ref.Key()] {
			out = append(out, ref)
		}
	}

	return out
}

// sameHostSet reports whether both slices name the same set of hosts.
func sameHostSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	hosts := make(map[string]bool, len(a))
	for _, host := range a {
		hosts[host] = true
	}
	for _, host := range b {
		if !hosts[host] {
			return false
		}
	}

	return true
}

// withoutDeletedPages drops references to pages the crawl confirmed deleted: the pipeline
// removes them from the stored links anyway.
func withoutDeletedPages(refs []store.PageRef, res *confluence.Result) []store.PageRef {
	out := make([]store.PageRef, 0, len(refs))
	for _, ref := range refs {
		if target := res.Pages[ref.Key()]; target != nil && target.Status == confluence.PageDeleted {
			continue
		}
		out = append(out, ref)
	}

	return out
}

// commentsFingerprint is a digest of the comments as they are rendered.
func commentsFingerprint(comments []confluence.CommentData) string {
	if len(comments) == 0 {
		return ""
	}
	sum := sha256.Sum256([]byte(confluencemarkdown.CommentsToMarkdown(comments)))

	return hex.EncodeToString(sum[:])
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
