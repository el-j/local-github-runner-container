package reaper

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/el-j/run-zero/pkg/driver"
	"github.com/el-j/run-zero/pkg/state"
)

type mockDriver struct {
	driver.RunnerDriver
	stopped  []string
	stopFunc func(string) error
}

func (m *mockDriver) StopRunner(ctx context.Context, id string) error {
	if m.stopFunc != nil {
		return m.stopFunc(id)
	}
	m.stopped = append(m.stopped, id)
	return nil
}

func TestClassify(t *testing.T) {
	timeouts := Timeouts{
		IdleSeconds:         600,
		UnregisteredSeconds: 180,
		BusySeconds:         7200,
	}

	// 1. Not registered, conclusive, past grace period
	if act := Classify(200, nil, true, timeouts); act != ActionReapUnregistered {
		t.Errorf("expected ReapUnregistered, got %s", act)
	}
	// 2. Not registered, inconclusive
	if act := Classify(200, nil, false, timeouts); act != ActionKeep {
		t.Errorf("expected Keep for inconclusive, got %s", act)
	}

	// 3. Registered & busy
	busyReg := &Registration{Busy: true}
	if act := Classify(1000, busyReg, true, timeouts); act != ActionKeep {
		t.Errorf("expected Keep for busy runner within limit, got %s", act)
	}
	if act := Classify(8000, busyReg, true, timeouts); act != ActionCheckStaleBusy {
		t.Errorf("expected CheckStaleBusy, got %s", act)
	}

	// 4. Registered & idle
	idleReg := &Registration{Busy: false}
	if act := Classify(300, idleReg, true, timeouts); act != ActionKeep {
		t.Errorf("expected Keep for idle runner within timeout, got %s", act)
	}
	if act := Classify(700, idleReg, true, timeouts); act != ActionReapIdle {
		t.Errorf("expected ReapIdle, got %s", act)
	}
}

func TestReconcileLocalRunners(t *testing.T) {
	d := &mockDriver{}
	reaper := NewReaper(d, nil, Timeouts{})

	createdOld := time.Unix(1000, 0).UTC().Format(time.RFC3339)
	createdNew := time.Unix(1900, 0).UTC().Format(time.RFC3339)

	runners := []state.RunnerInfo{
		{ID: "r-unreg", Name: "runzero-unreg", CreatedAt: &createdOld},
		{ID: "r-idle-standby", Name: "runzero-idle-1", CreatedAt: &createdOld},
		{ID: "r-idle-reap", Name: "runzero-idle-2", CreatedAt: &createdOld},
		{ID: "r-fresh", Name: "runzero-fresh", CreatedAt: &createdNew},
	}

	registrations := map[string]Registration{
		"runzero-idle-1": {Name: "runzero-idle-1", Busy: false},
		"runzero-idle-2": {Name: "runzero-idle-2", Busy: false},
		"runzero-fresh":  {Name: "runzero-fresh", Busy: false},
	}

	now := float64(2000)
	reaped := reaper.ReconcileLocalRunners(context.Background(), runners, registrations, map[string]bool{"": true}, now, 1)

	if len(reaped) != 2 {
		t.Fatalf("expected 2 reaped runners (r-unreg, r-idle-reap), got %d: %v", len(reaped), reaped)
	}
	if reaped[0] != "r-unreg" || reaped[1] != "r-idle-reap" {
		t.Errorf("unexpected reaped list: %v", reaped)
	}
	if len(d.stopped) != 2 {
		t.Errorf("expected 2 stops executed on driver, got %d", len(d.stopped))
	}
}

func TestScopes(t *testing.T) {
	if RepoScope("owner/repo") != "repos/owner/repo" {
		t.Errorf("unexpected repo scope")
	}
	if OrgScope("my-org") != "orgs/my-org" {
		t.Errorf("unexpected org scope")
	}
}

func TestReaper_Reconcile_EmptyRunners(t *testing.T) {
	d := &mockDriver{}
	r := NewReaper(d, nil, Timeouts{})
	reaped := r.Reconcile(context.Background(), nil, 0)
	if len(reaped) != 0 {
		t.Errorf("expected 0 reaped, got %d", len(reaped))
	}
}

// A registry listing only counts for the repo it was fetched from: a runner whose
// own repo listing failed (or was never fetched) must not be reaped as
// "unregistered" just because another repo's listing succeeded.
func TestReconcileLocalRunners_ConclusiveOnlyForListedRepo(t *testing.T) {
	d := &mockDriver{}
	reaper := NewReaper(d, nil, Timeouts{})

	created := time.Unix(1000, 0).UTC().Format(time.RFC3339)
	runners := []state.RunnerInfo{
		{ID: "r-unlisted", Name: "runzero-a", TargetRepo: "el-j/landing", CreatedAt: &created},
		{ID: "r-listed", Name: "runzero-b", TargetRepo: "el-j/herbful", CreatedAt: &created},
	}

	reaped := reaper.ReconcileLocalRunners(context.Background(), runners, map[string]Registration{},
		map[string]bool{"el-j/herbful": true}, 2000, 0)

	if len(reaped) != 1 || reaped[0] != "r-listed" {
		t.Fatalf("expected only r-listed reaped, got %v", reaped)
	}
}

