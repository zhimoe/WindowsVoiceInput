//go:build windows

package platform

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

func Beep(frequency, milliseconds uint32) {
	_, _, _ = beepProc.Call(uintptr(frequency), uintptr(milliseconds))
}

func ShowError(title, message string) {
	showMessage(title, message, 0x10)
}

func ShowInfo(title, message string) {
	showMessage(title, message, 0x40)
}

func OpenFile(path string) error {
	operation, operationErr := syscall.UTF16PtrFromString("open")
	pathPtr, pathErr := syscall.UTF16PtrFromString(path)
	if err := errors.Join(operationErr, pathErr); err != nil {
		return fmt.Errorf("prepare file path: %w", err)
	}
	result, _, callErr := shellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(operation)),
		uintptr(unsafe.Pointer(pathPtr)),
		0,
		0,
		1,
	)
	if result <= 32 {
		return fmt.Errorf("open %q (ShellExecute code %d): %w", path, result, callErr)
	}
	return nil
}

func showMessage(title, message string, icon uintptr) {
	titlePtr, titleErr := syscall.UTF16PtrFromString(title)
	messagePtr, messageErr := syscall.UTF16PtrFromString(message)
	if errors.Join(titleErr, messageErr) != nil {
		return
	}
	_, _, _ = messageBoxW.Call(
		0,
		uintptr(unsafe.Pointer(messagePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		icon,
	)
}
