package httptrace

import (
	"net/http"

	"github.com/hwwadmin/yomi-boot/component/core/traceid"
)

func Middleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, traceid.StartRequest(r, w.Header()))
		})
	}
}

func GetTraceparent(r *http.Request) string {
	if r == nil {
		return ""
	}
	return traceid.FromContext(r.Context())
}
