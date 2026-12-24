package service

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"filecodebox/internal/config"
)

// Preserve existing private installations, but validate changes before the
// storage manager builds or persists a new client.
func validateEndpoints(patch map[string]any, current config.DynamicConfig) error {
	if os.Getenv("APP_ENV") != "production" {
		return nil
	}
	for key, old := range map[string]string{"s3_hostname": current.S3Hostname, "s3_endpoint_url": current.S3EndpointURL, "webdav_url": current.WebDAVURL} {
		raw, ok := patch[key].(string)
		if !ok || raw == old || raw == "" {
			continue
		}
		if key == "s3_hostname" {
			if strings.ContainsAny(raw, "/@?#") {
				return fmt.Errorf("s3_hostname 必须为裸主机名")
			}
			raw = "https://" + raw
		}
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
			return fmt.Errorf("%s 必须是有效的 HTTP(S) 端点", key)
		}
		host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		for _, suffix := range []string{".internal", ".local", ".localhost", ".lan", ".home.arpa", ".corp"} {
			if strings.HasSuffix("."+host, suffix) {
				return fmt.Errorf("%s 不允许使用内部主机", key)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		cancel()
		if err != nil || len(addresses) == 0 {
			return fmt.Errorf("%s 无法解析", key)
		}
		for _, address := range addresses {
			ip := address.Unmap()
			if !ip.IsGlobalUnicast() || ip.IsPrivate() || reservedAddress(ip) {
				return fmt.Errorf("%s 不允许指向内网或保留地址", key)
			}
		}
	}
	return nil
}

var specialNetworks = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001:db8::/32"),
}

func reservedAddress(ip netip.Addr) bool {
	for _, network := range specialNetworks {
		if network.Contains(ip) {
			return true
		}
	}
	return false
}
