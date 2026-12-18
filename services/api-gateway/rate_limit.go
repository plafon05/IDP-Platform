package main

import (
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"
)

type apiRateLimit struct {
	requests int
	maxPeers int
	mu       sync.Mutex
	expires  time.Time
	peers    map[string]int
}

func (l *apiRateLimit) retryAfter(now time.Time, peer string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !now.Before(l.expires) {
		l.expires = now.Add(time.Minute)
		l.peers = make(map[string]int)
	}
	count, known := l.peers[peer]
	if count >= l.requests || !known && len(l.peers) >= l.maxPeers {
		return l.expires.Sub(now)
	}
	l.peers[peer] = count + 1
	return 0
}

func (l *apiRateLimit) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Use the transport peer, since clients can supply forwarding headers.
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		if delay := l.retryAfter(time.Now(), peer); delay > 0 {
			seconds := int((delay + time.Second - 1) / time.Second)
			w.Header().Set("Retry-After", strconv.Itoa(seconds))
			w.Header().Set("Cache-Control", "no-store")
			gatewayError(w, r, http.StatusTooManyRequests, "RATE_LIMITED")
			return
		}
		next.ServeHTTP(w, r)
	})
}
