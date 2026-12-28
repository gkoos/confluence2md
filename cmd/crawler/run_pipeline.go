package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gkoos/confluence2md/internal/config"
	"github.com/gkoos/confluence2md/internal/crawl"
	"github.com/gkoos/confluence2md/internal/events"
	"github.com/gkoos/confluence2md/internal/links"
	"github.com/gkoos/confluence2md/internal/store"
	confluenceclient "github.com/gkoos/eris/connectors/confluence"
	confluencemarkdown "github.com/gkoos/eris/connectors/confluence/markdown"
)

type runContext struct {
	mode                string
	dryRun              bool
	cfg                 *config.Config
	clients             *confluenceclient.ClientSet
	writer              *store.Writer
	crawler             *crawl.CrawlSession
	seeds               []store.PageRef
	spaceKey            string
	crawlResults        map[string]*crawl.CrawledPage
	previousCheckpoint  store.CheckpointSnapshot
	previousPages       map[string]store.PageRecord
	oldManagedArtifacts map[string]struct{}
}

func (rc *runContext) clientFor(host string) *confluenceclient.Client {
	return rc.clients.ForHost(host)
}

type runMetrics struct {
	successCount          int
	errorCount            int
	pagesWithComments     int
	totalCommentsFetched  int
	commentFetchFailures  int
	reusedCount           int
	rerenderedCount       int
	deletedCount          int
	fileAddedCount        int
	fileUpdatedCount      int
	attachmentsDownloaded int
	attachmentsReused     int
}

type runFinalizeResult struct {
	rewriteStats       links.RewriteStats
	reconcileStats     artifactReconcileStats
	checkpointAdvanced bool
}

func bootstrapRun(ctx context.Context, mode, cfgFile string, dryRun bool) (*runContext, error) {
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return nil, withExitCode(exitConfig, fmt.Errorf("config error: %w", err))
	}

	if mode != "full" && mode != "updates" {
		return nil, withExitCode(exitConfig, fmt.Errorf("--mode must be 'full' or 'updates'"))
	}

	printConfigSummary(cfg)

	auth, err := resolveConfluenceAuth(ctx, cfg)
	if err != nil {
		return nil, err
	}
	printCredentialStyles(auth)
	clients := auth.Clients()

	// Extract and validate seeds BEFORE clearing output directory.
	// This ensures that a bad seed doesn't destroy existing output.
	seeds, err := extractSeedPageRefs(ctx, clients, cfg.Crawl.Seeds)
	if err != nil {
		return nil, fmt.Errorf("extract seed page IDs: %w", err)
	}

	// An interrupt must not reach the destructive step below.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	// Now safe to clear output directory (seeds validated).
	if shouldPrepareOutputDirectory(mode, dryRun) {
		if err := clearDirectoryContents(cfg.Output.Dir); err != nil {
			return nil, fmt.Errorf("prepare output directory for full crawl: %w", err)
		}
	}

	writer, err := store.NewWriter(cfg.Output.Dir)
	if err != nil {
		return nil, fmt.Errorf("initialize output writer: %w", err)
	}

	previousPages := snapshotPageRecords(writer.GetPages())
	rc := &runContext{
		mode:                mode,
		dryRun:              dryRun,
		cfg:                 cfg,
		clients:             clients,
		writer:              writer,
		seeds:               seeds,
		previousCheckpoint:  writer.LastSuccessfulCheckpoint(),
		previousPages:       previousPages,
		oldManagedArtifacts: managedArtifactSet(previousPages),
	}
	rc.writer.SetSeedPageIDs(pageRefsToStringIDs(rc.seeds))

	fmt.Printf("\nStarting BFS crawl: %d seed(s), max depth %d, concurrency %d, rate %d rpm\n",
		len(rc.seeds), cfg.Crawl.MaxDepth, cfg.Crawl.Concurrency, cfg.Crawl.RateLimitRPM)
	fmt.Printf("  [Dx] fetched/visited  page-id — title  (+N links, queue:M)\n\n")

	for _, seed := range cfg.Crawl.Seeds {
		if s := extractSpaceKeyFromSeed(seed); s != "" {
			rc.spaceKey = s
			break
		}
	}

	rc.crawler = crawl.NewCrawlSession(clients, cfg, rc.spaceKey)
	rc.crawler.SetDryRun(dryRun)
	if rc.mode == "updates" {
		rc.crawler.EnableUpdatesMode(rc.previousPages)
	}

	return rc, nil
}

