//go:build windows

package platform

import (
	"fmt"
	"log"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	trayIconID               = 1
	hotkeyID                 = 1
	applicationIconResource  = 1
	defaultApplicationIconID = 32512

	wmDestroy        = 0x0002
	wmNull           = 0x0000
	wmCommand        = 0x0111
	wmHotkey         = 0x0312
	wmLButtonUp      = 0x0202
	wmRButtonUp      = 0x0205
	wmTrayCallback   = 0x8001
	wmHotkeyReleased = 0x8002

	modAlt       = 0x0001
	modControl   = 0x0002
	modNoRepeat  = 0x4000
	virtualSpace = 0x20

	cmdToggle       = 1001
	cmdOpenConfig   = 1002
	cmdExit         = 1003
	cmdLLMToggle    = 1004
	cmdLLMSettings  = 1005
	cmdOCR          = 1006
	cmdLanguageBase = 1100

	mfString    = 0x0000
	mfChecked   = 0x0008
	mfPopup     = 0x0010
	mfSeparator = 0x0800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	nimAdd     = 0x00000000
	nimModify  = 0x00000001
	nimDelete  = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
)

type Language struct {
	Code  string
	Label string
}

type point struct {
	X int32
	Y int32
}

type TrayOptions struct {
	Languages        []Language
	SelectedLanguage func() string
	OnLanguage       func(string) error
	OnHotkeyDown     func()
	OnHotkeyUp       func()
	OnEnabledChanged func(bool)
	OnOpenConfig     func() error
	LLMEnabled       func() bool
	OnLLMToggle      func(bool) error
	OnLLMSettings    func() error
	OnOCR            func(uintptr)
	OnExit           func()
}

type tray struct {
	hwnd       uintptr
	overlay    *overlay
	icon       uintptr
	iconAdded  bool
	enabled    bool
	holding    atomic.Bool
	options    TrayOptions
	className  *uint16
	instance   uintptr
	menuTarget uintptr
}

type windowClassEx struct {
	Size        uint32
	Style       uint32
	WindowProc  uintptr
	ClassExtra  int32
	WindowExtra int32
	Instance    uintptr
	Icon        uintptr
	Cursor      uintptr
	Background  uintptr
	MenuName    *uint16
	ClassName   *uint16
	SmallIcon   uintptr
}

type message struct {
	Window  uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Point   point
	Private uint32
}

type notifyIconData struct {
	Size            uint32
	Window          uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUID            [16]byte
	BalloonIcon     uintptr
}

var (
	activeTray       atomic.Pointer[tray]
	trayWindowProcCB = syscall.NewCallback(trayWindowProc)
)

func RunTray(options TrayOptions) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	enablePerMonitorDPIAwareness()

	t := &tray{options: options}
	activeTray.Store(t)
	defer activeTray.Store(nil)
	if err := t.createWindow(); err != nil {
		return err
	}
	defer t.cleanup()
	window, err := createOverlay(t.instance)
	if err != nil {
		return err
	}
	t.overlay = window
	if err := t.addIcon(); err != nil {
		return err
	}
	if err := t.enableHotkey(); err != nil {
		log.Printf("ERROR 全局快捷键启动失败：%v", err)
		ShowError("VoiceInput 快捷键不可用", err.Error()+"\n\n程序会保持在托盘，可稍后点击“启动语音输入”重试。")
		options.OnEnabledChanged(false)
	} else {
		options.OnEnabledChanged(true)
	}

	for {
		var msg message
		result, _, callErr := getMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		switch int32(result) {
		case -1:
			return fmt.Errorf("read Windows message: %w", callErr)
		case 0:
			return nil
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = dispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (t *tray) createWindow() error {
	instance, _, callErr := getModuleHandleW.Call(0)
	if instance == 0 {
		return fmt.Errorf("get application module: %w", callErr)
	}
	t.instance = instance
	className, err := syscall.UTF16PtrFromString("VoiceInputTrayWindow")
	if err != nil {
		return fmt.Errorf("encode tray window class: %w", err)
	}
	t.className = className
	class := windowClassEx{
		Size:       uint32(unsafe.Sizeof(windowClassEx{})),
		WindowProc: trayWindowProcCB,
		Instance:   instance,
		ClassName:  className,
	}
	atom, _, callErr := registerClassExW.Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return fmt.Errorf("register tray window class: %w", callErr)
	}
	title, err := syscall.UTF16PtrFromString("VoiceInput")
	if err != nil {
		return fmt.Errorf("encode tray window title: %w", err)
	}
	hwnd, _, callErr := createWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		0,
		0, 0, 0, 0,
		0, 0, instance, 0,
	)
	if hwnd == 0 {
		return fmt.Errorf("create tray window: %w", callErr)
	}
	t.hwnd = hwnd
	return nil
}

