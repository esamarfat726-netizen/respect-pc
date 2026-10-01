package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func desktopTestFolder(t *testing.T) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "FiveM.app")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	return folder
}

func desktopTestReport(folder string) ScanReport {
	return ScanReport{
		StartedAt: "2026-01-01T00:00:00Z",
		Folder:    folder,
		Complete:  false,
		Processes: []Process{{Name: "game.exe", PID: 123}},
		Files:     []FileRecord{{Path: "plugins/test.asi", ReviewReason: "review"}},
		FileCount: 1,
		Warnings:  []string{"partial result"},
	}
}

func waitForDesktopPhase(t *testing.T, state *desktopState, id int, phase string) desktopScanStateSnapshot {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snapshot, err := state.getScanState(id)
		if err == nil && snapshot.Phase == phase {
			return snapshot
		}
		time.Sleep(time.Millisecond)
	}
	snapshot, err := state.getScanState(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Fatalf("timed out waiting for phase %q; got %q", phase, snapshot.Phase)
	return desktopScanStateSnapshot{}
}

func TestDesktopStartRequiresConsentAndValidFolder(t *testing.T) {
	called := false
	state := newDesktopState(func(context.Context, string, bool, func(ScanProgress)) (ScanReport, error) {
		called = true
		return ScanReport{}, nil
	})
	if _, err := state.startScan(desktopTestFolder(t), false); err == nil || !strings.Contains(err.Error(), "consent") {
		t.Fatalf("expected consent error, got %v", err)
	}
	if _, err := state.startScan(filepath.Join(t.TempDir(), "elsewhere"), true); err == nil {
		t.Fatal("expected invalid folder error")
	}
	if called {
		t.Fatal("scanner must not be called when consent or folder validation fails")
	}
}

func TestDesktopCancellationDoesNotSaveACompleteVerdict(t *testing.T) {
	state := newDesktopState(func(ctx context.Context, folder string, consent bool, notify func(ScanProgress)) (ScanReport, error) {
		report := desktopTestReport(folder)
		report.Complete = true
		report.Warnings = nil
		<-ctx.Done()
		return report, nil
	})
	id, err := state.startScan(desktopTestFolder(t), true)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.cancelScan(id); err != nil {
		t.Fatal(err)
	}
	snapshot := waitForDesktopPhase(t, state, id, "cancelled")
	if snapshot.Report == nil || snapshot.Report.Complete || len(snapshot.Report.Warnings) == 0 {
		t.Fatal("cancelled report must remain explicitly partial in saved JSON")
	}
}

func TestDesktopStartStateProgressAndStaleRunIDs(t *testing.T) {
	folder := desktopTestFolder(t)
	state := newDesktopState(func(_ context.Context, folder string, consent bool, notify func(ScanProgress)) (ScanReport, error) {
		if !consent {
			t.Error("scanner was called without consent")
		}
		for i := 1; i <= 10; i++ {
			notify(ScanProgress{Stage: "files", FilePath: filepath.ToSlash(filepath.Join("sub", string(rune('a'+i)))), FilesDone: i, FilesTotal: 10, Percent: i * 10})
		}
		return desktopTestReport(folder), nil
	})
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}
	finished := waitForDesktopPhase(t, state, id, "done")
	if finished.Progress.Stage != "done" || finished.Progress.Percent != 100 {
		t.Fatalf("unexpected terminal progress: %+v", finished.Progress)
	}
	if len(finished.RecentFiles) != 8 || finished.RecentFiles[0] != filepath.ToSlash(filepath.Join("sub", "d")) {
		t.Fatalf("recent files should hold exactly the latest 8 paths: %#v", finished.RecentFiles)
	}
	if finished.Report == nil || finished.Report.Files[0].Path != "plugins/test.asi" {
		t.Fatalf("report was not retained: %#v", finished.Report)
	}
	finished.Report.Files[0].Path = "mutated"
	again, err := state.getScanState(id)
	if err != nil {
		t.Fatal(err)
	}
	if again.Report.Files[0].Path != "plugins/test.asi" {
		t.Fatal("state snapshots must defensively copy report slices")
	}

	if _, err := state.getScanState(id + 1); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale scan ID error, got %v", err)
	}
	if err := state.cancelScan(id + 1); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale cancellation error, got %v", err)
	}
	if _, err := state.saveScanReport(id + 1); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("expected stale save error, got %v", err)
	}
}

func TestDesktopCancellationRetainsPartialReportAndBusyWorker(t *testing.T) {
	folder := desktopTestFolder(t)
	started := make(chan struct{})
	observedCancel := make(chan struct{})
	releaseWorker := make(chan struct{})
	state := newDesktopState(func(ctx context.Context, folder string, _ bool, _ func(ScanProgress)) (ScanReport, error) {
		close(started)
		<-ctx.Done()
		close(observedCancel)
		<-releaseWorker // The worker still owns the scan slot until it returns.
		return desktopTestReport(folder), ctx.Err()
	})
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := state.cancelScan(id); err != nil {
		t.Fatal(err)
	}
	<-observedCancel
	stillRunning, err := state.getScanState(id)
	if err != nil {
		t.Fatal(err)
	}
	if stillRunning.Phase != "running" {
		t.Fatalf("cancellation must not release the worker early, phase is %q", stillRunning.Phase)
	}
	if _, err := state.startScan(folder, true); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("expected busy error while cancelled worker is still running, got %v", err)
	}
	close(releaseWorker)
	cancelled := waitForDesktopPhase(t, state, id, "cancelled")
	if cancelled.Report == nil || cancelled.Report.Complete {
		t.Fatalf("partial report should be retained after cancellation: %#v", cancelled.Report)
	}
}