func shouldPrepareOutputDirectory(mode string, dryRun bool) bool {
	return mode == "full" && !dryRun
}

func executeTraversal(ctx context.Context, rc *runContext) error {
	crawlResults, err := rc.crawler.Run(ctx, rc.seeds)
	if err != nil {
		return fmt.Errorf("crawl failed: %w", err)
	}
	rc.crawlResults = crawlResults

	if rc.crawler.Incomplete() {
		fmt.Printf("\nWARN: discovery is incomplete; pages not reached in this run are kept\n")
		for _, reason := range rc.crawler.IncompleteReasons() {
			fmt.Printf("  - %s\n", reason)
		}
		events.Emit("warning", map[string]any{"message": "crawl discovery is incomplete", "reasons": rc.crawler.IncompleteReasons()})
	}

	if rc.dryRun {
		fmt.Printf("\nProcessing %d crawled pages (dry-run, no writes)...\n", len(crawlResults))
	} else {
		fmt.Printf("\nProcessing and writing %d crawled pages...\n", len(crawlResults))
	}
	return nil
}

func processTraversalResults(ctx context.Context, rc *runContext, metrics *runMetrics) error {
	deletedPageIDs := collectDeletedPageIDs(rc.crawlResults)
	pruneDeletedOutgoingLinks(rc.crawlResults, deletedPageIDs)

	for _, crawledPage := range sortedCrawlResults(rc.crawlResults) {
		// Stop before writing more pages once cancelled; the rest would only fail.
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("processing stopped: %w", err)
		}

		pageID := crawledPage.ID
		if crawledPage.Deleted {
			metrics.deletedCount++
			logPageWithLevel("INFO", crawledPage.Host, pageID, "%s (deleted)", crawledPage.Title)
			continue
		}
		if rc.mode == "updates" && crawledPage.Reused {
			if err := processReusedPage(rc, metrics, pageID, crawledPage); err != nil {
				metrics.errorCount++
				continue
			}
			continue
		}

		if err := processRerenderedPage(ctx, rc, metrics, pageID, crawledPage); err != nil {
			metrics.errorCount++
		}
	}

	return nil
}

// sortedCrawlResults is the crawl result in a deterministic order: page ID, then host.
func sortedCrawlResults(results map[string]*crawl.CrawledPage) []*crawl.CrawledPage {
	keys := make([]string, 0, len(results))
	for key := range results {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		left, right := results[keys[i]], results[keys[j]]
		if left == nil || right == nil {
			return keys[i] < keys[j]
		}
		if left.ID != right.ID {
			return left.ID < right.ID
		}
		if left.Host != right.Host {
			return left.Host < right.Host
		}

		return keys[i] < keys[j]
	})

	pages := make([]*crawl.CrawledPage, 0, len(keys))
	for _, key := range keys {
		if page := results[key]; page != nil {
			pages = append(pages, page)
		}
	}

	return pages
}

func collectDeletedPageIDs(crawlResults map[string]*crawl.CrawledPage) map[string]struct{} {
	deletedPageIDs := make(map[string]struct{})
	for _, crawledPage := range crawlResults {
		if crawledPage != nil && crawledPage.Deleted {
			deletedPageIDs[store.PageKey(crawledPage.Host, crawledPage.ID)] = struct{}{}
		}
	}
	return deletedPageIDs
}

func pruneDeletedOutgoingLinks(crawlResults map[string]*crawl.CrawledPage, deletedPageIDs map[string]struct{}) {
	if len(deletedPageIDs) == 0 {
		return
	}
	for _, crawledPage := range crawlResults {
		if crawledPage == nil || crawledPage.Deleted {
			continue
		}
		crawledPage.OutgoingLinks = withoutDeletedRefs(crawledPage.OutgoingLinks, deletedPageIDs)
		crawledPage.ContentLinks = withoutDeletedRefs(crawledPage.ContentLinks, deletedPageIDs)
	}
}

func withoutDeletedRefs(refs []store.PageRef, deletedPageIDs map[string]struct{}) []store.PageRef {
	if len(refs) == 0 {
		return refs
	}
	filtered := refs[:0]
	for _, target := range refs {
		if _, deleted := deletedPageIDs[target.Key()]; !deleted {
			filtered = append(filtered, target)
		}
	}
	return filtered
}

