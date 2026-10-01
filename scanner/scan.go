package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	maxFiles     = 5000
	maxHashSize  = 64 << 20
	maxHashTotal = 256 << 20
)

type Process struct {
	Name string `json:"name"`
	PID  int    `json:"pid"`
}

type FileRecord struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	Modified       string `json:"modified"`
	SHA256         string `json:"sha256,omitempty"`
	ReviewReason   string `json:"reviewReason"`
	ReviewPriority int    `json:"reviewPriority"`
}

type ScanProgress struct {
	Stage      string
	FilePath   string
	FilesDone  int
	FilesTotal int
	Percent    int
}

type ScanReport struct {
	StartedAt   string       `json:"startedAt"`
	FinishedAt  string       `json:"finishedAt"`
	Folder      string       `json:"folder"`
	Complete    bool         `json:"complete"`
	Processes   []Process    `json:"processes"`
	Files       []FileRecord `json:"files"`
	FileCount   int          `json:"fileCount"`
	HashedCount int          `json:"hashedCount"`
	Warnings    []string     `json:"warnings"`
	Limitations []string     `json:"limitations"`
}

func defaultFiveMFolder() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "FiveM", "FiveM.app")
}

func validateFiveMFolder(folder string) (string, error) {
	if folder == "" || !filepath.IsAbs(folder) {
		return "", errors.New("اختر مسارًا كاملًا لمجلد FiveM.app أو FiveM")
	}
	folder = filepath.Clean(folder)
	base := filepath.Base(folder)
	if !strings.EqualFold(base, "FiveM.app") && !strings.EqualFold(base, "FiveM") {
		return "", errors.New("الفحص محدود بمجلد اسمه FiveM.app أو FiveM")
	}
	info, err := os.Lstat(folder)
	if err != nil {
		return "", fmt.Errorf("تعذّر الوصول إلى مجلد FiveM: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return "", errors.New("المسار يجب أن يكون مجلدًا عاديًا، وليس اختصارًا أو رابطًا")
	}
	resolved, err := filepath.EvalSymlinks(folder)
	if err != nil || !strings.EqualFold(filepath.Clean(resolved), folder) {
		return "", errors.New("لا يمكن فحص مجلد يمر عبر اختصار أو رابط لموقع آخر")
	}
	return folder, nil
}

func withinFolder(folder, path string) bool {
	relative, err := filepath.Rel(folder, path)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, ".."+string(os.PathSeparator))
}

func scanLocal(ctx context.Context, folder string, consent bool) (ScanReport, error) {
	return scanLocalWithProgress(ctx, folder, consent, nil)
}

func scanLocalWithProgress(ctx context.Context, folder string, consent bool, notify func(ScanProgress)) (ScanReport, error) {
	if !consent {
		return ScanReport{}, errors.New("الموافقة مطلوبة قبل الفحص")
	}
	folder, err := validateFiveMFolder(folder)
	if err != nil {
		return ScanReport{}, err
	}
	report := ScanReport{
		StartedAt: time.Now().UTC().Format(time.RFC3339),
		Folder:    folder,
		Complete:  true,
		Processes: []Process{},
		Files:     []FileRecord{},
		Warnings:  []string{},
		Limitations: []string{
			"هذه قائمة جرد وليست دليلًا قاطعًا على وجود غش. قد تكون الملفات والعمليات الظاهرة مشروعة.",
			"لا يفحص ذاكرة العمليات، الملفات المحذوفة، مجلدات أخرى، أو محتويات الملفات؛ ولا يرفع أي بيانات.",
			"يُستثنى محتوى cache و logs و crashes؛ فحص الملفات محدود بأول 5000 ملف، والبصمات مقيدة بالحجم.",
		},
	}

	progress := func(stage, path string, done, total, percent int) {
		if notify != nil {
			notify(ScanProgress{
				Stage:      stage,
				FilePath:   path,
				FilesDone:  done,
				FilesTotal: total,
				Percent:    percent,
			})
		}
	}
	finish := func() {
		report.Complete = len(report.Warnings) == 0
		report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	}

	progress("discovering", "", 0, 0, 0)
	filesTotal, err := countInventoryFiles(ctx, folder)
	if err != nil {
		report.Warnings = append(report.Warnings, "توقف اكتشاف الملفات: "+err.Error())
		finish()
		return report, err
	}
	progress("discovering", "", 0, filesTotal, 0)

	progress("processes", "", 0, filesTotal, 0)
	processes, err := listProcesses(ctx)
	if err != nil {
		report.Warnings = append(report.Warnings, "تعذّر جرد العمليات: "+err.Error())
	} else {
		report.Processes = processes
	}
	if err := ctx.Err(); err != nil {
		report.Warnings = append(report.Warnings, "توقف الفحص بسبب الإلغاء: "+err.Error())
		finish()
		return report, err
	}

	progress("files", "", 0, filesTotal, 0)
	lastPercent := 0
	cancellationWarningAdded := false
	inventoryErr := inventoryFilesWithProgress(ctx, &report, func(path string, done int) {
		percent := 0
		if filesTotal > 0 {
			percent = done * 99 / filesTotal
			if percent > 99 {
				percent = 99
			}
		}
		if percent < lastPercent {
			percent = lastPercent
		}
		lastPercent = percent
		progress("files", path, done, filesTotal, percent)
	})
	if inventoryErr != nil {
		report.Warnings = append(report.Warnings, "توقف جرد الملفات: "+inventoryErr.Error())
		if ctx.Err() != nil {
			report.Warnings = append(report.Warnings, "توقف الفحص بسبب الإلغاء: "+ctx.Err().Error())
			cancellationWarningAdded = true
		}
	}
	sortReviewFiles(report.Files)
	if err := ctx.Err(); err != nil {
		if !cancellationWarningAdded {
			report.Warnings = append(report.Warnings, "توقف الفحص بسبب الإلغاء: "+err.Error())
		}
		finish()
		return report, err
	}
	finish()
	if inventoryErr != nil {
		return report, inventoryErr
	}
	progress("done", "", report.FileCount, filesTotal, 100)
	return report, nil
}

