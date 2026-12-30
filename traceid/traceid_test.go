package traceid

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

const sampleTP = "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"

func TestSetTraceparent_ReusesContext(t *testing.T) {
	ctx := ContextWithTraceparent(context.Background(), sampleTP)
	req := httptest.NewRequest(http.MethodPost, "http://example.com/api", nil)
	SetTraceparent(ctx, req)
	if got := req.Header.Get(Traceparent); got != sampleTP {
		t.Fatalf("traceparent=%q", got)
	}
	if req.Header.Get("X-Trace-ID") != "" || req.Header.Get("X-Request-ID") != "" {
		t.Fatal("出站不应写自定义追踪头")
	}
}

func TestSetTraceparent_ForwardsTracestate(t *testing.T) {
	ctx := ContextWithSpanContext(context.Background(), SpanContext{
		TraceID:    "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:     "00f067aa0ba902b7",
		Flags:      "00",
		Tracestate: "vendor=opaque",
	})
	req := httptest.NewRequest(http.MethodGet, "http://example.com", nil)
	SetTraceparent(ctx, req)
	if got := req.Header.Get(Traceparent); got != "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-00" {
		t.Fatalf("traceparent=%q", got)
	}
	if got := req.Header.Get(Tracestate); got != "vendor=opaque" {
		t.Fatalf("tracestate=%q", got)
	}
}

func TestContextWithTraceparent_RejectsInvalid(t *testing.T) {
	ctx := ContextWithTraceparent(context.Background(), "order-42")
	if FromContext(ctx) != "" {
		t.Fatalf("非法头不应写入上下文: %q", FromContext(ctx))
	}
	if _, ok := parseTraceparent("00-00000000000000000000000000000000-00f067aa0ba902b7-01"); ok {
		t.Fatal("全 0 追踪号应拒绝")
	}
}

func TestParseTraceparent_Version00KeepsExtraFields(t *testing.T) {
	raw := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01-extra"
	parsed, ok := parseTraceparent(raw)
	if !ok {
		t.Fatal("版本 00 尾部多出来的字段应忽略")
	}
	if parsed.traceID != "4bf92f3577b34da6a3ce929d0e0e4736" || parsed.spanID != "00f067aa0ba902b7" || parsed.flags != "01" {
		t.Fatalf("parsed = %+v", parsed)
	}
	if _, ok := parseTraceparent("01-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"); ok {
		t.Fatal("非 00 版本应拒绝")
	}
}

func TestSpanHelpers_NilAndInvalid(t *testing.T) {
	if got := SpanFromContext(context.TODO()); got != (SpanContext{}) {
		t.Fatalf("无 span 的 ctx = %+v", got)
	}
	SetTraceparent(context.Background(), nil)
	writeTraceparent(nil, SpanContext{TraceID: "4bf92f3577b34da6a3ce929d0e0e4736", SpanID: "00f067aa0ba902b7"})

	ctx := ContextWithSpanContext(context.TODO(), SpanContext{TraceID: "not-hex", SpanID: "00f067aa0ba902b7"})
	if FromContext(ctx) != "" {
		t.Fatal("非法 trace id 不应写入上下文")
	}
	ctx = ContextWithSpanContext(context.Background(), SpanContext{
		TraceID:      "4bf92f3577b34da6a3ce929d0e0e4736",
		SpanID:       "00f067aa0ba902b7",
		ParentSpanID: "zz",
		Flags:        "gg",
	})
	sc := SpanFromContext(ctx)
	if sc.Flags != traceFlagsRecorded {
		t.Fatalf("非法 flags 应回退为 %s，实际 %q", traceFlagsRecorded, sc.Flags)
	}
	if sc.ParentSpanID != "" {
		t.Fatalf("非法 parent span 应被清空，实际 %q", sc.ParentSpanID)
	}
	if sc.Traceparent() == "" {
		t.Fatal("合法 trace/span 应能拼出 traceparent")
	}
}

func TestFromContext_EmptyWithoutSpan(t *testing.T) {
	if got := FromContext(context.Background()); got != "" {
		t.Fatalf("没有链路时应为空，实际 %q", got)
	}
}