func processReusedPage(rc *runContext, metrics *runMetrics, pageID int64, crawledPage *crawl.CrawledPage) error {
	pageIDStr := store.PageKey(crawledPage.Host, pageID)
	previous, ok := rc.previousPages[pageIDStr]
	if !ok {
		logPageWithLevel("ERR", crawledPage.Host, pageID, "reused page missing from previous metadata")
		return fmt.Errorf("reused page missing from previous metadata")
	}
	if rc.dryRun {
		if reusedPageArtifactMissing(rc.cfg.Output.Dir, previous) {
			metrics.fileAddedCount++
		}
	} else {
		materializedMarkdown := store.ComposeMarkdownWithFrontMatter(pageIDStr, previous, rc.writer.GetSeedPageIDs(), crawledPage.Markdown)
		materialized, materializeErr := ensureLocalPageArtifact(rc.cfg.Output.Dir, previous, materializedMarkdown)
		if materializeErr != nil {
			logPageWithLevel("ERR", crawledPage.Host, pageID, "reused page artifact check failed: %v", materializeErr)
			return materializeErr
		}
		if materialized {
			metrics.fileAddedCount++
		}
	}

	record := previous
	record.Depth = crawledPage.Depth
	record.Host = crawledPage.Host
	record.OutgoingLinks = pageRefsToStringIDs(crawledPage.OutgoingLinks)
	if previous.ContentLinks != nil {
		// Keep nil for older metadata so the next run still knows it lacks content links.
		record.ContentLinks = pageRefsToStringIDs(crawledPage.ContentLinks)
	}
	record.BodyLinks = pageRefsToStringIDs(crawledPage.BodyLinks)
	record.MacroLinks = pageRefsToStringIDs(crawledPage.MacroLinks)
	record.LinkHosts = crawledPage.LinkHosts
	record.MacroResults = crawledPage.MacroResults
	record.MacroFingerprint = crawledPage.MacroFingerprint
	record.MacroCQLs = crawledPage.MacroCQLs
	record.ChildrenMacro = crawledPage.ChildrenMacro
	record.CommentsFingerprint = crawledPage.CommentsFingerprint
	record.IncomingLinks = []string{}
	record.CommentCount = crawledPage.CommentCount
	record.CommentsFetchError = crawledPage.CommentFetchError
	record.CommentsLastFetched = time.Now().UTC()
	if crawledPage.CommentFetchError != "" {
		logPageWithLevel("WARN", crawledPage.Host, pageID, "%s", crawledPage.CommentFetchError)
		metrics.commentFetchFailures++
	} else {
		metrics.totalCommentsFetched += crawledPage.CommentCount
	}
	if strings.TrimSpace(crawledPage.AttachmentSignature) != "" {
		record.AttachmentSignature = crawledPage.AttachmentSignature
	}

	rc.writer.AddPageMetadata(pageIDStr, record)
	if rc.dryRun {
		logPageWithLevel("OK", crawledPage.Host, pageID, "%s (reused, dry-run)", record.Title)
	} else {
		logPageWithLevel("OK", crawledPage.Host, pageID, "%s (reused)", record.Title)
	}
	metrics.successCount++
	metrics.reusedCount++
	for _, filename := range record.Attachments {
		if strings.TrimSpace(filename) == "" {
			continue
		}
		attachmentPath := filepath.Join(rc.cfg.Output.Dir, "attachments", filename)
		if _, statErr := os.Stat(attachmentPath); statErr == nil {
			metrics.attachmentsReused++
		}
	}

	return nil
}