func listProcesses(ctx context.Context) ([]Process, error) {
	if runtime.GOOS != "windows" {
		return nil, errors.New("جرد العمليات متاح في برنامج ويندوز فقط")
	}
	command := exec.CommandContext(ctx, "tasklist.exe", "/FO", "CSV", "/NH")
	hideTasklistConsole(command)
	output, err := command.Output()
	if err != nil {
		return nil, err
	}
	text, err := decodeTasklist(output)
	if err != nil {
		return nil, err
	}
	return parseTasklist([]byte(text))
}

func parseTasklist(output []byte) ([]Process, error) {
	reader := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(output), "\ufeff")))
	reader.FieldsPerRecord = -1
	rows, err := reader.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("تعذّر قراءة قائمة العمليات: %w", err)
	}
	processes := make([]Process, 0, len(rows))
	malformed := 0
	for _, row := range rows {
		if len(row) < 2 {
			malformed++
			continue
		}
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, row[1])
		pid, err := strconv.Atoi(digits)
		// tasklist includes the valid System Idle Process with PID 0.
		if err != nil || pid < 0 || strings.TrimSpace(row[0]) == "" {
			malformed++
			continue
		}
		processes = append(processes, Process{Name: row[0], PID: pid})
	}
	if malformed > 0 {
		return nil, fmt.Errorf("تعذّر تفسير %d صفوف من قائمة العمليات؛ لا يُعرض جرد ناقص دون تنبيه", malformed)
	}
	if len(processes) == 0 {
		return nil, errors.New("لم تُرجع أداة ويندوز أي عملية قابلة للقراءة")
	}
	sort.Slice(processes, func(i, j int) bool {
		if processes[i].Name == processes[j].Name {
			return processes[i].PID < processes[j].PID
		}
		return strings.ToLower(processes[i].Name) < strings.ToLower(processes[j].Name)
	})
	return processes, nil
}

type cancelReader struct {
	ctx context.Context
	src io.Reader
}

func (r cancelReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.src.Read(p)
}

func inventoryFiles(ctx context.Context, report *ScanReport) error {
	return inventoryFilesWithProgress(ctx, report, nil)
}

func countInventoryFiles(ctx context.Context, folder string) (int, error) {
	count := 0
	limitReached := errors.New("بلغ جرد الملفات حد 5000 ملف")
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			return nil
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !withinFolder(folder, resolved) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != folder {
				switch strings.ToLower(entry.Name()) {
				case "cache", "logs", "crashes":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if count >= maxFiles {
			return limitReached
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			return nil
		}
		count++
		return nil
	})
	if errors.Is(err, limitReached) {
		return count, nil
	}
	return count, err
}

