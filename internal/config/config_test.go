package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureAndLoad(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	created, err := Ensure(path)
	if err != nil {
		t.Fatalf("Ensure() error = %v", err)
	}
	if !created {
		t.Fatal("Ensure() created = false, want true")
	}

	t.Setenv("VOICE_INPUT_API_KEY", "test-key")
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.APIKey != "test-key" {
		t.Fatalf("APIKey = %q, want environment override", cfg.APIKey)
	}
	if cfg.Language != "zh-CN" {
		t.Fatalf("Language = %q, want zh-CN", cfg.Language)
	}
	if cfg.OCRPrompt == "" {
		t.Fatal("OCRPrompt is empty")
	}
	if cfg.OCRModel == "" {
		t.Fatal("OCRModel is empty")
	}
	if cfg.OCRAPIURL == "" {
		t.Fatal("OCRAPIURL is empty")
	}
	created, err = Ensure(path)
	if err != nil {
		t.Fatalf("second Ensure() error = %v", err)
	}
	if created {
		t.Fatal("second Ensure() created = true, want false")
	}
}

func TestValidateOCR(t *testing.T) {
	cfg := Default()
	cfg.OCRAPIURL = "https://example.com/v1/chat/completions"
	cfg.OCRModel = "vision-model"
	if err := cfg.ValidateOCR(); err != nil {
		t.Fatalf("ValidateOCR() error = %v", err)
	}
	cfg.OCRPrompt = ""
	if err := cfg.ValidateOCR(); err == nil {
		t.Fatal("ValidateOCR() error = nil, want empty prompt error")
	}
	cfg.OCRPrompt = "extract"
	cfg.OCRModel = ""
	if err := cfg.ValidateOCR(); err == nil {
		t.Fatal("ValidateOCR() error = nil, want empty model error")
	}
	cfg.OCRModel = "vision-model"
	cfg.OCRAPIURL = "not-a-url"
	if err := cfg.ValidateOCR(); err == nil {
		t.Fatal("ValidateOCR() error = nil, want invalid URL error")
	}
}

func TestUpdateLanguageAndLLMEnabled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if _, err := Ensure(path); err != nil {
		t.Fatal(err)
	}
	if err := UpdateLanguage(path, "ja"); err != nil {
		t.Fatal(err)
	}
	if err := UpdateLLMEnabled(path, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOICE_INPUT_API_KEY", "test-key")
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Language != "ja" || !cfg.LLMEnabled {
		t.Fatalf("updated config = %#v", cfg)
	}
}

func TestLoadEndpointKeyFromQuery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := []byte(`{
  "asr_api_url": "ws://127.0.0.1:8080/v1/asr/ws?apikey=test-key",
  "api_key": "",
  "language": "zh",
  "request_timeout_seconds": 30,
  "max_recording_seconds": 60
}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err != nil {
		t.Fatalf("Load() error = %v", err)
	}
}

func TestValidateRequiresAPIKey(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want missing API key error")
	}
}

func TestValidateRejectsIncompleteURL(t *testing.T) {
	cfg := Default()
	cfg.ASRAPIURL = "localhost:8080"
	cfg.APIKey = "key"
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want invalid URL error")
	}
}
