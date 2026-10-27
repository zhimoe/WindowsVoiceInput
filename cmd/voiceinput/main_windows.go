//go:build windows

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"voiceinput/windows/internal/config"
	"voiceinput/windows/internal/ocr"
	"voiceinput/windows/internal/platform"
	"voiceinput/windows/internal/refine"
	"voiceinput/windows/internal/streamasr"
)

const logFileName = "VoiceInput.log"

const (
	// Keep idle at zero so a newly constructed app can accept its first hotkey.
	stateIdle int32 = iota
	stateConnecting
	stateRecording
	stateTranscribing
)

var languages = []platform.Language{
	{Code: "zh-CN", Label: "简体中文"},
	{Code: "en", Label: "English"},
	{Code: "zh-TW", Label: "繁體中文"},
	{Code: "ja", Label: "日本語"},
	{Code: "ko", Label: "한국어"},
}

type app struct {
	state         atomic.Int32
	enabled       atomic.Bool
	generation    atomic.Uint64
	targetWindow  atomic.Uintptr
	language      atomic.Value
	llmEnabled    atomic.Bool
	ocrRunning    atomic.Bool
	ocrGeneration atomic.Uint64
	recorder      platform.Recorder
	configPath    string

	configMu        sync.RWMutex
	recordingConfig config.Config
	timerMu         sync.Mutex
	stopTimer       *time.Timer
	requestMu       sync.Mutex
	stopRequest     context.CancelFunc
	requestID       uint64
	sessionMu       sync.Mutex
	activeSession   *streamasr.Session
	activeSessionID uint64
	ocrMu           sync.Mutex
	stopOCR         context.CancelFunc
	ocrRequestID    uint64
}

func main() {
	executable, err := os.Executable()
	if err != nil {
		platform.ShowError("VoiceInput 启动失败", "无法确定程序所在目录：\n"+err.Error())
		os.Exit(1)
	}
	executable, err = filepath.Abs(executable)
	if err != nil {
		platform.ShowError("VoiceInput 启动失败", "无法解析程序路径：\n"+err.Error())
		os.Exit(1)
	}
	executableDir := filepath.Dir(executable)
	logFile, err := setupLogging(executableDir)
	if err != nil {
		platform.ShowError("VoiceInput 启动失败", fmt.Sprintf("无法在程序目录创建 %s：\n%s\n\n请将程序放到当前用户可写的目录。", logFileName, err))
		os.Exit(1)
	}
	defer logFile.Close()

	configPath, err := config.DefaultPath()
	if err != nil {
		fatal(err)
	}
	initialize := flag.Bool("init-config", false, "create a starter config and exit")
	check := flag.Bool("check-config", false, "validate configuration and exit")
	flag.Parse()
	if !*initialize && !*check {
		if err := platform.EnsureAutoStart("VoiceInput", executable); err != nil {
			log.Printf("WARN 设置开机启动失败：%v", err)
		}
	}

	created, err := config.Ensure(configPath)
	if err != nil {
		fatal(err)
	}
	if created {
		_ = platform.OpenFile(configPath)
		platform.ShowInfo("VoiceInput 配置", "已创建并打开配置文件：\n"+configPath+"\n\n请填写实验室 ASR 的 api_key，保存后重新启动 VoiceInput。")
		return
	}
	if *initialize {
		platform.ShowInfo("VoiceInput 配置", "配置文件已存在：\n"+configPath)
		return
	}

	cfg, err := config.Load(configPath)
	if err != nil {
		fatal(err)
	}
	if *check {
		platform.ShowInfo("VoiceInput 配置", "配置有效：\n"+configPath)
		return
	}

	release, acquired, err := platform.AcquireSingleInstance()
	if err != nil {
		fatal(err)
	}
	if !acquired {
		platform.ShowInfo("VoiceInput", "VoiceInput 已在系统托盘中运行。")
		return
	}
	defer release()

	application := &app{configPath: configPath}
	application.language.Store(cfg.Language)
	application.llmEnabled.Store(cfg.LLMEnabled)
	application.enabled.Store(true)
	defer application.shutdown()

	log.Printf("VoiceInput 实时版已启动；程序目录：%s", executableDir)
	err = platform.RunTray(platform.TrayOptions{
		Languages: languages,
		SelectedLanguage: func() string {
			return application.language.Load().(string)
		},
		OnLanguage:       application.selectLanguage,
		OnHotkeyDown:     application.startRecording,
		OnHotkeyUp:       application.stopRecording,
		OnEnabledChanged: application.setEnabled,
		OnOpenConfig: func() error {
			return platform.OpenFile(configPath)
		},
		LLMEnabled: application.llmEnabled.Load,
		OnLLMToggle: func(enabled bool) error {
			if err := config.UpdateLLMEnabled(configPath, enabled); err != nil {
				return err
			}
			application.llmEnabled.Store(enabled)
			return nil
		},
		OnLLMSettings: func() error {
			return platform.OpenFile(configPath)
		},
		OnOCR:  application.startOCR,
		OnExit: application.shutdown,
	})
	if err != nil {
		fatal(err)
	}
	log.Print("VoiceInput 已退出")
}

