package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is a bytes.Buffer safe for the server's concurrent log writes.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// TestRun_ServesAndShutsDownGracefully starts the real server against a
// fake upstream, serves a request, then cancels the context while a slow
// request is in flight. The slow request must still complete, and run must
// return nil.
func TestRun_ServesAndShutsDownGracefully(t *testing.T) {
	slow := make(chan struct{})
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "slow" {
			close(slow)
			time.Sleep(200 * time.Millisecond)
		}
		_, _ = io.WriteString(w, `{"data":{"objects":[{"names":{"common":"India"},
			"capitals":[{"name":"New Delhi","attributes":{"primary":true}}],
			"currencies":[{"code":"INR","symbol":"₹"}],"population":1380004385}]}}`)
	}))
	t.Cleanup(upstream.Close)

	port := freePort(t)
	vars := map[string]string{
		"RESTCOUNTRIES_API_KEY":  "test-key",
		"RESTCOUNTRIES_BASE_URL": upstream.URL,
		"PORT":                   strconv.Itoa(port),
	}
	logs := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan error, 1)
	go func() { done <- run(ctx, func(k string) string { return vars[k] }, logs) }()

	// One connection per request. With keep-alives the transport may dial
	// a spare connection that never carries a request, and Shutdown waits
	// 5s for such brand-new connections before closing them.
	client := &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

	base := "http://127.0.0.1:" + strconv.Itoa(port) + "/api/countries/search?name="
	waitForServer(t, client, base+"india")

	resp, err := client.Get(base + "india")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || body["name"] != "India" || body["currency"] != "₹" {
		t.Fatalf("GET india = %d %v", resp.StatusCode, body)
	}

	// Start a slow request, then signal shutdown while it is in flight.
	slowStatus := make(chan int, 1)
	go func() {
		resp, err := client.Get(base + "slow")
		if err != nil {
			slowStatus <- -1
			return
		}
		resp.Body.Close()
		slowStatus <- resp.StatusCode
	}()
	<-slow
	cancel()

	if status := <-slowStatus; status != http.StatusOK {
		t.Fatalf("in-flight request during shutdown got status %d, want 200", status)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run returned %v, want nil", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("run did not return after shutdown; logs:\n%s", logs.String())
	}
	if !strings.Contains(logs.String(), "server stopped") {
		t.Errorf("missing shutdown log; logs:\n%s", logs.String())
	}
}

func TestRun_InvalidConfig(t *testing.T) {
	err := run(context.Background(), func(string) string { return "" }, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "RESTCOUNTRIES_API_KEY") {
		t.Fatalf("run() error = %v, want a missing API key error", err)
	}
}

func TestRun_PortInUse(t *testing.T) {
	l, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)

	vars := map[string]string{"RESTCOUNTRIES_API_KEY": "k", "PORT": port}
	err = run(context.Background(), func(k string) string { return vars[k] }, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "server failed") {
		t.Fatalf("run() error = %v, want a listen error", err)
	}
}

func TestRun_WarnsAboutDemoKey(t *testing.T) {
	vars := map[string]string{"RESTCOUNTRIES_API_KEY": demoAPIKey, "PORT": strconv.Itoa(freePort(t))}
	logs := &syncBuffer{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // shut down as soon as the server starts

	if err := run(ctx, func(k string) string { return vars[k] }, logs); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(logs.String(), "demo API key") {
		t.Fatalf("no demo key warning; logs:\n%s", logs.String())
	}
}

func waitForServer(t *testing.T, client *http.Client, url string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := client.Get(url)
		if err == nil {
			resp.Body.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("server did not start")
}
