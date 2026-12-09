package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// loginLimiter slows down password guessing: after maxFails failed logins
// within period, a key (a client IP) is locked until period has passed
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
			continue // the window expired meanwhile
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

// loginKey identifies the client of a login attempt by IP. There is no key
// per email: failures from other clients must not lock an account's owner
// out. The IP is the TCP peer, or with TrustProxy the last X-Forwarded-For
// address: the one the proxy itself appended. Earlier addresses come from the
// client and could be forged to escape the limit. An IPv6 client is counted
// by its /64, which one host usually owns whole, so new addresses in it do
// not reset the count; an IPv4 client (an IPv4-mapped one included) by address.
// nat64 is the well-known NAT64 prefix (RFC 6052); its last 32 bits are an
// IPv4 client's address.
var nat64 = &net.IPNet{IP: net.ParseIP("64:ff9b::"), Mask: net.CIDRMask(96, 128)}

func (s *Server) loginKey(r *http.Request) string {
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
	ip := parseForwardedIP(host) // drops a link-local peer's zone
	switch {
	case ip == nil: // not an address: as it is
		return "ip:" + host
	case ip.To4() != nil:
		return "ip:" + ip.To4().String()
	case nat64.Contains(ip): // an IPv4 client through a NAT64 translator
		return "ip:" + net.IP(ip[12:16]).String()
	}
	return "ip:" + ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// client names the client in a log line: its address as login throttling
// counts it (an IPv6 client by its /64).
func (s *Server) client(r *http.Request) string {
	return strings.TrimPrefix(s.loginKey(r), "ip:")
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
