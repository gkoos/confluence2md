package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gkoos/confluence2md/internal/crawl"
	"github.com/gkoos/confluence2md/internal/links"
	"github.com/gkoos/confluence2md/internal/store"
)

func rebuildIncomingLinks(pagesByID map[string]store.PageRecord) {
	for pageID, record := range pagesByID {
		record.IncomingLinks = record.IncomingLinks[:0]
		pagesByID[pageID] = record
	}

	pageIDs := make([]string, 0, len(pagesByID))
	for pageID := range pagesByID {
		pageIDs = append(pageIDs, pageID)
	}
	sort.Strings(pageIDs)

	// Build reverse index: for each page, add it to incoming_links of pages it's referenced from
	for _, pageID := range pageIDs {
		record := pagesByID[pageID]
		outgoing := append([]string(nil), record.OutgoingLinks...)
		sort.Strings(outgoing)
		for _, outgoingLink := range outgoing {
			if targetRecord, exists := pagesByID[outgoingLink]; exists {
				// Add pageID to targetRecord's incoming links
				targetRecord.IncomingLinks = append(targetRecord.IncomingLinks, pageID)
				pagesByID[outgoingLink] = targetRecord
			}
		}
	}
}

func finalizeTraversalOutput(outputDir string, w *store.Writer) (links.RewriteStats, error) {
	pagesByID := w.GetPages()
	rebuildIncomingLinks(pagesByID)

	// A retained record whose file is gone is neither a rewrite source nor a target: excluding
	// it leaves links to it unchanged instead of failing the pass.
	missing := make(map[string]store.PageRecord)
	for pageID, record := range pagesByID {
		localPath := normalizeManagedPath(record.LocalPath)
		if localPath == "" {
			continue
		}
		if _, err := os.Stat(filepath.Join(outputDir, filepath.FromSlash(localPath))); err != nil {
			if !os.IsNotExist(err) {
				return links.RewriteStats{}, fmt.Errorf("stat page artifact %s: %w", localPath, err)
			}
			missing[pageID] = record
			delete(pagesByID, pageID)
		}
	}

	stats, err := links.RewriteCrawledPageLinks(outputDir, pagesByID)
	for pageID, record := range missing {
		pagesByID[pageID] = record
	}
	if err != nil {
		return stats, err
	}

	return stats, nil
}

func writeStartIndex(outputDir string, w *store.Writer) error {
	indexPath := filepath.Join(outputDir, "index.md")
	pagesByID := w.GetPages()
	seedPageIDs := w.GetSeedPageIDs()
	lastSuccessful := w.LastSuccessfulCheckpoint()
	lastCompleted := w.LastCompletedCheckpoint()

	var b strings.Builder
	b.WriteString("# Start Here\n\n")
	b.WriteString("This index highlights crawl checkpoints and configured seed pages.\n\n")
	b.WriteString("## Crawl Summary\n\n")
	b.WriteString("- Last successful crawl: ")
	b.WriteString(formatCheckpoint(lastSuccessful))
	b.WriteString("\n")
	b.WriteString("- Last completed crawl: ")
	b.WriteString(formatCheckpoint(lastCompleted))
	b.WriteString("\n\n")
	b.WriteString("## Seed Pages\n\n")

	if len(seedPageIDs) == 0 {
		b.WriteString("- No configured seed pages were recorded for this crawl.\n")
	} else {
		for _, seedID := range seedPageIDs {
			record, ok := pagesByID[seedID]
			if !ok {
				b.WriteString("- Page ")
				b.WriteString(seedID)
				b.WriteString(" (not present in current crawl output)\n")
				continue
			}

			title := strings.TrimSpace(record.Title)
			if title == "" {
				title = "Page " + seedID
			}

			localPath := normalizeManagedPath(record.LocalPath)
			if localPath == "" {
				localPath = fmt.Sprintf("%s_%s.md", strings.ToLower(strings.ReplaceAll(title, " ", "-")), store.FlattenPageKey(seedID))
			}

			b.WriteString("- [")
			b.WriteString(title)
			b.WriteString("](")
			b.WriteString(localPath)
			b.WriteString(")")
			if sourceURL := strings.TrimSpace(record.SourceURL); sourceURL != "" {
				b.WriteString(" - source: <")
				b.WriteString(sourceURL)
				b.WriteString(">")
			}
			b.WriteString("\n")
		}
	}

	b.WriteString("\n## Metadata\n\n")
	b.WriteString("- See [metadata.json](metadata.json) for full graph and diagnostic details.\n")

	if err := os.WriteFile(indexPath, []byte(b.String()), 0644); err != nil {
		return fmt.Errorf("write index.md: %w", err)
	}

	return nil
}

