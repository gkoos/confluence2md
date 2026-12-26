package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gkoos/confluence2md/internal/config"
	"github.com/gkoos/confluence2md/internal/crawl"
	"github.com/gkoos/confluence2md/internal/store"
	"github.com/gkoos/eris-connectors/confluence"
)

func TestClearDirectoryContents_RejectsUnsafePath(t *testing.T) {
	err := clearDirectoryContents(".")
	if err == nil {
		t.Fatalf("expected error for unsafe directory path")
	}
}

func TestClearDirectoryContents_CreatesMissingDirectory(t *testing.T) {
	root := t.TempDir()
	outDir := filepath.Join(root, "output")

	if err := clearDirectoryContents(outDir); err != nil {
		t.Fatalf("clearDirectoryContents returned error: %v", err)
	}

	info, err := os.Stat(outDir)
	if err != nil {
		t.Fatalf("expected output dir to exist: %v", err)
	}
	if !info.IsDir() {
		t.Fatalf("expected output path to be a directory")
	}
}

func TestClearDirectoryContents_RemovesExistingContents(t *testing.T) {
	outDir := t.TempDir()
	childDir := filepath.Join(outDir, "nested")
	childFile := filepath.Join(outDir, "page.md")
	childNestedFile := filepath.Join(childDir, "attachment.bin")

	if err := os.MkdirAll(childDir, 0755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	if err := os.WriteFile(childFile, []byte("content"), 0644); err != nil {
		t.Fatalf("write page file: %v", err)
	}
	if err := os.WriteFile(childNestedFile, []byte("attachment"), 0644); err != nil {
		t.Fatalf("write nested file: %v", err)
	}

	if err := clearDirectoryContents(outDir); err != nil {
		t.Fatalf("clearDirectoryContents returned error: %v", err)
	}

	entries, err := os.ReadDir(outDir)
	if err != nil {
		t.Fatalf("read output dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected output dir to be empty, found %d entries", len(entries))
	}
}

func TestRebuildIncomingLinks_ResetsAndRecomputesDeterministically(t *testing.T) {
	pages := map[string]store.PageRecord{
		"1": {
			ID:            "1",
			IncomingLinks: []string{"stale"},
			OutgoingLinks: []string{"3", "2"},
		},
		"2": {
			ID:            "2",
			IncomingLinks: []string{"stale"},
			OutgoingLinks: []string{"3"},
		},
		"3": {
			ID:            "3",
			IncomingLinks: []string{"stale"},
			OutgoingLinks: []string{},
		},
	}

	rebuildIncomingLinks(pages)

	if !reflect.DeepEqual(pages["1"].IncomingLinks, []string{}) {
		t.Fatalf("expected page 1 incoming links to be empty, got %#v", pages["1"].IncomingLinks)
	}
	if !reflect.DeepEqual(pages["2"].IncomingLinks, []string{"1"}) {
		t.Fatalf("expected page 2 incoming links [1], got %#v", pages["2"].IncomingLinks)
	}
	if !reflect.DeepEqual(pages["3"].IncomingLinks, []string{"1", "2"}) {
		t.Fatalf("expected page 3 incoming links [1 2], got %#v", pages["3"].IncomingLinks)
	}
}

func TestPruneMetadataToCrawledSet_RemovesUnreachableRecords(t *testing.T) {
	const host = "company1.atlassian.net"
	const otherHost = "company2.atlassian.net"

	keptKey := store.PageKey(host, 1)
	unreachableKey := store.PageKey(host, 2)
	samePageIDOtherHostKey := store.PageKey(otherHost, 1)

	pages := map[string]store.PageRecord{
		keptKey:                {ID: keptKey, Host: host},
		unreachableKey:         {ID: unreachableKey, Host: host},
		samePageIDOtherHostKey: {ID: samePageIDOtherHostKey, Host: otherHost},
	}
	results := map[string]*crawl.CrawledPage{
		keptKey: {ID: 1, Host: host},
	}

	pruneMetadataToCrawledSet(pages, results, false)

	if len(pages) != 1 {
		t.Fatalf("expected 1 page after prune, got %d", len(pages))
	}
	if _, ok := pages[keptKey]; !ok {
		t.Fatalf("expected page %q to remain", keptKey)
	}
	if _, ok := pages[unreachableKey]; ok {
		t.Fatalf("expected page %q to be removed", unreachableKey)
	}
	if _, ok := pages[samePageIDOtherHostKey]; ok {
		t.Fatalf("expected page %q (same numeric ID, different host) to be removed", samePageIDOtherHostKey)
	}
}

func TestPruneMetadataToCrawledSet_KeepsUnreachablePagesWhenDiscoveryIsIncomplete(t *testing.T) {
	const host = "company1.atlassian.net"

	keptKey := store.PageKey(host, 1)
	unreachableKey := store.PageKey(host, 2)
	deletedKey := store.PageKey(host, 3)

	pages := map[string]store.PageRecord{
		keptKey:        {ID: keptKey, Host: host},
		unreachableKey: {ID: unreachableKey, Host: host},
		deletedKey:     {ID: deletedKey, Host: host},
	}
	results := map[string]*crawl.CrawledPage{
		keptKey:    {ID: 1, Host: host},
		deletedKey: {ID: 3, Host: host, Deleted: true},
	}

	pruneMetadataToCrawledSet(pages, results, true)

	if len(pages) != 2 {
		t.Fatalf("expected 2 pages after prune, got %d", len(pages))
	}
	if _, ok := pages[unreachableKey]; !ok {
		t.Fatalf("expected unreached page %q to be kept while discovery is incomplete", unreachableKey)
	}
	if _, ok := pages[deletedKey]; ok {
		t.Fatalf("expected confirmed deletion %q to be removed anyway", deletedKey)
	}
}

func TestSortedCrawlResultsOrdersByHostThenPageID(t *testing.T) {
	results := map[string]*crawl.CrawledPage{
		"b.atlassian.net/2":  {ID: 2, Host: "b.atlassian.net"},
		"a.atlassian.net/10": {ID: 10, Host: "a.atlassian.net"},
		"a.atlassian.net/2":  {ID: 2, Host: "a.atlassian.net"},
		"a.atlassian.net/1":  {ID: 1, Host: "a.atlassian.net"},
	}

	got := make([]string, 0, len(results))
	for _, page := range sortedCrawlResults(results) {
		got = append(got, store.PageKey(page.Host, page.ID))
	}
	want := []string{"a.atlassian.net/1", "a.atlassian.net/2", "b.atlassian.net/2", "a.atlassian.net/10"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order = %v, want %v", got, want)
	}
}

func TestPruneDeletedLinksFromRetainedRecords(t *testing.T) {
	const host = "company1.atlassian.net"
	key := store.PageKey(host, 1)
	deleted := store.PageKey(host, 2)

	outgoing := []string{key, deleted}
	pages := map[string]store.PageRecord{
		key: {
			ID:            key,
			Host:          host,
			OutgoingLinks: outgoing,
			ContentLinks:  outgoing,
			BodyLinks:     outgoing,
		},
	}

	pruneDeletedLinksFromRetainedRecords(pages, map[string]struct{}{deleted: {}})

	record := pages[key]
	for name, ids := range map[string][]string{"outgoing": record.OutgoingLinks, "content": record.ContentLinks} {
		if len(ids) != 1 || ids[0] != key {
			t.Fatalf("%s links = %v, want only the kept page", name, ids)
		}
	}
	if len(record.BodyLinks) != 2 {
		t.Fatalf("body links = %v, want the cached body links kept for rediscovery", record.BodyLinks)
	}
	if len(outgoing) != 2 {
		t.Fatal("the shared slice must not be mutated")
	}
}

func TestReconcileManagedArtifacts_DeletesOldMinusNew(t *testing.T) {
	outDir := t.TempDir()

	oldPage := filepath.Join(outDir, "old_1.md")
	oldAttachment := filepath.Join(outDir, "attachments", "1_old.bin")
	keepPage := filepath.Join(outDir, "keep_2.md")
	keepAttachment := filepath.Join(outDir, "attachments", "2_keep.bin")

	if err := os.MkdirAll(filepath.Dir(oldAttachment), 0755); err != nil {
		t.Fatalf("mkdir attachments: %v", err)
	}
	for _, p := range []string{oldPage, oldAttachment, keepPage, keepAttachment} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	oldPages := map[string]store.PageRecord{
		"1": {ID: "1", LocalPath: "old_1.md", Attachments: []string{"1_old.bin"}},
		"2": {ID: "2", LocalPath: "keep_2.md", Attachments: []string{"2_keep.bin"}},
	}
	newPages := map[string]store.PageRecord{
		"2": {ID: "2", LocalPath: "keep_2.md", Attachments: []string{"2_keep.bin"}},
	}

	stats, err := reconcileManagedArtifacts(outDir, oldPages, newPages, false)
	if err != nil {
		t.Fatalf("reconcileManagedArtifacts returned error: %v", err)
	}
	if stats.Deleted != 2 {
		t.Fatalf("expected 2 deleted artifacts, got %d", stats.Deleted)
	}

	if _, err := os.Stat(oldPage); !os.IsNotExist(err) {
		t.Fatalf("expected old page file removed, stat err=%v", err)
	}
	if _, err := os.Stat(oldAttachment); !os.IsNotExist(err) {
		t.Fatalf("expected old attachment removed, stat err=%v", err)
	}
	if _, err := os.Stat(keepPage); err != nil {
		t.Fatalf("expected kept page to exist, err=%v", err)
	}
	if _, err := os.Stat(keepAttachment); err != nil {
		t.Fatalf("expected kept attachment to exist, err=%v", err)
	}
}

func TestReconcileManagedArtifacts_DeletesOldFilenameOnRenameSamePageID(t *testing.T) {
	outDir := t.TempDir()

	oldPath := filepath.Join(outDir, "old-title_123.md")
	newPath := filepath.Join(outDir, "new-title_123.md")
	if err := os.WriteFile(oldPath, []byte("old"), 0644); err != nil {
		t.Fatalf("write old page file: %v", err)
	}
	if err := os.WriteFile(newPath, []byte("new"), 0644); err != nil {
		t.Fatalf("write new page file: %v", err)
	}

	oldPages := map[string]store.PageRecord{
		"123": {ID: "123", LocalPath: "old-title_123.md"},
	}
	newPages := map[string]store.PageRecord{
		"123": {ID: "123", LocalPath: "new-title_123.md"},
	}

	stats, err := reconcileManagedArtifacts(outDir, oldPages, newPages, false)
	if err != nil {
		t.Fatalf("reconcileManagedArtifacts returned error: %v", err)
	}
	if stats.Deleted != 1 {
		t.Fatalf("expected 1 deleted artifact, got %d", stats.Deleted)
	}

	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("expected old file removed, stat err=%v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("expected new file kept, err=%v", err)
	}
}

func TestReconcileManagedArtifacts_DryRunCountsWithoutDeleting(t *testing.T) {
	outDir := t.TempDir()

	stalePage := filepath.Join(outDir, "stale_1.md")
	staleAttachment := filepath.Join(outDir, "attachments", "1_stale.bin")
	if err := os.MkdirAll(filepath.Dir(staleAttachment), 0755); err != nil {
		t.Fatalf("mkdir attachments: %v", err)
	}
	for _, p := range []string{stalePage, staleAttachment} {
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	oldPages := map[string]store.PageRecord{
		"1": {ID: "1", LocalPath: "stale_1.md", Attachments: []string{"1_stale.bin"}},
	}

	stats, err := reconcileManagedArtifacts(outDir, oldPages, map[string]store.PageRecord{}, true)
	if err != nil {
		t.Fatalf("reconcileManagedArtifacts (dry-run) returned error: %v", err)
	}
	if stats.Deleted != 2 {
		t.Fatalf("expected dry-run to count 2 stale artifacts, got %d", stats.Deleted)
	}

	for _, p := range []string{stalePage, staleAttachment} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected dry-run to leave %s in place, stat err=%v", p, err)
		}
	}
}