func inventoryFilesWithProgress(ctx context.Context, report *ScanReport, onFile func(path string, done int)) error {
	var hashedBytes int64
	skippedHashes := 0
	skippedLinks := 0
	limitReached := errors.New("بلغ جرد الملفات حد 5000 ملف")
	err := filepath.WalkDir(report.Folder, func(path string, entry fs.DirEntry, walkErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if walkErr != nil {
			report.Warnings = append(report.Warnings, "تعذّر الوصول إلى: "+path+" — "+walkErr.Error())
			return nil
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err != nil || !withinFolder(report.Folder, resolved) {
			report.Warnings = append(report.Warnings, "تُرك مسار خارج نطاق المجلد أو غير قابل للتحقق: "+path)
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			if path != report.Folder {
				switch strings.ToLower(entry.Name()) {
				case "cache", "logs", "crashes":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			skippedLinks++
			return nil
		}
		if report.FileCount >= maxFiles {
			return limitReached
		}
		info, err := entry.Info()
		if err != nil {
			report.Warnings = append(report.Warnings, "تعذّر قراءة بيانات: "+path+" — "+err.Error())
			return nil
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		relative, err := filepath.Rel(report.Folder, path)
		if err != nil {
			return err
		}
		record := FileRecord{
			Path:     filepath.ToSlash(relative),
			Size:     info.Size(),
			Modified: info.ModTime().UTC().Format(time.RFC3339),
		}
		record.ReviewReason, record.ReviewPriority = fileReviewInfo(path)
		report.FileCount++
		ext := strings.ToLower(filepath.Ext(path))
		if ext == ".asi" || ext == ".dll" || ext == ".exe" {
			budget := int64(maxHashTotal) - hashedBytes
			if budget > maxHashSize {
				budget = maxHashSize
			}
			if info.Size() > budget {
				skippedHashes++
			} else {
				file, err := os.Open(path)
				if err != nil {
					report.Warnings = append(report.Warnings, "تعذّر فتح: "+relative+" — "+err.Error())
				} else {
					actualPath, pathErr := openedFilePath(file)
					if pathErr != nil || !withinFolder(report.Folder, actualPath) {
						report.Warnings = append(report.Warnings, "تُرك ملف لم نتحقق من بقائه ضمن المجلد: "+relative)
					} else {
						hash := sha256.New()
						n, hashErr := io.Copy(hash, io.LimitReader(cancelReader{ctx: ctx, src: file}, budget+1))
						if hashErr != nil {
							report.Warnings = append(report.Warnings, "تعذّر حساب بصمة: "+relative+" — "+hashErr.Error())
						} else if n > budget {
							skippedHashes++
						} else {
							record.SHA256 = hex.EncodeToString(hash.Sum(nil))
							hashedBytes += n
							report.HashedCount++
						}
					}
					_ = file.Close()
				}
			}
		}
		report.Files = append(report.Files, record)
		if onFile != nil {
			onFile(record.Path, report.FileCount)
		}
		return nil
	})
	if errors.Is(err, limitReached) {
		report.Warnings = append(report.Warnings, limitReached.Error()+"؛ النتائج جزئية")
		err = nil
	}
	if skippedLinks > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf("تُرك %d رابطًا رمزيًا دون تتبع", skippedLinks))
	}
	if skippedHashes > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf("تُركت بصمات %d ملف بسبب حدود الحجم", skippedHashes))
	}
	return err
}

func fileReviewInfo(path string) (string, int) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".asi":
		return "امتداد .asi يشير إلى ملف إضافة؛ الامتداد وحده لا يثبت الضرر.", 1
	case ".dll":
		return "امتداد .dll يشير إلى مكتبة؛ الامتداد وحده لا يثبت الضرر.", 1
	case ".exe":
		return "امتداد .exe يشير إلى ملف تنفيذي؛ الامتداد وحده لا يثبت الضرر.", 1
	default:
		return "", 0
	}
}

func sortReviewFiles(files []FileRecord) {
	for i := range files {
		if files[i].ReviewReason == "" && files[i].ReviewPriority == 0 {
			files[i].ReviewReason, files[i].ReviewPriority = fileReviewInfo(files[i].Path)
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		return files[i].ReviewPriority > files[j].ReviewPriority
	})
}

func renderReportVisible(report ScanReport, visibleFiles int) string {
	var output strings.Builder
	status := "مكتمل"
	if !report.Complete {
		status = "جزئي"
	}
	fmt.Fprintf(&output, "حالة الفحص: %s\r\n", status)
	for _, warning := range report.Warnings {
		fmt.Fprintf(&output, "تحذير: %s\r\n", warning)
	}
	fmt.Fprintf(&output, "الملفات: %d — الملفات المفحوصة: %d — البصمات: %d — العمليات: %d\r\n",
		report.FileCount, len(report.Files), report.HashedCount, len(report.Processes))

	files := append([]FileRecord(nil), report.Files...)
	sortReviewFiles(files)
	maxVisibleFiles := len(files)
	if maxVisibleFiles > 20 {
		maxVisibleFiles = 20
	}
	if visibleFiles < 0 {
		visibleFiles = 0
	} else if visibleFiles > maxVisibleFiles {
		visibleFiles = maxVisibleFiles
	}
	viewStatus := "كامل"
	if visibleFiles < len(files) {
		viewStatus = "جزئي"
	}
	fmt.Fprintf(&output, "عرض %s: %d من %d ملفًا ضمن التقرير\r\n", viewStatus, visibleFiles, len(files))
	output.WriteString("الملفات (أولوية المراجعة بحسب نوع الملف):\r\n")
	for _, file := range files[:visibleFiles] {
		fmt.Fprintf(&output, "- %s", file.Path)
		if file.ReviewReason != "" {
			fmt.Fprintf(&output, " — %s", file.ReviewReason)
		}
		output.WriteString("\r\n")
	}

	output.WriteString("العمليات:\r\n")
	for i, process := range report.Processes {
		if i >= 20 {
			break
		}
		fmt.Fprintf(&output, "- %s (PID %d)\r\n", process.Name, process.PID)
	}
	return output.String()
}
