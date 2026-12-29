package main

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func TestRetryTiming(t *testing.T) {
	p := retryPolicy{5, 100, 2000}
	now := time.Unix(1000, 0)
	for n, v := range []int{100, 200, 400, 800, 1600, 2000, 2000} {
		for range 100 {
			d, ok := p.delay(n+1, "bad", now)
			ceiling := time.Duration(v) * time.Millisecond
			if !ok || d > ceiling || d < ceiling/2 {
				t.Fatal(d)
			}
		}
	}
	for _, hint := range []string{"2", now.Add(2 * time.Second).UTC().Format(http.TimeFormat)} {
		if d, ok := p.delay(1, hint, now); !ok || d != 2*time.Second {
			t.Error(d)
		}
	}
	for _, hint := range []string{"3", "9999999999999999999999999", now.Add(time.Minute).UTC().Format(http.TimeFormat)} {
		if _, ok := p.delay(1, hint, now); ok {
			t.Error(hint)
		}
	}
	for _, p := range []retryPolicy{
		{9, 1, 1},
		{-1, 0, 0},
		{1, 4, 2},
		{1, 0, 30001},
		{1, -1, 1},
	} {
		if p.applyDefaults() {
			t.Fatal(p)
		}
	}
}

func TestRetryDecisions(t *testing.T) {
	for _, tc := range []struct {
		status int
		err    error
		want   int
	}{
		{408, nil, 3},
		{425, nil, 3},
		{429, nil, 3},
		{500, nil, 3},
		{502, nil, 3},
		{503, nil, 3},
		{504, nil, 3},
		{401, nil, 1},
		{501, nil, 1},
		{302, nil, 1},
		{204, io.ErrUnexpectedEOF, 1},
		{0, &url.Error{Err: syscall.ECONNREFUSED}, 3},
		{0, &url.Error{Err: x509.UnknownAuthorityError{}}, 1},
		{0, syscall.ECONNRESET, 3},
		{0, syscall.EPIPE, 3},
		{0, io.ErrUnexpectedEOF, 3},
		{0, io.EOF, 3},
		{0, context.DeadlineExceeded, 3},
		{0, invalidTarget, 1},
		{0, context.Canceled, 1},
	} {
		calls, waits := 0, 0
		d, _ := (retryPolicy{3, 1, 100}).run(t.Context(), func() (delivery, error) {
			calls++
			return delivery{Status: tc.status}, tc.err
		}, func(context.Context, time.Duration) error {
			waits++
			return nil
		})
		if calls != tc.want || waits != calls-1 || d.Attempts != calls {
			t.Error(tc, d, calls)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d, err := (retryPolicy{3, 100, 200}).run(ctx, func() (delivery, error) {
		cancel()
		return delivery{Status: 503}, nil
	}, waitRetry)
	if !errors.Is(err, context.Canceled) || d.Attempts != 1 {
		t.Fatal(d, err)
	}
}

func TestRetryHTTP(t *testing.T) {
	setupTestDatabase(t)
	s := httptest.NewServer(routes())
	defer s.Close()
	call(t, "POST", s.URL+"/event", "original", 200)
	var calls atomic.Int32
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if string(b) != "original" {
			t.Error("consumed body")
		}
		if calls.Add(1) < 3 {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(201)
	}))
	defer dest.Close()
	path := s.URL + "/requests/1/replay"
	body := `{"to":"` + dest.URL + `","attempts":4,"initial_ms":1}`
	if got := call(t, "POST", path, body, 200); !strings.Contains(got, `"attempts":3`) || !strings.Contains(got, `"status":201`) || calls.Load() != 3 {
		t.Fatal(got)
	}
	call(t, "POST", path, strings.Replace(body, "4,", "99,", 1), 400)
}

func TestRetryCancellationDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		// Virtual time advances only while all goroutines in the test are blocked.
		time.AfterFunc(time.Second, cancel)
		start := time.Now()
		d, err := (retryPolicy{8, 30000, 30000}).run(ctx, func() (delivery, error) { return delivery{Status: 503}, nil }, waitRetry)
		if !errors.Is(err, context.Canceled) || d.Attempts != 1 || time.Since(start) != time.Second {
			t.Fatal(d, err, time.Since(start))
		}
		_, err = (retryPolicy{}).run(ctx, func() (delivery, error) {
			t.Fatal("sent after cancellation")
			return delivery{}, nil
		}, waitRetry)
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	})
}

func TestRetryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		d, err := (retryPolicy{Attempts: 8, MaxDelayMS: 30000}).run(t.Context(), func() (delivery, error) {
			return delivery{Status: 429, retryAfter: "30"}, nil
		}, waitRetry)
		if err != nil || d.Attempts != 8 || time.Since(start) != 210*time.Second {
			t.Fatal(d, err, time.Since(start))
		}
	})
}

func TestRetryHTTPPolicy(t *testing.T) {
	setupTestDatabase(t)
	s := httptest.NewServer(routes())
	defer s.Close()
	call(t, "POST", s.URL+"/a", "payload", 200)
	var calls atomic.Int32
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/busy" {
			w.Header().Set("Retry-After", "10")
		}
		w.WriteHeader(429)
		w.Write([]byte("slow down"))
	}))
	defer dst.Close()
	for _, tc := range []struct {
		path, options string
		code          int
		want          int32
	}{
		{"/a", "", 200, 1},
		{"/a", `,"attempts":0`, 200, 1},
		{"/a", `,"attempts":2,"initial_ms":1`, 200, 2},
		{"/busy", `,"attempts":3`, 200, 1},
		{"/a", `,"attempts":9`, 400, 0},
		{"/a", `,"initial_ms":10,"max_delay_ms":5`, 400, 0},
		{"/a", `,"attempts":1.5`, 400, 0},
	} {
		calls.Store(0)
		body := `{"to":"` + dst.URL + tc.path + `"` + tc.options + `}`
		raw := call(t, "POST", s.URL+"/requests/1/replay", body, tc.code)
		if calls.Load() != tc.want {
			t.Fatalf("%s: %d calls", body, calls.Load())
		}
		if tc.want > 0 {
			var d delivery
			if json.Unmarshal([]byte(raw), &d) != nil || d.Status != 429 || d.Attempts != int(tc.want) || d.Body != "slow down" {
				t.Error(raw)
			}
		}
	}
}

func TestRetryConnectionLoss(t *testing.T) {
	setupTestDatabase(t)
	s := httptest.NewServer(routes())
	defer s.Close()
	call(t, "POST", s.URL+"/payment?tag=a&tag=b", "original", 200)
	var calls atomic.Int32
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || string(b) != "original" || r.RequestURI != "/payment?tag=a&tag=b" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected request %s %q %v", r.RequestURI, b, err)
		}
		if calls.Add(1) == 1 {
			// Simulate a handler that processed the request but never returned a status.
			panic(http.ErrAbortHandler)
		}
		w.WriteHeader(204)
	}))
	defer dst.Close()
	body := `{"to":"` + dst.URL + `","attempts":2,"initial_ms":1}`
	raw := call(t, "POST", s.URL+"/requests/1/replay", body, 200)
	var d delivery
	if json.Unmarshal([]byte(raw), &d) != nil || d.Status != 204 || d.Attempts != 2 || calls.Load() != 2 || d.Error != "" {
		t.Fatal(raw)
	}
}

func TestRetryIndependentReplays(t *testing.T) {
	setupTestDatabase(t)
	s := httptest.NewServer(routes())
	defer s.Close()
	call(t, "POST", s.URL+"/event", "raw", 200)
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer dst.Close()
	var group sync.WaitGroup
	for count := 1; count <= 8; count++ {
		group.Go(func() {
			body := fmt.Sprintf(`{"to":%q,"attempts":%d,"initial_ms":1,"max_delay_ms":2}`, dst.URL, count)
			resp, err := http.Post(s.URL+"/requests/1/replay", "application/json", strings.NewReader(body))
			if err != nil {
				t.Error(err)
				return
			}
			defer resp.Body.Close()
			var d delivery
			if err := json.NewDecoder(resp.Body).Decode(&d); err != nil || resp.StatusCode != 200 || d.Status != 503 || d.Attempts != count {
				t.Errorf("budget %d: %+v %v", count, d, err)
			}
		})
	}
	group.Wait()
}