func formatCheckpoint(cp store.CheckpointSnapshot) string {
	if !cp.Present {
		return "not available"
	}
	return fmt.Sprintf("mode=%s, started=%s, completed=%s", cp.Mode, cp.StartedAt.UTC().Format(time.RFC3339), cp.CompletedAt.UTC().Format(time.RFC3339))
}

type artifactReconcileStats struct {
	Deleted int
}

// pruneMetadataToCrawledSet drops metadata for pages the crawl did not reach. When discovery
// was incomplete, only confirmed deletions are dropped: an unreached page may still be
// reachable through the discovery step that failed.
func pruneMetadataToCrawledSet(pages map[string]store.PageRecord, crawlResults map[string]*crawl.CrawledPage, keepUnreachable bool) {
	if len(pages) == 0 {
		return
	}
	reachable := make(map[string]struct{}, len(crawlResults))
	deleted := make(map[string]struct{})
	for _, crawledPage := range crawlResults {
		if crawledPage == nil {
			continue
		}
		key := store.PageKey(crawledPage.Host, crawledPage.ID)
		if crawledPage.Deleted {
			deleted[key] = struct{}{}
			continue
		}
		reachable[key] = struct{}{}
	}
	for pageID := range pages {
		if _, ok := reachable[pageID]; ok {
			continue
		}
		if keepUnreachable {
			if _, gone := deleted[pageID]; !gone {
				continue
			}
		}
		delete(pages, pageID)
	}
}

// pruneDeletedLinksFromRetainedRecords drops references to confirmed deletions from the
// records kept because discovery was incomplete. It never mutates the shared slices.
func pruneDeletedLinksFromRetainedRecords(pages map[string]store.PageRecord, deleted map[string]struct{}) {
	if len(deleted) == 0 {
		return
	}
	for key, record := range pages {
		record.OutgoingLinks = withoutDeletedLinkIDs(record.OutgoingLinks, deleted)
		record.ContentLinks = withoutDeletedLinkIDs(record.ContentLinks, deleted)
		pages[key] = record
	}
}

func withoutDeletedLinkIDs(ids []string, deleted map[string]struct{}) []string {
	if len(ids) == 0 {
		return ids
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if _, gone := deleted[id]; gone {
			continue
		}
		out = append(out, id)
	}
	if len(out) == len(ids) {
		return ids
	}

	return out
}

// reconcileManagedArtifacts removes artifacts recorded by a previous crawl that
// the current crawl no longer produces.
//
// In dry-run mode nothing is removed and every stale artifact is counted, which
// keeps the preview an upper bound; the real run counts only files it actually
// removed, skipping paths that are already gone from disk.
func reconcileManagedArtifacts(outputDir string, oldPages, newPages map[string]store.PageRecord, dryRun bool) (artifactReconcileStats, error) {
	stats := artifactReconcileStats{}
	oldSet := managedArtifactSet(oldPages)
	newSet := managedArtifactSet(newPages)

	for relPath := range oldSet {
		if _, keep := newSet[relPath]; keep {
			continue
		}

		if dryRun {
			stats.Deleted++
			continue
		}

		absPath := filepath.Join(outputDir, filepath.FromSlash(relPath))
		if err := os.Remove(absPath); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return stats, fmt.Errorf("delete stale artifact %s: %w", absPath, err)
		}
		stats.Deleted++
	}

	return stats, nil
}

func managedArtifactSet(pages map[string]store.PageRecord) map[string]struct{} {
	artifacts := make(map[string]struct{})
	for _, record := range pages {
		if localPath := normalizeManagedPath(record.LocalPath); localPath != "" {
			artifacts[localPath] = struct{}{}
		}
		for _, attachment := range record.Attachments {
			if filename := strings.TrimSpace(attachment); filename != "" {
				artifacts[filepath.ToSlash(filepath.Join("attachments", filename))] = struct{}{}
			}
		}
	}
	return artifacts
}

func normalizeManagedPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(path))
}