func TestNormalizeManagedPath_RejectsEmpty(t *testing.T) {
	if got := normalizeManagedPath("   "); got != "" {
		t.Fatalf("expected empty normalized path for whitespace input, got %q", got)
	}
}

func TestEnsureLocalPageArtifact_CreatesMissingFile(t *testing.T) {
	outDir := t.TempDir()
	record := store.PageRecord{ID: "123", LocalPath: "page_123.md"}

	created, err := ensureLocalPageArtifact(outDir, record, "# Page")
	if err != nil {
		t.Fatalf("ensureLocalPageArtifact returned error: %v", err)
	}
	if !created {
		t.Fatalf("expected helper to create missing artifact")
	}

	absPath := filepath.Join(outDir, record.LocalPath)
	data, readErr := os.ReadFile(absPath)
	if readErr != nil {
		t.Fatalf("expected created artifact to be readable: %v", readErr)
	}
	if string(data) != "# Page" {
		t.Fatalf("unexpected artifact contents: %q", string(data))
	}
}

func TestEnsureLocalPageArtifact_NoOpWhenFileExists(t *testing.T) {
	outDir := t.TempDir()
	record := store.PageRecord{ID: "123", LocalPath: "page_123.md"}
	absPath := filepath.Join(outDir, record.LocalPath)
	if err := os.WriteFile(absPath, []byte("old"), 0644); err != nil {
		t.Fatalf("seed existing file: %v", err)
	}

	created, err := ensureLocalPageArtifact(outDir, record, "new")
	if err != nil {
		t.Fatalf("ensureLocalPageArtifact returned error: %v", err)
	}
	if created {
		t.Fatalf("expected helper not to recreate existing artifact")
	}

	data, readErr := os.ReadFile(absPath)
	if readErr != nil {
		t.Fatalf("read existing file: %v", readErr)
	}
	if string(data) != "old" {
		t.Fatalf("expected existing artifact to be unchanged, got %q", string(data))
	}
}

