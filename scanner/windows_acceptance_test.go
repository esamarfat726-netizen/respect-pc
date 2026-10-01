//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

type windowsAcceptanceFixture struct {
	folder         string
	expectedHashes map[string]string
	expectedPaths  []string
}

func makeWindowsAcceptanceFixture(t *testing.T, folder string) windowsAcceptanceFixture {
	t.Helper()
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}

	fixture := windowsAcceptanceFixture{
		folder:         folder,
		expectedHashes: make(map[string]string),
	}
	files := map[string][]byte{
		"launcher stub.exe": []byte("This is inert executable-extension fixture content."),
		filepath.Join("Plugins with spaces العربية", "addon Arabic.asi"): []byte("inert ASI fixture content"),
		strings.Repeat("long-file-name-", 10) + "-مع مسافات.txt":         []byte("ordinary metadata"),
	}
	for path, content := range files {
		fullPath := filepath.Join(folder, path)
		if err := os.MkdirAll(filepath.Dir(fullPath), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, content, 0600); err != nil {
			t.Fatal(err)
		}
		relative := filepath.ToSlash(path)
		fixture.expectedPaths = append(fixture.expectedPaths, relative)
		switch strings.ToLower(filepath.Ext(path)) {
		case ".asi", ".dll", ".exe":
			hash := sha256.Sum256(content)
			fixture.expectedHashes[relative] = hex.EncodeToString(hash[:])
		}
	}

	for _, excluded := range []string{"cache", "logs", "crashes"} {
		excludedDir := filepath.Join(folder, excluded)
		if err := os.MkdirAll(excludedDir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(excludedDir, "must-not-appear.dll"), []byte("excluded"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return fixture
}

func assertWindowsProcessInventoryContainsCurrentPID(t *testing.T, processes []Process) {
	t.Helper()
	currentPID := os.Getpid()
	for _, process := range processes {
		if process.PID == currentPID {
			return
		}
	}
	t.Fatalf("real tasklist.exe inventory did not include this Go test process (PID %d; %d processes reported)", currentPID, len(processes))
}

func assertWindowsProcessInventoryContainsIdleProcess(t *testing.T, processes []Process) {
	t.Helper()
	for _, process := range processes {
		if process.PID == 0 {
			return
		}
	}
	t.Fatalf("real tasklist.exe inventory did not include its PID 0 system process (%d processes reported)", len(processes))
}

func readSavedWindowsReport(t *testing.T, path string) ScanReport {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved ScanReport
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	return saved
}

func TestWindowsScannerRealInventoryAndSavedReport(t *testing.T) {
	fixture := makeWindowsAcceptanceFixture(t, filepath.Join(t.TempDir(), "FiveM fixture with spaces العربية", "FiveM.app"))

	var updates []ScanProgress
	report, err := scanLocalWithProgress(context.Background(), fixture.folder, true, func(progress ScanProgress) {
		updates = append(updates, progress)
	})
	if err != nil {
		t.Fatalf("scanLocalWithProgress failed against the isolated fixture: %v", err)
	}
	if !report.Complete || len(report.Warnings) != 0 {
		t.Fatalf("ordinary isolated fixture scan should complete without warnings: complete=%v warnings=%v", report.Complete, report.Warnings)
	}
	if report.Folder != fixture.folder {
		t.Fatalf("report folder = %q, want custom Unicode path %q", report.Folder, fixture.folder)
	}
	if report.FileCount != len(fixture.expectedPaths) || len(report.Files) != len(fixture.expectedPaths) {
		t.Fatalf("unexpected file inventory counts: fileCount=%d files=%d, want %d", report.FileCount, len(report.Files), len(fixture.expectedPaths))
	}
	if report.HashedCount != len(fixture.expectedHashes) {
		t.Fatalf("hashed %d files, want %d", report.HashedCount, len(fixture.expectedHashes))
	}
	assertWindowsProcessInventoryContainsCurrentPID(t, report.Processes)
	assertWindowsProcessInventoryContainsIdleProcess(t, report.Processes)

	seen := make(map[string]bool, len(report.Files))
	for _, file := range report.Files {
		seen[file.Path] = true
		wantHash, shouldHash := fixture.expectedHashes[file.Path]
		if shouldHash && file.SHA256 != wantHash {
			t.Errorf("SHA-256 for %q = %q, want %q", file.Path, file.SHA256, wantHash)
		}
		if !shouldHash && file.SHA256 != "" {
			t.Errorf("ordinary file %q unexpectedly received a SHA-256: %q", file.Path, file.SHA256)
		}
		for _, excluded := range []string{"cache/", "logs/", "crashes/"} {
			if strings.HasPrefix(strings.ToLower(file.Path), excluded) {
				t.Errorf("excluded directory entry appeared in inventory: %q", file.Path)
			}
		}
	}
	for _, path := range fixture.expectedPaths {
		if !seen[path] {
			t.Errorf("inventory omitted fixture file %q", path)
		}
	}
	if len(updates) == 0 || updates[len(updates)-1].Stage != "done" || updates[len(updates)-1].Percent != 100 {
		t.Fatalf("successful Windows scan did not report completion: %#v", updates)
	}

	saveDir := t.TempDir()
	firstPath, err := saveReportJSON(report, saveDir)
	if err != nil {
		t.Fatal(err)
	}
	firstBefore, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	secondPath, err := saveReportJSON(report, saveDir)
	if err != nil {
		t.Fatal(err)
	}
	if firstPath == secondPath {
		t.Fatalf("saving twice reused the same report path: %q", firstPath)
	}
	firstAfter, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstAfter) != string(firstBefore) {
		t.Fatal("saving another report overwrote the first report")
	}
	saved := readSavedWindowsReport(t, firstPath)
	if !saved.Complete || saved.FileCount != report.FileCount || saved.HashedCount != report.HashedCount ||
		len(saved.Files) != len(report.Files) || len(saved.Processes) != len(report.Processes) {
		t.Fatalf("saved full report did not preserve scan counts/status: %#v", saved)
	}
	assertWindowsProcessInventoryContainsCurrentPID(t, saved.Processes)
	assertWindowsProcessInventoryContainsIdleProcess(t, saved.Processes)
}

func TestWindowsScannerDefaultFolderUsesIsolatedLocalAppData(t *testing.T) {
	localAppData := filepath.Join(t.TempDir(), "Local App Data العربية")
	t.Setenv("LOCALAPPDATA", localAppData)
	folder := filepath.Join(localAppData, "FiveM", "FiveM.app")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "default-folder.txt"), []byte("isolated default-path fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if got := defaultFiveMFolder(); got != folder {
		t.Fatalf("defaultFiveMFolder() = %q, want isolated path %q", got, folder)
	}

	report, err := scanLocalWithProgress(context.Background(), defaultFiveMFolder(), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !report.Complete || report.FileCount != 1 || len(report.Files) != 1 || report.Files[0].Path != "default-folder.txt" {
		t.Fatalf("default-path scan did not stay within its isolated fixture: %#v", report)
	}
	assertWindowsProcessInventoryContainsCurrentPID(t, report.Processes)
}

func TestWindowsConsentAndFolderValidationPrecedeScanning(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "missing", "FiveM.app")
	wrongFolder := filepath.Join(root, "not-FiveM")
	if err := os.Mkdir(wrongFolder, 0700); err != nil {
		t.Fatal(err)
	}

	progressCalls := 0
	_, err := scanLocalWithProgress(context.Background(), missing, false, func(ScanProgress) {
		progressCalls++
	})
	if err == nil || !strings.Contains(err.Error(), "الموافقة") {
		t.Fatalf("scan without consent should fail at the consent gate, got %v", err)
	}
	if progressCalls != 0 {
		t.Fatalf("consent rejection emitted scan progress %d times", progressCalls)
	}
	for name, folder := range map[string]string{"missing folder": missing, "wrong folder name": wrongFolder} {
		_, err := scanLocalWithProgress(context.Background(), folder, true, func(ScanProgress) {
			progressCalls++
		})
		if err == nil {
			t.Errorf("%s was accepted: %q", name, folder)
		}
	}
	if progressCalls != 0 {
		t.Fatalf("invalid folders began scanning and emitted progress %d times", progressCalls)
	}
}

