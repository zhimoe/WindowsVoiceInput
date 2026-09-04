package refine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRefine(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("Authorization"); got != "Bearer secret" {
			t.Errorf("Authorization = %q", got)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"使用 Python 和 JSON"}}]}`))
	}))
	defer server.Close()

	client := New(server.URL, "secret", "test-model", server.Client())
	text, err := client.Refine(context.Background(), "使用配森和杰森")
	if err != nil {
		t.Fatal(err)
	}
	if text != "使用 Python 和 JSON" {
		t.Fatalf("Refine() = %q", text)
	}
}

func TestRefineRejectsEmptyChoices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write([]byte(`{"choices":[]}`))
	}))
	defer server.Close()
	client := New(server.URL, "", "model", server.Client())
	_, err := client.Refine(context.Background(), "hello")
	if err == nil || !strings.Contains(err.Error(), "no choices") {
		t.Fatalf("Refine() error = %v", err)
	}
}
