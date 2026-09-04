package streamasr

import (
	"cmp"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
	"uuid"

	"github.com/coder/websocket"
)

const (
	connectTimeout    = 10 * time.Second
	readLimit         = 256 << 10
	audioQueueSize    = 32
	pcmBytesPerSecond = 32000
)

type UpdateHandler func(text string)

type Session struct {
	ctx      context.Context
	cancel   context.CancelCauseFunc
	conn     *websocket.Conn
	onUpdate UpdateHandler
	audio    chan []byte
	writer   chan error
	result   chan sessionResult
	started  chan error

	startOnce  sync.Once
	resultOnce sync.Once
	finishOnce sync.Once
	mu         sync.Mutex
	final      map[int]string
	partial    string
}

type sessionResult struct {
	text string
	err  error
}

type startRequest struct {
	Action      string         `json:"action"`
	RequestID   string         `json:"reqId"`
	Filename    string         `json:"filename"`
	APIKey      string         `json:"apikey"`
	Convert     bool           `json:"convert"`
	ConvertArgs map[string]any `json:"convert_args"`
}

type stopRequest struct {
	Action string `json:"action"`
}

type serverMessage struct {
	TaskID  string  `json:"task_id"`
	Action  string  `json:"action"`
	Payload payload `json:"payload"`
	Message string  `json:"message"`
}

type payload struct {
	StatusCode    int     `json:"status_code"`
	SentenceIndex int     `json:"sentence_index"`
	FrameIndex    int     `json:"frame_index"`
	BeginTime     int     `json:"begin_time"`
	EndTime       int     `json:"end_time"`
	Confidence    float64 `json:"confidence"`
	Text          string  `json:"text"`
	Message       string  `json:"message"`
}

func Connect(parent context.Context, endpoint, apiKey string, onUpdate UpdateHandler) (*Session, error) {
	endpoint, apiKey, err := authenticatedEndpoint(endpoint, apiKey)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(parent)
	client := &http.Client{Timeout: connectTimeout}
	conn, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: client})
	if err != nil {
		cancel(err)
		safeErr := errors.New(strings.ReplaceAll(err.Error(), apiKey, "***"))
		if response != nil {
			return nil, fmt.Errorf("connect ASR WebSocket (%s): %w", response.Status, safeErr)
		}
		return nil, fmt.Errorf("connect ASR WebSocket: %w", safeErr)
	}
	conn.SetReadLimit(readLimit)
	session := &Session{
		ctx:      ctx,
		cancel:   cancel,
		conn:     conn,
		onUpdate: onUpdate,
		audio:    make(chan []byte, audioQueueSize),
		writer:   make(chan error, 1),
		result:   make(chan sessionResult, 1),
		started:  make(chan error, 1),
		final:    make(map[int]string),
	}
	requestID := uuid.New().String()
	if err := session.writeJSON(startRequest{
		Action:      "Start",
		RequestID:   requestID,
		Filename:    requestID,
		APIKey:      apiKey,
		Convert:     false,
		ConvertArgs: map[string]any{},
	}); err != nil {
		session.Cancel(err)
		return nil, fmt.Errorf("send ASR Start request: %w", err)
	}
	go session.readLoop()

	timer := time.NewTimer(connectTimeout)
	defer timer.Stop()
	select {
	case err := <-session.started:
		if err != nil {
			session.Cancel(err)
			return nil, err
		}
	case <-timer.C:
		err := errors.New("timed out waiting for TranscribeStarted")
		session.Cancel(err)
		return nil, err
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
	go session.writeLoop()
	return session, nil
}

func (session *Session) SendAudio(pcm []byte) error {
	select {
	case <-session.ctx.Done():
		return context.Cause(session.ctx)
	default:
	}
	select {
	case session.audio <- pcm:
		return nil
	default:
		return errors.New("ASR audio queue is full")
	}
}

func (session *Session) Finish(ctx context.Context) (string, error) {
	session.finishOnce.Do(func() {
		close(session.audio)
	})
	select {
	case err := <-session.writer:
		if err != nil {
			if text, resultErr, ok := session.resultIfReady(); ok {
				return text, resultErr
			}
			session.Cancel(err)
			return "", err
		}
	case <-ctx.Done():
		session.Cancel(context.Cause(ctx))
		return "", context.Cause(ctx)
	case <-session.ctx.Done():
		if text, resultErr, ok := session.resultIfReady(); ok {
			return text, resultErr
		}
		return "", context.Cause(session.ctx)
	}
	if err := session.writeJSON(stopRequest{Action: "Stop"}); err != nil {
		if text, resultErr, ok := session.resultIfReady(); ok {
			return text, resultErr
		}
		session.Cancel(err)
		return "", fmt.Errorf("send ASR Stop request: %w", err)
	}
	select {
	case result := <-session.result:
		if result.err != nil {
			session.Cancel(result.err)
			return "", result.err
		}
		_ = session.conn.Close(websocket.StatusNormalClosure, "")
		session.cancel(nil)
		return result.text, nil
	case <-ctx.Done():
		session.Cancel(context.Cause(ctx))
		return "", context.Cause(ctx)
	case <-session.ctx.Done():
		if text, resultErr, ok := session.resultIfReady(); ok {
			return text, resultErr
		}
		return "", context.Cause(session.ctx)
	}
}

func (session *Session) Cancel(cause error) {
	if cause == nil {
		cause = context.Canceled
	}
	session.cancel(cause)
	_ = session.conn.CloseNow()
}

