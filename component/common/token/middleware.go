// Package token 提供鉴权中间件能力
//
// @author zwei
package token

import (
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
)

var (
	// ErrTokenRequired 缺少访问令牌
	ErrTokenRequired = errors.NewNoStack("TOKEN_REQUIRED")
	// ErrTokenValidateFailed 令牌校验失败
	ErrTokenValidateFailed = errors.NewNoStack("TOKEN_VALIDATE_FAILED")
)

// TokenMiddleware 表示令牌鉴权中间件实例
type TokenMiddleware struct {
	tokenService TokenService
	authConfig   Config
}

// Handler 返回当前中间件实例对应的 HTTP 中间件处理器
func (m *TokenMiddleware) Handler() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !m.authConfig.MiddlewareEnabled || m.shouldSkipValidate(req.URL.EscapedPath()) {
				next.ServeHTTP(w, req)
				return
			}

			tokenValue := extractToken(req.Header.Get("Authorization"))
			if tokenValue == "" {
				handler.WriteBusinessError(w, req, errors.Sentinel(ErrTokenRequired))
				return
			}

			session, err := m.tokenService.Validate(req.Context(), tokenValue)
			if err != nil {
				handler.WriteBusinessErrorWithFallback(w, req, err, ErrTokenValidateFailed)
				return
			}

			ctx := WithSession(req.Context(), session)
			ctx = WithTokenValue(ctx, tokenValue)
			req = httputil.ObservedContext(req, ctx)
			next.ServeHTTP(w, req)
		})
	}
}

// Middleware 返回基于 AuthConfig 注入的令牌鉴权中间件（func(http.Handler) http.Handler）
func Middleware(tokenService TokenService, authConfig Config) func(http.Handler) http.Handler {
	return (&TokenMiddleware{
		tokenService: tokenService,
		authConfig:   authConfig,
	}).Handler()
}

// shouldSkipValidate 判断请求路径是否需要跳过令牌校验。根路径只认 "/"，空字符串和 "." 不是根路径。
func (m *TokenMiddleware) shouldSkipValidate(requestPath string) bool {
	currentPath := cleanSkipPath(requestPath)
	for _, skipPath := range m.authConfig.SkipValidatePaths {
		// 按 ServeMux 使用的转义路径比较，保留路径段边界。
		configured := (&url.URL{Path: strings.TrimSpace(skipPath)}).EscapedPath()
		if cleanSkipPath(configured) == currentPath {
			return true
		}
	}
	return false
}

// cleanSkipPath 去掉首尾空白并规范化路径。空字符串和 "." 保持为 "."，不收成 "/"。
func cleanSkipPath(raw string) string {
	return path.Clean(strings.TrimSpace(raw))
}

// extractToken 从 Authorization 请求头中提取 Bearer Token
func extractToken(authHeader string) string {
	trimmed := strings.TrimSpace(authHeader)
	if trimmed == "" {
		return ""
	}

	if len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "Bearer ") {
		return strings.TrimSpace(trimmed[7:])
	}

	return trimmed
}
