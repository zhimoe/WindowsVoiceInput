//go:build windows

package platform

import (
	"fmt"
	"math/rand/v2"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"
)

const (
	wmPaint         = 0x000f
	wmEraseBkgnd    = 0x0014
	wmOverlayUpdate = 0x8003

	wsPopup                   = 0x80000000
	wsExTopmost               = 0x00000008
	wsExTransparent           = 0x00000020
	wsExToolWindow            = 0x00000080
	wsExNoActivate            = 0x08000000
	swHide                    = 0
	swShowNoActivate          = 4
	hwndTopmost               = ^uintptr(0)
	swpNoActivate             = 0x0010
	swpShowWindow             = 0x0040
	spiGetWorkArea            = 0x0030
	monitorDefaultToNearest   = 0x00000002
	dtSingleLine              = 0x0020
	dtVCenter                 = 0x0004
	dtEndEllipsis             = 0x8000
	dtNoPrefix                = 0x0800
	transparent               = 1
	defaultGUIFont            = 17
	psSolid                   = 0
	dwmWindowCornerPreference = 33
	dwmWindowCornerRound      = 2
	dpiAwarenessPerMonitorV2  = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 (-4).
	defaultDPI                = 96

	overlayHeight       = 50
	overlayWidth        = 460
	overlayMargin       = 24
	overlayBottomMargin = 20
	overlayCornerRadius = 14
)

type rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type paintStruct struct {
	DC        uintptr
	Erase     int32
	Paint     rect
	Restore   int32
	IncUpdate int32
	Reserved  [32]byte
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

type overlay struct {
	mu            sync.Mutex
	hwnd          uintptr
	text          string
	envelope      float64
	visible       bool
	anchor        uintptr
	dpi           int
	nativeCorners bool
}

var (
	activeOverlay       atomic.Pointer[overlay]
	overlayWindowProcCB = syscall.NewCallback(overlayWindowProc)
)

func createOverlay(instance uintptr) (*overlay, error) {
	className, err := syscall.UTF16PtrFromString("VoiceInputOverlayWindow")
	if err != nil {
		return nil, fmt.Errorf("encode overlay window class: %w", err)
	}
	class := windowClassEx{
		Size:       uint32(unsafe.Sizeof(windowClassEx{})),
		WindowProc: overlayWindowProcCB,
		Instance:   instance,
		ClassName:  className,
	}
	if atom, _, callErr := registerClassExW.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return nil, fmt.Errorf("register overlay window class: %w", callErr)
	}
	title, err := syscall.UTF16PtrFromString("VoiceInput Status")
	if err != nil {
		return nil, fmt.Errorf("encode overlay window title: %w", err)
	}
	hwnd, _, callErr := createWindowExW.Call(
		wsExTopmost|wsExTransparent|wsExToolWindow|wsExNoActivate,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsPopup,
		0, 0, overlayWidth, overlayHeight,
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		return nil, fmt.Errorf("create overlay window: %w", callErr)
	}
	window := &overlay{hwnd: hwnd, text: "正在聆听…", dpi: defaultDPI}
	window.nativeCorners = enableNativeCorners(hwnd)
	activeOverlay.Store(window)
	return window, nil
}

func ShowOverlay(text string) {
	if window := activeOverlay.Load(); window != nil {
		window.update(text, 0, true, true, false)
	}
}

func AnchorOverlay(windowHandle uintptr) {
	if window := activeOverlay.Load(); window != nil {
		window.mu.Lock()
		window.anchor = windowHandle
		window.mu.Unlock()
	}
}

func UpdateOverlayText(text string) {
	if window := activeOverlay.Load(); window != nil {
		window.update(text, 0, false, true, false)
	}
}

func UpdateOverlayLevel(level float64) {
	if window := activeOverlay.Load(); window != nil {
		window.update("", max(0, min(level, 1)), false, false, true)
	}
}

func HideOverlay() {
	if window := activeOverlay.Load(); window != nil {
		window.mu.Lock()
		window.visible = false
		window.mu.Unlock()
		_, _, _ = postMessageW.Call(window.hwnd, wmOverlayUpdate, 0, 0)
	}
}