func TestEnsureLocalPageArtifact_RejectsMissingLocalPath(t *testing.T) {
	outDir := t.TempDir()
	record := store.PageRecord{ID: "123", LocalPath: "   "}

	_, err := ensureLocalPageArtifact(outDir, record, "# Page")
	if err == nil {
		t.Fatalf("expected error for missing local path")
	}
}

func TestFinalizeRun_PartialErrorsAdvanceCompletedOnly(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}

	oldStart := time.Now().UTC().Add(-2 * time.Hour)
	oldEnd := oldStart.Add(1 * time.Minute)
	if err := w.MarkSuccessfulCheckpoint("full", oldStart, oldEnd); err != nil {
		t.Fatalf("MarkSuccessfulCheckpoint returned error: %v", err)
	}

	rc := &runContext{
		mode:               "updates",
		cfg:                &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:             w,
		crawlResults:       map[string]*crawl.CrawledPage{},
		previousCheckpoint: w.LastSuccessfulCheckpoint(),
		previousPages:      snapshotPageRecords(w.GetPages()),
	}
	metrics := &runMetrics{errorCount: 1}

	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}
	if result.checkpointAdvanced {
		t.Fatalf("expected successful checkpoint not to advance on partial errors")
	}

	completed := w.LastCompletedCheckpoint()
	if !completed.Present {
		t.Fatalf("expected completed checkpoint to be present")
	}
	if completed.Mode != "updates" {
		t.Fatalf("expected completed checkpoint mode updates, got %q", completed.Mode)
	}

	successful := w.LastSuccessfulCheckpoint()
	if !successful.Present {
		t.Fatalf("expected successful checkpoint to remain present")
	}
	if successful.Mode != "full" {
		t.Fatalf("expected successful checkpoint mode to remain full, got %q", successful.Mode)
	}
	if !successful.StartedAt.Equal(oldStart) || !successful.CompletedAt.Equal(oldEnd) {
		t.Fatalf("expected successful checkpoint tuple unchanged")
	}
}

