package ocr

import (
	"bytes"
	"context"
	"encoding/base64"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const maxImageBytes = 20 << 20

type Client struct {
	url        string
	apiKey     string
	model      string
	httpClient *http.Client
}

type request struct {
	Model       string           `json:"model"`
	Messages    []requestMessage `json:"messages"`
	Temperature float64          `json:"temperature"`
	Stream      bool             `json:"stream"`
}

type requestMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

type response struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func New(url, apiKey, model string, httpClient *http.Client) *Client {
	return &Client{url: url, apiKey: apiKey, model: model, httpClient: httpClient}
}

func (client *Client) Recognize(ctx context.Context, imagePNG []byte, prompt string) (string, error) {
	if len(imagePNG) == 0 {
		return "", errors.New("clipboard image is empty")
	}
	if len(imagePNG) > maxImageBytes {
		return "", fmt.Errorf("clipboard image is larger than %d MiB", maxImageBytes>>20)
	}
	if strings.TrimSpace(prompt) == "" {
		return "", errors.New("OCR prompt is empty")
	}

	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(imagePNG)
	body, err := json.Marshal(request{
		Model: client.model,
		Messages: []requestMessage{
			{
				Role: "user",
				Content: []contentPart{
					{Type: "image_url", ImageURL: &imageURL{URL: dataURL}},
					{Type: "text", Text: prompt},
				},
			},
		},
		Temperature: 0,
		Stream:      false,
	})
	if err != nil {
		return "", fmt.Errorf("encode OCR request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, client.url, bytes.NewReader(body))
	if err != nil {
		return "", fmt.Errorf("create OCR request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream")
	if client.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+client.apiKey)
	}
	resp, err := client.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("send OCR request: %w", err)
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("read OCR response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("OCR API returned %s: %s", resp.Status, strings.TrimSpace(string(responseBody)))
	}
	var decoded response
	if err := json.Unmarshal(responseBody, &decoded); err != nil {
		return "", fmt.Errorf("decode OCR response: %w", err)
	}
	if len(decoded.Choices) == 0 {
		return "", errors.New("OCR API returned no choices")
	}
	text := strings.TrimSpace(decoded.Choices[0].Message.Content)
	if text == "" {
		return "", errors.New("OCR API returned empty text")
	}
	return text, nil
}
