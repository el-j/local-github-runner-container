package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/el-j/run-zero/pkg/state"
)

func TestNewPoller_DefaultInterval(t *testing.T) {
	p := NewPoller(nil, nil, nil, []string{"repo1", ""}, 0)
	if p.pollInterval != 10*time.Second {
		t.Errorf("expected 10s default interval, got %v", p.pollInterval)
	}
	if len(p.repos) != 1 {
		t.Errorf("expected 1 cleaned repo, got %d", len(p.repos))
	}
}

func TestPoller_PollOnceAndStart(t *testing.T) {
	var runsPolls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "good-repo/actions/runs") && !strings.Contains(r.URL.Path, "/jobs") {
			runsPolls.Add(1)
		}
		w.Header().Set("X-RateLimit-Remaining", "4800")
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("Content-Type", "application/json")

		if strings.Contains(r.URL.Path, "err-repo") {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error": "down"}`))
			return
		}

		if strings.Contains(r.URL.Path, "/jobs") {
			_, _ = w.Write([]byte(`{"total_count": 1, "jobs": [{"id": 999, "status": "queued", "name": "build", "created_at": "2026-10-05T09:00:00Z"}]}`))
			return
		}

		if strings.Contains(r.URL.Path, "/runs") {
			_, _ = w.Write([]byte(`{"total_count": 1, "workflow_runs": [{"id": 888, "name": "CI", "status": "queued"}]}`))
			return
		}

		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{}`))
	}))
	defer ts.Close()

	client := NewClient("test-token", ts.URL, nil)
	pm, _ := NewPriorityManager("", []string{"good-repo"}, nil)
	rec := NewReconciler(pm)
	st := state.NewState(5, "1.0.0", nil)

	poller := NewPoller(client, rec, st, []string{"good-repo"}, 10*time.Millisecond)

	err := poller.PollOnce(context.Background())
	perPoll := runsPolls.Load() // runs-endpoint requests made by one poll
	if err != nil {
		t.Fatalf("unexpected poll error: %v", err)
	}

	snap := st.GetSnapshot()
	if len(snap.QueuedJobs) != 1 {
		t.Fatalf("expected 1 queued job, got %d", len(snap.QueuedJobs))
	}
	if snap.RateLimitRemaining == nil || *snap.RateLimitRemaining != 4800 {
		t.Errorf("expected rate limit 4800, got %v", snap.RateLimitRemaining)
	}

	// Test with error repo
	pollerErr := NewPoller(client, rec, st, []string{"err-repo"}, 10*time.Millisecond)
	err = pollerErr.PollOnce(context.Background())
	if err == nil {
		t.Fatal("expected error on failing repo")
	}

	// Test Start loop with context cancel
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		poller.Start(ctx)
		close(done)
	}()

	// Wait for at least one ticker-driven poll (beyond the immediate one) rather
	// than sleeping: under -race and parallel packages a fixed sleep sometimes
	// ended before the first tick, dropping Start below 100% coverage on CI.
	// More requests than one poll makes means a second, ticker-driven poll ran
	// (Start polls once immediately), whether or not that first poll had
	// finished when `before` was read.
	before := runsPolls.Load()
	deadline := time.Now().Add(5 * time.Second)
	for runsPolls.Load() < before+perPoll+1 {
		if time.Now().After(deadline) {
			t.Fatal("poller never polled on its ticker")
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("poller failed to stop on context cancel")
	}
}

func TestPollerPollOnceCanceledContext(t *testing.T) {
	pm, _ := NewPriorityManager("", nil, nil)
	st := state.NewState(3, "v", nil)
	p := NewPoller(NewClient("", "http://127.0.0.1:1", nil), NewReconciler(pm), st, []string{"a", "b"}, time.Second)
	p.concurrency = 0
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := p.PollOnce(ctx); err != nil {
		t.Fatalf("canceled poll should finish cleanly: %v", err)
	}
}