func TestFinalizeRun_ZeroErrorsAdvanceCompletedAndSuccessful(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}

	rc := &runContext{
		mode:               "full",
		cfg:                &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:             w,
		crawlResults:       map[string]*crawl.CrawledPage{},
		previousCheckpoint: w.LastSuccessfulCheckpoint(),
		previousPages:      snapshotPageRecords(w.GetPages()),
	}
	metrics := &runMetrics{errorCount: 0}

	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}
	if !result.checkpointAdvanced {
		t.Fatalf("expected successful checkpoint to advance on zero-error run")
	}

	completed := w.LastCompletedCheckpoint()
	if !completed.Present {
		t.Fatalf("expected completed checkpoint to be present")
	}
	if completed.Mode != "full" {
		t.Fatalf("expected completed checkpoint mode full, got %q", completed.Mode)
	}

	successful := w.LastSuccessfulCheckpoint()
	if !successful.Present {
		t.Fatalf("expected successful checkpoint to be present")
	}
	if successful.Mode != "full" {
		t.Fatalf("expected successful checkpoint mode full, got %q", successful.Mode)
	}

	if _, statErr := os.Stat(filepath.Join(outDir, "index.md")); statErr != nil {
		t.Fatalf("expected index.md to be generated, stat err=%v", statErr)
	}
}

func TestFullModeDeletedPageIsRemovedFromMetadataAndManagedArtifacts(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	if err := w.AddPage("42", store.PageRecord{
		ID:            "42",
		Title:         "Deleted page",
		StorageFormat: "# Deleted page\n",
		Attachments:   []string{"42-diagram.png"},
	}); err != nil {
		t.Fatalf("AddPage returned error: %v", err)
	}
	previousPages := snapshotPageRecords(w.GetPages())
	deletedPath := previousPages["42"].LocalPath
	attachmentDir := filepath.Join(outDir, "attachments")
	if err := os.MkdirAll(attachmentDir, 0755); err != nil {
		t.Fatalf("create attachment directory: %v", err)
	}
	attachmentPath := filepath.Join(attachmentDir, "42-diagram.png")
	if err := os.WriteFile(attachmentPath, []byte("image"), 0644); err != nil {
		t.Fatalf("write attachment fixture: %v", err)
	}

	rc := &runContext{
		mode:          "full",
		cfg:           &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:        w,
		crawlResults:  map[string]*crawl.CrawledPage{"42": {ID: 42, Title: "Deleted page", Deleted: true}},
		previousPages: previousPages,
	}
	metrics := &runMetrics{}

	if err := processTraversalResults(context.Background(), rc, metrics); err != nil {
		t.Fatalf("processTraversalResults returned error: %v", err)
	}
	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}

	if _, ok := w.GetPages()["42"]; ok {
		t.Fatal("expected deleted page to be removed from metadata")
	}
	if _, statErr := os.Stat(filepath.Join(outDir, deletedPath)); !os.IsNotExist(statErr) {
		t.Fatalf("expected deleted page artifact to be removed, stat err=%v", statErr)
	}
	if _, statErr := os.Stat(attachmentPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected deleted page attachment to be removed, stat err=%v", statErr)
	}
	if result.reconcileStats.Deleted != 2 {
		t.Fatalf("expected two managed artifact deletions, got %d", result.reconcileStats.Deleted)
	}
	if !result.checkpointAdvanced {
		t.Fatal("expected deletion-only run to advance the successful checkpoint")
	}
	if metrics.deletedCount != 1 {
		t.Fatalf("expected one page detected as deleted, got %d", metrics.deletedCount)
	}
	if metrics.errorCount != 0 || metrics.successCount != 0 {
		t.Fatalf("expected deletion not to count as success or error, got success=%d errors=%d", metrics.successCount, metrics.errorCount)
	}
}

