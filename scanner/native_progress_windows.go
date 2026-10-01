//go:build windows && legacy_native

package main

import (
	"fmt"
	"math"
	"strings"
	"syscall"
	"unsafe"
)

const (
	wmPaint         = 0x000f
	wmTimer         = 0x0113
	wmSize          = 0x0005
	wmGetMinMaxInfo = 0x0024
	uiTimerID       = 1
)

var (
	windowBackground       uintptr
	controlBackground      uintptr
	beginPaint             = user32.NewProc("BeginPaint")
	endPaint               = user32.NewProc("EndPaint")
	fillRect               = user32.NewProc("FillRect")
	drawTextW              = user32.NewProc("DrawTextW")
	invalidateRect         = user32.NewProc("InvalidateRect")
	setTimer               = user32.NewProc("SetTimer")
	killTimer              = user32.NewProc("KillTimer")
	moveWindow             = user32.NewProc("MoveWindow")
	getClientRect          = user32.NewProc("GetClientRect")
	isDialogMessageW       = user32.NewProc("IsDialogMessageW")
	createPen              = gdi32.NewProc("CreatePen")
	createSolidBrush       = gdi32.NewProc("CreateSolidBrush")
	selectObject           = gdi32.NewProc("SelectObject")
	deleteObject           = gdi32.NewProc("DeleteObject")
	ellipse                = gdi32.NewProc("Ellipse")
	arc                    = gdi32.NewProc("Arc")
	setArcDirection        = gdi32.NewProc("SetArcDirection")
	setBkMode              = gdi32.NewProc("SetBkMode")
	setBkColor             = gdi32.NewProc("SetBkColor")
	setTextColor           = gdi32.NewProc("SetTextColor")
	createFontW            = gdi32.NewProc("CreateFontW")
	createCompatibleDC     = gdi32.NewProc("CreateCompatibleDC")
	createCompatibleBitmap = gdi32.NewProc("CreateCompatibleBitmap")
	deleteDC               = gdi32.NewProc("DeleteDC")
	bitBlt                 = gdi32.NewProc("BitBlt")
)

type nativeRect struct{ Left, Top, Right, Bottom int32 }
type nativePaint struct {
	DC                   uintptr
	Erase                int32
	Rect                 nativeRect
	Restore, Incremental int32
	Reserved             [32]byte
}
type nativeMinMax struct {
	Reserved, MaxSize, MaxPosition, MinTrackSize, MaxTrackSize point
}

func rgb(red, green, blue uintptr) uintptr { return red | green<<8 | blue<<16 }

func registerDial(instance uintptr) error {
	wc := windowClassEx{
		Size:      uint32(unsafe.Sizeof(windowClassEx{})),
		WndProc:   syscall.NewCallback(dialProcedure),
		Instance:  instance,
		ClassName: syscall.StringToUTF16Ptr("PCCheckerDial"),
	}
	if atom, _, err := registerClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("تعذّر إنشاء شريط التقدم الدائري: %w", err)
	}
	return nil
}

func dialProcedure(hwnd, event, wparam, lparam uintptr) uintptr {
	if event != wmPaint {
		value, _, _ := defWindowProcW.Call(hwnd, event, wparam, lparam)
		return value
	}
	var paint nativePaint
	dc, _, _ := beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	if dc != 0 {
		var rect nativeRect
		getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rect)))
		memory, _, _ := createCompatibleDC.Call(dc)
		bitmap, _, _ := createCompatibleBitmap.Call(dc, uintptr(rect.Right), uintptr(rect.Bottom))
		if memory != 0 && bitmap != 0 {
			old, _, _ := selectObject.Call(memory, bitmap)
			drawDial(memory, rect)
			bitBlt.Call(dc, 0, 0, uintptr(rect.Right), uintptr(rect.Bottom), memory, 0, 0, 0x00cc0020)
			selectObject.Call(memory, old)
		} else {
			drawDial(dc, rect)
		}
		if bitmap != 0 {
			deleteObject.Call(bitmap)
		}
		if memory != 0 {
			deleteDC.Call(memory)
		}
	}
	endPaint.Call(hwnd, uintptr(unsafe.Pointer(&paint)))
	return 0
}

