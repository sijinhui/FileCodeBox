package middleware

import (
	"net"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"filecodebox/internal/config"
	"filecodebox/pkg/response"

	"filecodebox/internal/api/httpx"
)

const maxRateLimitEntries = 4096

type ipRecord struct {
	count  int
	time   time.Time
	window time.Duration
}

// IPRateLimiter 内存时间窗口 IP 频率限制器
type IPRateLimiter struct {
	mu      sync.RWMutex
	buckets map[string]map[string]*ipRecord
}

func evictBucketIfFull(b map[string]*ipRecord, now time.Time, fallbackWindow time.Duration) {
	if len(b) < maxRateLimitEntries {
		return
	}
	var oldestKey string
	var oldestTime time.Time
	for key, item := range b {
		ttl := item.window
		if ttl <= 0 {
			ttl = fallbackWindow
		}
		if ttl > 0 && now.Sub(item.time) >= ttl {
			delete(b, key)
			continue
		}
		if oldestKey == "" || item.time.Before(oldestTime) {
			oldestKey = key
			oldestTime = item.time
		}
	}
	if len(b) >= maxRateLimitEntries && oldestKey != "" {
		delete(b, oldestKey)
	}
}

var globalLimiter = &IPRateLimiter{
	buckets: make(map[string]map[string]*ipRecord),
}

// GetLimiter 获取全局限频器实例
func GetLimiter() *IPRateLimiter {
	return globalLimiter
}

// GetClientIP 返回经过可信代理边界校验的 IP；未安装中间件时只信任连接地址。
func GetClientIP(c *httpx.Context) string {
	if ip := c.GetString("client_ip"); ip != "" {
		return ip
	}
	return resolveClientIP(c, nil)
}

// ClientIPMiddleware 为鉴权、限流和审计提供同一份客户端地址。
func ClientIPMiddleware(cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	forwarded := strings.FieldsFunc(os.Getenv("FORWARDED_ALLOW_IPS"), func(r rune) bool { return r == ',' || r == ' ' })
	return func(c *httpx.Context) {
		cfg := cfgMgr.Get()
		c.Set("client_ip", resolveClientIP(c, append(cfg.TrustedProxies, forwarded...)))
		c.Next()
	}
}

func resolveClientIP(c *httpx.Context, proxies []string) string {
	host, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		host = c.Request.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	peer = peer.Unmap()
	trusted := func(ip netip.Addr) bool {
		for _, raw := range proxies {
			if network, err := netip.ParsePrefix(raw); err == nil {
				if network.Contains(ip) {
					return true
				}
			} else if address, err := netip.ParseAddr(raw); err == nil && address.Unmap() == ip {
				return true
			}
		}
		return false
	}
	if !trusted(peer) {
		return peer.String()
	}
	if c.GetHeader("X-Forwarded-Proto") == "https" {
		c.Set("trusted_https", "true")
	}
	if forwarded := c.GetHeader("X-Forwarded-For"); forwarded != "" {
		chain := strings.Split(forwarded, ",")
		for i := len(chain) - 1; i >= 0; i-- {
			address, err := netip.ParseAddr(strings.TrimSpace(chain[i]))
			if err != nil {
				return peer.String()
			}
			address = address.Unmap()
			if !trusted(address) || i == 0 {
				return address.String()
			}
		}
	}
	if address, err := netip.ParseAddr(strings.TrimSpace(c.GetHeader("X-Real-IP"))); err == nil {
		return address.Unmap().String()
	}
	return peer.String()
}

