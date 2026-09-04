package streamasr

import (
	"context"
	json "encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/coder/websocket"
)

func TestStreamingSession(t *testing.T) {
	var receivedAudio []byte
	var serverErr error
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if got := request.URL.Query().Get("apikey"); got != "secret" {
			t.Errorf("query apikey = %q", got)
		}
		connection, err := websocket.Accept(response, request, nil)
		if err != nil {
			serverErr = err
			return
		}
		defer connection.CloseNow()
		messageType, data, err := connection.Read(t.Context())
		if err != nil {
			serverErr = err
			return
		}
		if messageType != websocket.MessageText {
			t.Errorf("Start message type = %v", messageType)
		}
		var start startRequest
		if err := json.Unmarshal(data, &start); err != nil {
			serverErr = err
			return
		}
		if start.Action != "Start" || start.APIKey != "secret" || start.Convert || start.RequestID == "" || start.Filename == "" {
			t.Errorf("Start request = %#v", start)
		}
		writeServerJSON(t.Context(), connection, serverMessage{Action: "TranscribeStarted"})

		for {
			messageType, data, err = connection.Read(t.Context())
			if err != nil {
				serverErr = err
				return
			}
			if messageType == websocket.MessageBinary {
				receivedAudio = append(receivedAudio, data...)
				writeServerJSON(t.Context(), connection, serverMessage{
					Action:  "ResultUpdated",
					Payload: payload{SentenceIndex: 0, Text: "测试 Python"},
				})
				continue
			}
			var stop stopRequest
			if err := json.Unmarshal(data, &stop); err != nil {
				serverErr = err
				return
			}
			if stop.Action != "Stop" {
				t.Errorf("Stop request = %#v", stop)
			}
			writeServerJSON(t.Context(), connection, serverMessage{
				Action:  "EndOfSentence",
				Payload: payload{SentenceIndex: 0, Text: "测试 Python"},
			})
			writeServerJSON(t.Context(), connection, serverMessage{Action: "TranscribeCompleted"})
			return
		}
	}))
	defer server.Close()

	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/v1/asr/ws?apikey=old"
	var updateMu sync.Mutex
	var updates []string
	session, err := Connect(t.Context(), endpoint, "secret", func(text string) {
		updateMu.Lock()
		updates = append(updates, text)
		updateMu.Unlock()
	})
	if err != nil {
		t.Fatal(err)
	}
	wantAudio := []byte{1, 2, 3, 4}
	if err := session.SendAudio(wantAudio); err != nil {
		t.Fatal(err)
	}
	text, err := session.Finish(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if serverErr != nil {
		t.Fatal(serverErr)
	}
	if text != "测试 Python" {
		t.Fatalf("Finish() = %q", text)
	}
	if string(receivedAudio) != string(wantAudio) {
		t.Fatalf("audio = %v", receivedAudio)
	}
	updateMu.Lock()
	defer updateMu.Unlock()
	if len(updates) == 0 || updates[0] != "测试 Python" {
		t.Fatalf("updates = %#v", updates)
	}
}

func TestTaskFailed(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		connection, err := websocket.Accept(response, request, nil)
		if err != nil {
			return
		}
		defer connection.CloseNow()
		_, _, _ = connection.Read(t.Context())
		writeServerJSON(t.Context(), connection, serverMessage{
			Action:  "TaskFailed",
			TaskID:  "task-1",
			Message: "鉴权失败",
			Payload: payload{StatusCode: 509},
		})
	}))
	defer server.Close()

	endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
	_, err := Connect(t.Context(), endpoint, "bad-key", nil)
	if err == nil || !strings.Contains(err.Error(), "509") {
		t.Fatalf("Connect() error = %v", err)
	}
}

func writeServerJSON(ctx context.Context, connection *websocket.Conn, value any) {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	if err := connection.Write(ctx, websocket.MessageText, data); err != nil {
		panic(err)
	}
}