func processRerenderedPage(ctx context.Context, rc *runContext, metrics *runMetrics, pageID int64, crawledPage *crawl.CrawledPage) error {
	if crawledPage.FetchError != "" {
		logPageWithLevel("ERR", crawledPage.Host, pageID, "%s", crawledPage.FetchError)
		return fmt.Errorf("fetch error")
	}

	pageIDStr := store.PageKey(crawledPage.Host, pageID)
	markdown := crawledPage.Markdown

	if !rc.dryRun {
		var err error
		markdown, err = absolutizeConfluenceLinks(markdown, "https://"+crawledPage.Host)
		if err != nil {
			logPageWithLevel("ERR", crawledPage.Host, pageID, "absolutize links failed: %v", err)
			return err
		}

		markdown, err = enrichURLOnlyLinkLabels(ctx, markdown, rc.clientFor(crawledPage.Host))
		if err != nil {
			logPageWithLevel("WARN", crawledPage.Host, pageID, "enrich links failed: %v", err)
		}
	}

	if crawledPage.CommentFetchError != "" {
		logPageWithLevel("WARN", crawledPage.Host, pageID, "%s", crawledPage.CommentFetchError)
		metrics.commentFetchFailures++
	}

	var savedAttachments []string
	if rc.cfg.Attachments.Download && len(crawledPage.Attachments) > 0 {
		if crawledPage.AttachmentFetchError != "" {
			logPageWithLevel("WARN", crawledPage.Host, pageID, "%s", crawledPage.AttachmentFetchError)
		}
		previous, hasPrevious := rc.previousPages[pageIDStr]
		preview := previewPageAttachments(pageIDStr, crawledPage.Attachments, rc.cfg.Attachments.MaxSizeMB)
		reuseAttachments := hasPrevious &&
			previous.AttachmentSignature == crawledPage.AttachmentSignature &&
			previewSaved(preview, previous.Attachments) &&
			attachmentsPresent(rc.cfg.Output.Dir, previous.Attachments)
		var results []store.AttachmentResult
		switch {
		case reuseAttachments:
			results = preview
		case rc.dryRun:
			results = preview
		default:
			results = store.DownloadPageAttachments(ctx, rc.cfg.Output.Dir, pageIDStr, crawledPage.Attachments, rc.cfg.Attachments.MaxSizeMB, rc.clientFor(crawledPage.Host))
		}
		for _, r := range results {
			if r.Error != nil {
				logPageAttachmentWarning(crawledPage.Host, pageID, r.Error)
			} else if r.Filename != "" {
				savedAttachments = append(savedAttachments, r.Filename)
				if reuseAttachments {
					metrics.attachmentsReused++
					continue
				}
				metrics.attachmentsDownloaded++
				artifactPath := filepath.ToSlash(filepath.Join("attachments", r.Filename))
				recordManagedArtifact(metrics, rc.oldManagedArtifacts, artifactPath)
			}
		}
		if !rc.dryRun {
			markdown = rewriteAttachmentLinks(markdown, results)
		}
	}

	if crawledPage.CommentCount > 0 {
		metrics.pagesWithComments++
		metrics.totalCommentsFetched += crawledPage.CommentCount
	}

	if !rc.dryRun {
		commentsMD := confluencemarkdown.CommentsToMarkdown(crawledPage.Comments)
		if commentsMD != "" {
			absolute, err := absolutizeConfluenceLinks(commentsMD, "https://"+crawledPage.Host)
			if err != nil {
				logPageWithLevel("WARN", crawledPage.Host, pageID, "absolutize comment links failed: %v", err)
			} else {
				commentsMD = absolute
			}
			markdown = strings.TrimRight(markdown, "\n") + "\n\n" + commentsMD + "\n"
		}
	}

	record := store.PageRecord{
		ID:                  pageIDStr,
		Title:               crawledPage.Title,
		Version:             crawledPage.Version,
		CrawledAt:           crawledPage.CrawledAt,
		CommentCount:        crawledPage.CommentCount,
		CommentsLastFetched: crawledPage.CrawledAt,
		CommentsFetchError:  crawledPage.CommentFetchError,
		SourceURL:           crawledPage.SourceURL,
		CanonicalURL:        crawledPage.CanonicalURL,
		SpaceKey:            crawledPage.SpaceKey,
		Depth:               crawledPage.Depth,
		OutgoingLinks:       pageRefsToStringIDs(crawledPage.OutgoingLinks),
		ContentLinks:        pageRefsToStringIDs(crawledPage.ContentLinks),
		BodyLinks:           pageRefsToStringIDs(crawledPage.BodyLinks),
		MacroLinks:          pageRefsToStringIDs(crawledPage.MacroLinks),
		LinkHosts:           crawledPage.LinkHosts,
		MacroResults:        crawledPage.MacroResults,
		MacroFingerprint:    crawledPage.MacroFingerprint,
		MacroCQLs:           crawledPage.MacroCQLs,
		ChildrenMacro:       crawledPage.ChildrenMacro,
		CommentsFingerprint: crawledPage.CommentsFingerprint,
		IncomingLinks:       []string{},
		Attachments:         savedAttachments,
		AttachmentSignature: crawledPage.AttachmentSignature,
		StorageFormat:       markdown,
		CreatedByID:         crawledPage.CreatedByID,
		CreatedByName:       crawledPage.CreatedByName,
		LastModifiedByID:    crawledPage.LastModifiedByID,
		LastModifiedByName:  crawledPage.LastModifiedByName,
	}
	record.Host = crawledPage.Host

	// Parse temporal metadata
	if crawledPage.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339, crawledPage.CreatedAt); err == nil {
			record.CreatedAt = t
		}
	}
	if crawledPage.LastModifiedAt != "" {
		if t, err := time.Parse(time.RFC3339, crawledPage.LastModifiedAt); err == nil {
			record.LastModifiedAt = t
		}
	}
	if crawledPage.ParentID != nil {
		record.ConfluenceParentID = crawledPage.ParentID
	}

	if rc.dryRun {
		rc.writer.AddPageMetadata(pageIDStr, record)
	} else {
		if err := rc.writer.AddPage(pageIDStr, record); err != nil {
			logPageWithLevel("ERR", crawledPage.Host, pageID, "write failed: %v", err)
			return err
		}
	}

	storedRecord, ok := rc.writer.GetPages()[pageIDStr]
	if ok {
		artifactPath := normalizeManagedPath(storedRecord.LocalPath)
		recordManagedArtifact(metrics, rc.oldManagedArtifacts, artifactPath)
	}
	metrics.rerenderedCount++

	if rc.dryRun {
		logPageWithLevel("OK", crawledPage.Host, pageID, "%s (dry-run)", crawledPage.Title)
	} else {
		logPageWithLevel("OK", crawledPage.Host, pageID, "%s", crawledPage.Title)
	}
	metrics.successCount++
	return nil
}

