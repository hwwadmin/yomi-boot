package httputil

import (
	"context"
	"net/http"
)

type observationKey struct{}

type observation struct{ request *http.Request }

// Observe 在同步中间件链上保留最后的请求副本。外层记录器在 ServeHTTP 返回后
// 读取已匹配的路由和鉴权信息，投递工作仍用进入中间件时的上下文。
func Observe(r *http.Request) (*http.Request, func() *http.Request) {
	o, _ := r.Context().Value(observationKey{}).(*observation)
	if o == nil {
		o = &observation{}
		r = r.WithContext(context.WithValue(r.Context(), observationKey{}, o))
	}
	o.request = r
	return r, func() *http.Request { return o.request }
}

// ObservedContext 将新上下文交给下游和记录器，不修改调用方的请求。
func ObservedContext(r *http.Request, ctx context.Context) *http.Request {
	next := r.WithContext(ctx)
	if o, ok := ctx.Value(observationKey{}).(*observation); ok {
		o.request = next
	}
	return next
}
