package httplog

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

func testRotation() logger.RotationConfig {
	return logger.RotationConfig{
		MaxSizeMB:     50,
		RetentionDays: 3,
		MaxBackups:    30,
		MaxTotalMB:    2048,
	}
}

func assertFileContains(t *testing.T, path, want string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if !strings.Contains(string(b), want) {
		t.Fatalf("%s missing %q, content=%s", path, want, string(b))
	}
}

func assertFileNotContains(t *testing.T, path, ban string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if strings.Contains(string(b), ban) {
		t.Fatalf("%s should not contain %q, content=%s", path, ban, string(b))
	}
}

// TestMiddleware_InboundOutboundPair 验证 access 中间件成对写入入站/出站日志
func TestMiddleware_InboundOutboundPair(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:           dir,
		Level:         "info",
		Rotation:      testRotation(),
		MaskSensitive: true,
		Access: logger.AccessConfig{
			SkipPaths:  []string{},
			RecordBody: true,
		},
	}
	maskSvc, err := masking.New(masking.Config{Rules: []masking.RuleConfig{
		{Keys: []string{"authorization", "password"}, Strategy: masking.StrategyRedact},
	}})
	if err != nil {
		t.Fatalf("masking.New: %v", err)
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, maskSvc)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	r := httptestutil.New()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			// 模拟 traceid.Middleware：入口 root span，inbound/outbound 共用
			req = req.WithContext(traceid.ContextWithSpanContext(req.Context(), traceid.SpanContext{
				TraceID: "4bf92f3577b34da6a3ce929d0e0e4736",
				SpanID:  "00f067aa0ba902b7",
			}))
			next.ServeHTTP(w, req)
		})
	})
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("POST /api/ping", func(w http.ResponseWriter, req *http.Request) {
		httputil.JSON(w, http.StatusOK, map[string]any{"ok": true, "password": "secret"})
	})

	w := httptest.NewRecorder()
	body := `{"name":"a","password":"p@ss"}`
	req := httptest.NewRequest(http.MethodPost, "/api/ping", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer secret-token")
	r.ServeHTTP(w, req)
	_ = logger.Sync()

	if w.Code != http.StatusOK {
		t.Fatalf("status=%d", w.Code)
	}

	accessPath := filepath.Join(dir, "access", "access.log")
	b, err := os.ReadFile(accessPath)
	if err != nil {
		t.Fatalf("read access: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 access lines (inbound+outbound), got %d content=%s", len(lines), string(b))
	}
	if !strings.Contains(lines[0], `"direction":"inbound"`) || !strings.Contains(lines[0], "http inbound") {
		t.Fatalf("line0 want inbound, got %s", lines[0])
	}
	if !strings.Contains(lines[0], `"request_headers"`) {
		t.Fatalf("inbound missing request_headers: %s", lines[0])
	}
	if !strings.Contains(lines[0], `"***"`) {
		t.Fatalf("inbound should redact authorization: %s", lines[0])
	}
	if !strings.Contains(lines[0], `"request_body"`) || !strings.Contains(lines[0], `"***"`) {
		t.Fatalf("inbound should have redacted request_body: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"direction":"outbound"`) || !strings.Contains(lines[1], "http outbound") {
		t.Fatalf("line1 want outbound, got %s", lines[1])
	}
	if !strings.Contains(lines[1], `"status":200`) || !strings.Contains(lines[1], "duration_ms") {
		t.Fatalf("outbound should have status/duration, got %s", lines[1])
	}
	if !strings.Contains(lines[1], `"response_body"`) {
		t.Fatalf("outbound missing response_body: %s", lines[1])
	}
	if strings.Contains(lines[1], `"password":"secret"`) {
		t.Fatalf("response password should be redacted: %s", lines[1])
	}
	for i, line := range lines {
		if !strings.Contains(line, `"traceparent":"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"`) {
			t.Fatalf("line%d missing traceparent: %s", i, line)
		}
		if strings.Contains(line, `"request_id"`) || strings.Contains(line, `"trace_id"`) || strings.Contains(line, `"span_id"`) {
			t.Fatalf("line%d 不应再拆追踪字段: %s", i, line)
		}
	}
	assertFileNotContains(t, filepath.Join(dir, "info", "info.log"), "http inbound")
	assertFileNotContains(t, filepath.Join(dir, "info", "info.log"), "http outbound")
}

// TestMiddleware_ErrorAlwaysLogged 验证错误响应不受采样率影响
func TestMiddleware_ErrorAlwaysLogged(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
		Access: logger.AccessConfig{
			SkipPaths:  []string{},
			SampleRate: 0.0001,
		},
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, nil)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	prev := accessRandFloat64
	accessRandFloat64 = func() float64 { return 0.999 } // 永不命中成功采样
	defer func() { accessRandFloat64 = prev }()

	r := httptestutil.New()
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("GET /fail", func(w http.ResponseWriter, req *http.Request) {
		httputil.JSON(w, http.StatusInternalServerError, map[string]any{"err": "boom"})
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/fail", nil)
	r.ServeHTTP(w, req)
	_ = logger.Sync()

	accessPath := filepath.Join(dir, "access", "access.log")
	b, err := os.ReadFile(accessPath)
	if err != nil {
		t.Fatalf("read access: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("error must keep inbound+outbound, got %d content=%s", len(lines), string(b))
	}
	if !strings.Contains(lines[1], `"status":500`) {
		t.Fatalf("want status 500, got %s", lines[1])
	}
}

// TestMiddleware_SampleDropsOK 验证成功请求可被采样丢弃
func TestMiddleware_SampleDropsOK(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
		Access: logger.AccessConfig{
			SkipPaths:  []string{},
			SampleRate: 0.1,
		},
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, nil)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	prev := accessRandFloat64
	accessRandFloat64 = func() float64 { return 0.99 } // 不命中 0.1
	defer func() { accessRandFloat64 = prev }()

	r := httptestutil.New()
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("GET /ok", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	r.ServeHTTP(w, req)
	_ = logger.Sync()

	accessPath := filepath.Join(dir, "access", "access.log")
	b, err := os.ReadFile(accessPath)
	if err == nil && strings.TrimSpace(string(b)) != "" {
		t.Fatalf("sampled-out 200 should not write access, got %s", string(b))
	}
}

// TestMiddleware_OutboundPanicLogged 验证出站落盘段 panic 被兜底记录且不影响响应
func TestMiddleware_OutboundPanicLogged(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
		Access: logger.AccessConfig{
			SkipPaths:  []string{},
			SampleRate: 0.5,
		},
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, nil)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	// 让采样判定在出站段 panic，模拟落盘代码自身的 bug
	prev := accessRandFloat64
	accessRandFloat64 = func() float64 { panic("sample boom") }
	defer func() { accessRandFloat64 = prev }()

	r := httptestutil.New()
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("GET /ok", func(w http.ResponseWriter, req *http.Request) {
		_, _ = io.WriteString(w, "ok")
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ok", nil)
	r.ServeHTTP(w, req)
	_ = logger.Sync()

	if w.Code != http.StatusOK {
		t.Fatalf("出站段 panic 不应影响响应: status=%d", w.Code)
	}
	errorPath := filepath.Join(dir, "error", "error.log")
	assertFileContains(t, errorPath, "access 出站落盘 panic")
	assertFileContains(t, errorPath, "sample boom")
}

// TestMiddleware_BodyOmittedBinary 验证二进制 body 被省略
func TestMiddleware_BodyOmittedBinary(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
		Access: logger.AccessConfig{
			SkipPaths:  []string{},
			RecordBody: true,
		},
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, nil)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	r := httptestutil.New()
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("POST /api/upload", func(w http.ResponseWriter, req *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/upload", strings.NewReader("fake-bytes"))
	req.Header.Set("Content-Type", "application/octet-stream")
	r.ServeHTTP(w, req)
	_ = logger.Sync()

	accessPath := filepath.Join(dir, "access", "access.log")
	b, err := os.ReadFile(accessPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	line := strings.Split(strings.TrimSpace(string(b)), "\n")[0]
	if !strings.Contains(line, `"body_omitted_reason":"binary_content"`) {
		t.Fatalf("want binary omit reason, got %s", line)
	}
	if strings.Contains(line, "fake-bytes") {
		t.Fatalf("binary body should not be logged: %s", line)
	}
}

// TestMiddleware_BodyTooLargeNotLogged 验证超限截断的 body 不落正文：
// 截断残片无法按字段脱敏，access 日志只保留 body_omitted_reason 与字节数
func TestMiddleware_BodyTooLargeNotLogged(t *testing.T) {
	dir := t.TempDir()
	cfg := logger.Config{
		Dir:           dir,
		Level:         "info",
		MaskSensitive: true,
		Rotation:      testRotation(),
		Access: logger.AccessConfig{
			SkipPaths:    []string{},
			RecordBody:   true,
			MaxBodyBytes: 16,
		},
	}
	maskSvc, err := masking.New(masking.Config{Rules: []masking.RuleConfig{
		{Keys: []string{"password"}, Strategy: masking.StrategyRedact},
	}})
	if err != nil {
		t.Fatalf("masking.New: %v", err)
	}
	closeFn, err := logger.InitLogger("test-svc", "test", cfg, maskSvc)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	r := httptestutil.New()
	r.Use(Middleware(cfg.Access))
	r.HandleFunc("POST /api/big-req", func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(http.StatusNoContent) })
	r.HandleFunc("POST /api/big-resp", func(w http.ResponseWriter, req *http.Request) {
		httputil.JSON(w, http.StatusOK, map[string]any{"password": "resp-secret", "pad": strings.Repeat("x", 64)})
	})

	bigReq := `{"password":"super-secret-value","pad":"` + strings.Repeat("x", 64) + `"}`
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/big-req", strings.NewReader(bigReq)))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/big-resp", strings.NewReader(`{"password":"x"}`)))
	_ = logger.Sync()

	accessPath := filepath.Join(dir, "access", "access.log")
	b, err := os.ReadFile(accessPath)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	content := string(b)
	if strings.Contains(content, "super-secret-value") || strings.Contains(content, "resp-secret") {
		t.Fatalf("截断正文不应落盘: %s", content)
	}
	// 请求体截断（第一条 inbound）与响应体截断（第二条 outbound）各产生一条省略原因
	if got := strings.Count(content, `"body_omitted_reason":"body_too_large"`); got != 2 {
		t.Fatalf("应恰有两条 body_too_large，实际 %d: %s", got, content)
	}
	// 未超限的请求体仍正常脱敏落盘（JSON 行内引号转义为 \"）
	if !strings.Contains(content, `\"password\":\"***\"`) {
		t.Fatalf("未超限请求体应正常脱敏: %s", content)
	}
}

// TestCollectHeaders_UTF8Truncate 验证超长 header 值按 UTF-8 边界截断，不切碎多字节字符
func TestCollectHeaders_UTF8Truncate(t *testing.T) {
	cfg := logger.AccessConfig{MaxFieldBytes: 10}
	h := http.Header{}
	h.Set("X-Long-CN", strings.Repeat("中", 10)) // 30 字节，10 字节处落在第 4 个"中"的中间
	h.Set("X-Long-ASCII", strings.Repeat("a", 30))

	// mask 传 nil：mask_sensitive=false 时生产即此形态，顺带覆盖 nil 安全
	out := collectHeaders(h, cfg, nil)

	got := out["x-long-cn"]
	body := strings.TrimSuffix(got, truncatedPlaceholder)
	if !strings.HasSuffix(got, truncatedPlaceholder) || !utf8.ValidString(body) {
		t.Fatalf("中文截断应回退到 UTF-8 边界并以占位符结尾: %q", got)
	}
	if body != strings.Repeat("中", 3) {
		t.Fatalf("应保留 3 个完整字符（9 字节），实际 %d 字节: %q", len(body), body)
	}

	gotASCII := out["x-long-ascii"]
	if gotASCII != strings.Repeat("a", 10)+truncatedPlaceholder {
		t.Fatalf("ASCII 截断应精确到上限: %q", gotASCII)
	}
}
