//go:build windows

package platform

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

const (
	waveFormatPCM  = 1
	waveMapper     = ^uint32(0)
	callbackEvent  = 0x00050000
	waveHeaderDone = 0x00000001
	waitObject0    = 0
	waitTimeout    = 258

	audioBufferCount = 4
	audioBufferBytes = 3200 // 100 ms at 16 kHz, 16-bit, mono.
)

type waveFormatEx struct {
	FormatTag      uint16
	Channels       uint16
	SamplesPerSec  uint32
	AvgBytesPerSec uint32
	BlockAlign     uint16
	BitsPerSample  uint16
	ExtraSize      uint16
}

type waveHeader struct {
	Data          *byte
	BufferLength  uint32
	BytesRecorded uint32
	User          uintptr
	Flags         uint32
	Loops         uint32
	Next          uintptr
	Reserved      uintptr
}

type AudioChunkHandler func(pcm []byte, rms float64)

type Recorder struct {
	mu         sync.Mutex
	running    bool
	stop       chan struct{}
	done       chan struct{}
	stopErr    error
	handle     uintptr
	event      uintptr
	headers    []waveHeader
	buffers    [][]byte
	onChunk    AudioChunkHandler
	nextBuffer int
}

func (recorder *Recorder) Start(onChunk AudioChunkHandler) error {
	recorder.mu.Lock()
	defer recorder.mu.Unlock()
	if recorder.running || recorder.done != nil {
		return errors.New("recorder is already running")
	}
	if onChunk == nil {
		return errors.New("audio chunk handler is required")
	}

	event, _, callErr := createEventW.Call(0, 0, 0, 0)
	if event == 0 {
		return fmt.Errorf("create audio event: %w", callErr)
	}
	format := waveFormatEx{
		FormatTag:      waveFormatPCM,
		Channels:       1,
		SamplesPerSec:  16000,
		AvgBytesPerSec: 32000,
		BlockAlign:     2,
		BitsPerSample:  16,
	}
	var handle uintptr
	if code, _, _ := waveInOpen.Call(
		uintptr(unsafe.Pointer(&handle)),
		uintptr(waveMapper),
		uintptr(unsafe.Pointer(&format)),
		event,
		0,
		callbackEvent,
	); code != 0 {
		_, _, _ = closeHandle.Call(event)
		return waveInputError("open microphone", code)
	}

	headers := make([]waveHeader, audioBufferCount)
	buffers := make([][]byte, audioBufferCount)
	for index := range audioBufferCount {
		buffers[index] = make([]byte, audioBufferBytes)
		headers[index] = waveHeader{
			Data:         &buffers[index][0],
			BufferLength: audioBufferBytes,
		}
		if code, _, _ := waveInPrepareHeader.Call(
			handle,
			uintptr(unsafe.Pointer(&headers[index])),
			unsafe.Sizeof(waveHeader{}),
		); code != 0 {
			recorder.cleanupStartFailure(handle, event, headers[:index])
			return waveInputError("prepare microphone buffer", code)
		}
		if code, _, _ := waveInAddBuffer.Call(
			handle,
			uintptr(unsafe.Pointer(&headers[index])),
			unsafe.Sizeof(waveHeader{}),
		); code != 0 {
			recorder.cleanupStartFailure(handle, event, headers[:index+1])
			return waveInputError("queue microphone buffer", code)
		}
	}
	if code, _, _ := waveInStart.Call(handle); code != 0 {
		recorder.cleanupStartFailure(handle, event, headers)
		return waveInputError("start microphone", code)
	}

	recorder.running = true
	recorder.stop = make(chan struct{})
	recorder.done = make(chan struct{})
	recorder.stopErr = nil
	recorder.handle = handle
	recorder.event = event
	recorder.headers = headers
	recorder.buffers = buffers
	recorder.onChunk = onChunk
	recorder.nextBuffer = 0
	go recorder.capture()
	runtime.KeepAlive(format)
	return nil
}

func (recorder *Recorder) Stop() error {
	return recorder.stopAndWait(true)
}

func (recorder *Recorder) Cancel() {
	_ = recorder.stopAndWait(false)
}

func (recorder *Recorder) stopAndWait(requireRunning bool) error {
	recorder.mu.Lock()
	if !recorder.running {
		done := recorder.done
		recorder.mu.Unlock()
		if done != nil {
			<-done
			recorder.mu.Lock()
			err := recorder.stopErr
			recorder.mu.Unlock()
			return err
		}
		if requireRunning {
			return errors.New("recorder is not running")
		}
		return nil
	}
	recorder.running = false
	close(recorder.stop)
	done := recorder.done
	recorder.mu.Unlock()
	<-done
	recorder.mu.Lock()
	err := recorder.stopErr
	recorder.mu.Unlock()
	return err
}

