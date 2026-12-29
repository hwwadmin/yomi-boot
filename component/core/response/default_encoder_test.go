package response

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/shared/dto"
)

// newTestContext 构造测试用 gin 上下文
func newTestContext(rec *httptest.ResponseRecorder) *gin.Context {
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
	return c
}

func TestDefaultEncoderMarshalFailure(t *testing.T) {
	enc := DefaultEncoder{}
	for _, prefix := range []string{"", "already written"} {
		w := httptest.NewRecorder()
		c := newTestContext(w)
		if prefix != "" {
			if _, err := c.Writer.WriteString(prefix); err != nil {
				t.Fatal(err)
			}
		}
		enc.EncodeSuccess(c, math.NaN())
		if !c.IsAborted() || c.Errors.Last() == nil {
			t.Fatal("编码失败应保留错误并终止后续处理")
		}
		if prefix != "" {
			if w.Body.String() != prefix {
				t.Fatalf("已写出的响应不可再追加失败信封: %s", w.Body)
			}
			continue
		}
		body, ok := enc.Parse(w.Body.Bytes())
		if !ok || w.Code != http.StatusOK || body.Code != "INTERNAL_ERROR" || strings.Contains(w.Body.String(), "NaN") {
			t.Fatalf("应写出统一失败响应: %d %s", w.Code, w.Body)
		}
	}
}

// TestDefaultEncoder_SuccessAndFailure 验证成功与失败响应编码
func TestDefaultEncoder_SuccessAndFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	(DefaultEncoder{}).EncodeSuccess(newTestContext(rec), map[string]string{"id": "1"})
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"OK"`) || !strings.Contains(body, `"msg":"success"`) {
		t.Fatalf("成功响应: %s", body)
	}

	rec2 := httptest.NewRecorder()
	(DefaultEncoder{}).EncodeFailure(newTestContext(rec2), errors.New("TOKEN_REQUIRED"))
	if !strings.Contains(rec2.Body.String(), `"code":"TOKEN_REQUIRED"`) {
		t.Fatalf("失败响应: %s", rec2.Body.String())
	}
}

func TestDefaultEncoder_ParseRejects(t *testing.T) {
	var enc DefaultEncoder
	if _, ok := enc.Parse([]byte("{")); ok {
		t.Fatal("非法 JSON 应无法识别")
	}
	if _, ok := enc.Parse([]byte(`{"timestamp":1}`)); ok {
		t.Fatal("空 code 与 msg 应无法识别")
	}
}

func TestWireFromErr_NilAndBiz(t *testing.T) {
	code, msg := wireFromErr(nil)
	if code != "INTERNAL_ERROR" || msg != "INTERNAL_ERROR" {
		t.Fatalf("nil error: %s %s", code, msg)
	}
	code, msg = wireFromErr(errors.NewBiz("BIZ_CODE", "业务失败"))
	if code != "BIZ_CODE" || msg != "业务失败" {
		t.Fatalf("biz error: %s %s", code, msg)
	}
}

// TestDefaultEncoder_PageUnderData 验证分页载荷整体落在 data 下，顶层不出现 total
func TestDefaultEncoder_PageUnderData(t *testing.T) {
	gin.SetMode(gin.TestMode)

	rec := httptest.NewRecorder()
	(DefaultEncoder{}).EncodeSuccess(newTestContext(rec), dto.NewPageOutput([]string{"a"}, 1))

	var body map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if _, ok := body["total"]; ok {
		t.Fatalf("顶层不应出现 total: %s", rec.Body.String())
	}

	var page dto.PageOutput[string]
	if err := json.Unmarshal(body["data"], &page); err != nil {
		t.Fatalf("unmarshal data: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0] != "a" || page.Total != 1 {
		t.Fatalf("data 应为 {items,total}: %s", body["data"])
	}

	parsed, ok := (DefaultEncoder{}).Parse(rec.Body.Bytes())
	if !ok || !(DefaultEncoder{}).IsSuccess(parsed.Code) {
		t.Fatalf("Parse 应识别本实现写出的 body: %+v ok=%v", parsed, ok)
	}
}