func TestWindowsScannerWarnsAndSkipsOutsideDirectoryLink(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Link fixture العربية", "FiveM.app")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private.dll"), []byte("outside fixture only"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(folder, "outside directory link")
	if err := os.Symlink(outside, link); err != nil {
		if errors.Is(err, syscall.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skipf("Windows symlink creation requires a privilege unavailable to this test process: %v", err)
		}
		t.Fatalf("creating isolated outside-directory symlink: %v", err)
	}

	report, err := scanLocalWithProgress(context.Background(), folder, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Complete || report.FileCount != 0 || len(report.Files) != 0 || len(report.Warnings) == 0 {
		t.Fatalf("outside directory link was not excluded with an explicit partial warning: %#v", report)
	}
}

func TestWindowsCanceledScanSavesPartialReportWithoutCompletion(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Cancel fixture العربية", "FiveM")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var updates []ScanProgress
	report, err := scanLocalWithProgress(ctx, folder, true, func(progress ScanProgress) {
		updates = append(updates, progress)
		if progress.Stage == "files" && progress.FilesDone == 1 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled scan error = %v, want context.Canceled", err)
	}
	if report.Complete || report.FileCount != 1 || len(report.Files) != 1 || len(report.Warnings) == 0 {
		t.Fatalf("canceled scan did not retain a warned partial report: %#v", report)
	}
	for _, progress := range updates {
		if progress.Stage == "done" || progress.Percent == 100 {
			t.Fatalf("canceled scan reported successful completion: %#v", progress)
		}
	}

	path, err := saveReportJSON(report, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved := readSavedWindowsReport(t, path)
	if saved.Complete || saved.FileCount != 1 || len(saved.Files) != 1 || len(saved.Warnings) == 0 {
		t.Fatalf("saved canceled report lost its partial counts/status: %#v", saved)
	}
}

func TestWindowsFileLimitProducesAndSavesPartialReport(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "Limit fixture with spaces العربية", "FiveM")
	if err := os.MkdirAll(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < maxFiles+1; i++ {
		name := fmt.Sprintf("fixture-%05d.txt", i)
		if err := os.WriteFile(filepath.Join(folder, name), nil, 0600); err != nil {
			t.Fatalf("creating lightweight file %d: %v", i, err)
		}
	}

	report, err := scanLocalWithProgress(context.Background(), folder, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Complete || report.FileCount != maxFiles || len(report.Files) != maxFiles || len(report.Warnings) == 0 {
		t.Fatalf("file limit did not produce a warned partial inventory: complete=%v count=%d files=%d warnings=%v",
			report.Complete, report.FileCount, len(report.Files), report.Warnings)
	}
	foundLimitWarning := false
	for _, warning := range report.Warnings {
		if strings.Contains(warning, "5000") {
			foundLimitWarning = true
			break
		}
	}
	if !foundLimitWarning {
		t.Fatalf("partial limit report omitted its explicit 5000-file warning: %v", report.Warnings)
	}
	assertWindowsProcessInventoryContainsCurrentPID(t, report.Processes)

	path, err := saveReportJSON(report, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved := readSavedWindowsReport(t, path)
	if saved.Complete || saved.FileCount != maxFiles || len(saved.Files) != maxFiles || len(saved.Warnings) == 0 {
		t.Fatalf("saved file-limit report lost partial counts/status: complete=%v count=%d files=%d warnings=%v",
			saved.Complete, saved.FileCount, len(saved.Files), saved.Warnings)
	}
}
