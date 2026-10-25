package ocr

import (
	"encoding/base64"
	json "encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecognize(t *testing.T) {
	image := []byte("png bytes")
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		if got := request.Header.Get("Accept"); got != "text/event-stream" {
			t.Errorf("Accept = %q", got)
		}
		bodyBytes, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			Model    string `json:"model"`
			Messages []struct {
				Role    string        `json:"role"`
				Content []contentPart `json:"content"`
			} `json:"messages"`
			Stream bool `json:"stream"`
		}
		if err := json.Unmarshal(bodyBytes, &body); err != nil {
			t.Fatal(err)
		}
		if body.Model != "vision-model" || len(body.Messages) != 1 || body.Messages[0].Role != "user" || body.Stream {
			t.Fatalf("request = %#v", body)
		}
		content := body.Messages[0].Content
		if len(content) != 2 || content[0].Type != "image_url" || content[0].ImageURL == nil || content[1].Type != "text" {
			t.Fatalf("content = %#v", content)
		}
		encoded := base64.StdEncoding.EncodeToString(image)
		requestJSON := string(bodyBytes)
		if !strings.Contains(requestJSON, encoded) || !strings.Contains(requestJSON, "识别文字") || !strings.Contains(requestJSON, `"stream":false`) || strings.Contains(requestJSON, `"detail"`) {
			t.Fatalf("request does not contain the prompt and encoded image: %s", requestJSON)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"choices":[{"message":{"content":"第一行\n第二行"}}]}`))
	}))
	defer server.Close()

	client := New(server.URL, "secret", "vision-model", server.Client())
	text, err := client.Recognize(t.Context(), image, "识别文字")
	if err != nil {
		t.Fatal(err)
	}
	if text != "第一行\n第二行" {
		t.Fatalf("Recognize() = %q", text)
	}
}

func TestRecognizeRejectsEmptyChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()
	client := New(server.URL, "", "model", server.Client())
	_, err := client.Recognize(t.Context(), []byte("image"), "extract")
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("Recognize() error = %v", err)
	}
}