func (window *overlay) update(text string, level float64, show, updateText, updateLevel bool) {
	window.mu.Lock()
	if updateText {
		window.text = text
	}
	if show {
		window.visible = true
		window.envelope = 0
	}
	if updateLevel {
		if level > window.envelope {
			window.envelope += (level - window.envelope) * 0.55
		} else {
			window.envelope += (level - window.envelope) * 0.18
		}
		if window.envelope < 0.01 {
			window.envelope = 0
		}
	}
	window.mu.Unlock()
	_, _, _ = postMessageW.Call(window.hwnd, wmOverlayUpdate, 0, 0)
}

func (window *overlay) refresh() {
	window.mu.Lock()
	visible := window.visible
	anchor := window.anchor
	window.mu.Unlock()
	if !visible {
		_, _, _ = showWindow.Call(window.hwnd, swHide)
		return
	}

	workArea, ok := monitorWorkArea(anchor)
	if !ok {
		workArea = rect{Right: 1920, Bottom: 1080}
	}
	dpi := dpiForWindow(anchor)
	if dpi == defaultDPI && anchor == 0 {
		dpi = dpiForWindow(window.hwnd)
	}
	width := min(scaleForDPI(overlayWidth, dpi), max(scaleForDPI(240, dpi), int(workArea.Right-workArea.Left)-scaleForDPI(overlayMargin, dpi)))
	height := scaleForDPI(overlayHeight, dpi)
	x := workArea.Left + (workArea.Right-workArea.Left-int32(width))/2
	y := workArea.Bottom - int32(height+scaleForDPI(overlayBottomMargin, dpi))
	if !window.nativeCorners {
		radius := scaleForDPI(overlayCornerRadius*2, dpi)
		region, _, _ := createRoundRectRgn.Call(0, 0, uintptr(width+1), uintptr(height+1), uintptr(radius), uintptr(radius))
		if region != 0 {
			if result, _, _ := setWindowRgn.Call(window.hwnd, region, 1); result == 0 {
				_, _, _ = deleteObject.Call(region)
			}
		}
	}
	_, _, _ = setWindowPos.Call(
		window.hwnd,
		hwndTopmost,
		uintptr(x), uintptr(y), uintptr(width), uintptr(height),
		swpNoActivate|swpShowWindow,
	)
	window.mu.Lock()
	window.dpi = dpi
	window.mu.Unlock()
	_, _, _ = showWindow.Call(window.hwnd, swShowNoActivate)
	_, _, _ = invalidateRect.Call(window.hwnd, 0, 0)
}

func enablePerMonitorDPIAwareness() {
	if err := setProcessDPIAwarenessContext.Find(); err == nil {
		_, _, _ = setProcessDPIAwarenessContext.Call(dpiAwarenessPerMonitorV2)
	}
}

func dpiForWindow(hwnd uintptr) int {
	if hwnd == 0 {
		return defaultDPI
	}
	if err := getDpiForWindow.Find(); err != nil {
		return defaultDPI
	}
	dpi, _, _ := getDpiForWindow.Call(hwnd)
	if dpi == 0 {
		return defaultDPI
	}
	return int(dpi)
}

func scaleForDPI(value, dpi int) int {
	return (value*dpi + defaultDPI/2) / defaultDPI
}

func enableNativeCorners(hwnd uintptr) bool {
	preference := uint32(dwmWindowCornerRound)
	result, _, _ := dwmSetWindowAttribute.Call(
		hwnd,
		dwmWindowCornerPreference,
		uintptr(unsafe.Pointer(&preference)),
		unsafe.Sizeof(preference),
	)
	return result == 0
}

func monitorWorkArea(anchor uintptr) (rect, bool) {
	if anchor != 0 {
		monitor, _, _ := monitorFromWindow.Call(anchor, monitorDefaultToNearest)
		if monitor != 0 {
			info := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
			if result, _, _ := getMonitorInfoW.Call(monitor, uintptr(unsafe.Pointer(&info))); result != 0 {
				return info.Work, true
			}
		}
	}
	var workArea rect
	result, _, _ := systemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&workArea)), 0)
	return workArea, result != 0
}

