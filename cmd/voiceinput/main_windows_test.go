//go:build windows

package main

import "testing"

func TestStartupAcceptsFirstRecording(t *testing.T) {
	application := &app{}
	application.setEnabled(true)

	if !application.enabled.Load() {
		t.Fatal("startup did not enable voice input")
	}
	if !application.state.CompareAndSwap(stateIdle, stateConnecting) {
		t.Fatalf("first recording rejected: startup state = %d, want idle (%d)", application.state.Load(), stateIdle)
	}
}