// CheckIP 检查 IP 是否超出限制
func (l *IPRateLimiter) CheckIP(bucket, ip string, maxCount, windowMinutes int) bool {
	if maxCount <= 0 || windowMinutes <= 0 {
		return true
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	b, exists := l.buckets[bucket]
	if !exists {
		return true
	}

	rec, exists := b[ip]
	if !exists {
		return true
	}

	window := time.Duration(windowMinutes) * time.Minute
	rec.window = window
	if time.Since(rec.time) >= window {
		// 窗口已过（包括未达阈值时的跨日累积），立即淘汰重置
		delete(b, ip)
		return true
	}
	return rec.count < maxCount
}

// AddIP 记录一次该 IP 的动作
func (l *IPRateLimiter) AddIP(bucket, ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	b, exists := l.buckets[bucket]
	if !exists {
		b = make(map[string]*ipRecord)
		l.buckets[bucket] = b
	}

	rec, exists := b[ip]
	if !exists {
		evictBucketIfFull(b, now, 24*time.Hour)
		b[ip] = &ipRecord{count: 1, time: now}
		return
	}
	if rec.window > 0 && now.Sub(rec.time) >= rec.window {
		rec.count = 1
		rec.time = now
		return
	}
	rec.count++
}

// LimitMiddleware 限频中间件，与原版 Python FastAPI Depends(ip_limit[...]) 对齐
func LimitMiddleware(bucket string, cfgMgr *config.ConfigManager) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		cfg := cfgMgr.Get()
		var maxCount, windowMin int

		switch bucket {
		case "upload":
			maxCount = cfg.UploadCount
			windowMin = cfg.UploadMinute
		case "error", "metadata":
			maxCount = cfg.ErrorCount
			windowMin = cfg.ErrorMinute
		case "login":
			maxCount = cfg.LoginCount
			windowMin = cfg.LoginMinute
		default:
			maxCount = 100
			windowMin = 1
		}

		ip := c.GetString("client_ip")
		if ip == "" {
			ip = resolveClientIP(c, cfg.TrustedProxies)
			c.Set("client_ip", ip)
		}

		if !globalLimiter.CheckIP(bucket, ip, maxCount, windowMin) {
			c.AbortWithStatusJSON(423, response.Envelope{
				Code:    423,
				Message: "error",
				Detail:  "请求次数过多，请稍后再试",
			})
			return
		}

		c.Next()
	}
}

// RecordIPAction 手动为指定 bucket 记一次 IP 违规/操作
func RecordIPAction(bucket, ip string) {
	globalLimiter.AddIP(bucket, ip)
}

// CleanExpiredIPs 清理内存中所有超过窗口或 24 小时未活动的 IP 记录
func CleanExpiredIPs() {
	globalLimiter.mu.Lock()
	defer globalLimiter.mu.Unlock()

	now := time.Now()
	for _, bucket := range globalLimiter.buckets {
		for ip, rec := range bucket {
			ttl := rec.window
			if ttl <= 0 {
				ttl = 24 * time.Hour
			}
			if now.Sub(rec.time) >= ttl {
				delete(bucket, ip)
			}
		}
	}
}

// RequestLimitMiddleware charges each request atomically, including failures
// and retries. Its windows are separate from successful-upload accounting.
func RequestLimitMiddleware(bucket string, maximum int, window time.Duration) httpx.HandlerFunc {
	return func(c *httpx.Context) {
		ip := GetClientIP(c)
		now := time.Now()
		globalLimiter.mu.Lock()
		b := globalLimiter.buckets[bucket]
		if b == nil {
			b = make(map[string]*ipRecord)
			globalLimiter.buckets[bucket] = b
		}
		rec := b[ip]
		if rec == nil && len(b) >= 4096 {
			for key, item := range b {
				if now.Sub(item.time) >= window {
					delete(b, key)
				}
			}
		}
		allowed := true
		if rec == nil {
			if len(b) >= 4096 {
				allowed = false
			} else {
				rec = &ipRecord{time: now}
				b[ip] = rec
			}
		} else if now.Sub(rec.time) >= window {
			rec.count, rec.time = 0, now
		}
		if allowed {
			allowed = rec.count < maximum
			if allowed {
				rec.count++
			}
		}
		globalLimiter.mu.Unlock()
		if !allowed {
			c.Header("Retry-After", "60")
			body := response.Error(429, "请求过于频繁，请稍后重试")
			body.ErrorCode = "UPLOAD_RATE_LIMITED"
			c.AbortWithStatusJSON(429, body)
			return
		}
		c.Next()
	}
}
