// Gin 中间件辅助函数测试
//
// @author zwei
package ginrecord

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestBodyRecordWriter_WriteString 验证 WriteString 同步采集且客户端收到完整内容
func TestBodyRecordWriter_WriteString(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	w := newBodyRecordWriter(c.Writer, 3)

	n, err := w.WriteString("你好")
	if err != nil || n != len("你好") {
		t.Fatalf("WriteString 返回不符: n=%d err=%v", n, err)
	}
	if rec.Body.String() != "你好" {
		t.Fatalf("客户端应收到完整内容: %q", rec.Body.String())
	}
	if got := w.recordedBody(); got != "你" {
		t.Fatalf("采集应按字节上限截断: %q", got)
	}
}

// TestBodyRecordWriter_ZeroMaxSize 验证上限为 0 时不采集
func TestBodyRecordWriter_ZeroMaxSize(t *testing.T) {
	w := newTestBodyWriter(0)
	if _, err := w.Write([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if got := w.recordedBody(); got != "" {
		t.Fatalf("上限为 0 不应采集，实际 %q", got)
	}
	if w.truncated {
		t.Fatal("上限为 0 不应标记截断")
	}
}

// TestBodyRecordWriterNilSafe 验证 nil 接收器的读取安全
func TestBodyRecordWriterNilSafe(t *testing.T) {
	var w *bodyRecordWriter
	if got := w.recordedBody(); got != "" {
		t.Fatalf("nil 接收器应返回空串，实际 %q", got)
	}
}

// errBody 始终返回读取错误的请求体
type errBody struct{}

// Read 返回预设错误
func (errBody) Read([]byte) (int, error) { return 0, errors.New("read failed") }

// Close 空实现
func (errBody) Close() error { return nil }

// TestReadRequestBodyForRecord_Guards 验证空请求、空 body 与读取失败的兜底
func TestReadRequestBodyForRecord_Guards(t *testing.T) {
	if got, truncated, err := readRequestBodyForRecord(nil, 10); got != "" || truncated || err != nil {
		t.Fatalf("nil 请求应返回空: %q %v %v", got, truncated, err)
	}
	req := httptest.NewRequest("POST", "/x", nil)
	req.Body = nil
	if got, truncated, err := readRequestBodyForRecord(req, 10); got != "" || truncated || err != nil {
		t.Fatalf("nil body 应返回空: %q %v %v", got, truncated, err)
	}
	req2 := httptest.NewRequest("POST", "/x", errBody{})
	got, truncated, err := readRequestBodyForRecord(req2, 10)
	if err == nil || got != requestBodyReadFailed || truncated {
		t.Fatalf("读取失败应记为 %q 并返回错误，实际 %q %v %v", requestBodyReadFailed, got, truncated, err)
	}
	if req2.Body == http.NoBody {
		t.Fatal("读取失败不应替换为 NoBody")
	}
}

func TestRecordBodyHelpers_Edges(t *testing.T) {
	if got := normalizePath("."); got != "/" {
		t.Fatalf("normalizePath(.) = %q", got)
	}
	if got := normalizePath("/"); got != "/" {
		t.Fatalf("normalizePath(/) = %q", got)
	}

	empty := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	if body, truncated, err := readRequestBodyForRecord(empty, 0); err != nil || body != "" || truncated {
		t.Fatalf("maxSize=0 应跳过读取: %q %v %v", body, truncated, err)
	}
	empty = httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	if body, truncated, err := readRequestBodyForRecord(empty, 8); err != nil || body != "" || truncated {
		t.Fatalf("空正文应返回空: %q %v %v", body, truncated, err)
	}

	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	w := &bodyRecordWriter{ResponseWriter: c.Writer, maxSize: 1}
	w.capture([]byte("a"))
	w.capture([]byte("b"))
	if !w.truncated || w.body.Len() != 1 {
		t.Fatalf("写满后应截断: truncated=%v len=%d", w.truncated, w.body.Len())
	}
	w.capture([]byte("c"))
}
