// Package ai talks to an OpenAI-compatible chat completions endpoint
// (Ollama, LM Studio, api gateways, ...) and builds commit messages, reviews,
// PR descriptions, and merge conflict advice on top of it. The provider is
// plain HTTP+JSON so stai ships with zero third-party dependencies.
package ai

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// lang is the default output language for prompts, validation and user-facing
// errors when Client.Lang is empty: "zh-CN" or "en". Protected by langMu so
// concurrent goroutines (e.g. parallel review workers or MCP) never race.
var (
	langMu sync.RWMutex
	lang   = "zh-CN"
)

// SetLang sets the package-default output language used when Client.Lang is empty.
func SetLang(l string) {
	langMu.Lock()
	lang = l
	langMu.Unlock()
}

func currentLang() string {
	langMu.RLock()
	l := lang
	langMu.RUnlock()
	return l
}

func langIsEnglish() bool { return currentLang() == "en" }

type Client struct {
	baseURL        string
	apiKey         string
	model          string
	http           *http.Client
	sessionID      string                           // one per run, so providers can group a conversation
	Lang           string                           // optional per-client output language ("zh-CN" or "en"); empty falls back to SetLang
	Temperature    float64                          // request temperature; 0 = deterministic. Some models only accept 1 — set it via config.
	Logf           func(format string, args ...any) // optional debug log; nil means silent
	seedWarnOnce   sync.Once                        // warns once per run if the provider ignores seed
	httpMaxRetries int                              // transient HTTP retries (default defaultHTTPMaxRetries)
	retryBaseDelay time.Duration                    // base backoff delay (default defaultRetryBaseDelay)
}

const (
	defaultHTTPMaxRetries = 2
	defaultRetryBaseDelay = 250 * time.Millisecond
	maxRetryAfterWait     = 30 * time.Second
)

func NewClient(baseURL, apiKey, model string, timeout time.Duration) *Client {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	return &Client{
		baseURL:        strings.TrimRight(baseURL, "/"),
		apiKey:         apiKey,
		model:          model,
		http:           &http.Client{Timeout: timeout},
		sessionID:      hex.EncodeToString(buf),
		httpMaxRetries: defaultHTTPMaxRetries,
		retryBaseDelay: defaultRetryBaseDelay,
	}
}

func (c *Client) effectiveLang() string {
	if c != nil && c.Lang != "" {
		return c.Lang
	}
	return currentLang()
}