func (t *tray) addIcon() error {
	if t.icon == 0 {
		icon, _, callErr := loadIconW.Call(t.instance, applicationIconResource)
		if icon == 0 {
			icon, _, callErr = loadIconW.Call(0, defaultApplicationIconID)
		}
		if icon == 0 {
			return fmt.Errorf("load tray icon: %w", callErr)
		}
		t.icon = icon
	}
	data := t.iconData(nifMessage | nifIcon | nifTip)
	result, _, callErr := shellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&data)))
	if result == 0 {
		return fmt.Errorf("add tray icon: %w", callErr)
	}
	t.iconAdded = true
	return nil
}

func (t *tray) iconData(flags uint32) notifyIconData {
	data := notifyIconData{
		Size:            uint32(unsafe.Sizeof(notifyIconData{})),
		Window:          t.hwnd,
		ID:              trayIconID,
		Flags:           flags,
		CallbackMessage: wmTrayCallback,
		Icon:            t.icon,
	}
	tip, _ := syscall.UTF16FromString(t.tooltip())
	copy(data.Tip[:], tip)
	return data
}

func (t *tray) tooltip() string {
	if t.enabled {
		return "VoiceInput - 已启动 (Ctrl+Alt+Space)"
	}
	return "VoiceInput - 已关闭"
}

func (t *tray) updateTooltip() {
	if !t.iconAdded {
		return
	}
	data := t.iconData(nifTip)
	_, _, _ = shellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&data)))
}

func (t *tray) removeIcon() {
	if !t.iconAdded {
		return
	}
	data := t.iconData(0)
	_, _, _ = shellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&data)))
	t.iconAdded = false
}

func (t *tray) enableHotkey() error {
	registered, _, callErr := registerHotKey.Call(
		t.hwnd,
		hotkeyID,
		modControl|modAlt|modNoRepeat,
		virtualSpace,
	)
	if registered == 0 {
		return fmt.Errorf("register Ctrl+Alt+Space (another app may already use it): %w", callErr)
	}
	t.enabled = true
	t.updateTooltip()
	return nil
}

func (t *tray) disableHotkey() {
	if t.enabled {
		_, _, _ = unregisterHotKey.Call(t.hwnd, hotkeyID)
	}
	t.holding.Store(false)
	t.enabled = false
	t.updateTooltip()
}

func (t *tray) toggleEnabled() {
	if t.enabled {
		t.disableHotkey()
		t.options.OnEnabledChanged(false)
		return
	}
	if err := t.enableHotkey(); err != nil {
		log.Printf("ERROR 启动全局快捷键失败：%v", err)
		ShowError("VoiceInput 快捷键不可用", err.Error())
		return
	}
	t.options.OnEnabledChanged(true)
}

func (t *tray) hotkeyDown() {
	if !t.enabled || !t.holding.CompareAndSwap(false, true) {
		return
	}
	t.options.OnHotkeyDown()
	hwnd := t.hwnd
	go func() {
		for keyDown(virtualSpace) {
			time.Sleep(10 * time.Millisecond)
		}
		_, _, _ = postMessageW.Call(hwnd, wmHotkeyReleased, 0, 0)
	}()
}

func (t *tray) hotkeyUp() {
	if t.holding.CompareAndSwap(true, false) {
		t.options.OnHotkeyUp()
	}
}

