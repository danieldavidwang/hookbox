package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type replayOptions struct {
	retryPolicy
	To        string `json:"to"`
	TimeoutMS int    `json:"timeout_ms"`
	MaxBytes  int    `json:"max_bytes"`
}

type delivery struct {
	Attempts   int `json:"attempts"`
	retryAfter string
	Status     int    `json:"status"`
	Body       string `json:"body"`
	Truncated  bool   `json:"truncated"`
	ElapsedMS  int64  `json:"elapsed_ms"`
	Error      string `json:"error,omitempty"`
}

var invalidTarget = errors.New("invalid replay destination or settings")

func loopback(host string) string {
	if strings.EqualFold(host, "localhost") {
		return "127.0.0.1"
	}
	if ip := net.ParseIP(host); ip.IsLoopback() {
		return ip.String()
	}
	return ""
}

// Pin localhost without DNS and recheck the actual address passed by Transport.
func localDial(blocked int) func(context.Context, string, string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		n, e := strconv.Atoi(port)
		ip := loopback(host)
		if err != nil || e != nil || n < 1 || n > 65535 || n == blocked || ip == "" {
			return nil, invalidTarget
		}
		return (&net.Dialer{}).DialContext(ctx, "tcp", net.JoinHostPort(ip, strconv.Itoa(n)))
	}
}

func (o *replayOptions) target(c CapturedRequest, blocked int) (string, error) {
	if o.TimeoutMS == 0 {
		o.TimeoutMS = 5000
	}
	if o.MaxBytes == 0 {
		o.MaxBytes = 65536
	}
	u, err := url.Parse(o.To)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || loopback(u.Hostname()) == "" {
		return "", invalidTarget
	}
	if u.User != nil || strings.ContainsAny(o.To, "?#") || strings.HasSuffix(u.Host, ":") {
		return "", invalidTarget
	}
	if o.TimeoutMS < 1 || o.TimeoutMS > 30000 || o.MaxBytes < 1 || o.MaxBytes > 1<<20 {
		return "", invalidTarget
	}
	if strings.EqualFold(c.Method, "CONNECT") || strings.EqualFold(c.Method, "TRACE") {
		return "", invalidTarget
	}
	port := 80
	if u.Scheme == "https" {
		port = 443
	}
	if u.Port() != "" {
		port, err = strconv.Atoi(u.Port())
	}
	if err != nil || port < 1 || port > 65535 || port == blocked {
		return "", invalidTarget
	}
	path, q, has := strings.Cut(c.Target, "?")
	if c.Target == "" {
		path = (&url.URL{Path: c.Path}).EscapedPath()
		q = c.Query.Encode()
		has = q != ""
	}
	if u.Path == "" {
		if !strings.HasPrefix(path, "/") {
			return "", invalidTarget
		}
		u.Path, err = url.PathUnescape(path)
		if err != nil {
			return "", invalidTarget
		}
		u.RawPath = path
	}
	if strings.ContainsAny(q, "# \r\n\t") {
		return "", invalidTarget
	}
	u.RawQuery = q
	u.ForceQuery = has
	return u.String(), nil
}

func replayHeaders(h http.Header) http.Header {
	out := make(http.Header)
	// Explicit allowlist: arbitrary X- headers can contain credentials.
	for _, name := range []string{"Content-Type", "Content-Encoding", "Accept", "X-Event", "X-Event-Id", "X-Github-Event", "X-Github-Delivery", "Idempotency-Key"} {
		if values := h.Values(name); len(values) > 0 {
			out[name] = values
		}
	}
	for _, line := range h.Values("Connection") {
		for _, token := range strings.Split(line, ",") {
			out.Del(strings.TrimSpace(token))
		}
	}
	out.Set("X-Hookbox-Replay", "1")
	return out
}

func deliver(ctx context.Context, c CapturedRequest, target string, o replayOptions, blocked int) (d delivery, err error) {
	start := time.Now()
	defer func() {
		d.ElapsedMS = time.Since(start).Milliseconds()
		if err != nil {
			d.Error = "delivery failed"
		}
	}()
	req, err := http.NewRequestWithContext(ctx, c.Method, target, bytes.NewReader(c.Body))
	if err != nil {
		return d, err
	}
	req.Header = replayHeaders(c.Headers)
	client := http.Client{
		Timeout: time.Duration(o.TimeoutMS) * time.Millisecond,
		Transport: &http.Transport{
			DialContext:            localDial(blocked),
			DisableKeepAlives:      true,
			DisableCompression:     true,
			MaxResponseHeaderBytes: 65536,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Do(req)
	if err != nil {
		return d, err
	}
	defer resp.Body.Close()
	d.Status = resp.StatusCode
	d.retryAfter = resp.Header.Get("Retry-After")
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(o.MaxBytes)+1))
	d.Truncated = len(b) > o.MaxBytes
	d.Body = string(b[:min(len(b), o.MaxBytes)])
	return d, err
}

func handleReplay(w http.ResponseWriter, r *http.Request, c CapturedRequest) {
	var o replayOptions
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&o) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid replay JSON", 400)
		return
	}
	addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	if !ok {
		http.Error(w, "missing listener", 500)
		return
	}
	target, err := o.target(c, addr.Port)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	d, err := o.run(r.Context(), func() (delivery, error) {
		return deliver(r.Context(), c, target, o, addr.Port)
	}, waitRetry)
	if errors.Is(err, errPolicy) {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(502)
	}
	json.NewEncoder(w).Encode(d)
}