func (c *Client) isEnglish() bool {
	return c.effectiveLang() == "en"
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	Stream      bool          `json:"stream"`
	Seed        *int64        `json:"seed,omitempty"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	SystemFingerprint string `json:"system_fingerprint"`
	Seed              int64  `json:"seed"`
	Error             *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Chat sends a single-turn conversation and returns the assistant's reply.
func (c *Client) Chat(ctx context.Context, system, user string) (string, error) {
	return c.chat(ctx, []chatMessage{
		{Role: "system", Content: system},
		{Role: "user", Content: user},
	}, nil)
}

func (c *Client) chat(ctx context.Context, messages []chatMessage, seed *int64) (string, error) {
	body, err := json.Marshal(chatRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: c.Temperature,
		Stream:      false,
		Seed:        seed,
	})
	if err != nil {
		return "", err
	}

	maxRetries := c.httpMaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseDelay := c.retryBaseDelay
	if baseDelay <= 0 {
		baseDelay = defaultRetryBaseDelay
	}

	var data []byte
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			c.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "stai/1.0")
		req.Header.Set("x-opencode-session", c.sessionID)
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}

		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("calling %s: %w", c.baseURL, err)
			if attempt < maxRetries && ctx.Err() == nil {
				wait := retryBackoff(baseDelay, attempt, "")
				if c.Logf != nil {
					c.Logf("ai http retry attempt=%d/%d err=%v wait=%s", attempt+1, maxRetries, err, wait.Round(time.Millisecond))
				}
				if serr := sleepContext(ctx, wait); serr != nil {
					return "", lastErr
				}
				continue
			}
			return "", lastErr
		}

		respData, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if rerr != nil {
			return "", rerr
		}
		if resp.StatusCode == http.StatusOK {
			data = respData
			lastErr = nil
			break
		}
		lastErr = fmt.Errorf("provider returned %s: %s", resp.Status, strings.TrimSpace(string(respData)))
		if attempt < maxRetries && isRetryableStatus(resp.StatusCode) && ctx.Err() == nil {
			wait := retryBackoff(baseDelay, attempt, resp.Header.Get("Retry-After"))
			if c.Logf != nil {
				c.Logf("ai http retry attempt=%d/%d status=%d wait=%s", attempt+1, maxRetries, resp.StatusCode, wait.Round(time.Millisecond))
			}
			if serr := sleepContext(ctx, wait); serr != nil {
				return "", lastErr
			}
			continue
		}
		return "", lastErr
	}
	if lastErr != nil {
		return "", lastErr
	}

	var out chatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return "", fmt.Errorf("decoding provider response: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return "", fmt.Errorf("provider error: %s", out.Error.Message)
	}
	if seed != nil && *seed != 0 && out.Seed == 0 {
		c.warnSeedIgnored()
	}
	if len(out.Choices) == 0 || strings.TrimSpace(out.Choices[0].Message.Content) == "" {
		return "", fmt.Errorf("provider returned an empty completion")
	}
	return out.Choices[0].Message.Content, nil
}

func isRetryableStatus(code int) bool {
	switch code {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryBackoff(base time.Duration, attempt int, retryAfter string) time.Duration {
	if d, ok := parseRetryAfter(retryAfter); ok {
		if d > maxRetryAfterWait {
			return maxRetryAfterWait
		}
		return d
	}
	wait := base << attempt
	if wait > maxRetryAfterWait {
		wait = maxRetryAfterWait
	}
	// Add deterministic-bounded jitter [0, 25%) using crypto/rand so concurrent
	// workers retrying a 429 do not stampede in lockstep.
	var b [1]byte
	if _, err := rand.Read(b[:]); err == nil && wait > 0 {
		wait += time.Duration(int64(wait) * int64(b[0]) / (4 * 255))
	}
	return wait
}

func parseRetryAfter(h string) (time.Duration, bool) {
	h = strings.TrimSpace(h)
	if h == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(h); err == nil {
		if secs < 0 {
			return 0, true
		}
		return time.Duration(secs) * time.Second, true
	}
	if t, err := http.ParseTime(h); err == nil {
		d := time.Until(t)
		if d < 0 {
			d = 0
		}
		return d, true
	}
	return 0, false
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ChatTTFT sends a streaming request and returns the time to first token (TTFT)
// in milliseconds, along with the full response. Uses a minimal test prompt.
func (c *Client) ChatTTFT(ctx context.Context) (int64, string, error) {
	messages := []chatMessage{
		{Role: "user", Content: "Reply with exactly: ok"},
	}
	body, err := json.Marshal(chatRequest{
		Model:       c.model,
		Messages:    messages,
		Temperature: c.Temperature,
		Stream:      true,
		Seed:        nil,
	})
	if err != nil {
		return 0, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "stai/1.0")
	req.Header.Set("x-opencode-session", c.sessionID)
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	req.Header.Set("Accept", "text/event-stream")

	start := time.Now()
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("calling %s: %w", c.baseURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return 0, "", fmt.Errorf("provider returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}

	ttft := int64(-1)
	var fullResponse strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20) // handle long SSE data lines
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			if ttft < 0 {
				ttft = time.Since(start).Milliseconds()
			}
			fullResponse.WriteString(chunk.Choices[0].Delta.Content)
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, "", err
	}
	if ttft < 0 {
		return 0, "", fmt.Errorf("no content received in stream")
	}
	return ttft, fullResponse.String(), nil
}

func (c *Client) warnSeedIgnored() {
	c.seedWarnOnce.Do(func() {
		if c.Logf != nil {
			c.Logf("review warning: provider did not echo seed; deterministic output cannot be guaranteed")
		}
	})
}