// previewSaved reports whether every attachment the preview would save was saved by the
// previous run.
func previewSaved(preview []store.AttachmentResult, saved []string) bool {
	savedSet := make(map[string]bool, len(saved))
	for _, filename := range saved {
		savedSet[strings.TrimSpace(filename)] = true
	}
	for _, result := range preview {
		if result.Error != nil || result.Filename == "" {
			continue
		}
		if !savedSet[result.Filename] {
			return false
		}
	}

	return true
}

// attachmentsPresent reports whether every recorded attachment file still exists.
func attachmentsPresent(outputDir string, filenames []string) bool {
	if len(filenames) == 0 {
		return false
	}
	for _, filename := range filenames {
		filename = strings.TrimSpace(filename)
		if filename == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(outputDir, "attachments", filename)); err != nil {
			return false
		}
	}

	return true
}

func reusedPageArtifactMissing(outputDir string, record store.PageRecord) bool {
	localPath := strings.TrimSpace(record.LocalPath)
	if localPath == "" {
		return true
	}

	absPath := filepath.Join(outputDir, filepath.FromSlash(localPath))
	if _, err := os.Stat(absPath); os.IsNotExist(err) {
		return true
	}

	return false
}

func previewPageAttachments(pageID string, attachments []confluenceclient.AttachmentData, maxSizeMB int) []store.AttachmentResult {
	if len(attachments) == 0 {
		return nil
	}

	maxBytes := int64(maxSizeMB) * 1024 * 1024
	results := make([]store.AttachmentResult, 0, len(attachments))
	for _, a := range attachments {
		result, savedFilename := store.ClassifyAttachment(pageID, a, maxBytes)
		if savedFilename == "" {
			results = append(results, result)
			continue
		}

		result.Filename = savedFilename
		result.FileID = a.FileID
		results = append(results, result)
	}

	return results
}

func logPageWithLevel(level, host string, pageID int64, messageFormat string, args ...any) {
	params := append([]any{level, pageID}, args...)
	fmt.Printf("  [%s] Page %d: "+messageFormat+"\n", params...)

	event := "page_processed"
	if level == "WARN" {
		event = "warning"
	}
	events.Emit(event, map[string]any{"level": level, "host": host, "page_id": pageID, "message": fmt.Sprintf(messageFormat, args...)})
}

func logPageAttachmentWarning(host string, pageID int64, err error) {
	fmt.Printf("  [WARN] Page %d attachment: %v\n", pageID, err)
	events.Emit("warning", map[string]any{"host": host, "page_id": pageID, "message": fmt.Sprintf("attachment: %v", err)})
}