func TestDeletedPageDryRunPreviewsRemovalWithoutMutation(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	if err := w.AddPage("42", store.PageRecord{
		ID:            "42",
		Title:         "Deleted page",
		StorageFormat: "# Deleted page\n",
	}); err != nil {
		t.Fatalf("AddPage returned error: %v", err)
	}
	previousPages := snapshotPageRecords(w.GetPages())
	deletedPath := previousPages["42"].LocalPath

	rc := &runContext{
		mode:          "updates",
		dryRun:        true,
		cfg:           &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:        w,
		crawlResults:  map[string]*crawl.CrawledPage{"42": {ID: 42, Title: "Deleted page", Deleted: true}},
		previousPages: previousPages,
	}
	metrics := &runMetrics{}

	if err := processTraversalResults(context.Background(), rc, metrics); err != nil {
		t.Fatalf("processTraversalResults returned error: %v", err)
	}
	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}

	if result.reconcileStats.Deleted != 1 {
		t.Fatalf("expected one previewed artifact deletion, got %d", result.reconcileStats.Deleted)
	}
	if metrics.deletedCount != 1 {
		t.Fatalf("expected one page detected as deleted, got %d", metrics.deletedCount)
	}
	if result.checkpointAdvanced {
		t.Fatal("expected dry-run not to advance the successful checkpoint")
	}
	if _, ok := w.GetPages()["42"]; !ok {
		t.Fatal("expected dry-run to leave writer metadata unchanged")
	}
	if _, statErr := os.Stat(filepath.Join(outDir, deletedPath)); statErr != nil {
		t.Fatalf("expected dry-run to retain page artifact, stat err=%v", statErr)
	}
}

func TestFinalizeRun_DryRunSkipsWritesAndCheckpoints(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}

	oldStart := time.Now().UTC().Add(-2 * time.Hour)
	oldEnd := oldStart.Add(1 * time.Minute)
	if err := w.MarkSuccessfulCheckpoint("full", oldStart, oldEnd); err != nil {
		t.Fatalf("MarkSuccessfulCheckpoint returned error: %v", err)
	}

	rc := &runContext{
		mode:               "updates",
		dryRun:             true,
		cfg:                &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:             w,
		crawlResults:       map[string]*crawl.CrawledPage{},
		previousCheckpoint: w.LastSuccessfulCheckpoint(),
		previousPages: map[string]store.PageRecord{
			"123": {ID: "123", LocalPath: "page_123.md"},
		},
	}
	metrics := &runMetrics{errorCount: 0}

	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}
	if result.checkpointAdvanced {
		t.Fatalf("expected dry-run not to advance successful checkpoint")
	}
	if result.reconcileStats.Deleted != 1 {
		t.Fatalf("expected dry-run to preview 1 stale artifact delete, got %d", result.reconcileStats.Deleted)
	}

	completed := w.LastCompletedCheckpoint()
	if completed.Present {
		t.Fatalf("expected dry-run not to write completed checkpoint")
	}

	successful := w.LastSuccessfulCheckpoint()
	if !successful.Present {
		t.Fatalf("expected successful checkpoint to remain present")
	}
	if successful.Mode != "full" {
		t.Fatalf("expected successful checkpoint mode to remain full, got %q", successful.Mode)
	}
	if !successful.StartedAt.Equal(oldStart) || !successful.CompletedAt.Equal(oldEnd) {
		t.Fatalf("expected successful checkpoint tuple unchanged")
	}

	if _, statErr := os.Stat(filepath.Join(outDir, "index.md")); !os.IsNotExist(statErr) {
		t.Fatalf("expected dry-run not to generate index.md, stat err=%v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(outDir, "metadata.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected dry-run not to save metadata.json, stat err=%v", statErr)
	}
}

