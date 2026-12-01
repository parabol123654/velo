package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// loginLimiter slows down password guessing: after maxFails failed logins
// within period, a key (client IP or email) is locked until period has passed
// since its first failure. State is in memory only; a restart clears it.
type loginLimiter struct {
	mu       sync.Mutex
	fails    map[string]*failWindow
	maxFails int
	period   time.Duration
	now      func() time.Time
}

type failWindow struct {
	count   int // failed logins in the window
	pending int // attempts reserved and still being checked
	start   time.Time
}

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{
		fails:    map[string]*failWindow{},
		maxFails: 5,
		period:   15 * time.Minute,
		now:      time.Now,
	}
}

// reservation is an attempt reserve counted, tied to the windows it was
// counted in, so settling it never touches a newer window.
type reservation map[string]*failWindow

// reserve holds a place for an attempt under every key before the password
// is checked, so attempts sent at once cannot all pass the limit. When a key
// is locked by failed logins it returns the rest of the window; when the
// limit is only reached by attempts still being checked, it returns one
// second. Either way nothing is reserved.
func (l *loginLimiter) reserve(keys ...string) (reservation, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for _, k := range keys {
		w, ok := l.fails[k]
		if !ok {
			continue
		}
		end := w.start.Add(l.period)
		if !now.Before(end) {
			continue // expired: a new window starts below
		}
		if w.count >= l.maxFails {
			wait = max(wait, end.Sub(now))
		} else if w.count+w.pending >= l.maxFails {
			wait = max(wait, time.Second)
		}
	}
	if wait > 0 {
		return nil, wait
	}
	res := reservation{}
	for _, k := range keys {
		w, ok := l.fails[k]
		if !ok || !now.Before(w.start.Add(l.period)) {
			l.pruneLocked(now) // only when the map grows, not on a refused attempt
			w = &failWindow{start: now}
			l.fails[k] = w
		}
		w.pending++
		res[k] = w
	}
	return res, 0
}

// settle ends a reservation: a failed login is counted, anything else is
// given back.
func (l *loginLimiter) settle(res reservation, failed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for k, w := range res {
		if l.fails[k] != w {
			continue // the window expired or was reset meanwhile
		}
		w.pending--
		if failed {
			w.count++
		}
		if w.count == 0 && w.pending == 0 {
			delete(l.fails, k)
		}
	}
}

// pruneLocked bounds memory under a flood of distinct keys: past 10000 it
// drops expired windows that no attempt is still being checked in.
func (l *loginLimiter) pruneLocked(now time.Time) {
	if len(l.fails) <= 10000 {
		return
	}
	for k, w := range l.fails {
		if w.pending == 0 && !now.Before(w.start.Add(l.period)) {
			delete(l.fails, k)
		}
	}
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	delete(l.fails, key)
	l.mu.Unlock()
}

// loginKeys identifies a login attempt by client IP and by email. The IP is
// the TCP peer, or with TrustProxy the last X-Forwarded-For address: the one
// the proxy itself appended. Earlier addresses come from the client and could
// be forged to escape the limit.
func (s *Server) loginKeys(r *http.Request, email string) (ipKey, emailKey string) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if s.TrustProxy {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if ip := parseForwardedIP(parts[len(parts)-1]); ip != nil {
				host = ip.String()
			}
		}
	}
	return "ip:" + host, "email:" + strings.ToLower(strings.TrimSpace(email))
}

// parseForwardedIP reads one X-Forwarded-For entry: a bare IP, or one with a
// port ("1.2.3.4:5678", "[2001:db8::1]:443") as some proxies send, or an IPv6
// zone. It returns nil when the entry is not an address.
func parseForwardedIP(entry string) net.IP {
	entry = strings.TrimSpace(entry)
	if h, _, err := net.SplitHostPort(entry); err == nil {
		entry = h
	}
	entry = strings.TrimSuffix(strings.TrimPrefix(entry, "["), "]")
	if i := strings.IndexByte(entry, '%'); i >= 0 {
		entry = entry[:i]
	}
	return net.ParseIP(entry)
}
