package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func call(t *testing.T, method, target, body string, status int) string {
	t.Helper()
	r, err := http.NewRequest(method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("X-Event", "abc")
	r.Header.Set("Authorization", "secret")
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s got %d %q %v", target, resp.StatusCode, b, err)
	}
	return string(b)
}

func TestReplayHTTP(t *testing.T) {
	setupTestDatabase(t)
	s := httptest.NewServer(routes())
	defer s.Close()
	raw := "/p%2Fq?x=1&y=%20&x=3&empty"
	body := string([]byte{255, 0, 42})
	if call(t, "PATCH", s.URL+raw, body, 200) != body {
		t.Fatal("echo")
	}
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if r.Method != "PATCH" || r.RequestURI != raw || !bytes.Equal(b, []byte(body)) || r.Header.Get("Authorization") != "" || r.Header.Get("X-Event") != "abc" {
			t.Errorf("bad replay %s %s", r.Method, r.RequestURI)
		}
		w.Header().Set("Location", s.URL+"/unexpected")
		w.WriteHeader(307)
		w.Write([]byte("hello"))
	}))
	defer dst.Close()
	path := s.URL + "/requests/1/replay"
	var d delivery
	if json.Unmarshal([]byte(call(t, "POST", path, `{"to":"`+dst.URL+`","max_bytes":3}`, 200)), &d) != nil || d.Status != 307 || !d.Truncated || d.Body != "hel" {
		t.Fatal(d)
	}
	for _, v := range []string{"{}", `{"to":"` + s.URL + `"}`, `{}{}`, strings.Repeat(" ", 9000) + "{}"} {
		call(t, "POST", path, v, 400)
	}
	call(t, "GET", path, "", 405)
	call(t, "GET", s.URL+"/requests/1", "", 200)
	call(t, "POST", s.URL+"/requests/2/replay", "{}", 404)
	call(t, "GET", s.URL+"/requests/bad", "", 400)
}

func TestReplaySafety(t *testing.T) {
	c := sampleRequest()
	for _, u := range []string{"http://example.com", "http://localhost@127.0.0.1", "http://[::1]:08080", "http://0.0.0.0", "http://localhost?x", "file:///tmp", "http://127.0.0.1:0", "http://localhost:99999"} {
		if _, err := (&replayOptions{To: u}).target(c, 8080); err == nil {
			t.Error(u)
		}
	}
	for _, addr := range []string{"192.0.2.1:80", "localhost:08080", "[::1]:8080"} {
		if _, err := localDial(8080)(t.Context(), "tcp", addr); err != invalidTarget {
			t.Fatal(addr, err)
		}
	}
	c.Headers.Set("Connection", "accept, X-Event")
	for _, k := range []string{"Cookie", "Proxy-Authorization", "X-Api-Key", "Stripe-Signature", "Forwarded", "Upgrade", "Accept"} {
		c.Headers.Set(k, "secret")
	}
	h := replayHeaders(c.Headers)
	if len(h) != 2 || h.Get("Content-Type") == "" {
		t.Fatal(h)
	}
	got, err := (&replayOptions{To: "http://localhost/override"}).target(c, 8080)
	if err != nil || got != "http://localhost/override?empty=&tag=first&tag=second" {
		t.Fatal(got, err)
	}
}

func TestReplayTimeout(t *testing.T) {
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(100 * time.Millisecond):
		}
	}))
	defer dst.Close()
	d, err := deliver(t.Context(), sampleRequest(), dst.URL, replayOptions{TimeoutMS: 10, MaxBytes: 10}, 0)
	if err == nil || d.Error == "" {
		t.Fatal(d)
	}
}

func TestLegacyMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "legacy.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`CREATE TABLE requests(id INTEGER PRIMARY KEY, method TEXT NOT NULL,path TEXT NOT NULL,query TEXT NOT NULL,headers TEXT NOT NULL,body BLOB NOT NULL,received_at TEXT NOT NULL);
 INSERT INTO requests VALUES(17,'POST','/p','{"x":["a","b"]}','{}',x'ff','2026-01-01T00:00:00Z')`)
	old.Close()
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := initDatabase(path); err != nil {
			t.Fatal(err)
		}
		c, found, err := getRequest(17)
		db.Close()
		if err != nil || !found || c.Target != "" || !bytes.Equal(c.Body, []byte{255}) || len(c.Query["x"]) != 2 {
			t.Fatal(c, err)
		}
	}
}

func TestManagementBoundary(t *testing.T) {
	setupTestDatabase(t)
	for _, tc := range []struct {
		host, key, value string
		want             int
	}{
		{"localhost", "Origin", "https://unrelated.example", 403},
		{"127.0.0.1:8080", "Sec-Fetch-Site", "cross-site", 403},
		{"unrelated.example", "Origin", "http://unrelated.example", 403},
		{"localhost", "X-Hookbox-Replay", "1", 508},
	} {
		r := httptest.NewRequest("POST", "/requests/1/replay", nil)
		r.Host = tc.host
		r.Header.Set(tc.key, tc.value)
		w := httptest.NewRecorder()
		routes().ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Error(tc, w.Code)
		}
	}
	r := httptest.NewRequest("POST", "/payment", strings.NewReader("<script>alert(1)</script>"))
	w := httptest.NewRecorder()
	routes().ServeHTTP(w, r)
	if w.Code != 200 || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/plain") {
		t.Error(w.Result().Header)
	}
}

func TestReplayLimitsAndTargets(t *testing.T) {
	c := sampleRequest()
	c.Target = "/escaped%2Fpath?"
	for _, tc := range []struct{ to, want string }{
		{"http://[::1]:3000", "http://[::1]:3000/escaped%2Fpath?"},
		{"https://localhost/", "https://localhost/?"},
	} {
		o := replayOptions{To: tc.to}
		got, err := o.target(c, 8080)
		if err != nil || got != tc.want || o.TimeoutMS != 5000 || o.MaxBytes != 65536 {
			t.Error(o, got, err)
		}
	}
	for _, o := range []replayOptions{{TimeoutMS: -1}, {TimeoutMS: 30001}, {MaxBytes: -1}, {MaxBytes: 1<<20 + 1}} {
		o.To = "http://localhost"
		if _, err := o.target(c, 8080); err == nil {
			t.Error(o)
		}
	}
	for _, m := range []string{"CONNECT", "trace"} {
		c.Method = m
		if _, err := (&replayOptions{To: "http://localhost"}).target(c, 8080); err == nil {
			t.Error(m)
		}
	}
}