func finalizeRun(rc *runContext, metrics *runMetrics) (*runFinalizeResult, error) {
	incomplete := rc.crawler.Incomplete()
	deletedPageIDs := collectDeletedPageIDs(rc.crawlResults)

	if rc.dryRun {
		pagesPreview := snapshotPageRecords(rc.writer.GetPages())
		pruneMetadataToCrawledSet(pagesPreview, rc.crawlResults, incomplete)
		if incomplete {
			pruneDeletedLinksFromRetainedRecords(pagesPreview, deletedPageIDs)
		}
		rebuildIncomingLinks(pagesPreview)

		reconcileStats, err := reconcileManagedArtifacts(rc.cfg.Output.Dir, rc.previousPages, pagesPreview, true)
		if err != nil {
			return nil, fmt.Errorf("preview managed artifact reconcile: %w", err)
		}
		return &runFinalizeResult{
			rewriteStats:       links.RewriteStats{},
			reconcileStats:     reconcileStats,
			checkpointAdvanced: false,
		}, nil
	}

	pruneMetadataToCrawledSet(rc.writer.GetPages(), rc.crawlResults, incomplete)
	if incomplete {
		pruneDeletedLinksFromRetainedRecords(rc.writer.GetPages(), deletedPageIDs)
	}

	rewriteStats, err := finalizeTraversalOutput(rc.cfg.Output.Dir, rc.writer)
	if err != nil {
		return nil, fmt.Errorf("finalize traversal output: %w", err)
	}

	reconcileStats, err := reconcileManagedArtifacts(rc.cfg.Output.Dir, rc.previousPages, rc.writer.GetPages(), false)
	if err != nil {
		return nil, fmt.Errorf("reconcile managed artifacts: %w", err)
	}

	checkpointCompletedAt := time.Now().UTC()
	if err := rc.writer.MarkCompletedCheckpoint(rc.mode, rc.writer.CrawlStartedAt(), checkpointCompletedAt); err != nil {
		return nil, fmt.Errorf("set completed crawl checkpoint: %w", err)
	}

	successfulAdvanced := false
	if metrics.errorCount == 0 && !incomplete {
		if err := rc.writer.MarkSuccessfulCheckpoint(rc.mode, rc.writer.CrawlStartedAt(), checkpointCompletedAt); err != nil {
			return nil, fmt.Errorf("set successful crawl checkpoint: %w", err)
		}
		successfulAdvanced = !rc.previousCheckpoint.Present ||
			rc.previousCheckpoint.Mode != rc.mode ||
			!rc.previousCheckpoint.StartedAt.Equal(rc.writer.CrawlStartedAt()) ||
			!rc.previousCheckpoint.CompletedAt.Equal(checkpointCompletedAt)
	}

	if err := rc.writer.SaveMetadata(); err != nil {
		return nil, fmt.Errorf("save metadata: %w", err)
	}

	if err := writeStartIndex(rc.cfg.Output.Dir, rc.writer); err != nil {
		return nil, fmt.Errorf("write start index: %w", err)
	}

	return &runFinalizeResult{
		rewriteStats:       rewriteStats,
		reconcileStats:     reconcileStats,
		checkpointAdvanced: successfulAdvanced,
	}, nil
}

