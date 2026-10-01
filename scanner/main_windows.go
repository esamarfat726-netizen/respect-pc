//go:build windows && legacy_native

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wsOverlappedWindow = 0x00cf0000
	wsChild            = 0x40000000
	wsVisible          = 0x10000000
	wsTabStop          = 0x00010000
	wsBorder           = 0x00800000
	wsVScroll          = 0x00200000
	esAutoHScroll      = 0x0080
	esAutoVScroll      = 0x0040
	esMultiline        = 0x0004
	esReadOnly         = 0x0800
	bsAutoCheckbox     = 0x0003
	bsMultiline        = 0x2000
	wmCommand          = 0x0111
	wmDestroy          = 0x0002
	wmSetFont          = 0x0030
	wmScanDone         = 0x8001
	bmGetCheck         = 0x00f0
	bstChecked         = 1
	idConsent          = 1001
	idStart            = 1002
	idSave             = 1003
	mbIconError        = 0x0010
	mbIconInfo         = 0x0040
)

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	gdi32                = syscall.NewLazyDLL("gdi32.dll")
	registerClassExW     = user32.NewProc("RegisterClassExW")
	createWindowExW      = user32.NewProc("CreateWindowExW")
	defWindowProcW       = user32.NewProc("DefWindowProcW")
	showWindow           = user32.NewProc("ShowWindow")
	updateWindow         = user32.NewProc("UpdateWindow")
	getMessageW          = user32.NewProc("GetMessageW")
	translateMessage     = user32.NewProc("TranslateMessage")
	dispatchMessageW     = user32.NewProc("DispatchMessageW")
	postQuitMessage      = user32.NewProc("PostQuitMessage")
	postMessageW         = user32.NewProc("PostMessageW")
	setWindowTextW       = user32.NewProc("SetWindowTextW")
	getWindowTextW       = user32.NewProc("GetWindowTextW")
	getWindowTextLengthW = user32.NewProc("GetWindowTextLengthW")
	enableWindow         = user32.NewProc("EnableWindow")
	sendMessageW         = user32.NewProc("SendMessageW")
	messageBoxW          = user32.NewProc("MessageBoxW")
	loadCursorW          = user32.NewProc("LoadCursorW")
	getModuleHandleW     = kernel32.NewProc("GetModuleHandleW")
	getStockObject       = gdi32.NewProc("GetStockObject")
	window               nativeWindow
)

type point struct{ X, Y int32 }

type windowMessage struct {
	Handle   uintptr
	Message  uint32
	_        uint32
	WParam   uintptr
	LParam   uintptr
	Time     uint32
	Position point
	Private  uint32
}

type windowClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClassExtra int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	SmallIcon  uintptr
}

type nativeWindow struct {
	handle            uintptr
	folder            uintptr
	consent           uintptr
	start             uintptr
	save              uintptr
	status            uintptr
	summary           uintptr
	currentFile       uintptr
	dial              uintptr
	footer            uintptr
	busy              bool
	stopping          bool
	cancel            context.CancelFunc
	mu                sync.Mutex
	report            *ScanReport
	scanErr           error
	live              ScanProgress
	recentFiles       []string
	displayedProgress float64
	resultVisible     int
	revealTicks       int
}

func message(text string, flags uintptr) {
	messageBoxW.Call(window.handle, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text))), uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("PC Checker"))), flags)
}

func setText(handle uintptr, text string) {
	setWindowTextW.Call(handle, uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text))))
}

func textOf(handle uintptr) string {
	length, _, _ := getWindowTextLengthW.Call(handle)
	text := make([]uint16, length+1)
	getWindowTextW.Call(handle, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return syscall.UTF16ToString(text)
}

func checked() bool {
	value, _, _ := sendMessageW.Call(window.consent, bmGetCheck, 0, 0)
	return value == bstChecked
}

func control(className, caption string, x, y, width, height int32, style, id uintptr) (uintptr, error) {
	instance, _, _ := getModuleHandleW.Call(0)
	handle, _, err := createWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(className))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(caption))),
		wsChild|wsVisible|style,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height),
		window.handle, id, instance, 0,
	)
	if handle == 0 {
		return 0, fmt.Errorf("تعذّر إنشاء واجهة ويندوز: %w", err)
	}
	font, _, _ := getStockObject.Call(17) // DEFAULT_GUI_FONT
	sendMessageW.Call(handle, wmSetFont, font, 1)
	return handle, nil
}

