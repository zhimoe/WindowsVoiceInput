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
	defaultOCRAPIURL    = "https://api.openai.com/v1/chat/completions"
	defaultOCRModel     = "gpt-4.1-mini"
	defaultOCRPrompt    = "识别图片中的所有可见文字，保持原始语言、阅读顺序、段落和换行；表格尽量使用 Markdown 表格表示。只返回识别结果，不要解释，不要添加图片中不存在的内容。"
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
	OCRAPIURL           string `json:"ocr_api_url"`
	OCRAPIKey           string `json:"ocr_api_key"`
	OCRModel            string `json:"ocr_model"`
	OCRPrompt           string `json:"ocr_prompt"`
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
		OCRAPIURL:           defaultOCRAPIURL,
		OCRModel:            defaultOCRModel,
		OCRPrompt:           defaultOCRPrompt,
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
		if err := c.validateLLM(); err != nil {
			return err
		}
	}
	if strings.TrimSpace(c.OCRPrompt) == "" {
		return errors.New("ocr_prompt must not be empty")
	}
	return nil
}

func (c Config) ValidateOCR() error {
	if err := validateHTTPURL("ocr_api_url", c.OCRAPIURL); err != nil {
		return err
	}
	if strings.TrimSpace(c.OCRModel) == "" {
		return errors.New("ocr_model must not be empty")
	}
	if strings.TrimSpace(c.OCRPrompt) == "" {
		return errors.New("ocr_prompt must not be empty")
	}
	return nil
}

func (c Config) validateLLM() error {
	if err := validateHTTPURL("llm_api_url", c.LLMAPIURL); err != nil {
		return err
	}
	if strings.TrimSpace(c.LLMModel) == "" {
		return errors.New("llm_model must not be empty")
	}
	return nil
}

func validateHTTPURL(name, value string) error {
	parsed, err := url.ParseRequestURI(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fmt.Errorf("%s must be a complete http or https URL", name)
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
