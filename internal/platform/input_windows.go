//go:build windows

package platform

import (
	"fmt"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	inputKeyboard     = 1
	keyEventFKeyUp    = 0x0002
	keyEventFUnicode  = 0x0004
	maxSendInputBatch = 256
	virtualControl    = 0x11
	virtualMenu       = 0x12
)

type mouseInput struct {
	DX        int32
	DY        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

// winInput uses the largest INPUT union member so its size matches the native
// INPUT struct on both 32-bit and 64-bit Windows.
type winInput struct {
	Type uint32
	Data mouseInput
}

type keyboardInput struct {
	VK        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

func InjectText(text string) error {
	if err := waitForHotkeyRelease(); err != nil {
		return err
	}
	units := utf16.Encode([]rune(text))
	inputs := make([]winInput, 0, len(units)*2)
	for _, unit := range units {
		inputs = append(inputs, unicodeInput(unit, false), unicodeInput(unit, true))
	}
	for len(inputs) > 0 {
		batchSize := min(len(inputs), maxSendInputBatch)
		batch := inputs[:batchSize]
		sent, _, callErr := sendInput.Call(
			uintptr(len(batch)),
			uintptr(unsafe.Pointer(&batch[0])),
			unsafe.Sizeof(winInput{}),
		)
		if sent != uintptr(len(batch)) {
			return fmt.Errorf("SendInput inserted %d of %d keyboard events: %w", sent, len(batch), callErr)
		}
		inputs = inputs[batchSize:]
	}
	return nil
}

func ForegroundWindow() uintptr {
	window, _, _ := getForegroundWindow.Call()
	return window
}

func RestoreForegroundWindow(window uintptr) {
	if window == 0 {
		return
	}
	_, _, _ = setForegroundWindow.Call(window)
	time.Sleep(35 * time.Millisecond)
}

func waitForHotkeyRelease() error {
	deadline := time.Now().Add(2 * time.Second)
	for keyDown(virtualControl) || keyDown(virtualMenu) {
		if time.Until(deadline) <= 0 {
			return fmt.Errorf("Ctrl or Alt is still held; release the hotkey before text injection")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

func keyDown(virtualKey uintptr) bool {
	state, _, _ := getAsyncKeyState.Call(virtualKey)
	return uint16(state)&0x8000 != 0
}

func unicodeInput(unit uint16, keyUp bool) winInput {
	input := winInput{Type: inputKeyboard}
	keyboard := (*keyboardInput)(unsafe.Pointer(&input.Data))
	keyboard.Scan = unit
	keyboard.Flags = keyEventFUnicode
	if keyUp {
		keyboard.Flags |= keyEventFKeyUp
	}
	return input
}
