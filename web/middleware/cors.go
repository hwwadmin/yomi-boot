package middleware

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/hwwadmin/yomi-boot/errs"
)

const defaultMaxAgeSeconds = 86400

// CORSConfig 表示跨域资源共享运行时配置
type CORSConfig struct {
	MiddlewareEnabled *bool    // 对应 cors.enabled，未设置时默认开启。
	AllowOrigins      []string // AllowOrigins 是允许的来源地址列表，* 表示允许所有来源；是否使用 * 由业务库决定
	AllowMethods      []string // AllowMethods 是允许的 HTTP 方法列表
	AllowHeaders      []string // AllowHeaders 是允许的请求头列表
	MaxAge            int      // MaxAge 是预检请求缓存秒数（Access-Control-Max-Age），0 表示默认 86400
	AllowCredentials  bool     // AllowCredentials 是否允许携带凭证（Cookie 等）
}

// Validate 校验 CORS 配置语义
func (c CORSConfig) Validate() error {
	if c.MaxAge < 0 {
		return errs.New("cors.max_age 不能为负数")
	}
	if len(c.AllowOrigins) > 1 && slices.Contains(c.AllowOrigins, "*") {
		return errs.New(`cors.allow_origins 为 "*" 时不能同时配置其他来源`)
	}
	return nil
}

// MiddlewareEnabledOrDefault 返回 CORS 中间件是否执行，未配置默认 true
func (c CORSConfig) MiddlewareEnabledOrDefault() bool {
	return c.MiddlewareEnabled == nil || *c.MiddlewareEnabled
}

// CORS 按配置写入跨域响应头。仅同时带 Origin 和 Access-Control-Request-Method
// 的 OPTIONS 请求会直接返回 204，其他请求继续交给下游处理。
func CORS(cfg CORSConfig) func(http.Handler) http.Handler {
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
