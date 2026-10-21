// SPDX-License-Identifier: MPL-2.0

package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// newTestClient returns a client for srv that records its waits instead of sleeping.
func newTestClient(t *testing.T, srv *httptest.Server, waits *[]time.Duration) *Client {
	t.Helper()
	c, err := New(Config{
		APIKey:    "rc_live_test",
		BaseURL:   srv.URL + "/api/v1",
		UserAgent: "test-agent",
		Sleep: func(_ context.Context, d time.Duration) error {
			*waits = append(*waits, d)
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
}

func TestNewRequiresKeyAndAbsoluteURL(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("expected an error without an API key")
	}
	if _, err := New(Config{APIKey: "eyJ.session.token"}); err == nil {
		t.Fatal("expected an error for a key that is not rc_live_")
	}
	if _, err := New(Config{APIKey: "rc_live_k", BaseURL: "not a url"}); err == nil {
		t.Fatal("expected an error for a relative base URL")
	}
}

func TestDoSendsHeadersAndDecodesEnvelope(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/ssh-keys" {
			t.Errorf("path = %q", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer rc_live_test" {
			t.Errorf("Authorization = %q", got)
		}
		if got := r.Header.Get("User-Agent"); got != "test-agent" {
			t.Errorf("User-Agent = %q", got)
		}
		writeJSON(w, 200, `{"data":[{"id":"k1","name":"laptop","fingerprint":"fp","type":"ED25519"}]}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	keys, err := newTestClient(t, srv, &waits).ListSSHKeys(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 1 || keys[0].ID != "k1" || keys[0].Type != "ED25519" {
		t.Fatalf("keys = %+v", keys)
	}
}

func TestErrorEnvelopeIsTyped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req-9")
		writeJSON(w, 422, `{"error":{"code":"validation_error","message":"port_from must be a whole number from 1 to 65535"}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	_, err := newTestClient(t, srv, &waits).CreateFirewallRule(context.Background(), "env", FirewallRuleInput{})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if apiErr.StatusCode != 422 || apiErr.Code != "validation_error" || apiErr.RequestID != "req-9" {
		t.Fatalf("apiErr = %+v", apiErr)
	}
	want := "Runcrate API error 422 (validation_error): port_from must be a whole number from 1 to 65535 [request req-9]"
	if err.Error() != want {
		t.Fatalf("Error() = %q, want %q", err.Error(), want)
	}
	if len(waits) != 0 {
		t.Fatalf("a 422 was retried %d times", len(waits))
	}
}

func TestNotFoundHelpers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 404, `{"error":{"code":"not_found","message":"Instance not found"}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	_, err := newTestClient(t, srv, &waits).GetInstance(context.Background(), "nope")
	if !IsNotFound(err) || StatusCode(err) != 404 {
		t.Fatalf("err = %v", err)
	}
	// A key missing from the list reads as a 404 too.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, `{"data":[]}`)
	}))
	defer srv2.Close()
	_, err = newTestClient(t, srv2, &waits).GetSSHKey(context.Background(), "gone")
	if !IsNotFound(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestRetriesRateLimitHonouringCappedRetryAfter(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "2")
			writeJSON(w, 429, `{"error":{"code":"rate_limited","message":"slow down"}}`)
		case 2:
			w.Header().Set("Retry-After", "600")
			writeJSON(w, 429, `{"error":{"code":"rate_limited","message":"slow down"}}`)
		default:
			writeJSON(w, 200, `{"data":[]}`)
		}
	}))
	defer srv.Close()
	var waits []time.Duration
	if _, err := newTestClient(t, srv, &waits).ListInstances(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != MaxRetryAfter {
		t.Fatalf("waits = %v, want [2s 1m0s]", waits)
	}
}

func TestRetriesServerErrorsThenGivesUp(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 503, `{"error":{"code":"service_unavailable","message":"retry"}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	_, err := newTestClient(t, srv, &waits).ListInstances(context.Background())
	if StatusCode(err) != 503 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("calls = %d, want 1 + 3 retries", calls.Load())
	}
	// Exponential: 0.5 s, 1 s, 2 s, each with up to 25% jitter.
	for i, base := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
		if waits[i] < base || waits[i] > base+base/4 {
			t.Fatalf("wait %d = %v, want %v plus up to 25%%", i, waits[i], base)
		}
	}
}

func TestNeverRetriesLaunchRefused(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 502, `{"error":{"code":"launch_refused","message":"the image is not allowed"}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	_, err := newTestClient(t, srv, &waits).CreateInstance(context.Background(), InstanceCreate{Name: "x", GPUType: "A4000"})
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "launch_refused" {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("calls = %d, want 1", calls.Load())
	}
}

func TestPostIsNotRetriedOnGatewayTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeJSON(w, 504, `{"error":{"code":"timeout","message":"gateway timeout"}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	c := newTestClient(t, srv, &waits)
	if _, err := c.CreateInstance(context.Background(), InstanceCreate{Name: "x"}); StatusCode(err) != 504 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("POST calls = %d, want 1 (a launch may have gone through)", calls.Load())
	}
	calls.Store(0)
	if _, err := c.GetInstance(context.Background(), "i"); StatusCode(err) != 504 {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() != 4 {
		t.Fatalf("GET calls = %d, want 4", calls.Load())
	}
}

func TestNoContentAndNonJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			w.WriteHeader(204)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html>"))
	}))
	defer srv.Close()
	var waits []time.Duration
	c := newTestClient(t, srv, &waits)
	if err := c.DeleteSSHKey(context.Background(), "k"); err != nil {
		t.Fatal(err)
	}
	_, err := c.ListSSHKeys(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "invalid_response" {
		t.Fatalf("err = %v", err)
	}
}

