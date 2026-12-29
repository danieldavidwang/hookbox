package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// RequestSummary is the lightweight representation returned by GET /requests.
// Listing many requests should not send every stored header, query value, and body.
type RequestSummary struct {
	ID         int       `json:"id"`
	Method     string    `json:"method"`
	Path       string    `json:"path"`
	ReceivedAt time.Time `json:"received_at"`
}

// RequestDetail is the full representation returned by GET /requests/{id}.
// Body is exposed as a string so captured text/JSON is readable in the API response.
type RequestDetail struct {
	ID         int         `json:"id"`
	Method     string      `json:"method"`
	Target     string      `json:"target,omitempty"`
	Path       string      `json:"path"`
	Query      url.Values  `json:"query"`
	Headers    http.Header `json:"headers"`
	Body       string      `json:"body"`
	ReceivedAt time.Time   `json:"received_at"`
}

func main() {
	if err := initDatabase("./hookbox.db"); err != nil {
		fmt.Println("database error:", err)
		return
	}
	defer db.Close()

	fmt.Println("Hookbox listening on http://localhost:8080")

	err := http.ListenAndServe("127.0.0.1:8080", routes())
	if err != nil {
		fmt.Println("server error:", err)
	}
}

func routes() http.Handler {
	protection := http.NewCrossOriginProtection()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Hookbox-Replay") != "" {
			http.Error(w, "recursive replay", 508)
			return
		}
		// Browser requests to a local service can originate on unrelated websites.
		if r.URL.Path == "/requests" || strings.HasPrefix(r.URL.Path, "/requests/") {
			host := (&url.URL{Host: r.Host}).Hostname()
			if loopback(host) == "" || protection.Check(r) != nil {
				http.Error(w, "forbidden", 403)
				return
			}
		}
		switch {
		case r.URL.Path == "/requests":
			handleListRequests(w, r)
		case strings.HasPrefix(r.URL.Path, "/requests/"):
			handleGetRequest(w, r)
		default:
			handleRequest(w, r)
		}
	})
}

func handleRequest(w http.ResponseWriter, r *http.Request) {
	// Step 1: bound the live request body before reading it into memory.
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "Could not read request body", http.StatusBadRequest)
		return
	}

	// Step 2: turn the live http.Request into Hookbox's own durable snapshot.
	// Clone the headers so the stored request does not share the live header map.
	captured := CapturedRequest{
		Method:     r.Method,
		Path:       r.URL.Path,
		Target:     r.URL.RequestURI(),
		Query:      r.URL.Query(),
		Headers:    r.Header.Clone(),
		Body:       body,
		ReceivedAt: time.Now(),
	}

	// Step 3: store the snapshot and receive the version with its assigned ID.
	captured, err = storeRequest(captured)
	if err != nil {
		fmt.Println("Error storing request:", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	fmt.Println("Captured request ID:", captured.ID)

	// Captured HTML must never execute with the management origin.
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	w.Write(body)
}

func handleListRequests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Read the stored requests, then project each one into a lightweight summary.
	requests, err := getRequests()
	if err != nil {
		fmt.Println("Error listing requests:", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	summaries := make([]RequestSummary, 0, len(requests))

	for _, request := range requests {
		summary := RequestSummary{
			ID:         request.ID,
			Method:     request.Method,
			Path:       request.Path,
			ReceivedAt: request.ReceivedAt,
		}

		summaries = append(summaries, summary)
	}

	w.Header().Set("Content-Type", "application/json")

	err = json.NewEncoder(w).Encode(summaries)
	if err != nil {
		fmt.Println("Error encoding requests:", err)
	}
}

func handleGetRequest(w http.ResponseWriter, r *http.Request) {
	idString, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/requests/"), "/")
	method := "GET"
	if action == "replay" {
		method = "POST"
	} else if action != "" {
		http.NotFound(w, r)
		return
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		http.Error(w, "Method not allowed", 405)
		return
	}
	id, err := strconv.Atoi(idString)
	if err != nil || id <= 0 {
		http.Error(w, "Invalid request ID", http.StatusBadRequest)
		return
	}

	request, found, err := getRequest(id)
	if err != nil {
		fmt.Println("Error retrieving request:", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "Request not found", http.StatusNotFound)
		return
	}

	if action == "replay" {
		handleReplay(w, r, request)
		return
	}
	// Step 3: convert the internal stored request into the API representation.
	detail := RequestDetail{
		ID:         request.ID,
		Method:     request.Method,
		Path:       request.Path,
		Query:      request.Query,
		Target:     request.Target,
		Headers:    request.Headers,
		Body:       string(request.Body),
		ReceivedAt: request.ReceivedAt,
	}

	w.Header().Set("Content-Type", "application/json")

	err = json.NewEncoder(w).Encode(detail)
	if err != nil {
		http.Error(w, "Could not encode response", http.StatusInternalServerError)
		return
	}
}
