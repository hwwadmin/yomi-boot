package httplog

import (
	"bytes"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

type errReadCloser struct{}

func (errReadCloser) Read([]byte) (int, error) { return 0, errors.New("read") }

func (errReadCloser) Close() error { return nil }

type partialRequest struct {
	closed bool
}

func (*partialRequest) Read(p []byte) (int, error) {
	return copy(p, "abc"), io.ErrUnexpectedEOF
}

func (b *partialRequest) Close() error {
	b.closed = true
	return nil
}

func TestAccessCapturePreservesReadFailure(t *testing.T) {
	original := &partialRequest{}
	req := httptest.NewRequest(http.MethodPost, "/", original)
	captured := captureRequestBody(req, logger.AccessConfig{RecordBody: true}, nil)
	if !original.closed || captured.OmittedReason != omitCaptureFailed || captured.Value != "" {
		t.Fatalf("失败时应关闭原始流且不采集残片: closed=%t capture=%+v", original.closed, captured)
	}
	// 下游小块读取时，所有已读字节都必须在原错误之前交付。
	p := make([]byte, 1)
	if n, err := req.Body.Read(p); n != 1 || err != nil || string(p) != "a" {
		t.Fatalf("前缀: %q n=%d err=%v", p, n, err)
	}
	if rest, err := io.ReadAll(req.Body); string(rest) != "bc" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("尾部: %q err=%v", rest, err)
	}
	empty := httptest.NewRequest(http.MethodPost, "/", errReadCloser{})
	captureRequestBody(empty, logger.AccessConfig{RecordBody: true}, nil)
	if _, err := io.ReadAll(empty.Body); err == nil || err.Error() != "read" {
		t.Fatalf("读取零字节时也应保留错误: %v", err)
	}
}

func TestCaptureRequestBody_EmptyAndImage(t *testing.T) {
	empty := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(""))
	empty.Header.Set("Content-Type", "application/json")
	got := captureRequestBody(empty, logger.AccessConfig{RecordBody: true, MaxBodyBytes: 64}, nil)
	if got.OmittedReason != "" || got.Value != "" {
		t.Fatalf("空正文应直接返回: %+v", got)
	}

	image := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("png"))
	image.Header.Set("Content-Type", "image/png")
	got = captureRequestBody(image, logger.AccessConfig{RecordBody: true, MaxBodyBytes: 64}, nil)
	if got.OmittedReason != omitImageContent {
		t.Fatalf("图片正文应省略: %+v", got)
	}
}

// buildMultipartBody 构造含文件分片与普通文本字段的 multipart/form-data 请求体
func buildMultipartBody(t *testing.T) (*bytes.Buffer, string) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "a.png")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte("png-bytes")); err != nil {
		t.Fatal(err)
	}
	if err := mw.WriteField("note", "hello"); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf, mw.FormDataContentType()
}

// TestCaptureRequestBody_MultipartOmitted 验证 multipart/form-data 正文按 file_upload 省略
func TestCaptureRequestBody_MultipartOmitted(t *testing.T) {
	buf, contentType := buildMultipartBody(t)
	req := httptest.NewRequest(http.MethodPost, "/upload", buf)
	req.Header.Set("Content-Type", contentType)
	got := captureRequestBody(req, logger.AccessConfig{RecordBody: true, MaxBodyBytes: 64}, nil)
	if got.OmittedReason != omitFileUpload {
		t.Fatalf("multipart 正文应按 file_upload 省略: %+v", got)
	}
	if got.Value != "" {
		t.Fatalf("multipart 正文不应记录: %+v", got)
	}
	if got.ContentType != contentType {
		t.Fatalf("应保留 Content-Type: %+v", got)
	}
	if got.Bytes <= 0 {
		t.Fatalf("应保留原始字节数: %+v", got)
	}
}