func (a *app) startOCR(targetWindow uintptr) {
	if a.state.Load() != stateIdle {
		platform.ShowInfo("VoiceInput OCR", "请先完成当前语音输入，再识别剪贴板图片。")
		return
	}
	if !a.ocrRunning.CompareAndSwap(false, true) {
		platform.ShowInfo("VoiceInput OCR", "正在识别上一张图片，请稍候。")
		return
	}
	requestID := a.ocrGeneration.Add(1)
	if targetWindow == 0 {
		targetWindow = platform.ForegroundWindow()
	}
	platform.AnchorOverlay(targetWindow)
	platform.ShowOverlay("正在读取剪贴板图片…")

	cfg, err := config.Load(a.configPath)
	if err != nil {
		a.ocrRunning.Store(false)
		a.failOCR(requestID, "OCR 配置无效", err)
		return
	}
	if err := cfg.ValidateOCR(); err != nil {
		a.ocrRunning.Store(false)
		a.failOCR(requestID, "OCR 配置无效", err)
		return
	}
	imagePNG, err := platform.ClipboardImagePNG()
	if err != nil {
		a.ocrRunning.Store(false)
		a.failOCR(requestID, "剪贴板中没有可识别图片", err)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout())
	a.setOCRCancel(requestID, cancel)
	platform.UpdateOverlayText("正在识别图片文字…")
	go a.runOCR(ctx, cancel, requestID, cfg, imagePNG)
}

func (a *app) runOCR(ctx context.Context, cancel context.CancelFunc, requestID uint64, cfg config.Config, imagePNG []byte) {
	defer func() {
		cancel()
		a.clearOCRCancel(requestID)
		if a.ocrGeneration.Load() == requestID {
			a.ocrRunning.Store(false)
		}
	}()
	httpClient := &http.Client{Timeout: cfg.Timeout()}
	client := ocr.New(cfg.OCRAPIURL, cfg.OCRAPIKey, cfg.OCRModel, httpClient)
	text, err := client.Recognize(ctx, imagePNG, cfg.OCRPrompt)
	if err != nil {
		a.failOCR(requestID, "OCR 识别失败", err)
		return
	}
	if a.ocrGeneration.Load() != requestID {
		return
	}
	characterCount := utf8.RuneCountInString(text)
	log.Printf("OCR 识别结果（%d 个字符）开始\n%s\nOCR 识别结果结束", characterCount, text)
	platform.UpdateOverlayText("识别完成，正在复制…")
	if err := platform.SetClipboardText(text); err != nil {
		a.failOCR(requestID, "OCR 文字复制到剪贴板失败", err)
		return
	}
	platform.Beep(1040, 35)
	platform.HideOverlay()
	log.Printf("OCR 已复制 %d 个字符到剪贴板", characterCount)
}

func (a *app) failOCR(requestID uint64, status string, err error) {
	if a.ocrGeneration.Load() != requestID {
		return
	}
	log.Printf("ERROR %s：%v", status, err)
	platform.Beep(260, 180)
	platform.UpdateOverlayText(status)
	time.AfterFunc(1800*time.Millisecond, func() {
		if a.ocrGeneration.Load() == requestID {
			platform.HideOverlay()
		}
	})
}