func buildControls() error {
	items := []struct {
		className, caption  string
		x, y, width, height int32
		style, id           uintptr
		place               *uintptr
	}{
		{"STATIC", "PC Checker — فحص محلي على هذا الجهاز", 24, 20, 690, 30, 0, 0, nil},
		{"STATIC", "جرد محلي للعمليات وملفات FiveM. لا يرفع بيانات ولا يغيّر ملفاتك.\r\nالأولوية للمراجعة حسب نوع الملف؛ ليست حكمًا بوجود غش أو برمجية خبيثة.", 24, 52, 690, 42, 0, 0, nil},
		{"STATIC", "مسار مجلد FiveM.app أو FiveM:", 24, 100, 690, 20, 0, 0, nil},
		{"EDIT", defaultFiveMFolder(), 24, 124, 678, 29, wsBorder | wsTabStop | esAutoHScroll, 0, &window.folder},
		{"BUTTON", "أوافق على جرد العمليات وملفات المجلد المحدد على جهازي. أفهم أن التقرير يبقى محليًا ولا يثبت وجود غش.", 24, 166, 680, 48, wsTabStop | bsAutoCheckbox | bsMultiline, idConsent, &window.consent},
		{"BUTTON", "ابدأ الفحص المحلي", 24, 220, 175, 34, wsTabStop, idStart, &window.start},
		{"BUTTON", "حفظ التقرير JSON", 211, 220, 172, 34, wsTabStop, idSave, &window.save},
		{"PCCheckerDial", "", 280, 267, 150, 150, 0, 0, &window.dial},
		{"STATIC", "بانتظار الموافقة.", 24, 429, 678, 28, 0, 0, &window.status},
		{"STATIC", "", 24, 461, 678, 33, 0, 0, &window.currentFile},
		{"EDIT", "تظهر الملفات هنا أثناء الجرد، ثم تظهر النتائج تدريجيًا مع أولوية المراجعة أولًا.", 24, 500, 678, 150, wsBorder | wsVScroll | esMultiline | esReadOnly | esAutoVScroll, 0, &window.summary},
		{"STATIC", "جرد فقط، وليس كشفًا مؤكدًا للغش. cache و logs و crashes مستثناة. لا يطلب UAC.", 24, 660, 690, 28, 0, 0, &window.footer},
	}
	for _, item := range items {
		handle, err := control(item.className, item.caption, item.x, item.y, item.width, item.height, item.style, item.id)
		if err != nil {
			return err
		}
		if item.place != nil {
			*item.place = handle
		}
	}
	enableWindow.Call(window.start, 0)
	enableWindow.Call(window.save, 0)
	layoutControls()
	return nil
}

func beginScan() {
	if window.busy {
		if window.cancel != nil {
			window.cancel()
		}
		window.stopping = true
		enableWindow.Call(window.start, 0)
		setText(window.status, "جاري إيقاف الفحص...")
		return
	}
	if !checked() {
		message("وافق على النطاق المعروض قبل بدء الفحص.", mbIconError)
		return
	}
	window.mu.Lock()
	window.report = nil
	window.scanErr = nil
	window.live = ScanProgress{Stage: "discovering"}
	window.recentFiles = nil
	window.mu.Unlock()
	window.resultVisible = 0
	window.revealTicks = 0
	window.displayedProgress = 0
	window.stopping = false
	invalidateRect.Call(window.dial, 0, 0)
	enableWindow.Call(window.save, 0)
	setText(window.summary, "لم يبدأ فحص جديد بعد.")
	folder, err := validateFiveMFolder(strings.TrimSpace(textOf(window.folder)))
	if err != nil {
		setText(window.status, "لم يبدأ الفحص؛ صحح مسار مجلد FiveM.")
		message(err.Error(), mbIconError)
		return
	}
	if err := startUITimer(); err != nil {
		message(err.Error(), mbIconError)
		return
	}
	window.busy = true
	enableWindow.Call(window.consent, 0)
	enableWindow.Call(window.folder, 0)
	setText(window.start, "إيقاف الفحص")
	setText(window.status, "جاري جرد العمليات وملفات FiveM... قد يستغرق ذلك قليلًا.")
	setText(window.summary, "الرجاء الانتظار؛ لن يتم إرسال التقرير إلى أي جهة.")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	window.cancel = cancel
	go func() {
		defer cancel()
		report, scanErr := scanLocalWithProgress(ctx, folder, true, func(progress ScanProgress) {
			window.mu.Lock()
			window.live = progress
			if progress.Stage == "files" && progress.FilePath != "" {
				if len(window.recentFiles) == 0 || window.recentFiles[len(window.recentFiles)-1] != progress.FilePath {
					window.recentFiles = append(window.recentFiles, progress.FilePath)
					if len(window.recentFiles) > 8 {
						window.recentFiles = window.recentFiles[len(window.recentFiles)-8:]
					}
				}
			}
			window.mu.Unlock()
		})
		window.mu.Lock()
		if report.StartedAt != "" {
			window.report = &report
		}
		window.scanErr = scanErr
		window.mu.Unlock()
		postMessageW.Call(window.handle, wmScanDone, 0, 0)
	}()
}

