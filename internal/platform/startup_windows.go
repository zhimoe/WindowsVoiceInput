//go:build windows

package platform

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser      = 0x80000001
	keySetValue          = 0x0002
	regOptionNonVolatile = 0
	regString            = 1
	errorAlreadyExist    = syscall.Errno(183)
)

func AcquireSingleInstance() (release func(), acquired bool, err error) {
	name, err := syscall.UTF16PtrFromString(`Local\VoiceInput.Windows.Singleton`)
	if err != nil {
		return nil, false, fmt.Errorf("encode instance name: %w", err)
	}
	handle, _, callErr := createMutexW.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if handle == 0 {
		return nil, false, fmt.Errorf("create single-instance mutex: %w", callErr)
	}
	if errors.Is(callErr, errorAlreadyExist) {
		_, _, _ = closeHandle.Call(handle)
		return func() {}, false, nil
	}
	return sync.OnceFunc(func() {
		_, _, _ = closeHandle.Call(handle)
	}), true, nil
}

func EnsureAutoStart(appName, executable string) error {
	if strings.ContainsAny(executable, `"`) {
		return errors.New("startup executable path must not contain quotation marks")
	}
	subkey, err := syscall.UTF16PtrFromString(`Software\Microsoft\Windows\CurrentVersion\Run`)
	if err != nil {
		return fmt.Errorf("encode startup registry path: %w", err)
	}
	var key uintptr
	status, _, _ := regCreateKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subkey)),
		0,
		0,
		regOptionNonVolatile,
		keySetValue,
		0,
		uintptr(unsafe.Pointer(&key)),
		0,
	)
	if status != 0 {
		return fmt.Errorf("open startup registry key: %w", syscall.Errno(status))
	}
	defer regCloseKey.Call(key)

	valueName, err := syscall.UTF16PtrFromString(appName)
	if err != nil {
		return fmt.Errorf("encode startup value name: %w", err)
	}
	command, err := syscall.UTF16FromString(`"` + executable + `"`)
	if err != nil {
		return fmt.Errorf("encode startup command: %w", err)
	}
	status, _, _ = regSetValueExW.Call(
		key,
		uintptr(unsafe.Pointer(valueName)),
		0,
		regString,
		uintptr(unsafe.Pointer(&command[0])),
		uintptr(len(command)*2),
	)
	if status != 0 {
		return fmt.Errorf("write startup registry value: %w", syscall.Errno(status))
	}
	return nil
}
