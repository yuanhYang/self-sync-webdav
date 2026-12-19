package httpguard

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestClientIPAndHTTPSRespectProxyMode(t *testing.T) {
	r := httptest.NewRequest("GET", "http://app/", nil)
	r.RemoteAddr = "[::ffff:192.0.2.8]:1234"
	r.Header.Set("X-Real-IP", "2001:db8::4")
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-For", "192.0.2.9")

	direct := New(false)
	if ip := direct.ClientIP(r); ip != netip.MustParseAddr("192.0.2.8") || direct.IsHTTPS(r) {
		t.Fatalf("direct client = %v, HTTPS = %t", ip, direct.IsHTTPS(r))
	}
	r.RemoteAddr = "192.0.2.8"
	if ip := direct.ClientIP(r); ip != netip.MustParseAddr("192.0.2.8") {
		t.Fatalf("bare client IP = %v", ip)
	}
	proxy := New(true)
	if ip := proxy.ClientIP(r); ip != netip.MustParseAddr("2001:db8::4") || !proxy.IsHTTPS(r) {
		t.Fatalf("proxied client = %v, HTTPS = %t", ip, proxy.IsHTTPS(r))
	}
	r.Header.Set("X-Real-IP", "invalid")
	if ip := proxy.ClientIP(r); ip != netip.MustParseAddr("192.0.2.8") {
		t.Fatalf("client with malformed proxy address = %v", ip)
	}
}

func TestLimiterRefillsPerAddress(t *testing.T) {
	l := newLimiter(2, 3*time.Second)
	ip := netip.MustParseAddr("192.0.2.1")
	other := netip.MustParseAddr("192.0.2.2")
	now := time.Now()
	for i := 0; i < 2; i++ {
		if got := l.take(ip, now); got != 0 {
			t.Fatalf("burst request %d must wait %v", i+1, got)
		}
	}
	if got := l.take(ip, now.Add(time.Second)); got != 2*time.Second {
		t.Fatalf("partial refill retry = %v, want 2s", got)
	}
	if got := l.take(other, now.Add(time.Second)); got != 0 {
		t.Fatalf("another IP must wait %v", got)
	}
	if got := l.take(ip, now.Add(3*time.Second)); got != 0 {
		t.Fatalf("refilled client must wait %v", got)
	}
}

func TestLimiterBoundsAndReclaimsClientState(t *testing.T) {
	l := newLimiter(1, time.Second)
	now := time.Now()
	for i := 0; i < maxClients; i++ {
		ip := netip.AddrFrom4([4]byte{192, 0, byte(i >> 8), byte(i)})
		if got := l.take(ip, now); got != 0 {
			t.Fatalf("initial client must wait %v", got)
		}
	}
	first := netip.MustParseAddr("198.51.100.1")
	second := netip.MustParseAddr("198.51.100.2")
	if got := l.take(first, now); got != 0 {
		t.Fatalf("first overflow client must wait %v", got)
	}
	if got := l.take(second, now); got != time.Second {
		t.Fatalf("second overflow client retry = %v, want 1s", got)
	}
	if len(l.clients) != maxClients {
		t.Fatalf("tracked clients = %d, want %d", len(l.clients), maxClients)
	}
	if got := l.take(second, now.Add(clientIdleTime)); got != 0 || len(l.clients) != 1 {
		t.Fatalf("idle clients were not reclaimed: retry = %v, clients = %d", got, len(l.clients))
	}
}

func TestPasswordWorkLimit(t *testing.T) {
	g := New(false)
	for i := 0; i < cap(g.checks); i++ {
		if !g.TryStartPasswordCheck() {
			t.Fatalf("password check %d could not acquire a slot", i+1)
		}
	}
	if g.TryStartPasswordCheck() {
		t.Fatal("busy verifier accepted an extra check")
	}
	g.FinishPasswordCheck()
	if !g.TryStartPasswordCheck() {
		t.Fatal("verifier did not release its slot")
	}
}

func TestDAVPasswordBudgetPrecedesBusySlot(t *testing.T) {
	g := New(false)
	g.DAVPassword = newLimiter(1, time.Hour)
	ip := netip.MustParseAddr("192.0.2.1")
	if retry, ok := g.StartDAVPasswordCheck(ip); !ok || retry != 0 {
		t.Fatal("first request rejected")
	}
	for g.TryStartPasswordCheck() {
	}
	if retry, ok := g.StartDAVPasswordCheck(ip); ok || retry <= 0 {
		t.Fatal("missing IP retry while slots busy")
	}
	other := ip.Next()
	if retry, ok := g.StartDAVPasswordCheck(other); ok || retry != 0 {
		t.Fatal("unexpected IP limit for fresh client")
	}
	g.FinishPasswordCheck()
	if _, ok := g.StartDAVPasswordCheck(other); !ok {
		t.Fatal("busy slot consumed the fresh client's token")
	}
}

func TestRefusalsDoNotRefreshClientLifetime(t *testing.T) {
	l := newLimiter(1, 2*clientIdleTime)
	ip := netip.MustParseAddr("192.0.2.1")
	now := time.Now()
	l.take(ip, now)
	if retry := l.take(ip, now.Add(clientIdleTime-time.Second)); retry <= 0 {
		t.Fatal("expected refusal")
	}
	l.take(ip.Next(), now.Add(clientIdleTime+pruneInterval))
	if _, ok := l.clients[ip]; ok {
		t.Fatal("denied request extended bucket lifetime")
	}
}
