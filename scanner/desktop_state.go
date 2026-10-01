package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"
)

const desktopScanTimeout = 2 * time.Minute

type desktopProgress struct {
	Stage      string `json:"stage"`
	FilePath   string `json:"filePath"`
	FilesDone  int    `json:"filesDone"`
	FilesTotal int    `json:"filesTotal"`
	Percent    int    `json:"percent"`
}

type desktopScanStateSnapshot struct {
	RunID       int             `json:"runId"`
	Phase       string          `json:"phase"`
	Progress    desktopProgress `json:"progress"`
	RecentFiles []string        `json:"recentFiles"`
	Report      *ScanReport     `json:"report"`
	Error       string          `json:"error"`
}

type desktopConfig struct {
	DefaultFolder string `json:"defaultFolder"`
}

type desktopSaveResult struct {
	Path string `json:"path"`
}

type desktopScanFunc func(context.Context, string, bool, func(ScanProgress)) (ScanReport, error)
type desktopSaveFunc func(ScanReport, string) (string, error)
type desktopHomeDirFunc func() (string, error)

type desktopScanRun struct {
	id          int
	phase       string
	progress    desktopProgress
	recentFiles []string
	report      *ScanReport
	errText     string
	active      bool
	cancel      context.CancelFunc
}

// desktopState owns the one current WebView scan and serializes every snapshot
// and lifecycle transition. The function fields keep the state machine
// testable; production supplies the real local scanner and report writer.
type desktopState struct {
	mu      sync.Mutex
	nextID  int
	current *desktopScanRun
	scan    desktopScanFunc
	save    desktopSaveFunc
	homeDir desktopHomeDirFunc
}

func newDesktopState(scan desktopScanFunc) *desktopState {
	return newDesktopStateWithIO(scan, saveReportJSON, os.UserHomeDir)
}

func newDesktopStateWithIO(scan desktopScanFunc, save desktopSaveFunc, homeDir desktopHomeDirFunc) *desktopState {
	return &desktopState{
		scan:    scan,
		save:    save,
		homeDir: homeDir,
	}
}

func (s *desktopState) getConfig() desktopConfig {
	return desktopConfig{DefaultFolder: defaultFiveMFolder()}
}

func (s *desktopState) startScan(folder string, consent bool) (int, error) {
	if !consent {
		return 0, errors.New("consent is required before scanning")
	}
	validatedFolder, err := validateFiveMFolder(strings.TrimSpace(folder))
	if err != nil {
		return 0, err
	}

	s.mu.Lock()
	if s.current != nil && s.current.active {
		s.mu.Unlock()
		return 0, errors.New("a scan is already running")
	}
	s.nextID++
	ctx, cancel := context.WithTimeout(context.Background(), desktopScanTimeout)
	run := &desktopScanRun{
		id:       s.nextID,
		phase:    "running",
		progress: desktopProgress{Stage: "starting"},
		active:   true,
		cancel:   cancel,
	}
	s.current = run
	s.mu.Unlock()

	go s.runScan(ctx, cancel, run, validatedFolder)
	return run.id, nil
}

func (s *desktopState) runScan(ctx context.Context, cancel context.CancelFunc, run *desktopScanRun, folder string) {
	defer cancel()
	report, scanErr := s.scan(ctx, folder, true, func(progress ScanProgress) {
		s.updateProgress(run, progress)
	})

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != run {
		return
	}
	if report.StartedAt != "" {
		reportCopy := cloneScanReport(report)
		s.current.report = &reportCopy
	}
	s.current.active = false
	s.current.cancel = nil

	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		s.current.phase = "error"
		s.current.errText = "scan exceeded the two-minute timeout"
	case errors.Is(ctx.Err(), context.Canceled):
		s.current.phase = "cancelled"
	case scanErr != nil:
		s.current.phase = "error"
		s.current.errText = scanErr.Error()
	default:
		s.current.phase = "done"
	}
	if scanErr != nil && s.current.phase == "error" && s.current.errText == "" {
		s.current.errText = scanErr.Error()
	}
	// Cancellation can arrive after the scanner prepares a report but before
	// this lifecycle transition. Keep saved JSON consistent with the UI.
	if s.current.report != nil && s.current.phase != "done" && s.current.report.Complete {
		s.current.report.Complete = false
		s.current.report.Warnings = append(s.current.report.Warnings, "توقف الفحص قبل تأكيد الاكتمال؛ التقرير جزئي.")
	}
	if s.current.phase == "done" {
		s.current.progress = desktopProgress{
			Stage:      "done",
			FilesDone:  report.FileCount,
			FilesTotal: report.FileCount,
			Percent:    100,
		}
	}
}

