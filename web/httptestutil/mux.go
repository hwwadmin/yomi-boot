// Package httptestutil assembles test handlers with the same wrapping order as the HTTP server.
package httptestutil

import "net/http"

type Mux struct {
	*http.ServeMux
	middlewares []func(http.Handler) http.Handler
}

func New() *Mux { return &Mux{ServeMux: http.NewServeMux()} }

func (m *Mux) Use(mw ...func(http.Handler) http.Handler) {
	m.middlewares = append(m.middlewares, mw...)
}

func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var h http.Handler = m.ServeMux
	for i := len(m.middlewares) - 1; i >= 0; i-- {
		h = m.middlewares[i](h)
	}
	h.ServeHTTP(w, r)
}