func finishScan() {
	window.busy = false
	window.cancel = nil
	enableWindow.Call(window.consent, 1)
	enableWindow.Call(window.folder, 1)
	enableWindow.Call(window.start, boolToUintptr(checked()))
	setText(window.start, "ابدأ الفحص المحلي")
	window.mu.Lock()
	report, scanErr := window.report, window.scanErr
	window.mu.Unlock()
	if scanErr != nil && report == nil {
		setText(window.status, "لم يكتمل الفحص.")
		setText(window.summary, scanErr.Error())
		return
	}
	if report == nil {
		setText(window.status, "لم يُنتج الفحص تقريرًا.")
		return
	}
	if report.Complete {
		setText(window.status, "اكتمل الجرد المحلي. يمكنك مراجعة النتيجة وحفظها.")
	} else {
		setText(window.status, "الجرد جزئي أو غير مكتمل؛ راجع التنبيهات قبل الحفظ.")
	}
	setText(window.currentFile, "النتائج مرتبة حسب أولوية المراجعة، وليست خطورة مؤكدة.")
	setText(window.summary, renderReportVisible(*report, 0))
	enableWindow.Call(window.save, 1)
}

func boolToUintptr(value bool) uintptr {
	if value {
		return 1
	}
	return 0
}

func saveReport() {
	window.mu.Lock()
	report := window.report
	window.mu.Unlock()
	if report == nil {
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		message("تعذّر تحديد مجلد المستخدم: "+err.Error(), mbIconError)
		return
	}
	path, err := saveReportJSON(*report, home)
	if err != nil {
		message("تعذّر حفظ التقرير: "+err.Error(), mbIconError)
		return
	}
	message("حُفظ التقرير محليًا في:\r\n"+filepath.Clean(path), mbIconInfo)
}

func windowProcedure(hwnd, event, wparam uintptr, lparam unsafe.Pointer) uintptr {
	switch event {
	case 0x0138, 0x0135: // WM_CTLCOLORSTATIC, WM_CTLCOLORBTN
		return nativeControlColor(wparam, false)
	case 0x0133: // WM_CTLCOLOREDIT
		return nativeControlColor(wparam, true)
	case wmTimer:
		if wparam == uiTimerID {
			animateScan()
		}
		return 0
	case wmSize:
		layoutControls()
		return 0
	case wmGetMinMaxInfo:
		limits := (*nativeMinMax)(lparam)
		limits.MinTrackSize = point{740, 710}
		return 0
	case wmCommand:
		switch wparam & 0xffff {
		case idConsent:
			if !window.busy {
				enableWindow.Call(window.start, boolToUintptr(checked()))
			}
		case idStart:
			beginScan()
		case idSave:
			saveReport()
		}
		return 0
	case wmScanDone:
		finishScan()
		return 0
	case wmDestroy:
		killTimer.Call(hwnd, uiTimerID)
		if window.cancel != nil {
			window.cancel()
		}
		postQuitMessage.Call(0)
		return 0
	}
	value, _, _ := defWindowProcW.Call(hwnd, event, wparam, uintptr(lparam))
	return value
}

func runNativeUI() error {
	instance, _, _ := getModuleHandleW.Call(0)
	if err := registerDial(instance); err != nil {
		return err
	}
	windowBackground, _, _ = createSolidBrush.Call(rgb(23, 17, 29))
	controlBackground, _, _ = createSolidBrush.Call(rgb(35, 25, 43))
	if windowBackground == 0 || controlBackground == 0 {
		return fmt.Errorf("تعذّر إنشاء ألوان الواجهة")
	}
	defer deleteObject.Call(windowBackground)
	defer deleteObject.Call(controlBackground)
	cursor, _, _ := loadCursorW.Call(0, 32512) // IDC_ARROW
	className := syscall.StringToUTF16Ptr("PCCheckerNative")
	wc := windowClassEx{
		Size: uint32(unsafe.Sizeof(windowClassEx{})), WndProc: syscall.NewCallback(windowProcedure),
		Instance: instance, Cursor: cursor, Background: windowBackground, ClassName: className,
	}
	if atom, _, err := registerClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("تعذّر تهيئة نافذة ويندوز: %w", err)
	}
	handle, _, err := createWindowExW.Call(0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("PC Checker — فحص محلي"))),
		wsOverlappedWindow|0x02000000, 100, 20, 780, 750, 0, 0, instance, 0)
	if handle == 0 {
		return fmt.Errorf("تعذّر فتح التطبيق: %w", err)
	}
	window.handle = handle
	if err := buildControls(); err != nil {
		return err
	}
	showWindow.Call(handle, 1)
	updateWindow.Call(handle)
	var msg windowMessage
	for {
		result, _, err := getMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(result) == -1 {
			return fmt.Errorf("توقف استقبال رسائل النافذة: %w", err)
		}
		if result == 0 {
			break
		}
		handled, _, _ := isDialogMessageW.Call(handle, uintptr(unsafe.Pointer(&msg)))
		if handled == 0 {
			translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
			dispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}
	return nil
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := runNativeUI(); err != nil {
		message(err.Error(), mbIconError)
	}
}