func (a *app) setOCRCancel(requestID uint64, cancel context.CancelFunc) {
	a.ocrMu.Lock()
	if a.stopOCR != nil {
		a.stopOCR()
	}
	a.stopOCR = cancel
	a.ocrRequestID = requestID
	a.ocrMu.Unlock()
}

func (a *app) clearOCRCancel(requestID uint64) {
	a.ocrMu.Lock()
	if a.ocrRequestID == requestID {
		a.stopOCR = nil
		a.ocrRequestID = 0
	}
	a.ocrMu.Unlock()
}

func (a *app) cancelOCR() {
	a.ocrMu.Lock()
	if a.stopOCR != nil {
		a.stopOCR()
		a.stopOCR = nil
		a.ocrRequestID = 0
	}
	a.ocrMu.Unlock()
	a.ocrGeneration.Add(1)
	a.ocrRunning.Store(false)
}

func (a *app) setEnabled(enabled bool) {
	if enabled {
		a.generation.Add(1)
		a.enabled.Store(true)
		log.Print("语音输入已启动；按住 Ctrl+Alt+Space 录音，松开后输入文字")
		return
	}
	previous := a.generation.Load()
	a.enabled.Store(false)
	a.generation.Add(1)
	a.cancelWork(previous)
	a.state.Store(stateIdle)
	platform.HideOverlay()
	log.Print("语音输入已关闭")
}

func (a *app) selectLanguage(language string) error {
	if err := config.UpdateLanguage(a.configPath, language); err != nil {
		return err
	}
	a.language.Store(language)
	log.Printf("显示语言偏好已切换为 %s；实验室 ASR 协议没有语言参数", language)
	return nil
}

func (a *app) startRecording() {
	if !a.enabled.Load() || a.ocrRunning.Load() || !a.state.CompareAndSwap(stateIdle, stateConnecting) {
		return
	}
	generation := a.generation.Load()
	cfg, err := config.Load(a.configPath)
	if err != nil {
		a.state.Store(stateIdle)
		log.Printf("ERROR 配置无效：%v", err)
		platform.ShowError("VoiceInput 配置无效", err.Error())
		return
	}
	a.language.Store(cfg.Language)
	a.llmEnabled.Store(cfg.LLMEnabled)
	a.configMu.Lock()
	a.recordingConfig = cfg
	a.configMu.Unlock()
	targetWindow := platform.ForegroundWindow()
	a.targetWindow.Store(targetWindow)
	platform.AnchorOverlay(targetWindow)
	platform.ShowOverlay("正在连接 ASR…")

	ctx, cancel := context.WithCancel(context.Background())
	a.setRequestCancel(generation, cancel)
	go a.connectAndRecord(ctx, generation, cfg)
}

func (a *app) connectAndRecord(ctx context.Context, generation uint64, cfg config.Config) {
	session, err := streamasr.Connect(ctx, cfg.ASRAPIURL, cfg.APIKey, func(text string) {
		if a.enabled.Load() && a.generation.Load() == generation && a.state.Load() == stateRecording {
			platform.UpdateOverlayText(text)
		}
	})
	if err != nil {
		a.failConnecting(generation, err)
		return
	}
	a.setActiveSession(generation, session)
	if !a.enabled.Load() || a.generation.Load() != generation || a.state.Load() != stateConnecting {
		session.Cancel(context.Canceled)
		a.clearActiveSession(generation)
		return
	}

	var uploadAborted atomic.Bool
	err = a.recorder.Start(func(pcm []byte, rms float64) {
		platform.UpdateOverlayLevel(rms)
		if err := session.SendAudio(pcm); err != nil {
			log.Printf("ERROR 发送实时 PCM 失败：%v", err)
			if uploadAborted.CompareAndSwap(false, true) {
				go a.abortRecording(generation, err)
			}
		}
	})
	if err != nil {
		session.Cancel(err)
		a.clearActiveSession(generation)
		a.failConnecting(generation, err)
		return
	}
	if !a.state.CompareAndSwap(stateConnecting, stateRecording) {
		a.recorder.Cancel()
		session.Cancel(context.Canceled)
		a.clearActiveSession(generation)
		return
	}
	platform.Beep(880, 45)
	platform.ShowOverlay("正在聆听…")
	a.setMaxRecordingTimer(generation, cfg)
	log.Print("实时录音已开始")
}

