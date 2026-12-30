// Package httputil 标准库 HTTP 请求相关的工具函数
//
// @author zwei
package httputil

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// RemoteAddrHost 从 HTTP 请求的 RemoteAddr 解析客户端主机地址（不解析代理头）
func RemoteAddrHost(r *http.Request) string {
	if r == nil {
		return ""
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return host
	}

	return strings.TrimSpace(r.RemoteAddr)
}

type proxyKey struct{}

// TrustedProxies 只在直连对端可信时解析转发头，按从右向左的顺序跳过可信代理。
func TrustedProxies(values []string) (func(http.Handler) http.Handler, error) {
	var networks []netip.Prefix
	for _, v := range values {
		prefix, err := netip.ParsePrefix(v)
		if err != nil {
			addr, e := netip.ParseAddr(v)
			if e != nil {
				return nil, err
			}
			addr = addr.Unmap()
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		networks = append(networks, prefix)
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), proxyKey{}, networks)))
		})
	}, nil
}

func ClientIP(r *http.Request) string {
	remote := RemoteAddrHost(r)
	if r == nil {
		return remote
	}
	networks, _ := r.Context().Value(proxyKey{}).([]netip.Prefix)
	trusted := func(addr netip.Addr) bool {
		for _, network := range networks {
			if network.Contains(addr.Unmap()) {
				return true
			}
		}
		return false
	}
	addr, err := netip.ParseAddr(remote)
	if err != nil || !trusted(addr) {
		return remote
	}
	for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
		fields := strings.Split(strings.Join(r.Header.Values(header), ","), ",")
		for i := len(fields) - 1; i >= 0; i-- {
			ip, err := netip.ParseAddr(strings.TrimSpace(fields[i]))
			if err != nil {
				break
			}
			if i == 0 || !trusted(ip) {
				return ip.String()
			}
		}
	}
	return remote
}
