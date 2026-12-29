package gintrace

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
)

const sampleTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestMiddleware_ContinuesTraceparent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Middleware())
	var got traceid.SpanContext
	r.GET("/ping", func(c *gin.Context) {
		got = traceid.SpanFromContext(c.Request.Context())
		c.String(http.StatusOK, "ok")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set(traceid.Traceparent, sampleTP)
	req.Header.Set(traceid.Tracestate, "vendor=opaque")
	req.Header.Set("X-Trace-ID", "order-42")
	r.ServeHTTP(w, req)

	if got.TraceID != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("trace=%q", got.TraceID)
	}
	if got.ParentSpanID != "00f067aa0ba902b7" {
		t.Fatalf("parent=%q", got.ParentSpanID)
	}
	if got.SpanID == got.ParentSpanID || len(got.SpanID) != 16 {
		t.Fatalf("本跳 span=%q", got.SpanID)
	}
	if got.Flags != "01" || got.Tracestate != "vendor=opaque" {
		t.Fatalf("flags=%q tracestate=%q", got.Flags, got.Tracestate)
	}
	want := got.Traceparent()
	if got := w.Header().Get(traceid.Traceparent); got != want {
		t.Fatalf("响应 traceparent=%q，期望 %q", got, want)
	}
	if got := w.Header().Get(traceid.Tracestate); got != "vendor=opaque" {
		t.Fatalf("响应 tracestate=%q", got)
	}
	if w.Header().Get("X-Trace-ID") != "" || w.Header().Get("X-Request-ID") != "" {
		t.Fatalf("不应再写自定义追踪头: %v", w.Header())
	}
	if strings.Contains(want, "order-42") {
		t.Fatalf("非标准头不应进入 traceparent: %s", want)
	}
}

func TestMiddleware_InvalidTraceparentStartsNew(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(Middleware())
	var got string
	r.GET("/ping", func(c *gin.Context) {
		got = traceid.FromContext(c.Request.Context())
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ping", nil)
	req.Header.Set(traceid.Traceparent, "00-zzzz-00f067aa0ba902b7-01")
	req.Header.Set(traceid.Tracestate, "vendor=drop")
	r.ServeHTTP(w, req)

	if got == "" || !strings.HasPrefix(got, "00-") || !strings.HasSuffix(got, "-01") {
		t.Fatalf("应新开一条 traceparent，实际 %q", got)
	}
	if strings.Contains(got, "zzzz") {
		t.Fatalf("非法头不应被沿用: %s", got)
	}
	if w.Header().Get(traceid.Tracestate) != "" {
		t.Fatal("非法 traceparent 时不应转发 tracestate")
	}
	if w.Header().Get(traceid.Traceparent) != got {
		t.Fatalf("响应头 %q 与上下文 %q 不一致", w.Header().Get(traceid.Traceparent), got)
	}
}

func TestEmptyTraceparent(t *testing.T) {
	if GetTraceparent(nil) != "" {
		t.Fatal("nil gin context 应返回空 traceparent")
	}
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	if GetTraceparent(c) != "" {
		t.Fatal("没有 Request 时应返回空 traceparent")
	}
	c.Request = httptest.NewRequest(http.MethodGet, "/", nil)
	if GetTraceparent(c) != "" {
		t.Fatal("没有链路时应返回空 traceparent")
	}
}
