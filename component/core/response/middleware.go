package response

import (
	"context"
	"net/http"
)

type encoderKey struct{}

func Middleware(enc Encoder) func(http.Handler) http.Handler {
	if enc == nil {
		enc = DefaultEncoder{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), encoderKey{}, enc)))
		})
	}
}

func For(r *http.Request) Encoder {
	if r != nil {
		if v, ok := r.Context().Value(encoderKey{}).(Encoder); ok {
			return v
		}
	}
	return DefaultEncoder{}
}
