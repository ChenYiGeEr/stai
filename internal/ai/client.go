// Package ai talks to an OpenAI-compatible chat completions endpoint
// (Ollama, LM Studio, api gateways, ...) and builds commit messages, reviews,
// PR descriptions, repo chat, and merge conflict advice on top of it. The
// package uses plain stdlib HTTP+JSON with zero third-party dependencies.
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
	"sync/atomic"
	"time"

	"github.com/ChenYiGeEr/stai/internal/redact"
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

// TokenUsage summarizes cumulative model token consumption across a Client's
// lifetime. Providers that omit usage fields leave token counts at zero while
// Requests still reflects completed HTTP calls.
type TokenUsage struct {
	PromptTokens     int64
	CompletionTokens int64
	TotalTokens      int64
	Requests         int64
}

type Client struct {
	baseURL             string
	apiKey              string
	model               string
	http                *http.Client
	streamHTTP          *http.Client
	sessionID           string                           // one per run, so providers can group a conversation
	Lang                string                           // optional per-client output language ("zh-CN" or "en"); empty falls back to SetLang
	Temperature         float64                          // request temperature; 0 = deterministic. Some models only accept 1 — set it via config.
	ReasoningEffort     string                           // optional OpenAI reasoning_effort ("low", "medium", "high"); empty/"off" omits the field
	Logf                func(format string, args ...any) // optional debug log; nil means silent
	OnStreamDelta       func(delta string)               // optional streaming callback for single-shot long-form generators
	RedactSecrets       bool                             // redact detected credentials before sending prompts to the provider
	RedactAllowPatterns []string                         // regex patterns for allowed test/placeholder secrets
	seedWarnOnce        sync.Once                        // warns once per run if the provider ignores seed
	toolsUnsupported    atomic.Bool                      // set after the provider rejects tools; later groups skip the agent loop
	httpMaxRetries      int                              // transient HTTP retries (default defaultHTTPMaxRetries)
	retryBaseDelay      time.Duration                    // base backoff delay (default defaultRetryBaseDelay)
	promptTokens        atomic.Int64
	completionTokens    atomic.Int64
	totalTokens         atomic.Int64
	requestCount        atomic.Int64
}

// Usage returns the cumulative token usage observed by this client.
func (c *Client) Usage() TokenUsage {
	if c == nil {
		return TokenUsage{}
	}
	return TokenUsage{
		PromptTokens:     c.promptTokens.Load(),
		CompletionTokens: c.completionTokens.Load(),
		TotalTokens:      c.totalTokens.Load(),
		Requests:         c.requestCount.Load(),
	}
}

func (c *Client) recordUsage(u *usagePayload) {
	c.requestCount.Add(1)
	if u == nil {
		return
	}
	c.promptTokens.Add(u.PromptTokens)
	c.completionTokens.Add(u.CompletionTokens)
	total := u.TotalTokens
	if total == 0 && (u.PromptTokens > 0 || u.CompletionTokens > 0) {
		total = u.PromptTokens + u.CompletionTokens
	}
	c.totalTokens.Add(total)
}

const (
	defaultHTTPMaxRetries = 2
	defaultRetryBaseDelay = 250 * time.Millisecond
	maxRetryAfterWait     = 30 * time.Second
)

func NewClient(baseURL, apiKey, model string, timeout time.Duration) *Client {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	var tr http.RoundTripper = http.DefaultTransport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		cloned := dt.Clone()
		if timeout > 0 {
			cloned.ResponseHeaderTimeout = timeout
		}
		tr = cloned
	}
	return &Client{
		baseURL:        strings.TrimRight(baseURL, "/"),
		apiKey:         apiKey,
		model:          model,
		http:           &http.Client{Timeout: timeout, Transport: tr},
		streamHTTP:     &http.Client{Transport: tr},
		sessionID:      hex.EncodeToString(buf),
		RedactSecrets:  true,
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
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []toolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

type toolCall struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Function toolCallFunction `json:"function"`
}

type toolCallFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolDef struct {
	Type     string       `json:"type"`
	Function toolFunction `json:"function"`
}

type toolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type chatRequest struct {
	Model           string        `json:"model"`
	Messages        []chatMessage `json:"messages"`
	Temperature     float64       `json:"temperature"`
	Stream          bool          `json:"stream"`
	Seed            *int64        `json:"seed,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	Tools           []toolDef     `json:"tools,omitempty"`
}

func (c *Client) apiReasoningEffort() string {
	v := strings.ToLower(strings.TrimSpace(c.ReasoningEffort))
	if v == "" || v == "off" || v == "default" || v == "none" {
		return ""
	}
	return v
}

type usagePayload struct {
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	TotalTokens      int64 `json:"total_tokens"`
}

type chatResponse struct {
	Choices []struct {
		Message chatMessage `json:"message"`
	} `json:"choices"`
	SystemFingerprint string        `json:"system_fingerprint"`
	Seed              int64         `json:"seed"`
	Usage             *usagePayload `json:"usage,omitempty"`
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

func (c *Client) sanitizeMessages(messages []chatMessage) []chatMessage {
	if !c.RedactSecrets {
		return messages
	}
	opts := redact.Options{AllowPatterns: c.RedactAllowPatterns}
	out := make([]chatMessage, len(messages))
	total := 0
	for i, m := range messages {
		if m.Role == "user" || m.Role == "tool" {
			red, n := redact.RedactText(m.Content, opts)
			m.Content = red
			total += n
		}
		out[i] = m
	}
	if total > 0 && c.Logf != nil {
		c.Logf("ai redacted %d secret(s) before sending request", total)
	}
	return out
}

func (c *Client) chat(ctx context.Context, messages []chatMessage, seed *int64) (string, error) {
	msg, err := c.chatTurn(ctx, messages, seed, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(msg.Content) == "" {
		return "", fmt.Errorf("provider returned an empty completion")
	}
	return msg.Content, nil
}

// chatTurn sends one non-streaming completion and returns the assistant
// message, including tool_calls when the provider used tools. Empty content
// is allowed when tool_calls are present.
func (c *Client) chatTurn(ctx context.Context, messages []chatMessage, seed *int64, tools []toolDef) (chatMessage, error) {
	messages = c.sanitizeMessages(messages)
	body, err := json.Marshal(chatRequest{
		Model:           c.model,
		Messages:        messages,
		Temperature:     c.Temperature,
		Stream:          false,
		Seed:            seed,
		ReasoningEffort: c.apiReasoningEffort(),
		Tools:           tools,
	})
	if err != nil {
		return chatMessage{}, err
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
			return chatMessage{}, err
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
					return chatMessage{}, lastErr
				}
				continue
			}
			return chatMessage{}, lastErr
		}

		respData, rerr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if rerr != nil {
			return chatMessage{}, rerr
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
				return chatMessage{}, lastErr
			}
			continue
		}
		return chatMessage{}, lastErr
	}
	if lastErr != nil {
		return chatMessage{}, lastErr
	}

	var out chatResponse
	if err := json.Unmarshal(data, &out); err != nil {
		return chatMessage{}, fmt.Errorf("decoding provider response: %w", err)
	}
	if out.Error != nil && out.Error.Message != "" {
		return chatMessage{}, fmt.Errorf("provider error: %s", out.Error.Message)
	}
	c.recordUsage(out.Usage)
	if seed != nil && *seed != 0 && out.Seed == 0 {
		c.warnSeedIgnored()
	}
	if len(out.Choices) == 0 {
		return chatMessage{}, fmt.Errorf("provider returned an empty completion")
	}
	msg := out.Choices[0].Message
	if strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0 {
		return chatMessage{}, fmt.Errorf("provider returned an empty completion")
	}
	return msg, nil
}

func isToolsUnsupported(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	if !strings.Contains(s, "tool") && !strings.Contains(s, "function") {
		return false
	}
	return strings.Contains(s, "not support") ||
		strings.Contains(s, "unsupported") ||
		strings.Contains(s, "unknown") ||
		strings.Contains(s, "unrecognized") ||
		strings.Contains(s, "invalid") ||
		strings.Contains(s, "does not") ||
		strings.Contains(s, "not allowed")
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

// chatText uses streaming when Client.OnStreamDelta is configured and falls
// back to a standard non-streaming chat request otherwise. Only single-shot
// generators without validation retries should use this so partial unvalidated
// text is never printed before a retry.
func (c *Client) chatText(ctx context.Context, messages []chatMessage) (string, error) {
	if c.OnStreamDelta != nil {
		text, _, err := c.chatStream(ctx, messages, nil, c.OnStreamDelta)
		return text, err
	}
	return c.chat(ctx, messages, nil)
}

// chatStream sends a streaming chat completion request, invoking onDelta for
// each non-empty content delta, and returns the accumulated text plus time to
// first token (TTFT) in milliseconds. Transient HTTP errors before the stream
// starts are retried with exponential backoff.
func (c *Client) chatStream(ctx context.Context, messages []chatMessage, seed *int64, onDelta func(string)) (string, int64, error) {
	messages = c.sanitizeMessages(messages)
	body, err := json.Marshal(chatRequest{
		Model:           c.model,
		Messages:        messages,
		Temperature:     c.Temperature,
		Stream:          true,
		Seed:            seed,
		ReasoningEffort: c.apiReasoningEffort(),
	})
	if err != nil {
		return "", 0, err
	}

	maxRetries := c.httpMaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	baseDelay := c.retryBaseDelay
	if baseDelay <= 0 {
		baseDelay = defaultRetryBaseDelay
	}

	var resp *http.Response
	var start time.Time
	var lastErr error
	for attempt := 0; attempt <= maxRetries; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost,
			c.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return "", 0, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "stai/1.0")
		req.Header.Set("x-opencode-session", c.sessionID)
		if c.apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+c.apiKey)
		}
		req.Header.Set("Accept", "text/event-stream")

		start = time.Now()
		httpClient := c.streamHTTP
		if httpClient == nil {
			httpClient = c.http
		}
		r, err := httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("calling %s: %w", c.baseURL, err)
			if attempt < maxRetries && ctx.Err() == nil {
				wait := retryBackoff(baseDelay, attempt, "")
				if c.Logf != nil {
					c.Logf("ai stream http retry attempt=%d/%d err=%v wait=%s", attempt+1, maxRetries, err, wait.Round(time.Millisecond))
				}
				if serr := sleepContext(ctx, wait); serr != nil {
					return "", 0, lastErr
				}
				continue
			}
			return "", 0, lastErr
		}
		if r.StatusCode == http.StatusOK {
			resp = r
			lastErr = nil
			break
		}
		errBody, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		r.Body.Close()
		lastErr = fmt.Errorf("provider returned %s: %s", r.Status, strings.TrimSpace(string(errBody)))
		if attempt < maxRetries && isRetryableStatus(r.StatusCode) && ctx.Err() == nil {
			wait := retryBackoff(baseDelay, attempt, r.Header.Get("Retry-After"))
			if c.Logf != nil {
				c.Logf("ai stream http retry attempt=%d/%d status=%d wait=%s", attempt+1, maxRetries, r.StatusCode, wait.Round(time.Millisecond))
			}
			if serr := sleepContext(ctx, wait); serr != nil {
				return "", 0, lastErr
			}
			continue
		}
		return "", 0, lastErr
	}
	if lastErr != nil {
		return "", 0, lastErr
	}
	defer resp.Body.Close()

	ttft := int64(-1)
	var fullResponse strings.Builder
	var streamUsage *usagePayload
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20) // handle long SSE data lines
	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
			Usage *usagePayload `json:"usage,omitempty"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Usage != nil {
			streamUsage = chunk.Usage
		}
		if len(chunk.Choices) > 0 && chunk.Choices[0].Delta.Content != "" {
			delta := chunk.Choices[0].Delta.Content
			if ttft < 0 {
				ttft = time.Since(start).Milliseconds()
			}
			fullResponse.WriteString(delta)
			if onDelta != nil {
				onDelta(delta)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return "", 0, err
	}
	if ttft < 0 {
		return "", 0, fmt.Errorf("no content received in stream")
	}
	c.recordUsage(streamUsage)
	return fullResponse.String(), ttft, nil
}

// ChatTTFT sends a streaming request and returns the time to first token (TTFT)
// in milliseconds, along with the full response. Uses a minimal test prompt.
func (c *Client) ChatTTFT(ctx context.Context) (int64, string, error) {
	messages := []chatMessage{
		{Role: "user", Content: "Reply with exactly: ok"},
	}
	text, ttft, err := c.chatStream(ctx, messages, nil, nil)
	if err != nil {
		return 0, "", err
	}
	return ttft, text, nil
}

func (c *Client) warnSeedIgnored() {
	c.seedWarnOnce.Do(func() {
		if c.Logf != nil {
			c.Logf("review warning: provider did not echo seed; deterministic output cannot be guaranteed")
		}
	})
}