func (t *tray) showMenu() {
	foreground, _, _ := getForegroundWindow.Call()
	if foreground != 0 && foreground != t.hwnd {
		t.menuTarget = foreground
	}
	menu, _, _ := createPopupMenu.Call()
	if menu == 0 {
		return
	}
	defer destroyMenu.Call(menu)

	toggleLabel := "关闭语音输入"
	if !t.enabled {
		toggleLabel = "启动语音输入"
	}
	appendMenuText(menu, mfString, cmdToggle, toggleLabel)
	if t.options.OnOCR != nil {
		appendMenuText(menu, mfString, cmdOCR, "识别剪贴板图片")
	}

	if len(t.options.Languages) > 0 {
		languageMenu, _, _ := createPopupMenu.Call()
		if languageMenu != 0 {
			selected := ""
			if t.options.SelectedLanguage != nil {
				selected = t.options.SelectedLanguage()
			}
			for index, language := range t.options.Languages {
				flags := uintptr(mfString)
				if language.Code == selected {
					flags |= mfChecked
				}
				appendMenuText(languageMenu, flags, cmdLanguageBase+uintptr(index), language.Label)
			}
			appendMenuText(menu, mfPopup, languageMenu, "识别语言")
		}
	}
	if t.options.LLMEnabled != nil {
		llmMenu, _, _ := createPopupMenu.Call()
		if llmMenu != 0 {
			flags := uintptr(mfString)
			label := "启用"
			if t.options.LLMEnabled() {
				flags |= mfChecked
				label = "已启用"
			}
			appendMenuText(llmMenu, flags, cmdLLMToggle, label)
			appendMenuText(llmMenu, mfString, cmdLLMSettings, "设置…")
			appendMenuText(menu, mfPopup, llmMenu, "LLM 校正")
		}
	}

	_, _, _ = appendMenuW.Call(menu, mfSeparator, 0, 0)
	appendMenuText(menu, mfString, cmdOpenConfig, "打开配置")
	appendMenuText(menu, mfString, cmdExit, "退出")

	var cursor point
	if result, _, _ := getCursorPos.Call(uintptr(unsafe.Pointer(&cursor))); result == 0 {
		return
	}
	_, _, _ = setForegroundWindow.Call(t.hwnd)
	command, _, _ := trackPopupMenu.Call(
		menu,
		tpmRightButton|tpmNoNotify|tpmReturnCmd,
		uintptr(cursor.X),
		uintptr(cursor.Y),
		0,
		t.hwnd,
		0,
	)
	if command != 0 {
		t.handleCommand(command)
	}
	_, _, _ = postMessageW.Call(t.hwnd, wmNull, 0, 0)
}

func (t *tray) handleCommand(command uintptr) {
	switch command {
	case cmdToggle:
		t.toggleEnabled()
	case cmdOpenConfig:
		if err := t.options.OnOpenConfig(); err != nil {
			log.Printf("ERROR 打开配置失败：%v", err)
			ShowError("VoiceInput 打开配置失败", err.Error())
		}
	case cmdLLMToggle:
		if t.options.LLMEnabled != nil && t.options.OnLLMToggle != nil {
			if err := t.options.OnLLMToggle(!t.options.LLMEnabled()); err != nil {
				log.Printf("ERROR 修改 LLM 设置失败：%v", err)
				ShowError("VoiceInput LLM 设置失败", err.Error())
			}
		}
	case cmdLLMSettings:
		if t.options.OnLLMSettings != nil {
			if err := t.options.OnLLMSettings(); err != nil {
				log.Printf("ERROR 打开 LLM 设置失败：%v", err)
				ShowError("VoiceInput 打开 LLM 设置失败", err.Error())
			}
		}
	case cmdOCR:
		if t.options.OnOCR != nil {
			t.options.OnOCR(t.menuTarget)
		}
	case cmdExit:
		t.disableHotkey()
		t.removeIcon()
		t.options.OnExit()
		window := t.hwnd
		t.hwnd = 0
		_, _, _ = destroyWindow.Call(window)
		postQuitMessage.Call(0)
	default:
		index := int(command - cmdLanguageBase)
		if index >= 0 && index < len(t.options.Languages) && t.options.OnLanguage != nil {
			if err := t.options.OnLanguage(t.options.Languages[index].Code); err != nil {
				log.Printf("ERROR 切换识别语言失败：%v", err)
				ShowError("VoiceInput 语言切换失败", err.Error())
			}
		}
	}
}

func (t *tray) cleanup() {
	t.disableHotkey()
	t.removeIcon()
	activeOverlay.Store(nil)
	if t.overlay != nil && t.overlay.hwnd != 0 {
		_, _, _ = destroyWindow.Call(t.overlay.hwnd)
	}
	if t.hwnd != 0 {
		_, _, _ = destroyWindow.Call(t.hwnd)
	}
}

func appendMenuText(menu, flags, id uintptr, label string) {
	text, err := syscall.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	_, _, _ = appendMenuW.Call(menu, flags, id, uintptr(unsafe.Pointer(text)))
}

func trayWindowProc(hwnd uintptr, message uint32, wParam, lParam uintptr) uintptr {
	t := activeTray.Load()
	if t != nil {
		switch message {
		case wmHotkey:
			if wParam == hotkeyID {
				t.hotkeyDown()
				return 0
			}
		case wmHotkeyReleased:
			t.hotkeyUp()
			return 0
		case wmTrayCallback:
			mouseMessage := uint32(lParam)
			if mouseMessage == wmRButtonUp || mouseMessage == wmLButtonUp {
				t.showMenu()
				return 0
			}
		case wmCommand:
			t.handleCommand(wParam & 0xffff)
			return 0
		case wmDestroy:
			postQuitMessage.Call(0)
			return 0
		}
	}
	result, _, _ := defWindowProcW.Call(hwnd, uintptr(message), wParam, lParam)
	return result
}