func printRunSummary(rc *runContext, metrics *runMetrics, finalizeResult *runFinalizeResult, elapsed time.Duration) {
	stats := rc.crawler.Stats()
	events.Emit("run_finished", map[string]any{
		"mode":                rc.mode,
		"dry_run":             rc.dryRun,
		"pages_crawled":       stats.TotalPages,
		"pages_ok":            metrics.successCount,
		"pages_failed":        metrics.errorCount,
		"pages_deleted":       metrics.deletedCount,
		"pages_reused":        metrics.reusedCount,
		"pages_rerendered":    metrics.rerenderedCount,
		"files_deleted":       finalizeResult.reconcileStats.Deleted,
		"checkpoint_advanced": finalizeResult.checkpointAdvanced,
		"output_dir":          rc.cfg.Output.Dir,
		"elapsed_ms":          elapsed.Milliseconds(),
	})
	fmt.Printf("\n=== Crawl Complete ===\n")
	if rc.dryRun {
		fmt.Printf("Mode: %s (dry-run)\n", rc.mode)
		fmt.Printf("Dry-run: no output artifacts, metadata, or checkpoints were written\n")
	} else {
		fmt.Printf("Mode: %s\n", rc.mode)
	}
	fmt.Printf("Total pages crawled: %d\n", stats.TotalPages)
	for depth := 0; depth <= rc.cfg.Crawl.MaxDepth; depth++ {
		if count, exists := stats.DepthDistribution[depth]; exists && count > 0 {
			fmt.Printf("  Depth %d: %d pages\n", depth, count)
		}
	}
	if rc.dryRun {
		fmt.Printf("Pages processed successfully (predicted): %d\n", metrics.successCount)
	} else {
		fmt.Printf("Pages written successfully: %d\n", metrics.successCount)
	}
	fmt.Printf("Pages with errors: %d\n", metrics.errorCount)
	fmt.Printf("Pages detected as deleted: %d\n", metrics.deletedCount)
	fmt.Printf("Internal crawl links discovered (edge count): %d\n", stats.TotalLinks)
	fmt.Printf("Unique internal target pages linked: %d\n", stats.UniqueInternalTargets)
	if rc.dryRun {
		fmt.Printf("Link rewrite pass: skipped (dry-run)\n")
	} else {
		fmt.Printf("Pages with rewritten links: %d/%d\n", finalizeResult.rewriteStats.PagesUpdated, finalizeResult.rewriteStats.PagesProcessed)
		fmt.Printf("Markdown links rewritten to local paths: %d/%d\n", finalizeResult.rewriteStats.LinksRewritten, finalizeResult.rewriteStats.LinksSeen)
	}
	fmt.Printf("Pages with comments appended: %d\n", metrics.pagesWithComments)
	fmt.Printf("Total comments fetched: %d\n", metrics.totalCommentsFetched)
	fmt.Printf("Pages with comment fetch warnings: %d\n", metrics.commentFetchFailures)
	if rc.mode == "updates" {
		reachablePages := len(rc.crawlResults) - metrics.deletedCount
		renderCandidates := metrics.rerenderedCount + metrics.reusedCount
		rerenderSavedCount := metrics.reusedCount
		rerenderSavedPercent := 0.0
		if renderCandidates > 0 {
			rerenderSavedPercent = (float64(rerenderSavedCount) / float64(renderCandidates)) * 100
		}

		fmt.Printf("Reachable pages: %d\n", reachablePages)
		fmt.Printf("Pages re-rendered: %d\n", metrics.rerenderedCount)
		fmt.Printf("Pages reused without full re-processing: %d\n", metrics.reusedCount)
		fmt.Printf("Re-render saves: %d (%.1f%%)\n", rerenderSavedCount, rerenderSavedPercent)
		if rc.dryRun {
			fmt.Printf("Managed files that would be added/updated/deleted: %d/%d/%d\n", metrics.fileAddedCount, metrics.fileUpdatedCount, finalizeResult.reconcileStats.Deleted)
		} else {
			fmt.Printf("Managed files added/updated/deleted: %d/%d/%d\n", metrics.fileAddedCount, metrics.fileUpdatedCount, finalizeResult.reconcileStats.Deleted)
		}
		fmt.Printf("Attachments downloaded/reused: %d/%d\n", metrics.attachmentsDownloaded, metrics.attachmentsReused)
		if rc.dryRun {
			fmt.Printf("Output commit status: dry-run (no writes)\n")
			fmt.Printf("Checkpoint advanced: no (dry-run suppresses checkpoint writes)\n")
		} else {
			fmt.Printf("Output commit status: direct-write (non-transactional)\n")
			if finalizeResult.checkpointAdvanced {
				fmt.Printf("Checkpoint advanced: yes\n")
			} else {
				fmt.Printf("Checkpoint advanced: no\n")
			}
		}
	}
	if rc.dryRun {
		fmt.Printf("Managed artifacts that would be deleted as stale: %d\n", finalizeResult.reconcileStats.Deleted)
	} else {
		fmt.Printf("Managed artifacts deleted as stale: %d\n", finalizeResult.reconcileStats.Deleted)
	}
	fmt.Printf("Output directory: %s\n", rc.cfg.Output.Dir)
	fmt.Printf("Total time: %s\n", elapsed.Round(time.Second))
}
