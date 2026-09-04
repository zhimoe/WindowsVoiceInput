package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultASRAPIURL    = "ws://asr-online-gch.paasuat.cmbchina.cn/v1/asr/ws"
	defaultLanguage     = "zh-CN"
	defaultTimeout      = 90
	defaultMaxRecording = 120
	defaultLLMAPIURL    = "https://api.openai.com/v1/chat/completions"
	defaultLLMModel     = "gpt-4.1-mini"
)

// Config contains the small set of options needed by the Windows client.
// ASRAPIURL is expected to implement the laboratory streaming WebSocket protocol.
type Config struct {
	ASRAPIURL           string `json:"asr_api_url"`
	APIKey              string `json:"api_key"`
	Language            string `json:"language,omitempty"`
	RequestTimeoutSecs  int    `json:"request_timeout_seconds"`
	MaxRecordingSeconds int    `json:"max_recording_seconds"`
	LLMEnabled          bool   `json:"llm_enabled"`
	LLMAPIURL           string `json:"llm_api_url"`
	LLMAPIKey           string `json:"llm_api_key"`
	LLMModel            string `json:"llm_model"`
}

func Default() Config {
	return Config{
		ASRAPIURL:           defaultASRAPIURL,
		APIKey:              "",
		Language:            defaultLanguage,
		RequestTimeoutSecs:  defaultTimeout,
		MaxRecordingSeconds: defaultMaxRecording,
		LLMAPIURL:           defaultLLMAPIURL,
		LLMModel:            defaultLLMModel,
	}
}

func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(dir, "VoiceInput", "config.json"), nil
}

// Load reads path and then applies VOICE_INPUT_* environment overrides.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config %q: %w", path, err)
	}

	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("parse config %q: %w", path, err)
	}
	cfg.applyEnvironment()
	if err := cfg.Validate(); err != nil {
		return Config{}, fmt.Errorf("invalid config %q: %w", path, err)
	}
	return cfg, nil
}

// Ensure creates a starter config if path does not already exist.
// It returns true only when a new file was written.
func Ensure(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("check config %q: %w", path, err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, fmt.Errorf("create config directory: %w", err)
	}
	data, err := json.MarshalIndent(Default(), "", "  ")
	if err != nil {
		return false, fmt.Errorf("encode default config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return false, fmt.Errorf("write config %q: %w", path, err)
	}
	return true, nil
}

func (c Config) Timeout() time.Duration {
	return time.Duration(c.RequestTimeoutSecs) * time.Second
}

func (c Config) Validate() error {
	parsed, err := url.Parse(c.ASRAPIURL)
	if err != nil || (parsed.Scheme != "ws" && parsed.Scheme != "wss") || parsed.Host == "" {
		return errors.New("asr_api_url must be a complete ws or wss URL")
	}
	if strings.TrimSpace(c.APIKey) == "" && strings.TrimSpace(parsed.Query().Get("apikey")) == "" {
		return errors.New("set api_key or the apikey query parameter in asr_api_url")
	}
	if c.RequestTimeoutSecs < 1 || c.RequestTimeoutSecs > 600 {
		return errors.New("request_timeout_seconds must be between 1 and 600")
	}
	if c.MaxRecordingSeconds < 1 || c.MaxRecordingSeconds > 600 {
		return errors.New("max_recording_seconds must be between 1 and 600")
	}
	if c.LLMEnabled {
		parsed, err := url.ParseRequestURI(c.LLMAPIURL)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return errors.New("llm_api_url must be a complete http or https URL when LLM refinement is enabled")
		}
		if strings.TrimSpace(c.LLMModel) == "" {
			return errors.New("llm_model must not be empty when LLM refinement is enabled")
		}
	}
	return nil
}

func UpdateLanguage(path, language string) error {
	return update(path, func(cfg *Config) {
		cfg.Language = language
	})
}

func UpdateLLMEnabled(path string, enabled bool) error {
	return update(path, func(cfg *Config) {
		cfg.LLMEnabled = enabled
	})
}

func update(path string, change func(*Config)) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config %q: %w", path, err)
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("parse config %q: %w", path, err)
	}
	change(&cfg)
	data, err = json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("write config %q: %w", path, err)
	}
	return nil
}

func (c *Config) applyEnvironment() {
	if value := os.Getenv("VOICE_INPUT_ASR_API_URL"); value != "" {
		c.ASRAPIURL = value
	}
	if value := os.Getenv("VOICE_INPUT_API_KEY"); value != "" {
		c.APIKey = value
	}
	if value := os.Getenv("VOICE_INPUT_LANGUAGE"); value != "" {
		c.Language = value
	}
}
