// SPDX-License-Identifier: MPL-2.0

// Package client is a small client for the Runcrate v1 API (https://www.runcrate.ai/api/v1).
//
// It follows the official SDKs (runcrate-ts and runcrate-py): a bearer API key, the
// `{ data, meta }` / `{ error: { code, message } }` envelope, and retries on 429 and 5xx with
// exponential backoff, a Retry-After header honoured up to 60 seconds, and no retry of a
// `launch_refused` error.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// DefaultBaseURL is the root of the Runcrate infrastructure API.
const DefaultBaseURL = "https://www.runcrate.ai/api/v1"

const (
	defaultTimeout    = 120 * time.Second
	defaultMaxRetries = 3
	baseDelay         = 500 * time.Millisecond
	maxDelay          = 30 * time.Second
	jitterFactor      = 0.25
	// MaxRetryAfter is the longest a Retry-After header is honoured; a server asking for more is capped.
	MaxRetryAfter = 60 * time.Second
)

// retryableStatus are the statuses the SDKs retry.
var retryableStatus = map[int]bool{429: true, 500: true, 502: true, 503: true, 504: true}

// nonRetryableCodes are error codes never retried, whatever their status: the same request
// fails the same way. launch_refused (502): the machine was refused for the request itself.
var nonRetryableCodes = map[string]bool{"launch_refused": true}

// Config configures a Client.
type Config struct {
	// APIKey is the bearer token: a Runcrate API key (rc_live_...) or a session token.
	APIKey string
	// BaseURL is the API root, DefaultBaseURL when empty.
	BaseURL string
	// ProjectID is sent as X-Project-Id. The API reads it for session tokens only; an API key
	// already belongs to one workspace.
	ProjectID string
	// Environment is an environment name sent as X-Environment. An API key acts only in its own
	// environment.
	Environment string
	// UserAgent is sent as User-Agent.
	UserAgent string
	// HTTPClient defaults to a client with a 120 second timeout.
	HTTPClient *http.Client
	// MaxRetries defaults to 3. A negative value disables retries.
	MaxRetries int
	// Sleep waits between attempts; tests replace it. Defaults to a context-aware timer.
	Sleep func(ctx context.Context, d time.Duration) error
}

// Client calls the Runcrate v1 API.
type Client struct {
	apiKey      string
	baseURL     *url.URL
	projectID   string
	environment string
	userAgent   string
	http        *http.Client
	maxRetries  int
	sleep       func(ctx context.Context, d time.Duration) error
}

// New returns a Client for cfg.
func New(cfg Config) (*Client, error) {
	if strings.TrimSpace(cfg.APIKey) == "" {
		return nil, errors.New("an API key is required: set api_key or the RUNCRATE_API_KEY environment variable")
	}
	raw := cfg.BaseURL
	if raw == "" {
		raw = DefaultBaseURL
	}
	base, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || base.Scheme == "" || base.Host == "" {
		return nil, fmt.Errorf("base_url %q is not an absolute URL", raw)
	}
	c := &Client{
		apiKey:      cfg.APIKey,
		baseURL:     base,
		projectID:   cfg.ProjectID,
		environment: cfg.Environment,
		userAgent:   cfg.UserAgent,
		http:        cfg.HTTPClient,
		maxRetries:  cfg.MaxRetries,
		sleep:       cfg.Sleep,
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: defaultTimeout}
	}
	if c.maxRetries == 0 {
		c.maxRetries = defaultMaxRetries
	} else if c.maxRetries < 0 {
		c.maxRetries = 0
	}
	if c.sleep == nil {
		c.sleep = sleepContext
	}
	if c.userAgent == "" {
		c.userAgent = "terraform-provider-runcrate"
	}
	return c, nil
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// APIError is a non-2xx answer from the API.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Details    map[string]any
	RequestID  string
}

func (e *APIError) Error() string {
	msg := e.Message
	if msg == "" {
		msg = http.StatusText(e.StatusCode)
	}
	s := fmt.Sprintf("Runcrate API error %d", e.StatusCode)
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	s += ": " + msg
	if e.RequestID != "" {
		s += " [request " + e.RequestID + "]"
	}
	return s
}

// IsNotFound reports whether err is an API 404.
func IsNotFound(err error) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound
}

// StatusCode returns the HTTP status of an API error, or 0.
func StatusCode(err error) int {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	return 0
}

// Meta is the `meta` of a list answer.
type Meta struct {
	Cursor  *string `json:"cursor,omitempty"`
	HasMore bool    `json:"hasMore,omitempty"`
	Total   *int    `json:"total,omitempty"`
	Warning string  `json:"warning,omitempty"`
}

type envelope struct {
	Data json.RawMessage `json:"data"`
	Meta *Meta           `json:"meta"`
}

