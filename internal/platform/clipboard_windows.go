//go:build windows

package platform

import (
	"bytes"
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"

	"voiceinput/windows/internal/clipboardimage"
)

const (
	clipboardFormatDIB         = 8
	clipboardFormatUnicodeText = 13
	clipboardFormatDIBV5       = 17
	globalMemoryMoveable       = 0x0002
	maxClipboardBytes          = 160 << 20
)

func ClipboardImagePNG() ([]byte, error) {
	if err := openClipboardWithRetry(); err != nil {
		return nil, err
	}
	defer closeClipboard.Call()

	pngFormat := registeredClipboardFormat("PNG")
	if pngFormat != 0 && clipboardFormatAvailable(pngFormat) {
		data, err := copyClipboardData(pngFormat)
		if err == nil && bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			return data, nil
		}
	}

	for _, format := range []uintptr{clipboardFormatDIBV5, clipboardFormatDIB} {
		if !clipboardFormatAvailable(format) {
			continue
		}
		data, err := copyClipboardData(format)
		if err != nil {
			return nil, err
		}
		return clipboardimage.PNGFromDIB(data)
	}
	return nil, errors.New("clipboard does not contain a supported image")
}

// SetClipboardText replaces the current clipboard contents with Unicode text.
func SetClipboardText(text string) error {
	encoded, err := syscall.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("encode clipboard text: %w", err)
	}
	byteSize := uintptr(len(encoded)) * unsafe.Sizeof(encoded[0])
	handle, _, callErr := globalAlloc.Call(globalMemoryMoveable, byteSize)
	if handle == 0 {
		return fmt.Errorf("allocate clipboard text: %w", callErr)
	}
	transferred := false
	defer func() {
		if !transferred {
			globalFree.Call(handle)
		}
	}()

	pointer, _, callErr := globalLock.Call(handle)
	if pointer == 0 {
		return fmt.Errorf("lock clipboard text: %w", callErr)
	}
	_, _, _ = rtlMoveMemory.Call(pointer, uintptr(unsafe.Pointer(&encoded[0])), byteSize)
	_, _, _ = globalUnlock.Call(handle)

	if err := openClipboardWithRetry(); err != nil {
		return err
	}
	defer closeClipboard.Call()
	if emptied, _, callErr := emptyClipboard.Call(); emptied == 0 {
		return fmt.Errorf("empty clipboard: %w", callErr)
	}
	if stored, _, callErr := setClipboardData.Call(clipboardFormatUnicodeText, handle); stored == 0 {
		return fmt.Errorf("set clipboard text: %w", callErr)
	}
	transferred = true
	return nil
}

func openClipboardWithRetry() error {
	var lastErr error
	for attempt := range 6 {
		opened, _, callErr := openClipboard.Call(0)
		if opened != 0 {
			return nil
		}
		lastErr = callErr
		if attempt < 5 {
			time.Sleep(20 * time.Millisecond)
		}
	}
	return fmt.Errorf("open clipboard: %w", lastErr)
}

func registeredClipboardFormat(name string) uintptr {
	encoded, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	format, _, _ := registerClipboardFormatW.Call(uintptr(unsafe.Pointer(encoded)))
	return format
}

func clipboardFormatAvailable(format uintptr) bool {
	available, _, _ := isClipboardFormatAvailable.Call(format)
	return available != 0
}

func copyClipboardData(format uintptr) ([]byte, error) {
	handle, _, callErr := getClipboardData.Call(format)
	if handle == 0 {
		return nil, fmt.Errorf("get clipboard data for format %d: %w", format, callErr)
	}
	size, _, callErr := globalSize.Call(handle)
	if size == 0 {
		return nil, fmt.Errorf("get clipboard image size: %w", callErr)
	}
	if size > maxClipboardBytes {
		return nil, fmt.Errorf("clipboard image is larger than %d MiB", maxClipboardBytes>>20)
	}
	pointer, _, callErr := globalLock.Call(handle)
	if pointer == 0 {
		return nil, fmt.Errorf("lock clipboard image: %w", callErr)
	}
	defer globalUnlock.Call(handle)
	data := make([]byte, int(size))
	_, _, _ = rtlMoveMemory.Call(uintptr(unsafe.Pointer(&data[0])), pointer, size)
	return data, nil
}
