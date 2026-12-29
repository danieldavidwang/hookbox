package main

import (
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var errPolicy = errors.New("expected 1–8 attempts and 1 <= initial_ms <= max_delay_ms <= 30000 after defaults")

type retryPolicy struct {
	Attempts   int `json:"attempts"`
	InitialMS  int `json:"initial_ms"`
	MaxDelayMS int `json:"max_delay_ms"`
}

// Zero values preserve the single-send behavior of existing replay clients.
func (p *retryPolicy) applyDefaults() bool {
	if p.Attempts == 0 {
		p.Attempts = 1
	}
	if p.InitialMS == 0 {
		p.InitialMS = 250
	}
	if p.MaxDelayMS == 0 {
		p.MaxDelayMS = 5000
	}
	return p.Attempts >= 1 && p.Attempts <= 8 && p.InitialMS >= 1 && p.MaxDelayMS >= p.InitialMS && p.MaxDelayMS <= 30000
}

func retryable(status int, err error) bool {
	// A broken response body after a success is not a reason to redeliver.
	if status != 0 {
		switch status {
		case 408, 425, 429, 500, 502, 503, 504:
			return true
		}
		return false
	}
	var ne net.Error
	return (errors.As(err, &ne) && ne.Timeout()) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

func (p retryPolicy) delay(n int, hint string, now time.Time) (time.Duration, bool) {
	limit := time.Duration(p.MaxDelayMS) * time.Millisecond
	ceiling := min(time.Duration(p.InitialMS)*time.Millisecond<<(n-1), limit)
	delay := ceiling/2 + rand.N(ceiling/2+1)
	// A server's requested minimum may exceed our budget. Stop instead of retrying early.
	if hint != "" && strings.Trim(hint, "0123456789") == "" {
		seconds, err := strconv.ParseUint(hint, 10, 32)
		if err != nil || seconds > uint64(limit/time.Second) {
			return 0, false
		}
		delay = max(delay, time.Duration(seconds)*time.Second)
	} else if hint != "" {
		date, err := http.ParseTime(hint)
		if err != nil {
			return delay, true
		}
		delay = max(delay, date.Sub(now))
	}
	return delay, delay <= limit
}

func waitRetry(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (p retryPolicy) run(ctx context.Context, send func() (delivery, error), wait func(context.Context, time.Duration) error) (delivery, error) {
	if !p.applyDefaults() {
		return delivery{}, errPolicy
	}
	var d delivery
	for n := 1; ; n++ {
		if err := ctx.Err(); err != nil {
			return d, err
		}
		var err error
		d, err = send()
		d.Attempts = n
		if ctx.Err() != nil {
			d.Error = "retry canceled"
			return d, ctx.Err()
		}
		if n == p.Attempts || !retryable(d.Status, err) {
			return d, err
		}
		delay, ok := p.delay(n, d.retryAfter, time.Now())
		if !ok {
			return d, err
		}
		if err := wait(ctx, delay); err != nil {
			d.Error = "retry canceled"
			return d, err
		}
	}
}