func (s *desktopState) updateProgress(run *desktopScanRun, progress ScanProgress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != run || !run.active {
		return
	}
	s.current.progress = desktopProgress{
		Stage:      progress.Stage,
		FilePath:   progress.FilePath,
		FilesDone:  progress.FilesDone,
		FilesTotal: progress.FilesTotal,
		Percent:    progress.Percent,
	}
	if progress.Stage == "files" && progress.FilePath != "" {
		files := s.current.recentFiles
		if len(files) == 0 || files[len(files)-1] != progress.FilePath {
			files = append(files, progress.FilePath)
			if len(files) > 8 {
				files = append([]string(nil), files[len(files)-8:]...)
			}
			s.current.recentFiles = files
		}
	}
}

func (s *desktopState) getScanState(runID int) (desktopScanStateSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.id != runID {
		return desktopScanStateSnapshot{}, fmt.Errorf("stale scan run id %d", runID)
	}
	return snapshotDesktopRun(s.current), nil
}

func (s *desktopState) cancelScan(runID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.id != runID {
		return fmt.Errorf("stale scan run id %d", runID)
	}
	if s.current.active && s.current.cancel != nil {
		s.current.cancel()
	}
	return nil
}

func (s *desktopState) cancelCurrentScan() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current.active && s.current.cancel != nil {
		s.current.cancel()
	}
}

func (s *desktopState) saveScanReport(runID int) (desktopSaveResult, error) {
	s.mu.Lock()
	if s.current == nil || s.current.id != runID {
		s.mu.Unlock()
		return desktopSaveResult{}, fmt.Errorf("stale scan run id %d", runID)
	}
	if s.current.active {
		s.mu.Unlock()
		return desktopSaveResult{}, errors.New("the scan has not finished yet")
	}
	if s.current.report == nil {
		s.mu.Unlock()
		return desktopSaveResult{}, errors.New("no report is available to save")
	}
	report := cloneScanReport(*s.current.report)
	s.mu.Unlock()

	home, err := s.homeDir()
	if err != nil {
		return desktopSaveResult{}, fmt.Errorf("cannot determine the user home directory: %w", err)
	}
	path, err := s.save(report, home)
	if err != nil {
		return desktopSaveResult{}, fmt.Errorf("cannot save report: %w", err)
	}
	return desktopSaveResult{Path: path}, nil
}

func snapshotDesktopRun(run *desktopScanRun) desktopScanStateSnapshot {
	snapshot := desktopScanStateSnapshot{
		RunID:       run.id,
		Phase:       run.phase,
		Progress:    run.progress,
		RecentFiles: append([]string{}, run.recentFiles...),
		Error:       run.errText,
	}
	if run.report != nil {
		report := cloneScanReport(*run.report)
		snapshot.Report = &report
	}
	return snapshot
}

func cloneScanReport(report ScanReport) ScanReport {
	report.Processes = append([]Process{}, report.Processes...)
	report.Files = append([]FileRecord{}, report.Files...)
	report.Warnings = append([]string{}, report.Warnings...)
	report.Limitations = append([]string{}, report.Limitations...)
	return report
}
