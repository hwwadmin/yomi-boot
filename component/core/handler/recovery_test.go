package handler_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

func TestRecovery_PanicUsesFailureEnvelope(t *testing.T) {
	engine := httptestutil.New()
	engine.Use(handler.Recovery())
	engine.HandleFunc("GET /panic", func(w http.ResponseWriter, req *http.Request) {
		panic("secret-panic-detail")
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/panic", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("期望 HTTP 200，实际 %d body=%s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, `"code":"INTERNAL_ERROR"`) || !strings.Contains(body, `"msg":"INTERNAL_ERROR"`) || !strings.Contains(body, `"timestamp"`) {
		t.Fatalf("期望统一失败信封，实际 body=%s", body)
	}
	if strings.Contains(body, "secret-panic-detail") {
		t.Fatalf("panic 原文不应出现在响应中: %s", body)
	}
}

func TestRecovery_SkipsWhenResponseWritten(t *testing.T) {
	engine := httptestutil.New()
	engine.Use(handler.Recovery())
	engine.HandleFunc("GET /partial", func(w http.ResponseWriter, req *http.Request) {
		httputil.JSON(w, http.StatusOK, map[string]any{"code": "OK", "msg": "success"})
		panic("secret-panic-detail")
	})

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/partial", nil))

	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("期望 HTTP 200，实际 %d body=%s", rec.Code, body)
	}
	if !strings.Contains(body, `"code":"OK"`) || strings.Contains(body, "INTERNAL_ERROR") || strings.Contains(body, "secret-panic-detail") {
		t.Fatalf("已写出的响应不应再被失败信封覆盖: %s", body)
	}
}