func (session *Session) writeLoop() {
	var nextWrite time.Time
	for {
		select {
		case pcm, ok := <-session.audio:
			if !ok {
				session.writer <- nil
				return
			}
			if !nextWrite.IsZero() {
				timer := time.NewTimer(time.Until(nextWrite))
				select {
				case <-timer.C:
				case <-session.ctx.Done():
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					session.writer <- context.Cause(session.ctx)
					return
				}
			}
			if err := session.conn.Write(session.ctx, websocket.MessageBinary, pcm); err != nil {
				session.writer <- fmt.Errorf("send PCM audio: %w", err)
				return
			}
			nextWrite = time.Now().Add(time.Duration(len(pcm)) * time.Second / pcmBytesPerSecond)
		case <-session.ctx.Done():
			session.writer <- context.Cause(session.ctx)
			return
		}
	}
}

func (session *Session) readLoop() {
	for {
		messageType, data, err := session.conn.Read(session.ctx)
		if err != nil {
			cause := context.Cause(session.ctx)
			if cause == nil {
				cause = fmt.Errorf("read ASR response: %w", err)
			}
			session.signalStarted(cause)
			if text := session.currentText(true); text != "" {
				session.complete(text, nil)
			} else {
				session.complete("", cause)
			}
			session.Cancel(cause)
			return
		}
		if messageType != websocket.MessageText {
			continue
		}
		var message serverMessage
		if err := json.Unmarshal(data, &message); err != nil {
			err = fmt.Errorf("decode ASR response: %w", err)
			session.complete("", err)
			session.Cancel(err)
			return
		}
		switch message.Action {
		case "TranscribeStarted":
			session.signalStarted(nil)
		case "ResultUpdated":
			session.updatePartial(message.Payload.Text)
		case "EndOfSentence":
			session.finishSentence(message.Payload.SentenceIndex, message.Payload.Text)
		case "TranscribeCompleted":
			session.complete(session.currentText(false), nil)
			return
		case "TaskFailed":
			detail := cmp.Or(message.Message, message.Payload.Message, "unknown error")
			err := fmt.Errorf("ASR task failed (status %d, task %s): %s", message.Payload.StatusCode, message.TaskID, detail)
			session.signalStarted(err)
			session.complete("", err)
			session.Cancel(err)
			return
		}
	}
}

func (session *Session) resultIfReady() (string, error, bool) {
	select {
	case result := <-session.result:
		return result.text, result.err, true
	default:
		return "", nil, false
	}
}

func (session *Session) writeJSON(value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode WebSocket request: %w", err)
	}
	if err := session.conn.Write(session.ctx, websocket.MessageText, data); err != nil {
		return err
	}
	return nil
}

func (session *Session) signalStarted(err error) {
	session.startOnce.Do(func() {
		session.started <- err
	})
}

func (session *Session) complete(text string, err error) {
	session.resultOnce.Do(func() {
		if err == nil && strings.TrimSpace(text) == "" {
			err = errors.New("ASR completed without transcribed text")
		}
		session.result <- sessionResult{text: text, err: err}
	})
}

func (session *Session) updatePartial(text string) {
	session.mu.Lock()
	session.partial = text
	combined := session.combinedTextLocked(true)
	session.mu.Unlock()
	if session.onUpdate != nil && combined != "" {
		session.onUpdate(combined)
	}
}

func (session *Session) finishSentence(index int, text string) {
	session.mu.Lock()
	session.final[index] = text
	session.partial = ""
	combined := session.combinedTextLocked(false)
	session.mu.Unlock()
	if session.onUpdate != nil && combined != "" {
		session.onUpdate(combined)
	}
}

func (session *Session) currentText(includePartial bool) string {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.combinedTextLocked(includePartial)
}

func (session *Session) combinedTextLocked(includePartial bool) string {
	indices := slices.Sorted(maps.Keys(session.final))
	parts := make([]string, 0, len(indices)+1)
	for _, index := range indices {
		if text := strings.TrimSpace(session.final[index]); text != "" {
			parts = append(parts, text)
		}
	}
	if includePartial {
		if text := strings.TrimSpace(session.partial); text != "" {
			parts = append(parts, text)
		}
	}
	return joinSpeech(parts)
}

func joinSpeech(parts []string) string {
	var result strings.Builder
	for _, part := range parts {
		if result.Len() > 0 && needsSpace(result.String(), part) {
			result.WriteByte(' ')
		}
		result.WriteString(part)
	}
	return result.String()
}

func needsSpace(left, right string) bool {
	last, _ := utf8.DecodeLastRuneInString(left)
	first, _ := utf8.DecodeRuneInString(right)
	return (unicode.IsLetter(last) || unicode.IsDigit(last)) && last <= unicode.MaxASCII &&
		(unicode.IsLetter(first) || unicode.IsDigit(first)) && first <= unicode.MaxASCII
}

func authenticatedEndpoint(endpoint, apiKey string) (string, string, error) {
	parsed, err := url.Parse(endpoint)
	if err != nil {
		return "", "", fmt.Errorf("parse ASR WebSocket URL: %w", err)
	}
	if parsed.Scheme != "ws" && parsed.Scheme != "wss" {
		return "", "", errors.New("ASR endpoint must use ws:// or wss://")
	}
	query := parsed.Query().Clone()
	if apiKey != "" {
		query.Set("apikey", apiKey)
	} else {
		apiKey = query.Get("apikey")
	}
	if apiKey == "" {
		return "", "", errors.New("ASR apikey is required in api_key or the WebSocket URL")
	}
	parsed = parsed.Clone()
	parsed.RawQuery = query.Encode()
	return parsed.String(), apiKey, nil
}
