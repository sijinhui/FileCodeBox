package middleware

import (
	"net/http/httptest"
	"testing"

	"filecodebox/internal/api/httpx"
)

func TestIPRateLimiter(t *testing.T) {
	limiter := &IPRateLimiter{
		buckets: make(map[string]map[string]*ipRecord),
	}

	ip := "192.168.1.100"
	bucket := "upload"

	// 初始状态应放行
	if !limiter.CheckIP(bucket, ip, 3, 1) {
		t.Fatal("initial check should pass")
	}

	// 记录 3 次
	limiter.AddIP(bucket, ip)
	limiter.AddIP(bucket, ip)
	limiter.AddIP(bucket, ip)

	// 第 4 次应被拦截
	if limiter.CheckIP(bucket, ip, 3, 1) {
		t.Fatal("expected 4th request to be blocked by rate limit")
	}

	// 另一个未触发阈值的 IP 依然放行
	otherIP := "192.168.1.101"
	if !limiter.CheckIP(bucket, otherIP, 3, 1) {
		t.Fatal("other IP should not be blocked")
	}
}

func TestIPRateLimiterWindowDecayAndBucketCap(t *testing.T) {
	limiter := &IPRateLimiter{
		buckets: make(map[string]map[string]*ipRecord),
	}
	bucket := "login"
	ip := "198.51.100.10"

	// 记录 2 次未达阈值（maxCount=3, window=1min），随后模拟窗口已过期
	limiter.AddIP(bucket, ip)
	limiter.AddIP(bucket, ip)
	if !limiter.CheckIP(bucket, ip, 3, 1) {
		t.Fatal("2 attempts < 3 should pass")
	}
	limiter.mu.Lock()
	limiter.buckets[bucket][ip].time = limiter.buckets[bucket][ip].time.Add(-2 * 60 * 1e9)
	limiter.mu.Unlock()

	// 窗口期过后 CheckIP 应立即淘汰旧计数，后续再记录 2 次不应累计为 4 次触发封禁
	if !limiter.CheckIP(bucket, ip, 3, 1) {
		t.Fatal("expired partial attempts should decay")
	}
	limiter.AddIP(bucket, ip)
	limiter.AddIP(bucket, ip)
	if !limiter.CheckIP(bucket, ip, 3, 1) {
		t.Fatal("fresh 2 attempts after window expiry must not lock out user")
	}

	// 验证桶容量硬上限不会超过 maxRateLimitEntries
	for i := 0; i < maxRateLimitEntries+128; i++ {
		limiter.AddIP("flood", string(rune(i/256))+string(rune(i%256))+ip)
	}
	limiter.mu.RLock()
	size := len(limiter.buckets["flood"])
	limiter.mu.RUnlock()
	if size > maxRateLimitEntries {
		t.Fatalf("bucket exceeded maxRateLimitEntries: got %d > %d", size, maxRateLimitEntries)
	}
}

func TestTrustedProxyBoundary(t *testing.T) {
	for _, test := range []struct {
		name, peer, xff, real, want string
		trusted                     []string
	}{
		{"direct spoof", "192.0.2.1:1234", "198.51.100.1", "203.0.113.1", "192.0.2.1", nil},
		{"trusted chain", "10.0.0.2:1234", "203.0.113.9, 198.51.100.2, 10.0.0.1", "", "198.51.100.2", []string{"10.0.0.0/8"}},
		{"bad chain", "10.0.0.2:1234", "198.51.100.2, invalid", "", "10.0.0.2", []string{"10.0.0.0/8"}},
		{"real IP", "10.0.0.2:1234", "", "198.51.100.3", "198.51.100.3", []string{"10.0.0.2"}},
		{"IPv6", "[::1]:1234", "2001:db8::2", "", "2001:db8::2", []string{"::1/128"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			context, _ := httpx.CreateTestContext(httptest.NewRecorder())
			context.Request = httptest.NewRequest("GET", "/", nil)
			context.Request.RemoteAddr = test.peer
			context.Request.Header.Set("X-Forwarded-For", test.xff)
			context.Request.Header.Set("X-Real-IP", test.real)
			if got := resolveClientIP(context, test.trusted); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}
