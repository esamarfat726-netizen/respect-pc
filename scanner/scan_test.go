package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func testFiveMFolder(t *testing.T) string {
	t.Helper()
	folder := filepath.Join(t.TempDir(), "FiveM.app")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	return folder
}

func TestParseTasklist(t *testing.T) {
	processes, err := parseTasklist([]byte("\"FiveM.exe\",\"1,234\",\"Console\",\"1\",\"123 K\"\r\n\"notepad.exe\",\"42\",\"Console\",\"1\",\"10 K\"\r\n\"System Idle Process\",\"0\",\"Services\",\"0\",\"8 K\"\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	if len(processes) != 3 || processes[0].Name != "FiveM.exe" || processes[0].PID != 1234 {
		t.Fatalf("unexpected processes: %#v", processes)
	}
	if processes[2].Name != "System Idle Process" || processes[2].PID != 0 {
		t.Fatalf("tasklist's valid PID 0 system process was rejected or changed: %#v", processes)
	}
	if _, err := parseTasklist([]byte("INFO: No tasks match the specified criteria.")); err == nil {
		t.Fatal("expected an explicit error for non-CSV tasklist output")
	}
	for name, output := range map[string]string{
		"missing PID":    "\"broken.exe\"\r\n",
		"nonnumeric PID": "\"broken.exe\",\"N/A\"\r\n",
	} {
		if _, err := parseTasklist([]byte(output)); err == nil {
			t.Errorf("%s must not be silently dropped", name)
		}
	}
}

func TestInventoryReadsOnlyTheChosenFolder(t *testing.T) {
	folder := testFiveMFolder(t)
	if err := os.WriteFile(filepath.Join(folder, "mod.asi"), []byte("safe test fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "readme.txt"), []byte("metadata only"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(folder, "cache"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "cache", "skipped.dll"), []byte("not read"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, excluded := range []string{"logs", "crashes"} {
		if err := os.Mkdir(filepath.Join(folder, excluded), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, excluded, "skipped.dll"), []byte("not read"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	report, err := scanLocal(context.Background(), folder, true)
	if err != nil {
		t.Fatal(err)
	}
	if report.FileCount != 2 || report.HashedCount != 1 || len(report.Files) != 2 {
		t.Fatalf("unexpected inventory: %#v", report)
	}
	if report.Files[0].SHA256 == "" || report.Files[1].SHA256 != "" {
		t.Fatal("only executable-type files should be hashed")
	}
	if _, err := validateFiveMFolder(filepath.Dir(folder)); err == nil {
		t.Fatal("the parent directory must not be scannable")
	}
	if withinFolder(folder, folder+"-outside") {
		t.Fatal("a path with the same prefix is not in scope")
	}
}

func TestInventorySkipsLinkedDirectories(t *testing.T) {
	folder := testFiveMFolder(t)
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "private.dll"), []byte("outside scope"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "linked")); err != nil {
		t.Skipf("symlinks unavailable here: %v", err)
	}
	report, err := scanLocal(context.Background(), folder, true)
	if err != nil {
		t.Fatal(err)
	}
	if report.FileCount != 0 || report.HashedCount != 0 || report.Complete {
		t.Fatalf("outside files must be skipped and a partial scan disclosed: %#v", report)
	}
	if len(report.Warnings) == 0 {
		t.Fatal("linked directory must produce a warning")
	}
}

func TestScanRequiresConsent(t *testing.T) {
	folder := testFiveMFolder(t)
	if _, err := scanLocal(context.Background(), folder, false); err == nil {
		t.Fatal("scan must not start without explicit consent")
	}
}

func TestSavePartialReportLocally(t *testing.T) {
	report := ScanReport{Complete: false, Warnings: []string{"تعذّر قراءة بعض الملفات"}}
	path, err := saveReportJSON(report, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var saved ScanReport
	if err := json.Unmarshal(content, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Complete || len(saved.Warnings) != 1 {
		t.Fatalf("partial status was lost from saved report: %#v", saved)
	}
}

func TestScanProgressAndReviewOrdering(t *testing.T) {
	folder := testFiveMFolder(t)
	for name, content := range map[string]string{
		"readme.txt":    "metadata",
		"z-last.exe":    "exe",
		"b-library.dll": "dll",
		"a-addon.asi":   "asi",
	} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	var updates []ScanProgress
	report, err := scanLocalWithProgress(context.Background(), folder, true, func(progress ScanProgress) {
		updates = append(updates, progress)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.FileCount != 4 || len(report.Files) != 4 {
		t.Fatalf("unexpected inventory: fileCount=%d files=%d", report.FileCount, len(report.Files))
	}
	wantPaths := []string{"a-addon.asi", "b-library.dll", "z-last.exe", "readme.txt"}
	for i, want := range wantPaths {
		if report.Files[i].Path != want {
			t.Fatalf("review order at %d = %q, want %q", i, report.Files[i].Path, want)
		}
	}
	for i := 0; i < 3; i++ {
		if report.Files[i].ReviewPriority != 1 || report.Files[i].ReviewReason == "" {
			t.Fatalf("missing type-based review metadata: %#v", report.Files[i])
		}
	}
	if report.Files[3].ReviewPriority != 0 || report.Files[3].ReviewReason != "" {
		t.Fatalf("ordinary file received an unexplained review priority: %#v", report.Files[3])
	}

	lastPercent := 0
	doneUpdates := 0
	for _, update := range updates {
		if update.Percent < lastPercent {
			t.Fatalf("progress percentage regressed: %#v", updates)
		}
		lastPercent = update.Percent
		if update.Stage == "files" && update.FilePath != "" {
			doneUpdates++
			if update.FilesDone != doneUpdates || update.FilesTotal != 4 || update.Percent > 99 {
				t.Fatalf("invalid completed-file progress: %#v", update)
			}
		}
	}
	if doneUpdates != 4 {
		t.Fatalf("got %d completed-file updates, want 4: %#v", doneUpdates, updates)
	}
	if len(updates) == 0 || updates[len(updates)-1].Stage != "done" || updates[len(updates)-1].Percent != 100 {
		t.Fatalf("successful scan must finish at 100%%: %#v", updates)
	}
	for _, stage := range []string{"discovering", "processes", "files", "done"} {
		found := false
		for _, update := range updates {
			if update.Stage == stage {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("missing progress stage %q: %#v", stage, updates)
		}
	}

	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"reviewReason"`) || !strings.Contains(string(data), `"reviewPriority"`) {
		t.Fatalf("serialized file review metadata is missing: %s", data)
	}
	if !strings.Contains(string(data), `"path":"readme.txt"`) {
		t.Fatalf("full JSON report omitted a file: %s", data)
	}
	visible := renderReportVisible(report, 2)
	if !strings.Contains(visible, "عرض جزئي: 2 من 4 ملفًا") ||
		!strings.Contains(visible, "امتداد .asi") ||
		!strings.Contains(visible, "العمليات:") {
		t.Fatalf("visible report omitted its count, review reason, or processes: %s", visible)
	}
	for _, visibleCount := range []int{0, 1, 2} {
		visible = renderReportVisible(report, visibleCount)
		for i, file := range wantPaths {
			shouldShow := i < visibleCount
			if strings.Contains(visible, file) != shouldShow {
				t.Fatalf("visibleFiles=%d: path %q presence did not match request:\n%s", visibleCount, file, visible)
			}
		}
	}
}

func TestCanceledScanReturnsPartialReportWithoutCompletion(t *testing.T) {
	folder := testFiveMFolder(t)
	for _, name := range []string{"a.txt", "b.txt"} {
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
		t.Fatalf("expected cancellation error, got %v", err)
	}
	if report.Complete || report.FileCount != 1 || len(report.Files) != 1 || len(report.Warnings) == 0 {
		t.Fatalf("canceled scan must retain partial results and warnings: %#v", report)
	}
	for _, update := range updates {
		if update.Stage == "done" || update.Percent == 100 {
			t.Fatalf("canceled scan reported successful completion: %#v", updates)
		}
	}
}

func TestEmptyFolderProgressCompletes(t *testing.T) {
	folder := testFiveMFolder(t)
	var updates []ScanProgress
	report, err := scanLocalWithProgress(context.Background(), folder, true, func(progress ScanProgress) {
		updates = append(updates, progress)
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.FileCount != 0 || len(report.Files) != 0 {
		t.Fatalf("empty folder returned files: %#v", report.Files)
	}
	if len(updates) == 0 || updates[len(updates)-1].Stage != "done" ||
		updates[len(updates)-1].FilesTotal != 0 || updates[len(updates)-1].Percent != 100 {
		t.Fatalf("empty successful scan did not complete: %#v", updates)
	}
}

func TestRenderReportVisibleClampsAndDoesNotMutate(t *testing.T) {
	report := ScanReport{
		Complete:  false,
		FileCount: 25,
		Files:     make([]FileRecord, 25),
		Warnings:  []string{"test warning"},
	}
	for i := range report.Files {
		report.Files[i].Path = fmt.Sprintf("file-%02d.txt", i)
	}
	report.Files[0].Path = "review.asi"
	before, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}

	negative := renderReportVisible(report, -5)
	if !strings.Contains(negative, "حالة الفحص: جزئي\r\n") ||
		!strings.Contains(negative, "تحذير: test warning\r\n") ||
		!strings.Contains(negative, "عرض جزئي: 0 من 25 ملفًا ضمن التقرير\r\n") ||
		strings.Contains(negative, "review.asi") {
		t.Fatalf("negative visible count was not clamped to zero with explicit labels: %s", negative)
	}

	tooMany := renderReportVisible(report, 1000)
	if !strings.Contains(tooMany, "عرض جزئي: 20 من 25 ملفًا ضمن التقرير\r\n") ||
		!strings.Contains(tooMany, "review.asi") ||
		!strings.Contains(tooMany, "file-19.txt") ||
		strings.Contains(tooMany, "file-20.txt") ||
		strings.Contains(tooMany, "file-24.txt") {
		t.Fatalf("out-of-range visible count did not clamp to the first 20 files: %s", tooMany)
	}
	if strings.Contains(strings.ReplaceAll(tooMany, "\r\n", ""), "\n") {
		t.Fatalf("multiline native edit output must use CRLF: %q", tooMany)
	}

	after, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("rendering mutated report data:\nbefore: %s\nafter:  %s", before, after)
	}
}
