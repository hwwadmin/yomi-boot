// Package middleware 提供 HTTP 请求守卫能力（请求体大小限制与请求级超时）
//
// @author zwei
package middleware

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/web/handler"
	"github.com/hwwadmin/yomi-boot/web/httputil"
	"github.com/hwwadmin/yomi-boot/web/router"
)

// Guard 返回基于 HTTP 配置的请求守卫中间件。
// 限制请求体大小，并按 write_timeout - 2s 注入请求级 context deadline。
func Guard(cfg router.Config) func(http.Handler) http.Handler {
	maxBodyBytes := cfg.MaxRequestBodyBytesOrDefault()
	requestTimeout := cfg.RequestTimeout()

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ctx := req.Context()
			if requestTimeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = appctx.WithTimeout(ctx, requestTimeout)
				defer cancel()
			}
			req = httputil.ObservedContext(req, ctx)
			// 限制请求体最大读取字节数，超限时由下游 handler.BindJSON 映射为 REQUEST_BODY_TOO_LARGE
			if maxBodyBytes > 0 {
				req.Body = http.MaxBytesReader(w, req.Body, maxBodyBytes)
			}

			out := &httputil.Writer{ResponseWriter: w}
			next.ServeHTTP(out, req)

			// 后置兜底：若 handler 未写入响应且 context 已超时，回写超时错误
			if requestTimeout <= 0 || out.Written() {
				return
			}
			if errs.Is(req.Context().Err(), context.DeadlineExceeded) {
				handler.WriteBusinessError(w, req, errs.Sentinel(errs.ErrRequestTimeout))
			}
		})
	}
}