func TestDesktopSavePartialReportAndExplicitErrors(t *testing.T) {
	folder := desktopTestFolder(t)
	saved := make(chan ScanReport, 2)
	started := make(chan struct{})
	finishWorker := make(chan struct{})
	var mu sync.Mutex
	saveCalls := 0
	state := newDesktopStateWithIO(
		func(_ context.Context, folder string, _ bool, _ func(ScanProgress)) (ScanReport, error) {
			close(started)
			<-finishWorker
			return desktopTestReport(folder), errors.New("scan ended with partial results")
		},
		func(report ScanReport, dir string) (string, error) {
			if dir != "/user/home" {
				t.Errorf("unexpected report directory %q", dir)
			}
			saved <- cloneScanReport(report)
			mu.Lock()
			saveCalls++
			mu.Unlock()
			return filepath.Join(dir, "PC-Checker-Report-test.json"), nil
		},
		func() (string, error) { return "/user/home", nil },
	)
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if _, err := state.saveScanReport(id); err == nil || !strings.Contains(err.Error(), "not finished") {
		t.Fatalf("expected save-before-finish error, got %v", err)
	}
	close(finishWorker)
	finished := waitForDesktopPhase(t, state, id, "error")
	if finished.Report == nil || !strings.Contains(finished.Error, "partial results") {
		t.Fatalf("expected error with retained report, state=%+v", finished)
	}
	for i := 0; i < 2; i++ {
		result, err := state.saveScanReport(id)
		if err != nil {
			t.Fatal(err)
		}
		if result.Path != "/user/home/PC-Checker-Report-test.json" {
			t.Fatalf("unexpected save result: %+v", result)
		}
	}
	<-saved
	<-saved
	mu.Lock()
	if saveCalls != 2 {
		t.Fatalf("expected repeated saves to work, got %d", saveCalls)
	}
	mu.Unlock()
}

func TestDesktopSaveErrorsAreSurfaced(t *testing.T) {
	folder := desktopTestFolder(t)
	state := newDesktopStateWithIO(
		func(_ context.Context, folder string, _ bool, _ func(ScanProgress)) (ScanReport, error) {
			return desktopTestReport(folder), nil
		},
		func(ScanReport, string) (string, error) { return "", errors.New("disk full") },
		func() (string, error) { return "/home/test", nil },
	)
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}
	waitForDesktopPhase(t, state, id, "done")
	if _, err := state.saveScanReport(id); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("expected explicit save error, got %v", err)
	}
}

func TestDesktopSnapshotJSONShapeUsesEmptyArrays(t *testing.T) {
	folder := desktopTestFolder(t)
	started := make(chan struct{})
	finishWorker := make(chan struct{})
	state := newDesktopState(func(_ context.Context, folder string, _ bool, _ func(ScanProgress)) (ScanReport, error) {
		close(started)
		<-finishWorker
		return ScanReport{
			StartedAt: "2026-01-01T00:00:00Z",
			Folder:    folder,
		}, nil
	})
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}
	<-started
	initial, err := state.getScanState(id)
	if err != nil {
		t.Fatal(err)
	}
	initialJSON, err := json.Marshal(initial)
	if err != nil {
		t.Fatal(err)
	}
	var initialValue map[string]json.RawMessage
	if err := json.Unmarshal(initialJSON, &initialValue); err != nil {
		t.Fatal(err)
	}
	if string(initialValue["report"]) != "null" {
		t.Fatalf("report should be null before the worker returns: %s", initialJSON)
	}
	if string(initialValue["recentFiles"]) != "[]" {
		t.Fatalf("initial recentFiles should be an empty array: %s", initialJSON)
	}
	close(finishWorker)
	snapshot := waitForDesktopPhase(t, state, id, "done")
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &value); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"runId", "phase", "progress", "recentFiles", "report", "error"} {
		if _, ok := value[key]; !ok {
			t.Errorf("missing JSON state key %q: %s", key, encoded)
		}
	}
	assertJSONArray := func(raw json.RawMessage, name string) {
		t.Helper()
		if len(raw) == 0 || string(raw) == "null" || raw[0] != '[' {
			t.Errorf("%s must be an array, got %s", name, raw)
		}
	}
	assertJSONArray(value["recentFiles"], "recentFiles")

	var report map[string]json.RawMessage
	if err := json.Unmarshal(value["report"], &report); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"files", "processes", "warnings", "limitations"} {
		assertJSONArray(report[key], "report."+key)
	}
}

func TestDesktopStateConcurrentSnapshotsAndCancellation(t *testing.T) {
	folder := desktopTestFolder(t)
	state := newDesktopState(func(ctx context.Context, folder string, _ bool, notify func(ScanProgress)) (ScanReport, error) {
		for i := 0; i < 30; i++ {
			if err := ctx.Err(); err != nil {
				return desktopTestReport(folder), err
			}
			notify(ScanProgress{Stage: "files", FilePath: filepath.Join("f", string(rune('a'+i))), FilesDone: i})
			time.Sleep(time.Millisecond)
		}
		return desktopTestReport(folder), nil
	})
	id, err := state.startScan(folder, true)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				snapshot, err := state.getScanState(id)
				if err != nil {
					t.Errorf("state snapshot failed: %v", err)
					return
				}
				snapshot.RecentFiles = append(snapshot.RecentFiles, "caller mutation")
				if snapshot.Report != nil && len(snapshot.Report.Files) > 0 {
					snapshot.Report.Files[0].Path = "caller mutation"
				}
			}
		}()
	}
	if err := state.cancelScan(id); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	final := waitForDesktopPhase(t, state, id, "cancelled")
	if final.Report == nil || final.Report.Files[0].Path != "plugins/test.asi" {
		t.Fatalf("concurrent readers mutated stored report: %+v", final.Report)
	}
}
