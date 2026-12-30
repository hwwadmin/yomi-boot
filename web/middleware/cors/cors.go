package cors

import (
	"net/http"
	"strconv"
	"strings"
)

const defaultMaxAgeSeconds = 86400

// Middleware 返回基于配置的 CORS 中间件；未启用时直接放行
func Middleware(cfg Config) func(http.Handler) http.Handler {
	allowMethods := strings.Join(cfg.AllowMethods, ", ")
	allowHeaders := strings.Join(cfg.AllowHeaders, ", ")
	allowAllOrigins := len(cfg.AllowOrigins) == 1 && cfg.AllowOrigins[0] == "*"

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !cfg.MiddlewareEnabledOrDefault() {
				next.ServeHTTP(w, req)
				return
			}

			origin := req.Header.Get("Origin")

			// 来源列表里要不要写 *，由业务库的配置决定，本包不替它拒绝。
			// 浏览器不允许 Access-Control-Allow-Origin: * 和凭证同时出现，
			// 所以配置为 * 且允许凭证时，回显请求里的 Origin。
			if cfg.AllowCredentials && allowAllOrigins && origin != "" {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			} else if allowAllOrigins {
				w.Header().Set("Access-Control-Allow-Origin", "*")
			} else if isOriginAllowed(origin, cfg.AllowOrigins) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			}

			if cfg.AllowCredentials {
				w.Header().Set("Access-Control-Allow-Credentials", "true")
			}

			maxAge := cfg.MaxAge
			if maxAge <= 0 {
				maxAge = defaultMaxAgeSeconds
			}
			w.Header().Set("Access-Control-Max-Age", strconv.Itoa(maxAge))

			w.Header().Set("Access-Control-Allow-Methods", allowMethods)
			w.Header().Set("Access-Control-Allow-Headers", allowHeaders)

			// 浏览器预检才直接 204，CORS 头已写在上面。其它 OPTIONS 交给后面的路由。
			if isPreflight(req) {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, req)
		})
	}
}

// isPreflight 判断是不是 CORS 预检：OPTIONS，且同时带 Origin 和 Access-Control-Request-Method
func isPreflight(r *http.Request) bool {
	if r == nil || r.Method != http.MethodOptions {
		return false
	}
	if strings.TrimSpace(r.Header.Get("Origin")) == "" {
		return false
	}
	return strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")) != ""
}

// isOriginAllowed 检查请求来源是否在允许列表中
func isOriginAllowed(origin string, allowOrigins []string) bool {
	if origin == "" {
		return false
	}
	for _, o := range allowOrigins {
		if o == origin {
			return true
		}
	}
	return false
}
