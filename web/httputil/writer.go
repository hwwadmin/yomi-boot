package httputil

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

// Writer 跟踪最终状态和实际写出的字节。ResponseController 可沿 Unwrap 访问底层响应。
type Writer struct {
	http.ResponseWriter
	status, size int
}

func (w *Writer) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *Writer) Status() int {
	if w.status == 0 {
		return http.StatusOK
	}
	return w.status
}

func (w *Writer) Size() int { return w.size }

func (w *Writer) Written() bool { return w.status != 0 }

func (w *Writer) WriteHeader(code int) {
	if w.Written() {
		return
	}
	w.ResponseWriter.WriteHeader(code)
	if code >= 200 || code == http.StatusSwitchingProtocols {
		w.status = code
	}
}

func (w *Writer) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.size += n
	return n, err
}

func (w *Writer) FlushError() error {
	if !w.Written() {
		w.WriteHeader(http.StatusOK)
	}
	return http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *Writer) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && !w.Written() {
		w.status = http.StatusSwitchingProtocols
	}
	return conn, rw, err
}

func (w *Writer) Flush() { _ = w.FlushError() }

func Written(w http.ResponseWriter) bool {
	if v, ok := w.(interface{ Written() bool }); ok {
		return v.Written()
	}
	return false
}

func Route(r *http.Request) string {
	_, path, ok := strings.Cut(r.Pattern, " ")
	if ok {
		return path
	}
	return r.Pattern
}

func JSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, http.StatusText(500), 500)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}