func (window *overlay) paint() {
	var paint paintStruct
	dc, _, _ := beginPaint.Call(window.hwnd, uintptr(unsafe.Pointer(&paint)))
	if dc == 0 {
		return
	}
	defer endPaint.Call(window.hwnd, uintptr(unsafe.Pointer(&paint)))

	var bounds rect
	_, _, _ = getClientRect.Call(window.hwnd, uintptr(unsafe.Pointer(&bounds)))
	background, _, _ := createSolidBrush.Call(rgb(246, 247, 249))
	_, _, _ = fillRect.Call(dc, uintptr(unsafe.Pointer(&bounds)), background)
	_, _, _ = deleteObject.Call(background)

	window.mu.Lock()
	text := window.text
	envelope := window.envelope
	dpi := window.dpi
	window.mu.Unlock()
	drawWaveform(dc, envelope, dpi, int(bounds.Bottom))

	textUTF16, err := syscall.UTF16FromString(text)
	if err != nil || len(textUTF16) <= 1 {
		return
	}
	textBounds := rect{
		Left:   int32(scaleForDPI(74, dpi)),
		Top:    0,
		Right:  bounds.Right - int32(scaleForDPI(18, dpi)),
		Bottom: bounds.Bottom,
	}
	_, _, _ = setBkMode.Call(dc, transparent)
	_, _, _ = setTextColor.Call(dc, rgb(35, 38, 42))
	font := overlayFont(dpi)
	ownedFont := font != 0
	if font == 0 {
		font, _, _ = getStockObject.Call(defaultGUIFont)
	}
	oldFont, _, _ := selectObject.Call(dc, font)
	_, _, _ = drawTextW.Call(
		dc,
		uintptr(unsafe.Pointer(&textUTF16[0])),
		uintptr(len(textUTF16)-1),
		uintptr(unsafe.Pointer(&textBounds)),
		dtSingleLine|dtVCenter|dtEndEllipsis|dtNoPrefix,
	)
	_, _, _ = selectObject.Call(dc, oldFont)
	if ownedFont {
		_, _, _ = deleteObject.Call(font)
	}
}

func overlayFont(dpi int) uintptr {
	face, err := syscall.UTF16PtrFromString("Microsoft YaHei UI")
	if err != nil {
		return 0
	}
	height := int32(-scaleForDPI(14, dpi))
	font, _, _ := createFontW.Call(
		uintptr(height), 0, 0, 0, 400,
		0, 0, 0, 1, 0, 0, 4, 0,
		uintptr(unsafe.Pointer(face)),
	)
	return font
}

func drawWaveform(dc uintptr, level float64, dpi, height int) {
	weights := [...]float64{0.50, 0.80, 1.00, 0.75, 0.55}
	brush, _, _ := createSolidBrush.Call(rgb(67, 133, 245))
	pen, _, _ := createPen.Call(psSolid, 1, rgb(67, 133, 245))
	oldBrush, _, _ := selectObject.Call(dc, brush)
	oldPen, _, _ := selectObject.Call(dc, pen)
	defer func() {
		_, _, _ = selectObject.Call(dc, oldBrush)
		_, _, _ = selectObject.Call(dc, oldPen)
		_, _, _ = deleteObject.Call(brush)
		_, _, _ = deleteObject.Call(pen)
	}()
	for index, weight := range weights {
		jitter := 0.96 + rand.Float64()*0.08
		barHeight := scaleForDPI(max(4, int((4+level*24*weight)*jitter)), dpi)
		barWidth := scaleForDPI(4, dpi)
		x := scaleForDPI(22+index*8, dpi)
		top := (height - barHeight) / 2
		radius := scaleForDPI(3, dpi)
		_, _, _ = roundRect.Call(dc, uintptr(x), uintptr(top), uintptr(x+barWidth), uintptr(top+barHeight), uintptr(radius), uintptr(radius))
	}
}

func overlayWindowProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	if window := activeOverlay.Load(); window != nil && window.hwnd == hwnd {
		switch message {
		case wmOverlayUpdate:
			window.refresh()
			return 0
		case wmPaint:
			window.paint()
			return 0
		case wmEraseBkgnd:
			return 1
		}
	}
	result, _, _ := defWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return result
}

func rgb(red, green, blue byte) uintptr {
	return uintptr(red) | uintptr(green)<<8 | uintptr(blue)<<16
}