func TestReconcileLocalRunners_FirstSeenFallback(t *testing.T) {
	d := &mockDriver{}
	reaper := NewReaper(d, nil, Timeouts{UnregisteredSeconds: 100})

	runners := []state.RunnerInfo{
		{ID: "r-nocreated", Name: "runzero-nocreated", TargetRepo: "el-j/herbful", CreatedAt: nil},
	}

	// First cycle at time 1000: firstSeen recorded as 1000 (age 0), kept
	reaped := reaper.ReconcileLocalRunners(context.Background(), runners, map[string]Registration{},
		map[string]bool{"el-j/herbful": true}, 1000, 0)
	if len(reaped) != 0 {
		t.Fatalf("expected 0 reaped on first cycle, got %v", reaped)
	}

	// Second cycle at time 1200: age = 200 > 100 (UnregisteredSeconds), reaped
	reaped = reaper.ReconcileLocalRunners(context.Background(), runners, map[string]Registration{},
		map[string]bool{"el-j/herbful": true}, 1200, 0)
	if len(reaped) != 1 || reaped[0] != "r-nocreated" {
		t.Fatalf("expected r-nocreated reaped on second cycle, got %v", reaped)
	}
}

// Without a GitHub client no repo listing is conclusive, so the reaper must not
// tear down a runner it cannot confirm is unregistered.
func TestReconcile_WithoutGitHubClientReapsNothing(t *testing.T) {
	created := time.Unix(1000, 0).UTC().Format(time.RFC3339)
	runners := []state.RunnerInfo{{ID: "r1", Name: "runzero-a", TargetRepo: "el-j/herbful", CreatedAt: &created}}

	if got := NewReaper(&mockDriver{}, nil, Timeouts{}).Reconcile(context.Background(), runners, 0); len(got) != 0 {
		t.Fatalf("expected nothing reaped without a GitHub client, got %v", got)
	}
}

func TestReconcileLocalRunners_StopsWithNameFallback(t *testing.T) {
	var stopCalls []string
	drv := &mockDriver{
		stopFunc: func(id string) error {
			stopCalls = append(stopCalls, id)
			if id == "r-id" {
				return fmt.Errorf("fail")
			}
			return nil
		},
	}
	r := NewReaper(drv, nil, Timeouts{IdleSeconds: 600, UnregisteredSeconds: 10})
	created := time.Unix(1000, 0).UTC().Format(time.RFC3339)
	runners := []state.RunnerInfo{{ID: "r-id", Name: "runner-name", TargetRepo: "o/r", CreatedAt: &created}}
	reaped := r.ReconcileLocalRunners(context.Background(), runners, map[string]Registration{}, map[string]bool{"o/r": true}, 1050, 0)
	if len(reaped) != 1 || reaped[0] != "r-id" {
		t.Fatalf("expected r-id reaped, got %v", reaped)
	}
	if len(stopCalls) != 2 || stopCalls[0] != "r-id" || stopCalls[1] != "runner-name" {
		t.Fatalf("expected stop by id and fallback by name, got %v", stopCalls)
	}
}

type mockCmdExecutor struct {
	runFunc func(ctx context.Context, name string, args ...string) ([]byte, error)
	calls   [][]string
}

func (m *mockCmdExecutor) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	m.calls = append(m.calls, append([]string{name}, args...))
	if m.runFunc != nil {
		return m.runFunc(ctx, name, args...)
	}
	return nil, nil
}

func (m *mockCmdExecutor) LookPath(file string) (string, error) {
	return file, nil
}

func TestReapOrphanedEmulators(t *testing.T) {
	ctx := context.Background()
	mock := &mockCmdExecutor{}
	r := NewReaper(nil, nil, Timeouts{})
	r.SetExecutor(mock)

	// 1. When an active runner is running an android job, emulators are kept
	activeRunners := []state.RunnerInfo{{Name: "runzero-android-job1"}}
	if err := r.ReapOrphanedEmulators(ctx, activeRunners); err != nil {
		t.Fatal(err)
	}
	if len(mock.calls) != 0 {
		t.Fatalf("expected no pkill calls when android runner active, got %d", len(mock.calls))
	}

	// 2. When no android runner active, pkill is called
	noAndroidRunners := []state.RunnerInfo{{Name: "runzero-linux-job2"}}
	if err := r.ReapOrphanedEmulators(ctx, noAndroidRunners); err != nil {
		t.Fatal(err)
	}
	if len(mock.calls) != 1 || mock.calls[0][0] != "pkill" {
		t.Fatalf("expected pkill call, got: %v", mock.calls)
	}

	// 3. Fallback to OSExecutor when exec is nil
	rNilExec := NewReaper(nil, nil, Timeouts{})
	rNilExec.exec = nil
	_ = rNilExec.ReapOrphanedEmulators(ctx, noAndroidRunners)
}
