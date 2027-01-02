package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestPerClientAndBoardLimits(t *testing.T) {
	traffic := newTraffic()
	h := traffic.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Real-IP") != "" {
			t.Error("IP header forwarded to application")
		}
		w.WriteHeader(200)
	}))
	get := func(source string, counter int) int {
		req := httptest.NewRequest("GET", "/", nil)
		req.RemoteAddr = source + ":10000"
		req.Header.Set("X-Real-IP", fmt.Sprintf("192.0.2.%d", counter))
		req.Header.Set("X-Forwarded-For", req.Header.Get("X-Real-IP"))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code == 429 && (w.Header().Get("Retry-After") != "1" || w.Header().Get("Cache-Control") != "no-store") {
			t.Fatal(w.Header())
		}
		return w.Code
	}
	// Freeze replenishment for deterministic assertions under -race.
	traffic.board[anyRequest].SetLimit(0)
	a := traffic.client(netip.MustParseAddr("192.0.2.1"), time.Now())
	a[anyRequest].SetLimit(0)
	for i := range a[anyRequest].Burst() {
		if get("192.0.2.1", i) != 200 {
			t.Fatalf("too early %d", i)
		}
	}
	if get("192.0.2.1", 100) != 429 || get("192.0.2.2", 101) != 200 {
		t.Fatal("client limit")
	}
	for i := range traffic.board[anyRequest].Burst() - a[anyRequest].Burst() - 1 {
		if get(fmt.Sprintf("198.51.100.%d", i+1), i) != 200 {
			t.Fatal("unexpected shared rejection")
		}
	}
	if get("203.0.113.4", 0) != 429 {
		t.Fatal("board limit")
	}
	if len(traffic.clients) != traffic.board[anyRequest].Burst()-a[anyRequest].Burst()+2 {
		t.Fatal("trusted a spoofed header")
	}
}

func TestAnonymousAndUnixPeerKeys(t *testing.T) {
	r := httptest.NewRequest("POST", mcpPath, nil)
	r.RemoteAddr = "[::ffff:192.0.2.4]:124"
	r.Header.Set("X-Real-IP", "198.51.100.1")
	if clientAddress(r).String() != "192.0.2.4" {
		t.Fatal("trusted TCP headers")
	}
	r.RemoteAddr = "@"
	if clientAddress(r).IsValid() {
		t.Fatal("no verified local socket")
	}
	r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.UnixAddr{Net: "unix", Name: "/web.sock"}))
	if clientAddress(r).String() != "198.51.100.1" {
		t.Fatal("lost proxy peer")
	}
	r.Header.Add("X-Real-IP", "198.51.100.2")
	if clientAddress(r).IsValid() {
		t.Fatal("ambiguous peer header")
	}
	r.Header.Del("X-Real-IP")
	if clientAddress(r).IsValid() {
		t.Fatal("unexpected Tor identity")
	}
}

func TestBoundedClientsAndExpiry(t *testing.T) {
	b := newTraffic()
	now := time.Now()
	addr := netip.MustParseAddr("2001:db8::1")
	for range maxClients {
		if b.client(addr, now) == b.overflow {
			t.Fatal("early overflow")
		}
		addr = addr.Next()
	}
	if b.client(addr, now) != b.overflow || len(b.clients) != maxClients {
		t.Fatal("unbounded client table")
	}
	if b.client(addr, now.Add(6*time.Minute)) == b.overflow || len(b.clients) != 1 {
		t.Fatal("stale clients")
	}
}

func TestSharedFormAndMCPQuota(t *testing.T) {
	config, root, d := tenantsFixture(t)
	d.Boards[0].MCPHosts = []string{"guide.example"}
	d.Boards[0].WebHosts = []string{"mirror.example"}
	writeFixture(t, config, d)
	h := tenantsHandler(t, config, root)
	const home = "https://one.example"
	post := func(code int) *httptest.ResponseRecorder {
		return do(t, h, "POST", home+"/new", url.Values{"key": {rand.Text()}, "body": {"下書き"}, "format": {"text"}}, code)
	}
	post(303)
	for i := 1; i < clientAllowance()[writeRequest].Burst(); i++ {
		invoke(t, h, "guide.example", "reply", arguments{"thread_id": 1, "request_id": fmt.Sprintf("reply-id-%d", i), "body": "追加"}, false)
	}
	limited := post(429)
	mustContain(t, limited.Body.String(), "下書き", writeLimitMessage)
	if limited.Header().Get("Retry-After") != "5" {
		t.Fatal(limited.Header())
	}
	msg := rpc(t, h, mcpPath, "mirror.example", "tools/call", arguments{"name": "create_thread", "arguments": arguments{"request_id": "blocked-post", "body": "不可"}}, 200, nil)
	if msg["isError"] != true || !strings.Contains(fmt.Sprint(msg), writeLimitMessage) {
		t.Fatal(msg)
	}
	status := invoke(t, h, "guide.example", "board_status", arguments{}, false)
	if status["threads"] != float64(1) || status["replies"] != float64(5) {
		t.Fatal(status)
	}
	invoke(t, h, "two.example", "create_thread", arguments{"request_id": "other-id", "body": "別の板"}, false)
	for range clientAllowance()[searchRequest].Burst() {
		do(t, h, "GET", home+"/search?q=1", nil, 200)
	}
	msg = rpc(t, h, mcpPath, "mirror.example", "tools/call", arguments{"name": "search_posts", "arguments": arguments{"query": "1"}}, 200, nil)
	if msg["isError"] != true || !strings.Contains(fmt.Sprint(msg), searchLimitMessage) {
		t.Fatal(msg)
	}
	do(t, h, "GET", home+"/search?q=1", nil, 429)
	do(t, h, "GET", home+"/", nil, 200)
}

func TestConcurrentRequestsReleaseSlots(t *testing.T) {
	b := newTraffic()
	wait := make(chan struct{})
	entered := make(chan struct{}, cap(b.slots))
	var calls atomic.Int32
	h := b.wrap(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) <= int32(cap(b.slots)) {
			entered <- struct{}{}
			<-wait
		}
		w.WriteHeader(200)
	}))
	run := func() int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w.Code
	}
	var wg sync.WaitGroup
	for range cap(b.slots) {
		wg.Go(func() {
			if run() != 200 {
				t.Error("unexpected refusal")
			}
		})
	}
	for range cap(b.slots) {
		select {
		case <-entered:
		case <-time.After(3 * time.Second):
			close(wait)
			wg.Wait()
			t.Fatal("stalled")
		}
	}
	if run() != 429 {
		t.Error("admitted beyond concurrency cap")
	}
	close(wait)
	wg.Wait()
	if run() != 200 || len(b.slots) != 0 {
		t.Fatal("work did not recover")
	}
}