func (recorder *Recorder) capture() {
	var captureErr error
	defer func() {
		stopErr := errors.Join(captureErr, recorder.closeCapture())
		recorder.mu.Lock()
		done := recorder.done
		recorder.stopErr = stopErr
		recorder.handle = 0
		recorder.event = 0
		recorder.headers = nil
		recorder.buffers = nil
		recorder.onChunk = nil
		recorder.nextBuffer = 0
		recorder.stop = nil
		recorder.done = nil
		close(done)
		recorder.mu.Unlock()
	}()
	for {
		select {
		case <-recorder.stop:
			return
		default:
		}
		result, _, callErr := waitForSingleObject.Call(recorder.event, 50)
		switch result {
		case waitObject0:
			if err := recorder.consumeReadyBuffers(true); err != nil {
				captureErr = err
				return
			}
		case waitTimeout:
			continue
		default:
			captureErr = fmt.Errorf("wait for microphone data: %w", callErr)
			return
		}
	}
}

func (recorder *Recorder) consumeReadyBuffers(requeue bool) error {
	for range len(recorder.headers) {
		index := recorder.nextBuffer
		header := &recorder.headers[index]
		if header.Flags&waveHeaderDone == 0 {
			break
		}
		length := min(int(header.BytesRecorded), len(recorder.buffers[index]))
		if length > 0 {
			chunk := append([]byte(nil), recorder.buffers[index][:length]...)
			recorder.onChunk(chunk, pcmRMS(chunk))
		}
		if !requeue {
			recorder.nextBuffer = (index + 1) % len(recorder.headers)
			continue
		}
		header.BytesRecorded = 0
		if code, _, _ := waveInAddBuffer.Call(
			recorder.handle,
			uintptr(unsafe.Pointer(header)),
			unsafe.Sizeof(waveHeader{}),
		); code != 0 {
			return waveInputError("requeue microphone buffer", code)
		}
		recorder.nextBuffer = (index + 1) % len(recorder.headers)
	}
	return nil
}

func (recorder *Recorder) closeCapture() error {
	stopCode, _, _ := waveInStop.Call(recorder.handle)
	resetCode, _, _ := waveInReset.Call(recorder.handle)
	consumeErr := recorder.consumeReadyBuffers(false)
	var unprepareErr error
	for index := range recorder.headers {
		if code, _, _ := waveInUnprepareHeader.Call(
			recorder.handle,
			uintptr(unsafe.Pointer(&recorder.headers[index])),
			unsafe.Sizeof(waveHeader{}),
		); code != 0 {
			unprepareErr = errors.Join(unprepareErr, waveInputError("unprepare microphone buffer", code))
		}
	}
	closeCode, _, _ := waveInClose.Call(recorder.handle)
	closed, _, callErr := closeHandle.Call(recorder.event)
	var closeEventErr error
	if closed == 0 {
		closeEventErr = fmt.Errorf("close microphone event: %w", callErr)
	}
	return errors.Join(
		waveInputResult("stop microphone", stopCode),
		waveInputResult("reset microphone", resetCode),
		consumeErr,
		unprepareErr,
		waveInputResult("close microphone", closeCode),
		closeEventErr,
	)
}

func (recorder *Recorder) cleanupStartFailure(handle, event uintptr, headers []waveHeader) {
	_, _, _ = waveInReset.Call(handle)
	for index := range headers {
		_, _, _ = waveInUnprepareHeader.Call(
			handle,
			uintptr(unsafe.Pointer(&headers[index])),
			unsafe.Sizeof(waveHeader{}),
		)
	}
	_, _, _ = waveInClose.Call(handle)
	_, _, _ = closeHandle.Call(event)
}

func pcmRMS(pcm []byte) float64 {
	sampleCount := len(pcm) / 2
	if sampleCount == 0 {
		return 0
	}
	var sum float64
	for index := range sampleCount {
		sample := int16(binary.LittleEndian.Uint16(pcm[index*2:]))
		normalized := float64(sample) / 32768
		sum += normalized * normalized
	}
	rms := math.Sqrt(sum / float64(sampleCount))
	if rms <= 0 {
		return 0
	}
	// Map roughly -52 dB (quiet room) to -12 dB (loud speech) into 0...1.
	// A logarithmic scale makes ordinary speech visibly animate the waveform
	// without turning low-level microphone noise into a full-height signal.
	decibels := 20 * math.Log10(rms)
	return max(0, min((decibels+52)/40, 1))
}

func waveInputResult(operation string, code uintptr) error {
	if code == 0 {
		return nil
	}
	return waveInputError(operation, code)
}

func waveInputError(operation string, code uintptr) error {
	buffer := make([]uint16, 256)
	result, _, _ := waveInGetErrorTextW.Call(code, uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)))
	message := fmt.Sprintf("waveIn error %d", code)
	if result == 0 {
		message = syscall.UTF16ToString(buffer)
	}
	return fmt.Errorf("%s: %s", operation, message)
}