func TestPathSegmentsAreEscaped(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/api/v1/instances/a%2Fb/links" {
			t.Errorf("path = %q", r.URL.EscapedPath())
		}
		writeJSON(w, 200, `{"data":[]}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	if _, err := newTestClient(t, srv, &waits).ListInstanceLinks(context.Background(), "a/b"); err != nil {
		t.Fatal(err)
	}
}

func TestTemplatesReadsEveryPage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "1" {
			writeJSON(w, 200, `{"data":[{"id":"t1","name":"A"}],"meta":{"hasMore":true}}`)
			return
		}
		writeJSON(w, 200, `{"data":[{"id":"t2","name":"B"}],"meta":{"hasMore":false}}`)
	}))
	defer srv.Close()
	var waits []time.Duration
	got, err := newTestClient(t, srv, &waits).ListTemplates(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].ID != "t2" {
		t.Fatalf("templates = %+v", got)
	}
}

func TestCurrentEnvironmentIsTheOneTheKeyCanRead(t *testing.T) {
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/environments":
			writeJSON(w, 200, `{"data":[{"id":"e-default","name":"main","is_default":true},{"id":"e-key","name":"ci","is_default":false}]}`)
		case "/api/v1/environments/e-default":
			gets.Add(1)
			writeJSON(w, 404, `{"error":{"code":"not_found","message":"Environment not found"}}`)
		case "/api/v1/environments/e-key":
			gets.Add(1)
			writeJSON(w, 200, `{"data":{"id":"e-key","name":"ci","is_default":false,"monthly_budget_usd":50,"month_to_date_usd":1.5,"budget_remaining_usd":48.5}}`)
		}
	}))
	defer srv.Close()
	var waits []time.Duration
	c := newTestClient(t, srv, &waits)
	for range 2 {
		env, err := c.CurrentEnvironment(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if env.ID != "e-key" || env.MonthlyBudgetUSD == nil || *env.MonthlyBudgetUSD != 50 {
			t.Fatalf("env = %+v", env)
		}
	}
	if gets.Load() != 2 {
		t.Fatalf("environment reads = %d, want 2 (then cached)", gets.Load())
	}
}