func drawDial(dc uintptr, rect nativeRect) {
	background, _, _ := createSolidBrush.Call(rgb(23, 17, 29))
	fillRect.Call(dc, uintptr(unsafe.Pointer(&rect)), background)
	deleteObject.Call(background)
	nullBrush, _, _ := getStockObject.Call(5)
	oldBrush, _, _ := selectObject.Call(dc, nullBrush)
	track, _, _ := createPen.Call(0, 9, rgb(62, 49, 73))
	oldPen, _, _ := selectObject.Call(dc, track)
	const inset = 12
	right, bottom := rect.Right-inset, rect.Bottom-inset
	ellipse.Call(dc, inset, inset, uintptr(right), uintptr(bottom))
	progress, _, _ := createPen.Call(0, 9, rgb(194, 144, 238))
	selectObject.Call(dc, progress)
	value := math.Max(0, math.Min(100, window.displayedProgress))
	if value >= 99.95 {
		ellipse.Call(dc, inset, inset, uintptr(right), uintptr(bottom))
	} else if value >= .5 {
		cx, cy := float64(rect.Right)/2, float64(rect.Bottom)/2
		angle := (value / 100 * 2 * math.Pi) - math.Pi/2
		x := int32(cx + (cx-inset)*math.Cos(angle))
		y := int32(cy + (cy-inset)*math.Sin(angle))
		setArcDirection.Call(dc, 2) // AD_CLOCKWISE
		arc.Call(dc, inset, inset, uintptr(right), uintptr(bottom), uintptr(int32(cx)), inset, uintptr(x), uintptr(y))
	}
	selectObject.Call(dc, oldPen)
	selectObject.Call(dc, oldBrush)
	deleteObject.Call(track)
	deleteObject.Call(progress)

	font, _, _ := createFontW.Call(uintptr(^uintptr(27)), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0,
		uintptr(unsafe.Pointer(syscall.StringToUTF16Ptr("Segoe UI"))))
	oldFont, _, _ := selectObject.Call(dc, font)
	setBkMode.Call(dc, 1)
	setTextColor.Call(dc, rgb(234, 210, 247))
	caption := syscall.StringToUTF16Ptr(fmt.Sprintf("%.0f%%", value))
	drawTextW.Call(dc, uintptr(unsafe.Pointer(caption)), uintptr(^uintptr(0)), uintptr(unsafe.Pointer(&rect)), 0x0001|0x0004|0x0020)
	selectObject.Call(dc, oldFont)
	if font != 0 {
		deleteObject.Call(font)
	}
}

func nativeControlColor(dc uintptr, editable bool) uintptr {
	setTextColor.Call(dc, rgb(234, 210, 247))
	if editable {
		setBkColor.Call(dc, rgb(35, 25, 43))
		return controlBackground
	}
	setBkColor.Call(dc, rgb(23, 17, 29))
	return windowBackground
}

func layoutControls() {
	if window.folder == 0 {
		return
	}
	var rect nativeRect
	getClientRect.Call(window.handle, uintptr(unsafe.Pointer(&rect)))
	width, height := rect.Right, rect.Bottom
	moveWindow.Call(window.dial, uintptr((width-150)/2), 267, 150, 150, 1)
	for _, row := range []struct {
		handle uintptr
		y, h   int32
	}{
		{window.folder, 124, 29}, {window.consent, 166, 48},
		{window.status, 429, 28}, {window.currentFile, 461, 33},
		{window.summary, 500, height - 545}, {window.footer, height - 34, 28},
	} {
		moveWindow.Call(row.handle, 24, uintptr(row.y), uintptr(width-48), uintptr(max(row.h, 20)), 1)
	}
}

func startUITimer() error {
	if timer, _, err := setTimer.Call(window.handle, uiTimerID, 50, 0); timer == 0 {
		return fmt.Errorf("تعذّر بدء تحديث عرض التقدم: %w", err)
	}
	return nil
}

func animateScan() {
	window.mu.Lock()
	live := window.live
	recent := append([]string(nil), window.recentFiles...)
	report := window.report
	window.mu.Unlock()
	target := float64(live.Percent)
	diff := target - window.displayedProgress
	if math.Abs(diff) < .15 {
		window.displayedProgress = target
	} else {
		window.displayedProgress += diff * .25
	}
	invalidateRect.Call(window.dial, 0, 0)
	if window.busy {
		if !window.stopping {
			switch live.Stage {
			case "discovering":
				setText(window.status, "جاري حصر ملفات المجلد لتحديد التقدم الحقيقي...")
			case "processes":
				setText(window.status, "جاري جرد العمليات المحلية...")
			default:
				setText(window.status, fmt.Sprintf("جرد الملفات: %d / %d — %d%%", live.FilesDone, live.FilesTotal, live.Percent))
			}
		}
		setText(window.currentFile, live.FilePath)
		if len(recent) > 0 {
			setText(window.summary, "آخر الملفات التي انتهى جردها:\r\n"+strings.Join(recent, "\r\n"))
		}
		return
	}
	if report != nil && window.resultVisible < min(20, len(report.Files)) {
		window.revealTicks++
		if window.revealTicks%2 == 0 {
			window.resultVisible++
			setText(window.summary, renderReportVisible(*report, window.resultVisible))
		}
		return
	}
	if math.Abs(target-window.displayedProgress) < .15 {
		killTimer.Call(window.handle, uiTimerID)
	}
}
