//go:build windows && !legacy_native

package main

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"github.com/jchv/go-webview2/webviewloader"
)

const (
	desktopTitle       = "PC Checker"
	wmClose            = 0x0010
	wmNCDestroy        = 0x0082
	desktopMessageIcon = 0x0010
)

var (
	desktopUser32          = syscall.NewLazyDLL("user32.dll")
	desktopComctl32        = syscall.NewLazyDLL("comctl32.dll")
	desktopMessageBoxW     = desktopUser32.NewProc("MessageBoxW")
	desktopDefSubclassProc = desktopComctl32.NewProc("DefSubclassProc")
	desktopRemoveSubclass  = desktopComctl32.NewProc("RemoveWindowSubclass")
	desktopSetSubclass     = desktopComctl32.NewProc("SetWindowSubclass")
	desktopCloseState      *desktopState
	desktopSubclassProc    uintptr
)

//go:embed ui/desktop.html
var embeddedDesktopHTML []byte

type desktopStartResult struct {
	RunID int `json:"runId"`
}

func desktopMessage(text string) {
	desktopMessageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(text))),
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr(desktopTitle))),
		desktopMessageIcon,
	)
}

func desktopWindowSubclass(hwnd, message, wParam, lParam, subclassID, refData uintptr) uintptr {
	if message == wmClose && desktopCloseState != nil {
		desktopCloseState.cancelCurrentScan()
	}
	if message == wmNCDestroy {
		desktopRemoveSubclass.Call(hwnd, desktopSubclassProc, subclassID)
		desktopCloseState = nil
	}
	result, _, _ := desktopDefSubclassProc.Call(hwnd, message, wParam, lParam)
	return result
}

func installDesktopCloseHandler(view webview2.WebView, state *desktopState) error {
	if desktopSubclassProc == 0 {
		desktopSubclassProc = syscall.NewCallback(desktopWindowSubclass)
	}
	desktopCloseState = state
	hwnd := uintptr(view.Window())
	ok, _, callErr := desktopSetSubclass.Call(hwnd, desktopSubclassProc, 1, 0)
	if ok == 0 {
		desktopCloseState = nil
		return fmt.Errorf("could not install the window-close handler: %w", callErr)
	}
	return nil
}

func runDesktopWebView() error {
	version, err := webviewloader.GetInstalledVersion()
	if err != nil {
		desktopMessage("تعذّر التحقق من وجود WebView2 Runtime.\n\nثبّت Microsoft Edge WebView2 Runtime ثم أعد تشغيل PC Checker.\n\n" + err.Error())
		return fmt.Errorf("WebView2 runtime detection failed: %w", err)
	}
	if strings.TrimSpace(version) == "" {
		err := fmt.Errorf("Microsoft Edge WebView2 Runtime is not installed")
		desktopMessage("يتطلب PC Checker وجود Microsoft Edge WebView2 Runtime لفتح واجهته.\n\nثبّت WebView2 Runtime من Microsoft ثم أعد تشغيل التطبيق. لن يتم فتح متصفح أو استخدام بديل.")
		return err
	}

	cacheDir, err := os.UserCacheDir()
	if err != nil {
		desktopMessage("تعذّر تحديد مجلد ذاكرة المستخدم لتشغيل WebView2: " + err.Error())
		return fmt.Errorf("could not determine the user cache directory: %w", err)
	}
	profileDir := filepath.Join(cacheDir, "PC Checker", "WebView2Profile")
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		desktopMessage("تعذّر إنشاء مجلد ملف WebView2 في ذاكرة المستخدم: " + err.Error())
		return fmt.Errorf("could not create the WebView2 profile directory: %w", err)
	}

	view := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:    false,
		DataPath: profileDir,
		WindowOptions: webview2.WindowOptions{
			Title:  desktopTitle,
			Width:  980,
			Height: 760,
			Center: true,
		},
	})
	if view == nil {
		err := fmt.Errorf("WebView2 could not create a window")
		desktopMessage("تعذّر إنشاء نافذة PC Checker باستخدام WebView2.\n\nتحقق من تثبيت WebView2 Runtime ثم أعد تشغيل التطبيق.")
		return err
	}
	defer view.Destroy()

	state := newDesktopState(scanLocalWithProgress)
	defer state.cancelCurrentScan()
	if err := installDesktopCloseHandler(view, state); err != nil {
		desktopMessage("تعذّر تهيئة إغلاق نافذة PC Checker بأمان: " + err.Error())
		return err
	}

	view.Init("window.PCCheckerDesktop = true;")
	bindings := []struct {
		name string
		fn   interface{}
	}{
		{name: "pcGetConfig", fn: state.getConfig},
		{name: "pcStartScan", fn: func(folder string, consent bool) (desktopStartResult, error) {
			runID, err := state.startScan(folder, consent)
			if err != nil {
				return desktopStartResult{}, err
			}
			return desktopStartResult{RunID: runID}, nil
		}},
		{name: "pcGetScanState", fn: state.getScanState},
		{name: "pcCancelScan", fn: state.cancelScan},
		{name: "pcSaveReport", fn: state.saveScanReport},
	}
	for _, binding := range bindings {
		if err := view.Bind(binding.name, binding.fn); err != nil {
			desktopMessage(fmt.Sprintf("تعذّر ربط واجهة PC Checker بالخدمة المحلية (%s): %s", binding.name, err.Error()))
			return fmt.Errorf("could not bind %s: %w", binding.name, err)
		}
	}

	// Bind installs its RPC initialization scripts, so navigate only after all
	// bridge functions have been registered.
	view.SetHtml(string(embeddedDesktopHTML))
	view.Run()
	return nil
}

func main() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := runDesktopWebView(); err != nil {
		// Errors already surfaced through a native message box at their source.
		return
	}
}