// Do sends one request and decodes the `data` of the answer into out (when not nil). query and
// body may be nil.
func (c *Client) Do(ctx context.Context, method, path string, query url.Values, body, out any) (*Meta, error) {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return nil, fmt.Errorf("encoding the request body: %w", err)
		}
	}
	u, err := url.Parse(c.baseURL.String() + path)
	if err != nil {
		return nil, fmt.Errorf("building the request URL: %w", err)
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	// A POST is not idempotent: a timeout or a 504 may come after the server acted (a launch
	// that went through), so it is retried only on answers that say nothing was done.
	idempotent := method != http.MethodPost

	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", c.userAgent)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.projectID != "" {
			req.Header.Set("X-Project-Id", c.projectID)
		}
		if c.environment != "" {
			req.Header.Set("X-Environment", c.environment)
		}

		resp, err := c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if idempotent && attempt < c.maxRetries {
				if serr := c.sleep(ctx, backoff(attempt, nil)); serr != nil {
					return nil, serr
				}
				continue
			}
			return nil, fmt.Errorf("calling the Runcrate API (%s %s): %w", method, path, err)
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("reading the Runcrate API answer: %w", readErr)
		}

		if resp.StatusCode >= 400 {
			apiErr := parseError(resp, raw)
			if attempt < c.maxRetries && c.shouldRetry(resp.StatusCode, apiErr.Code, idempotent) {
				if serr := c.sleep(ctx, backoff(attempt, retryAfter(resp))); serr != nil {
					return nil, serr
				}
				continue
			}
			return nil, apiErr
		}
		if resp.StatusCode == http.StatusNoContent || len(bytes.TrimSpace(raw)) == 0 {
			return nil, nil
		}
		if !strings.Contains(resp.Header.Get("Content-Type"), "json") {
			return nil, &APIError{
				StatusCode: resp.StatusCode,
				Code:       "invalid_response",
				Message:    fmt.Sprintf("expected JSON but got %q; check that base_url is the API root (%s)", resp.Header.Get("Content-Type"), DefaultBaseURL),
			}
		}
		var env envelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return nil, fmt.Errorf("decoding the Runcrate API answer: %w", err)
		}
		if out != nil && len(env.Data) > 0 {
			if err := json.Unmarshal(env.Data, out); err != nil {
				return env.Meta, fmt.Errorf("decoding the Runcrate API answer: %w", err)
			}
		}
		return env.Meta, nil
	}
}

func (c *Client) shouldRetry(status int, code string, idempotent bool) bool {
	if !retryableStatus[status] || nonRetryableCodes[code] {
		return false
	}
	if !idempotent && status == http.StatusGatewayTimeout {
		return false
	}
	return true
}

// backoff is the wait before attempt+1: Retry-After when given (capped at MaxRetryAfter),
// otherwise 0.5 s doubling per attempt up to 30 s, plus up to 25% jitter.
func backoff(attempt int, retryAfter *time.Duration) time.Duration {
	if retryAfter != nil {
		d := *retryAfter
		if d < 0 {
			d = 0
		}
		if d > MaxRetryAfter {
			d = MaxRetryAfter
		}
		return d
	}
	d := baseDelay << attempt
	if d > maxDelay || d <= 0 {
		d = maxDelay
	}
	return d + time.Duration(float64(d)*jitterFactor*rand.Float64())
}

func retryAfter(resp *http.Response) *time.Duration {
	v := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if v == "" {
		return nil
	}
	if secs, err := strconv.ParseFloat(v, 64); err == nil {
		d := time.Duration(secs * float64(time.Second))
		return &d
	}
	if at, err := http.ParseTime(v); err == nil {
		d := time.Until(at)
		return &d
	}
	return nil
}

func parseError(resp *http.Response, raw []byte) *APIError {
	e := &APIError{StatusCode: resp.StatusCode, Code: "api_error", RequestID: resp.Header.Get("X-Request-Id")}
	var body map[string]any
	if json.Unmarshal(raw, &body) == nil {
		switch v := body["error"].(type) {
		case map[string]any:
			if m, ok := v["message"].(string); ok {
				e.Message = m
			}
			if code, ok := v["code"].(string); ok && code != "" {
				e.Code = code
			}
			if d, ok := v["details"].(map[string]any); ok {
				e.Details = d
			}
		case string:
			e.Message = v
		}
		if e.Message == "" {
			if m, ok := body["message"].(string); ok {
				e.Message = m
			}
		}
	}
	if e.Message == "" {
		text := strings.TrimSpace(string(raw))
		if len(text) > 500 {
			text = text[:500]
		}
		e.Message = text
	}
	return e
}

// escape is a path segment, escaped.
func escape(s string) string { return url.PathEscape(s) }
