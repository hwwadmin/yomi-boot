package ginrecord

import (
	"errors"
	"io"
	"net/http/httptest"
	"testing"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/httprecord/internal/recordwire"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/logger/ginlog"
	"github.com/hwwadmin/yomi-boot/component/core/utils/utf8util"
)

type shortResponse struct{ *httptest.ResponseRecorder }

func (w shortResponse) Write(p []byte) (int, error) {
	n, _ := w.ResponseRecorder.Write(p[:min(5, len(p))])
	return n, io.ErrShortWrite
}

func (w shortResponse) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func TestShortWriteDoesNotRecordBusinessSuccess(t *testing.T) {
	for _, asString := range []bool{false, true} {
		svc := &recorderService{}
		g := newTestEngine(t, httprecord.Config{MiddlewareEnabled: true, RecordResponseBody: true}, svc, newTestMaskService(t))
		g.Use(ginlog.Middleware(logger.AccessConfig{RecordBody: true}))
		g.GET("/", func(c *gin.Context) {
			const body = `{"code":"OK","msg":"success"}`
			var n int
			var err error
			if asString {
				n, err = c.Writer.WriteString(body)
			} else {
				n, err = c.Writer.Write([]byte(body))
			}
			if n != 5 || !errors.Is(err, io.ErrShortWrite) {
				t.Errorf("底层写入结果被改变: n=%d err=%v", n, err)
			}
		})
		w := shortResponse{httptest.NewRecorder()}
		g.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		got := waitForRecords(t, svc, 1)[0]
		if !got.ResponseWriteFailed || got.ResponseBodyTruncated || got.ResponseBody != "" || got.BizCode != "" || got.BizMsg != "" {
			t.Errorf("短写不能算作完整响应或采集截断: %+v", got)
		}
		if replay := recordwire.ToRecord(recordwire.FromRecord(got)); replay == nil || !replay.ResponseWriteFailed {
			t.Errorf("队列消息未保留写入失败状态: %+v", replay)
		}
	}
}

func newTestBodyWriter(maxSize int) *bodyRecordWriter {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	return newBodyRecordWriter(c.Writer, maxSize)
}

func TestBodyRecordWriter_UTF8Boundary(t *testing.T) {
	w := newTestBodyWriter(5)
	payload := []byte("报错")
	if _, err := w.Write(payload); err != nil {
		t.Fatal(err)
	}
	if !w.truncated {
		t.Fatal("want truncated")
	}
	got := w.recordedBody()
	if !utf8.ValidString(got) {
		t.Fatalf("recorded body is not valid UTF-8: %q %x", got, got)
	}
	if got != "报" {
		t.Fatalf("got %q want 报", got)
	}
}

func TestBodyRecordWriter_SplitRuneThenTruncate(t *testing.T) {
	w := newTestBodyWriter(5)
	// 报=E6 8A A5，错=E9 94 99；第一次写满「报」+ 错的首字节，第二次再截断
	if _, err := w.Write([]byte("报\xE9")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("\x94\x99")); err != nil {
		t.Fatal(err)
	}
	if !w.truncated {
		t.Fatal("want truncated")
	}
	got := w.recordedBody()
	if !utf8.ValidString(got) {
		t.Fatalf("recorded body is not valid UTF-8: %x", got)
	}
	if got != "报" {
		t.Fatalf("got %q want 报", got)
	}
}

func TestBodyRecordWriter_Unlimited(t *testing.T) {
	w := newTestBodyWriter(utf8util.Unlimited)
	raw := []byte("有基于WebSocket的消息推送的API吗")
	if _, err := w.Write(raw); err != nil {
		t.Fatal(err)
	}
	if w.truncated {
		t.Fatal("unlimited should not truncate")
	}
	if got := w.recordedBody(); got != string(raw) {
		t.Fatalf("got %q want %q", got, raw)
	}
}

func TestBodyRecordWriter_ClientStillReceivesFullBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	w := newBodyRecordWriter(c.Writer, 3)
	payload := []byte("你好")
	n, err := w.Write(payload)
	if err != nil {
		t.Fatal(err)
	}
	if n != len(payload) {
		t.Fatalf("Write n=%d want %d", n, len(payload))
	}
	if rec.Body.String() != "你好" {
		t.Fatalf("client got %q want 你好", rec.Body.String())
	}
	if got := w.recordedBody(); got != "你" {
		t.Fatalf("record got %q want 你", got)
	}
}