func TestWriteStartIndex_IncludesSummaryAndSeedLinks(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}

	start := time.Date(2026, 5, 23, 12, 0, 0, 0, time.UTC)
	end := start.Add(2 * time.Minute)
	if err := w.MarkCompletedCheckpoint("updates", start, end); err != nil {
		t.Fatalf("MarkCompletedCheckpoint returned error: %v", err)
	}
	if err := w.MarkSuccessfulCheckpoint("updates", start, end); err != nil {
		t.Fatalf("MarkSuccessfulCheckpoint returned error: %v", err)
	}

	w.SetSeedPageIDs([]string{"100", "999"})
	w.AddPageMetadata("100", store.PageRecord{
		ID:           "100",
		Title:        "Decision Records",
		LocalPath:    "decision-records_100.md",
		SourceURL:    "https://example/wiki/pages/viewpage.action?pageId=100",
		CanonicalURL: "https://example/wiki/pages/viewpage.action?pageId=100",
		SpaceKey:     "SFD",
		CrawledAt:    start,
	})

	if err := writeStartIndex(outDir, w); err != nil {
		t.Fatalf("writeStartIndex returned error: %v", err)
	}

	indexBytes, err := os.ReadFile(filepath.Join(outDir, "index.md"))
	if err != nil {
		t.Fatalf("read index.md: %v", err)
	}
	index := string(indexBytes)

	wants := []string{
		"# Start Here",
		"## Crawl Summary",
		"mode=updates, started=2026-05-23T12:00:00Z, completed=2026-05-23T12:02:00Z",
		"## Seed Pages",
		"- [Decision Records](decision-records_100.md) - source: <https://example/wiki/pages/viewpage.action?pageId=100>",
		"- Page 999 (not present in current crawl output)",
		"## Metadata",
		"[metadata.json](metadata.json)",
	}

	for _, want := range wants {
		if !strings.Contains(index, want) {
			t.Fatalf("expected index to contain %q, got:\n%s", want, index)
		}
	}
}

func TestRootCommand_HasDryRunFlagWithDefaultFalse(t *testing.T) {
	flag := rootCmd.Flags().Lookup("dry-run")
	if flag == nil {
		t.Fatalf("expected dry-run flag to be registered")
	}

	if flag.DefValue != "false" {
		t.Fatalf("expected dry-run default to be false, got %q", flag.DefValue)
	}
}

func TestVersionDefaultsToDev(t *testing.T) {
	if version != "dev" {
		t.Fatalf("expected default version to be %q, got %q", "dev", version)
	}
}

func TestVersionFlagPrintsVersion(t *testing.T) {
	oldOut := rootCmd.OutOrStdout()

	var buf bytes.Buffer
	rootCmd.SetOut(&buf)
	rootCmd.SetArgs([]string{"--version"})

	err := rootCmd.Execute()

	rootCmd.SetOut(oldOut)
	rootCmd.SetArgs(nil)

	if err != nil {
		t.Fatalf("expected --version to succeed, got: %v", err)
	}
	if got := strings.TrimSpace(buf.String()); got != version {
		t.Fatalf("expected --version output %q, got %q", version, got)
	}
}

func TestProcessReusedPage_DryRunSkipsArtifactMaterialization(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	w.SetSeedPageIDs([]string{"123"})

	previous := store.PageRecord{
		ID:            "123",
		Title:         "Decision Records",
		LocalPath:     "decision-records_123.md",
		OutgoingLinks: []string{"555"},
	}
	previousPages := map[string]store.PageRecord{"123": previous}

	rc := &runContext{
		dryRun:              true,
		cfg:                 &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:              w,
		previousPages:       previousPages,
		oldManagedArtifacts: managedArtifactSet(previousPages),
	}
	metrics := &runMetrics{}
	crawledPage := &crawl.CrawledPage{
		ID:            123,
		Title:         "Decision Records",
		Depth:         1,
		OutgoingLinks: []store.PageRef{{ID: 555}},
	}

	if err := processReusedPage(rc, metrics, 123, crawledPage); err != nil {
		t.Fatalf("processReusedPage returned error: %v", err)
	}

	if _, statErr := os.Stat(filepath.Join(outDir, previous.LocalPath)); !os.IsNotExist(statErr) {
		t.Fatalf("expected dry-run to skip reused-page artifact write, stat err=%v", statErr)
	}
	if got := metrics.fileAddedCount; got != 1 {
		t.Fatalf("expected dry-run to predict one added reused artifact, got %d", got)
	}
	if got := metrics.reusedCount; got != 1 {
		t.Fatalf("expected reused count 1, got %d", got)
	}
	if got := metrics.successCount; got != 1 {
		t.Fatalf("expected success count 1, got %d", got)
	}
}

