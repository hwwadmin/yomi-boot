package handler

import (
	"net/http"
	"runtime/debug"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	sharederr "github.com/hwwadmin/yomi-boot/component/core/shared/error"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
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
						WriteBusinessError(out, r, errors.Sentinel(sharederr.ErrInternal))
					}
				}
			}()
			next.ServeHTTP(out, r)
		})
	}
}
