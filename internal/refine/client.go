package refine

import (
	"bytes"
	"context"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const systemPrompt = `You are a conservative speech recognition error corrector.
ONLY fix clear, obvious transcription mistakes. When in doubt, leave unchanged.
Fix English words or acronyms wrongly rendered as Chinese (for example 配森→Python, 杰森→JSON, 阿皮爱→API), obvious Chinese homophones, and broken English words or phrases split or merged incorrectly.
Do NOT rephrase, rewrite, polish, summarize, add, or remove content. Do not change plausible text or alter punctuation unless clearly wrong.
If the input appears correct, return it exactly as-is. Return ONLY the corrected text.`

type Client struct {
	url        string
	apiKey     string
	model      string
	httpClient *http.Client
}

type request struct {
	Model       string    `json:"model"`
	Messages    []message `json:"messages"`
	Temperature float64   `json:"temperature"`
}

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type response struct {
	Choices []struct {
		Message message `json:"message"`
	} `json:"choices"`
}

func New(url, apiKey, model string, httpClient *http.Client) *Client {
	return &Client{url: url, apiKey: apiKey, model: model, httpClient: httpClient}
}

func (client *Client) Refine(ctx context.Context, input string) (string, error) {
	body, err := json.Marshal(request{
		Model: client.model,
		Messages: []message{
			{Role: "system", Content: systemPrompt},
			{Role: "user", Content: input},
		},
		Temperature: 0,
	})
	if err != nil {
		return "", fmt.Errorf("encode refinement request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create refinement request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if client.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+client.apiKey)
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("send refinement request: %w", err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read refinement response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("refinement API returned %s: %s", resp.Status, strings.TrimSpace(string(responseBody)))
	}
	var decoded response
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return "", fmt.Errorf("decode refinement response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return "", errors.New("refinement API returned no choices")
	}
	text := strings.TrimSpace(decoded.Choices[0].Message.Content)
	if text == "" {
		return "", errors.New("refinement API returned empty text")
	}
	return text, nil
}
