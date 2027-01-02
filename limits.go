package main

import (
	"context"
	"hash/maphash"
	"net"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

type operation int

const (
	anyRequest operation = iota
	searchRequest
	writeRequest
	maxClients         = 4096
	searchLimitMessage = "検索が集中しています。1秒以上待ってから再試行してください。"
	writeLimitMessage  = "書き込みが集中しています。5秒以上待ってから同じ内容で再試行してください。"
)

type allowance [3]*rate.Limiter

func clientAllowance() allowance {
	return allowance{
		anyRequest:    rate.NewLimiter(10, 48),
		searchRequest: rate.NewLimiter(2, 10),
		writeRequest:  rate.NewLimiter(rate.Every(5*time.Second), 6),
	}
}

type clientSlot struct {
	limits allowance
	last   time.Time
}

// One bounded, memory-only table per board, shared by the website, MCP,
// WebMCP and aliases. Never attach the client key to a post or log message.
type traffic struct {
	board, overflow allowance
	slots           chan struct{}
	seed            maphash.Seed
	mu              sync.Mutex
	clients         map[uint64]*clientSlot
	nextSweep       time.Time
}

func newTraffic() *traffic {
	return &traffic{
		board: allowance{
			anyRequest:    rate.NewLimiter(80, 160),
			searchRequest: rate.NewLimiter(8, 20),
			writeRequest:  rate.NewLimiter(2, 12),
		},
		overflow: clientAllowance(),
		slots:    make(chan struct{}, 32),
		seed:     maphash.MakeSeed(),
		clients:  make(map[uint64]*clientSlot),
	}
}

// A TCP client cannot select its bucket through forwarded headers. Only
// the private Unix-socket proxy may supply one overwritten X-Real-IP value.
// Sources without an address (e.g. a Tor Unix socket) share one allowance.
func clientAddress(r *http.Request) netip.Addr {
	if peer, err := netip.ParseAddrPort(r.RemoteAddr); err == nil {
		return peer.Addr().Unmap().WithZone("")
	}
	if _, ok := r.Context().Value(http.LocalAddrContextKey).(*net.UnixAddr); ok {
		if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
			addr, _ := netip.ParseAddr(values[0])
			return addr.Unmap().WithZone("")
		}
	}
	return netip.Addr{}
}

func (t *traffic) client(addr netip.Addr, now time.Time) allowance {
	key := maphash.Bytes(t.seed, addr.AsSlice())
	t.mu.Lock()
	defer t.mu.Unlock()
	if !now.Before(t.nextSweep) {
		for k, slot := range t.clients {
			if now.Sub(slot.last) >= 5*time.Minute {
				delete(t.clients, k)
			}
		}
		t.nextSweep = now.Add(time.Minute)
	}
	if slot := t.clients[key]; slot != nil {
		slot.last = now
		return slot.limits
	}
	if len(t.clients) >= maxClients {
		return t.overflow
	}
	limits := clientAllowance()
	t.clients[key] = &clientSlot{limits, now}
	return limits
}

type budgetKey struct{}
type budget struct{ client, board allowance }

func (b budget) allow(op operation) bool {
	// An individual already over its limit cannot drain the shared pool.
	return b.client[op].Allow() && b.board[op].Allow()
}

func admit(ctx context.Context, op operation) bool {
	b, ok := ctx.Value(budgetKey{}).(budget)
	return ok && b.allow(op)
}

func throttle(w http.ResponseWriter, seconds, message string) {
	w.Header().Set("Retry-After", seconds)
	w.Header().Set("Cache-Control", "no-store")
	http.Error(w, message, http.StatusTooManyRequests)
}

func (t *traffic) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := budget{t.client(clientAddress(r), time.Now()), t.board}
		r.Header.Del("X-Real-IP")
		if !b.allow(anyRequest) {
			throttle(w, "1", "アクセスが集中しています。1秒以上待ってから再試行してください。")
			return
		}
		select {
		case t.slots <- struct{}{}:
			defer func() { <-t.slots }()
		default:
			throttle(w, "1", "同時接続が多いため、少し待ってから再試行してください。")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), budgetKey{}, b)))
	})
}
