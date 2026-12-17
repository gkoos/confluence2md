package crawl

import (
	"context"
	"testing"
	"time"

	"github.com/gkoos/confluence2md/internal/config"
)

// Run must not hold the session lock across the seed send: with a bounded queue, a producer
// blocked on queue capacity while holding the lock stalls the worker that has to take the lock
// before it can drain the queue.
func TestRunSeedEnqueueDoesNotDeadlock(t *testing.T) {
	cfg := &config.Config{
		Crawl: config.CrawlConfig{
			MaxDepth:     1,
			Concurrency:  1,
			RateLimitRPM: 60000,
			QueueSize:    1,
		},
	}
	cs := NewCrawlSession(nil, cfg, "")
	if err := cs.SetNodeHandler(func(ctx context.Context, host string, pageID int64, depth int) *NodeHandlerResult {
		return &NodeHandlerResult{Page: &CrawledPage{ID: pageID, Host: host, Depth: depth, Title: "seed"}}
	}); err != nil {
		t.Fatalf("SetNodeHandler: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, err := cs.Run(context.Background(), testSeeds(1, 2, 3))
		done <- err
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not finish: the seed enqueue is blocked while holding the session lock")
	}
}