// TestAccessMiddleware_MultipartBodyOmitted 端到端验证中间件对 multipart 请求
// 只落 file_upload 省略原因，不落正文；且正文未被消费，handler 仍能正常解析表单
func TestAccessMiddleware_MultipartBodyOmitted(t *testing.T) {
	dir := t.TempDir()
	closeFn, err := logger.InitLogger("test-svc", "test", logger.Config{
		Dir:      dir,
		Level:    "info",
		Rotation: testRotation(),
	}, nil)
	if err != nil {
		t.Fatalf("logger.InitLogger: %v", err)
	}
	defer func() { _ = closeFn() }()

	buf, contentType := buildMultipartBody(t)

	router := httptestutil.New()
	router.Use(Middleware(logger.AccessConfig{RecordBody: true, MaxBodyBytes: 1024}))
	router.HandleFunc("POST /upload", func(w http.ResponseWriter, req *http.Request) {
		if note := req.FormValue("note"); note != "hello" {
			t.Errorf("普通字段应可正常解析: %q", note)
		}
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequest(http.MethodPost, "/upload", buf)
	req.Header.Set("Content-Type", contentType)
	router.ServeHTTP(httptest.NewRecorder(), req)

	_ = logger.Sync()
	accessPath := filepath.Join(dir, "access", "access.log")
	assertFileContains(t, accessPath, `"body_omitted_reason":"file_upload"`)
	assertFileNotContains(t, accessPath, "png-bytes")
	assertFileNotContains(t, accessPath, "hello")
}

func TestAccessBodyWriter_SecondWriteTruncates(t *testing.T) {
	w := &accessBodyWriter{enabled: true, maxSize: 1}
	w.capture([]byte("ab"))
	w.capture([]byte("c"))
	if !w.truncated || w.body.Len() != 1 {
		t.Fatalf("超出上限后应截断: truncated=%v len=%d", w.truncated, w.body.Len())
	}
}

type failingResponseWriter struct{ http.ResponseWriter }

func (w failingResponseWriter) Write(p []byte) (int, error) {
	n, _ := w.ResponseWriter.Write(p[:2])
	return n, io.ErrShortWrite
}

func (w failingResponseWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func TestAccessCaptureDiscardsPartialResponse(t *testing.T) {
	for _, asString := range []bool{false, true} {
		rec := httptest.NewRecorder()
		w := newAccessBodyWriter(rec, 128, true)
		if _, err := w.Write([]byte(`{"code":"OK"}`)); err != nil {
			t.Fatal(err)
		}
		// 已写完一个合法 JSON 后再发生短写，也不能将先前的前缀当作完整正文。
		w.ResponseWriter = failingResponseWriter{rec}
		var err error
		if asString {
			_, err = w.WriteString("tail")
		} else {
			_, err = w.Write([]byte("tail"))
		}
		got := w.captureResult(logger.AccessConfig{RecordBody: true}, nil, "application/json")
		if !errors.Is(err, io.ErrShortWrite) || got.Value != "" || got.OmittedReason != omitWriteFailed || got.Bytes != 15 {
			t.Fatalf("短写结果=%+v err=%v", got, err)
		}
	}
}

func TestAccessCapture_MiddlewareAndBody(t *testing.T) {
	if captureRequestBody(nil, logger.AccessConfig{RecordBody: true}, nil).OmittedReason != "" {
		t.Fatal("nil 请求应返回空采集结果")
	}
	imageReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("png"))
	imageReq.Header.Set("Content-Type", "image/png")
	if captureRequestBody(imageReq, logger.AccessConfig{RecordBody: true}, nil).OmittedReason != omitImageContent {
		t.Fatal("图片正文应省略")
	}
	pdfReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("pdf"))
	pdfReq.Header.Set("Content-Type", "application/pdf")
	if captureRequestBody(pdfReq, logger.AccessConfig{RecordBody: true}, nil).OmittedReason != omitBinaryContent {
		t.Fatal("二进制正文应省略")
	}
	emptyBody := httptest.NewRequest(http.MethodPost, "/", nil)
	emptyBody.Header.Set("Content-Type", "application/json")
	emptyBody.Body = nil
	if captureRequestBody(emptyBody, logger.AccessConfig{RecordBody: true}, nil).OmittedReason != "" {
		t.Fatal("空 body 应直接返回")
	}
	failReq := httptest.NewRequest(http.MethodPost, "/", errReadCloser{})
	failReq.Header.Set("Content-Type", "text/plain")
	if captureRequestBody(failReq, logger.AccessConfig{RecordBody: true, MaxBodyBytes: 0}, nil).OmittedReason != omitCaptureFailed {
		t.Fatal("读取失败应标记采集失败")
	}
	zeroLen := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("ab"))
	zeroLen.ContentLength = 0
	zeroLen.Header.Set("Content-Type", "text/plain")
	got := captureRequestBody(zeroLen, logger.AccessConfig{RecordBody: true, MaxBodyBytes: 8}, nil)
	if got.Value != "ab" || got.Bytes != 2 {
		t.Fatalf("零 Content-Length 应回填字节数: %+v", got)
	}
	headers := http.Header{"X-Empty": {}, "X-Long": {string(bytes.Repeat([]byte("a"), 20))}}
	collected := collectHeaders(headers, logger.AccessConfig{MaxFieldBytes: 4}, nil)
	if _, ok := collected["x-empty"]; ok || collected["x-long"] == "" {
		t.Fatalf("header 采集结果 = %v", collected)
	}

	recorder := httptest.NewRecorder()
	engine := httptestutil.New()
	engine.HandleFunc("GET /body", func(w http.ResponseWriter, req *http.Request) {
		writer := newAccessBodyWriter(w, 4, true)
		if _, err := writer.WriteString("hello"); err != nil {
			t.Fatal(err)
		}
		writer.capture([]byte("more"))
		image := writer.captureResult(logger.AccessConfig{RecordBody: true}, nil, "image/png")
		if image.OmittedReason != omitImageContent {
			t.Fatal("响应图片应省略")
		}
		disabled := writer.captureResult(logger.AccessConfig{}, nil, "text/plain")
		if disabled.OmittedReason != omitAccessBodyDisabled {
			t.Fatal("关闭正文时应给出原因")
		}
	})
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/body", nil))

	if requestContext(nil) == nil || normalizePath("  ") != "/" || normalizePath("health") != "/health" {
		t.Fatal("路径和空上下文归一化不正确")
	}
	if !shouldKeepAccess(500, 0) || !shouldSample(0) {
		t.Fatal("错误状态和零采样率应保留日志")
	}

	router := httptestutil.New()
	disabledAccess := false
	router.Use(Middleware(logger.AccessConfig{Enabled: &disabledAccess}))
	router.HandleFunc("GET /off", func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(http.StatusNoContent) })
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/off", nil))

	sampled := httptestutil.New()
	sampled.Use(Middleware(logger.AccessConfig{
		RecordBody:   false,
		SkipPaths:    []string{"/skip"},
		MaxBodyBytes: 32,
	}))
	sampled.HandleFunc("GET /skip", func(w http.ResponseWriter, req *http.Request) { w.WriteHeader(http.StatusOK) })
	sampled.HandleFunc("GET /live", func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = io.WriteString(w, "ok")
	})
	skipReq := httptest.NewRequest(http.MethodGet, "/skip", nil)
	sampled.ServeHTTP(httptest.NewRecorder(), skipReq)
	liveReq := httptest.NewRequest(http.MethodGet, "/live?q=1", nil)
	liveReq.Header.Set("User-Agent", "test-agent")
	sampled.ServeHTTP(httptest.NewRecorder(), liveReq)
}
