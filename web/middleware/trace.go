package middleware

import (
	"net/http"

	"github.com/hwwadmin/yomi-boot/traceid"
)

// Trace 继承或生成请求追踪号，并将其写入响应头。
func Trace() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, traceid.StartRequest(r, w.Header()))
		})
	}
}

// GetTraceparent 读取当前请求的追踪号。未绑定时返回空字符串。
func GetTraceparent(r *http.Request) string {
	if r == nil {
		return ""
	}
	return traceid.FromContext(r.Context())
}
