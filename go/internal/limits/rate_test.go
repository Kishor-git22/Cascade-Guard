package limits

import (
	"fmt"
	"testing"
	"time"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func TestIPLimiterAllowsBurstThenRefuses(t *testing.T) {
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := NewIPLimiter(3)
	l.now = c.now
	for i := range 3 {
		if ok, _ := l.Allow("1.2.3.4"); !ok {
			t.Fatalf("request %d refused", i)
		}
	}
	ok, wait := l.Allow("1.2.3.4")
	if ok || wait <= 0 || wait > 20*time.Second {
		t.Fatalf("4th request: ok=%v wait=%v", ok, wait)
	}
	if ok, _ := l.Allow("5.6.7.8"); !ok {
		t.Fatal("another IP shares the bucket")
	}
	c.t = c.t.Add(20 * time.Second)
	if ok, _ := l.Allow("1.2.3.4"); !ok {
		t.Fatal("token not refilled after 20s")
	}
}

func TestRefusedRequestsDoNotDrainTheBucket(t *testing.T) {
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := NewIPLimiter(1)
	l.now = c.now
	l.Allow("ip")
	for range 50 {
		l.Allow("ip")
	}
	c.t = c.t.Add(time.Minute)
	if ok, _ := l.Allow("ip"); !ok {
		t.Fatal("refused requests pushed the refill back")
	}
}

func TestIPTableIsBounded(t *testing.T) {
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := NewIPLimiter(5)
	l.now = c.now
	for i := range MaxTrackedIPs {
		l.Allow(fmt.Sprintf("10.0.%d.%d", i/256, i%256))
	}
	if ok, _ := l.Allow("new-ip"); ok {
		t.Fatal("full table accepted a new IP")
	}
	c.t = c.t.Add(idleAfter + time.Second)
	if ok, _ := l.Allow("new-ip"); !ok {
		t.Fatal("idle IPs were not dropped")
	}
	if n := l.Len(); n != 1 {
		t.Fatalf("table size %d, want 1", n)
	}
}

func TestIPv6SharesABucketPerSlash64(t *testing.T) {
	l := NewIPLimiter(1)
	if ok, _ := l.Allow("2001:db8:1:2::1"); !ok {
		t.Fatal("first request refused")
	}
	if ok, _ := l.Allow("2001:db8:1:2:ffff::9"); ok {
		t.Fatal("another address in the same /64 got its own bucket")
	}
	if ok, _ := l.Allow("2001:db8:1:3::1"); !ok {
		t.Fatal("a different /64 shared the bucket")
	}
	if ok, _ := l.Allow("::ffff:10.0.0.1"); !ok {
		t.Fatal("IPv4-mapped address refused")
	}
	if ok, _ := l.Allow("10.0.0.1"); ok {
		t.Fatal("IPv4-mapped and plain IPv4 got separate buckets")
	}
}

func TestIdleSweepIsThrottled(t *testing.T) {
	c := &clock{t: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	l := NewIPLimiter(5)
	l.now = c.now
	for i := range MaxTrackedIPs {
		l.Allow(fmt.Sprintf("10.1.%d.%d", i/256, i%256))
	}
	c.t = c.t.Add(idleAfter - time.Second)
	if ok, _ := l.Allow("new-1"); ok { // sweeps; nothing is idle yet
		t.Fatal("full table accepted a new IP")
	}
	c.t = c.t.Add(2 * time.Second)
	if ok, _ := l.Allow("new-2"); ok { // entries are idle now, but a sweep ran 2s ago
		t.Fatal("sweep was not throttled")
	}
	c.t = c.t.Add(sweepEvery)
	if ok, _ := l.Allow("new-3"); !ok {
		t.Fatal("sweep did not run after the throttle window")
	}
}