func (a *app) stopRecording() {
	generation := a.generation.Load()
	switch a.state.Load() {
	case stateConnecting:
		if a.state.CompareAndSwap(stateConnecting, stateIdle) {
			a.cancelRequest(generation)
			a.cancelActiveSession(generation, context.Canceled)
			platform.HideOverlay()
		}
	case stateRecording:
		a.configMu.RLock()
		cfg := a.recordingConfig
		a.configMu.RUnlock()
		a.finishRecording(generation, cfg)
	}
}

func (a *app) finishRecording(generation uint64, cfg config.Config) {
	if !a.enabled.Load() || a.generation.Load() != generation || !a.state.CompareAndSwap(stateRecording, stateTranscribing) {
		return
	}
	a.stopMaxRecordingTimer()
	platform.UpdateOverlayText("正在完成识别…")
	session := a.activeSessionFor(generation)
	go a.finalize(generation, cfg, session)
}

func (a *app) finalize(generation uint64, cfg config.Config, session *streamasr.Session) {
	defer a.finishGeneration(generation)
	if err := a.recorder.Stop(); err != nil {
		if session != nil {
			session.Cancel(err)
		}
		a.failTranscription(generation, "录音失败", err)
		return
	}
	if session == nil {
		a.failTranscription(generation, "识别失败", errors.New("ASR session is unavailable"))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), cfg.Timeout())
	defer cancel()
	text, err := session.Finish(ctx)
	if err != nil {
		a.failTranscription(generation, "识别失败", err)
		return
	}
	if cfg.LLMEnabled && strings.TrimSpace(cfg.LLMAPIURL) != "" && strings.TrimSpace(cfg.LLMModel) != "" {
		platform.UpdateOverlayText("正在校正…")
		httpClient := &http.Client{Timeout: cfg.Timeout()}
		refiner := refine.New(cfg.LLMAPIURL, cfg.LLMAPIKey, cfg.LLMModel, httpClient)
		refined, refineErr := refiner.Refine(ctx, text)
		if refineErr != nil {
			log.Printf("WARN LLM 校正失败，使用原始转写：%v", refineErr)
		} else {
			text = refined
		}
	}
	if !a.enabled.Load() || a.generation.Load() != generation {
		return
	}
	platform.UpdateOverlayText(text)
	time.Sleep(350 * time.Millisecond)
	if !a.enabled.Load() || a.generation.Load() != generation {
		return
	}
	platform.RestoreForegroundWindow(a.targetWindow.Load())
	if err := platform.InjectText(text); err != nil {
		log.Printf("ERROR 输入文字失败：%v", err)
		platform.UpdateOverlayText("输入失败")
		a.hideLater(generation, 1500*time.Millisecond)
		return
	}
	platform.Beep(1040, 35)
	platform.HideOverlay()
	log.Printf("已输入 %d 个字符", utf8.RuneCountInString(text))
}

func (a *app) abortRecording(generation uint64, err error) {
	if a.generation.Load() != generation || !a.state.CompareAndSwap(stateRecording, stateIdle) {
		return
	}
	a.stopMaxRecordingTimer()
	a.cancelRequest(generation)
	a.cancelActiveSession(generation, err)
	a.recorder.Cancel()
	a.failStatus(generation, "实时识别中断", err)
}

func (a *app) failConnecting(generation uint64, err error) {
	if !a.enabled.Load() || a.generation.Load() != generation || !a.state.CompareAndSwap(stateConnecting, stateIdle) {
		return
	}
	a.cancelRequest(generation)
	a.clearActiveSession(generation)
	if errors.Is(err, context.Canceled) {
		platform.HideOverlay()
		return
	}
	a.failStatus(generation, "ASR 连接失败", err)
}

func (a *app) failTranscription(generation uint64, status string, err error) {
	if a.generation.Load() != generation {
		return
	}
	a.state.CompareAndSwap(stateTranscribing, stateIdle)
	a.cancelRequest(generation)
	a.clearActiveSession(generation)
	a.failStatus(generation, status, err)
}

