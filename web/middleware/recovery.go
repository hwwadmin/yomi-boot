package middleware

import (
	"net/http"
	"runtime/debug"

	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/web/handler"
	"github.com/hwwadmin/yomi-boot/web/httputil"
)

func Recovery() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			out := &httputil.Writer{ResponseWriter: w}
			defer func() {
				if v := recover(); v != nil {
					if v == http.ErrAbortHandler {
						panic(v)
					}
					logger.Error(r.Context(), "HTTP handler panic", "method", r.Method, "path", r.URL.Path, "stack", string(debug.Stack()))
					if !out.Written() {
						handler.WriteBusinessError(out, r, errs.Sentinel(errs.ErrInternal))
					}
				}
			}()
			next.ServeHTTP(out, r)
		})
	}
}
