package limits

import (
	"net/netip"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// MaxTrackedIPs bounds the per-IP table so a flood of addresses cannot exhaust memory.
const MaxTrackedIPs = 10_000

// idleAfter is how long an IP is kept after its last request.
const idleAfter = 10 * time.Minute

// sweepEvery limits how often a full table is scanned for idle entries.
const sweepEvery = 10 * time.Second

type visitor struct {
	lim  *rate.Limiter
	seen time.Time
}

// IPLimiter is a token bucket per client IP: perMin requests a minute, with bursts up to
// perMin. When the table is full and no idle entry can be dropped, new IPs are refused.
type IPLimiter struct {
	mu     sync.Mutex
	perMin int
	ips    map[string]*visitor
	now    func() time.Time
	swept  time.Time
}

// clientKey is the bucket key: an IPv4 address, or an IPv6 address's /64, so one host
// rotating addresses inside its own /64 shares one bucket.
func clientKey(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}

// NewIPLimiter allows perMin requests a minute per IP; perMin must be positive.
func NewIPLimiter(perMin int) *IPLimiter {
	return &IPLimiter{perMin: perMin, ips: make(map[string]*visitor), now: time.Now}
}

// Allow reports whether ip may make a request now. When it may not, wait is how long until
// it may try again.
func (l *IPLimiter) Allow(ip string) (ok bool, wait time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	ip = clientKey(ip)
	v, found := l.ips[ip]
	if !found {
		if len(l.ips) >= MaxTrackedIPs && now.Sub(l.swept) >= sweepEvery {
			l.swept = now
			l.dropIdle(now)
		}
		if len(l.ips) >= MaxTrackedIPs {
			return false, time.Minute
		}
		v = &visitor{lim: rate.NewLimiter(rate.Every(time.Minute/time.Duration(l.perMin)), l.perMin)}
		l.ips[ip] = v
	}
	v.seen = now
	r := v.lim.ReserveN(now, 1)
	if d := r.DelayFrom(now); d > 0 {
		r.CancelAt(now)
		return false, d
	}
	return true, 0
}

func (l *IPLimiter) dropIdle(now time.Time) {
	for ip, v := range l.ips {
		if now.Sub(v.seen) > idleAfter {
			delete(l.ips, ip)
		}
	}
}

// Len is the number of tracked IPs.
func (l *IPLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.ips)
}