func TestPruneDeletedOutgoingLinksFiltersEverySurvivingPage(t *testing.T) {
	const host = "company1.atlassian.net"
	key := func(id int64) string { return store.PageKey(host, id) }
	ref := func(id int64) store.PageRef { return store.PageRef{Host: host, ID: id} }

	crawlResults := map[string]*crawl.CrawledPage{
		key(1): {ID: 1, Host: host, Reused: true, OutgoingLinks: []store.PageRef{ref(2), ref(3), ref(2)}},
		key(2): {ID: 2, Host: host, Deleted: true, OutgoingLinks: []store.PageRef{ref(4)}},
		key(3): {ID: 3, Host: host, OutgoingLinks: []store.PageRef{ref(2), ref(4)}, ContentLinks: []store.PageRef{ref(2), ref(4)}},
		key(4): {ID: 4, Host: host},
	}

	deletedPageIDs := collectDeletedPageIDs(crawlResults)
	if _, ok := deletedPageIDs[key(2)]; !ok || len(deletedPageIDs) != 1 {
		t.Fatalf("unexpected deleted page set: %#v", deletedPageIDs)
	}

	pruneDeletedOutgoingLinks(crawlResults, deletedPageIDs)

	if got := crawlResults[key(1)].OutgoingLinks; len(got) != 1 || got[0].ID != 3 {
		t.Fatalf("unexpected reused-page outgoing links: %#v", got)
	}
	if got := crawlResults[key(3)].OutgoingLinks; len(got) != 1 || got[0].ID != 4 {
		t.Fatalf("unexpected rerendered-page outgoing links: %#v", got)
	}
	if got := crawlResults[key(3)].ContentLinks; len(got) != 1 || got[0].ID != 4 {
		t.Fatalf("unexpected rerendered-page content links: %#v", got)
	}
	if got := crawlResults[key(2)].OutgoingLinks; len(got) != 1 || got[0].ID != 4 {
		t.Fatalf("expected deleted page payload to remain untouched, got %#v", got)
	}
}

func TestProcessTraversalResultsPersistsPrunedOutgoingLinks(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	previous := store.PageRecord{ID: "1", Title: "Reused", LocalPath: "reused_1.md", OutgoingLinks: []string{"2"}}
	rc := &runContext{
		mode:          "updates",
		dryRun:        true,
		cfg:           &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:        w,
		previousPages: map[string]store.PageRecord{"1": previous},
		crawlResults: map[string]*crawl.CrawledPage{
			"1": {ID: 1, Title: "Reused", Reused: true, OutgoingLinks: []store.PageRef{{ID: 2}}},
			"2": {ID: 2, Title: "Deleted", Deleted: true},
			"3": {ID: 3, Title: "Rerendered", OutgoingLinks: []store.PageRef{{ID: 2}}},
		},
		oldManagedArtifacts: managedArtifactSet(map[string]store.PageRecord{"1": previous}),
	}
	metrics := &runMetrics{}

	if err := processTraversalResults(context.Background(), rc, metrics); err != nil {
		t.Fatalf("processTraversalResults returned error: %v", err)
	}
	for _, pageID := range []string{"1", "3"} {
		record, ok := w.GetPages()[pageID]
		if !ok {
			t.Fatalf("expected page %s metadata to be written", pageID)
		}
		if len(record.OutgoingLinks) != 0 {
			t.Fatalf("expected page %s deleted links to be pruned, got %#v", pageID, record.OutgoingLinks)
		}
	}
	if _, ok := w.GetPages()["2"]; ok {
		t.Fatal("expected deleted page metadata not to be written")
	}
}

func TestProcessTraversalResultsPersistsReusedContentLinks(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	legacy := store.PageRecord{ID: "1", Title: "Legacy", LocalPath: "legacy_1.md", OutgoingLinks: []string{"2"}}
	current := store.PageRecord{ID: "3", Title: "Current", LocalPath: "current_3.md", OutgoingLinks: []string{"2", "4"}, ContentLinks: []string{"2", "4"}}
	previousPages := map[string]store.PageRecord{"1": legacy, "3": current}
	rc := &runContext{
		mode:          "updates",
		dryRun:        true,
		cfg:           &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:        w,
		previousPages: previousPages,
		crawlResults: map[string]*crawl.CrawledPage{
			"1": {ID: 1, Title: "Legacy", Reused: true, OutgoingLinks: []store.PageRef{{ID: 2}}},
			"2": {ID: 2, Title: "Deleted", Deleted: true},
			"3": {ID: 3, Title: "Current", Reused: true, OutgoingLinks: []store.PageRef{{ID: 2}, {ID: 4}}, ContentLinks: []store.PageRef{{ID: 2}, {ID: 4}}},
			"4": {ID: 4, Title: "Target", OutgoingLinks: []store.PageRef{}},
		},
		oldManagedArtifacts: managedArtifactSet(previousPages),
	}
	metrics := &runMetrics{}

	if err := processTraversalResults(context.Background(), rc, metrics); err != nil {
		t.Fatalf("processTraversalResults returned error: %v", err)
	}
	if got := w.GetPages()["1"].ContentLinks; got != nil {
		t.Fatalf("expected legacy record to keep nil content links, got %#v", got)
	}
	if got := w.GetPages()["3"].ContentLinks; len(got) != 1 || !strings.HasSuffix(got[0], "4") {
		t.Fatalf("expected deleted content link pruned, got %#v", got)
	}
}