func (a *app) failStatus(generation uint64, status string, err error) {
	if a.generation.Load() != generation {
		return
	}
	log.Printf("ERROR %s：%v", status, err)
	platform.Beep(260, 180)
	platform.UpdateOverlayText(status)
	a.hideLater(generation, 1500*time.Millisecond)
}

func (a *app) finishGeneration(generation uint64) {
	if a.generation.Load() != generation {
		return
	}
	a.state.CompareAndSwap(stateTranscribing, stateIdle)
	a.cancelRequest(generation)
	a.clearActiveSession(generation)
}

func (a *app) setMaxRecordingTimer(generation uint64, cfg config.Config) {
	timer := time.AfterFunc(time.Duration(cfg.MaxRecordingSeconds)*time.Second, func() {
		a.finishRecording(generation, cfg)
	})
	a.timerMu.Lock()
	if a.stopTimer != nil {
		a.stopTimer.Stop()
	}
	a.stopTimer = timer
	a.timerMu.Unlock()
}

func (a *app) stopMaxRecordingTimer() {
	a.timerMu.Lock()
	if a.stopTimer != nil {
		a.stopTimer.Stop()
		a.stopTimer = nil
	}
	a.timerMu.Unlock()
}

func (a *app) setRequestCancel(generation uint64, cancel context.CancelFunc) {
	a.requestMu.Lock()
	if a.stopRequest != nil {
		a.stopRequest()
	}
	a.stopRequest = cancel
	a.requestID = generation
	a.requestMu.Unlock()
}

func (a *app) cancelRequest(generation uint64) {
	a.requestMu.Lock()
	if a.requestID == generation && a.stopRequest != nil {
		a.stopRequest()
		a.stopRequest = nil
		a.requestID = 0
	}
	a.requestMu.Unlock()
}

func (a *app) setActiveSession(generation uint64, session *streamasr.Session) {
	a.sessionMu.Lock()
	a.activeSession = session
	a.activeSessionID = generation
	a.sessionMu.Unlock()
}

func (a *app) activeSessionFor(generation uint64) *streamasr.Session {
	a.sessionMu.Lock()
	defer a.sessionMu.Unlock()
	if a.activeSessionID != generation {
		return nil
	}
	return a.activeSession
}

func (a *app) cancelActiveSession(generation uint64, cause error) {
	a.sessionMu.Lock()
	if a.activeSessionID == generation && a.activeSession != nil {
		a.activeSession.Cancel(cause)
		a.activeSession = nil
		a.activeSessionID = 0
	}
	a.sessionMu.Unlock()
}

func (a *app) clearActiveSession(generation uint64) {
	a.sessionMu.Lock()
	if a.activeSessionID == generation {
		a.activeSession = nil
		a.activeSessionID = 0
	}
	a.sessionMu.Unlock()
}

func (a *app) cancelWork(generation uint64) {
	a.stopMaxRecordingTimer()
	a.cancelRequest(generation)
	a.cancelActiveSession(generation, context.Canceled)
	a.recorder.Cancel()
}

func (a *app) hideLater(generation uint64, delay time.Duration) {
	time.AfterFunc(delay, func() {
		if a.generation.Load() == generation {
			platform.HideOverlay()
		}
	})
}

func (a *app) shutdown() {
	previous := a.generation.Load()
	a.enabled.Store(false)
	a.generation.Add(1)
	a.stopMaxRecordingTimer()
	a.cancelRequest(previous)
	a.cancelActiveSession(previous, context.Canceled)
	a.recorder.Cancel()
	a.cancelOCR()
	a.state.Store(stateIdle)
	platform.HideOverlay()
}

func setupLogging(executableDir string) (*os.File, error) {
	log.SetFlags(log.Ldate | log.Ltime | log.Lmicroseconds)
	path := filepath.Join(executableDir, logFileName)
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open log %q: %w", path, err)
	}
	log.SetOutput(file)
	return file, nil
}

func fatal(err error) {
	if errors.Is(err, context.DeadlineExceeded) {
		err = fmt.Errorf("operation timed out: %w", err)
	}
	log.Printf("ERROR %v", err)
	platform.ShowError("VoiceInput 错误", err.Error())
	os.Exit(1)
}