func TestFetchErrorResultIncrementsErrorsAndBlocksCheckpoint(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}
	rc := &runContext{
		mode:          "updates",
		cfg:           &config.Config{Output: config.OutputConfig{Dir: outDir}},
		writer:        w,
		crawlResults:  map[string]*crawl.CrawledPage{"42": {ID: 42, FetchError: "fetch failed"}},
		previousPages: map[string]store.PageRecord{},
	}
	metrics := &runMetrics{}

	if err := processTraversalResults(context.Background(), rc, metrics); err != nil {
		t.Fatalf("processTraversalResults returned error: %v", err)
	}
	if metrics.errorCount != 1 {
		t.Fatalf("expected one page error, got %d", metrics.errorCount)
	}
	result, err := finalizeRun(rc, metrics)
	if err != nil {
		t.Fatalf("finalizeRun returned error: %v", err)
	}
	if result.checkpointAdvanced {
		t.Fatal("expected fetch error to block successful checkpoint advancement")
	}
}

func TestProcessRerenderedPage_DryRunSkipsPageAndAttachmentWrites(t *testing.T) {
	outDir := t.TempDir()
	w, err := store.NewWriter(outDir)
	if err != nil {
		t.Fatalf("NewWriter returned error: %v", err)
	}

	rc := &runContext{
		dryRun: true,
		cfg: &config.Config{
			Confluence: config.ConfluenceConfig{Username: "user", Token: "token"},
			Crawl:      config.CrawlConfig{Seeds: []string{"https://example.atlassian.net/wiki/spaces/SPACE/pages/123/Title"}},
			Output:     config.OutputConfig{Dir: outDir},
			Attachments: config.AttachmentsConfig{
				Download:  true,
				MaxSizeMB: 10,
			},
			Retry: config.RetryConfig{MaxAttempts: 1, InitialBackoffMS: 1000},
		},
		writer:              w,
		oldManagedArtifacts: map[string]struct{}{},
	}
	metrics := &runMetrics{}
	crawledPage := &crawl.CrawledPage{
		ID:               123,
		Title:            "Rendering Candidate",
		Version:          2,
		SourceURL:        "https://example.atlassian.net/wiki/pages/viewpage.action?pageId=123",
		CanonicalURL:     "https://example.atlassian.net/wiki/pages/viewpage.action?pageId=123",
		SpaceKey:         "SPACE",
		Depth:            0,
		CrawledAt:        time.Now().UTC(),
		OutgoingLinks:    []store.PageRef{{ID: 456}},
		CommentCount:     1,
		Comments:         []confluence.CommentData{{ID: "c1", Body: "{\"type\":\"doc\",\"content\":[]}"}},
		Attachments:      []confluence.AttachmentData{{ID: "a1", Filename: "diagram.png", FileID: "fid-1", FileSizeBytes: 1024}},
		CreatedByID:      "u1",
		LastModifiedByID: "u2",
	}

	if err := processRerenderedPage(context.Background(), rc, metrics, 123, crawledPage); err != nil {
		t.Fatalf("processRerenderedPage returned error: %v", err)
	}

	entries, readErr := os.ReadDir(outDir)
	if readErr != nil {
		t.Fatalf("ReadDir returned error: %v", readErr)
	}
	if len(entries) != 0 {
		t.Fatalf("expected dry-run to avoid filesystem writes, found %d entries", len(entries))
	}

	if got := metrics.successCount; got != 1 {
		t.Fatalf("expected success count 1, got %d", got)
	}
	if got := metrics.rerenderedCount; got != 1 {
		t.Fatalf("expected rerendered count 1, got %d", got)
	}
	if got := metrics.attachmentsDownloaded; got != 1 {
		t.Fatalf("expected one predicted attachment download, got %d", got)
	}
	if got := metrics.fileAddedCount; got != 2 {
		t.Fatalf("expected predicted added files count 2 (page + attachment), got %d", got)
	}
}

func TestShouldPrepareOutputDirectory(t *testing.T) {
	if !shouldPrepareOutputDirectory("full", false) {
		t.Fatalf("expected full non-dry-run to prepare output directory")
	}
	if shouldPrepareOutputDirectory("full", true) {
		t.Fatalf("expected full dry-run not to prepare output directory")
	}
	if shouldPrepareOutputDirectory("updates", false) {
		t.Fatalf("expected updates mode not to prepare output directory")
	}
}
