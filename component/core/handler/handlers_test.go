package handler_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

type nameInput struct {
	Name string `json:"name"`
}

type validatedInput struct {
	Amount int `json:"amount"`
}

func (in *validatedInput) Validate() error {
	if in.Amount <= 0 {
		return errors.New("private validation detail")
	}
	return nil
}

func TestBindJSONValidatesBeforeBusinessLogic(t *testing.T) {
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{`{"amount":-1}`, false},
		{`{"amount":1}`, true},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		called := false
		handler.BindAndHandleVoid(w, req, func(context.Context, *validatedInput) error {
			called = true
			return nil
		})
		if called != tc.valid || strings.Contains(w.Body.String(), "private validation detail") {
			t.Fatalf("body=%s called=%v response=%s", tc.body, called, w.Body)
		}
		if !tc.valid && !strings.Contains(w.Body.String(), "INVALID_BODY") {
			t.Fatalf("invalid response: %s", w.Body)
		}
	}
}

func TestBindJSONRequiresSingleDocument(t *testing.T) {
	type input struct {
		Name string `json:"name" binding:"required"`
	}
	const good = `{"name":"ok"}`
	for _, tc := range []struct {
		body  string
		limit int64
		code  string
	}{
		{good + " \n\t", 0, "OK"},
		{good + good, 0, "INVALID_BODY"},
		{good + ",", 0, "INVALID_BODY"},
		{good + " null", 0, "INVALID_BODY"},
		{"{}", 0, "INVALID_BODY"},
		{good + " ", int64(len(good)), "REQUEST_BODY_TOO_LARGE"},
	} {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
		if tc.limit > 0 {
			req.Body = http.MaxBytesReader(w, req.Body, tc.limit)
		}
		called := false
		handler.BindAndHandleVoid(w, req, func(context.Context, *input) error {
			called = true
			return nil
		})
		resp, ok := response.DefaultEncoder{}.Parse(w.Body.Bytes())
		if !ok || resp.Code != tc.code || called != (tc.code == "OK") {
			t.Errorf("body=%q limit=%d: called=%t response=%s", tc.body, tc.limit, called, w.Body)
		}
	}
}

func TestHandlersAndHealth(t *testing.T) {
	engine := httptestutil.New()
	engine.HandleFunc("GET /ok", func(w http.ResponseWriter, req *http.Request) {
		handler.Handle(w, req, func(context.Context) (string, error) {
			return "pong", nil
		})
	})
	engine.HandleFunc("GET /fail", func(w http.ResponseWriter, req *http.Request) {
		handler.HandleVoid(w, req, func(context.Context) error {
			return errors.New("nope")
		})
	})
	engine.HandleFunc("GET /fail-data", func(w http.ResponseWriter, req *http.Request) {
		handler.Handle(w, req, func(context.Context) (string, error) {
			return "", errors.New("nope")
		})
	})
	engine.HandleFunc("POST /bind", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandle(w, req, func(_ context.Context, in *nameInput) (string, error) {
			return in.Name, nil
		})
	})
	engine.HandleFunc("POST /bind-void", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandleVoid(w, req, func(_ context.Context, in *nameInput) error {
			if in.Name == "" {
				return errors.New("empty")
			}
			return nil
		})
	})
	engine.HandleFunc("POST /bind-req", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandleWithRequest(w, req, func(_ context.Context, req *http.Request, in *nameInput) (string, error) {
			return req.Method + ":" + in.Name, nil
		})
	})
	engine.HandleFunc("POST /bad-void", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandleVoid(w, req, func(context.Context, *nameInput) error {
			return nil
		})
	})
	engine.HandleFunc("POST /bad-req", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandleWithRequest(w, req, func(context.Context, *http.Request, *nameInput) (string, error) {
			return "", nil
		})
	})
	engine.HandleFunc("POST /bad", func(w http.ResponseWriter, req *http.Request) {
		handler.BindAndHandle(w, req, func(context.Context, *nameInput) (string, error) {
			return "", nil
		})
	})
	engine.HandleFunc("GET /write", func(w http.ResponseWriter, req *http.Request) {
		handler.WriteSuccess(w, req, "ok")
	})
	engine.HandleFunc("GET /write-fail", func(w http.ResponseWriter, req *http.Request) {
		handler.WriteFailure(w, req, errors.New("fail"))
	})

	app := appctx.NewAppCtx("yomi", "test", "1")
	handler.NewHealthHandler(" /live ", "", nil).Routes(engine.ServeMux)
	handler.NewHealthHandler("", " /ready ", app).Routes(engine.ServeMux)
	handler.NewHealthHandler(" ", " ", nil).Routes(engine.ServeMux)

	if err := handler.JSONBindError(&http.MaxBytesError{Limit: 8}); err == nil {
		t.Fatal("超限绑定错误不应为空")
	}

	get := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec
	}
	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		engine.ServeHTTP(rec, req)
		return rec
	}

	if rec := get("/ok"); !strings.Contains(rec.Body.String(), "pong") {
		t.Fatalf("Handle 响应 %s", rec.Body.String())
	}
	if rec := get("/fail"); !strings.Contains(rec.Body.String(), "nope") && rec.Body.Len() == 0 {
		t.Fatal("HandleVoid 失败应写出响应")
	}
	if rec := get("/fail-data"); rec.Body.Len() == 0 {
		t.Fatal("Handle 失败应写出响应")
	}
	if rec := post("/bind", `{"name":"ada"}`); !strings.Contains(rec.Body.String(), "ada") {
		t.Fatalf("BindAndHandle 响应 %s", rec.Body.String())
	}
	if rec := post("/bind-void", `{"name":"ada"}`); rec.Code == 0 {
		t.Fatal("BindAndHandleVoid 应写出响应")
	}
	if rec := post("/bind-void", `{"name":""}`); rec.Body.Len() == 0 {
		t.Fatal("BindAndHandleVoid 失败应写出响应")
	}
	if rec := post("/bind-req", `{"name":"ada"}`); !strings.Contains(rec.Body.String(), "POST:ada") {
		t.Fatalf("BindAndHandleWithRequest 响应 %s", rec.Body.String())
	}
	if rec := post("/bad", `{`); rec.Body.Len() == 0 {
		t.Fatal("非法 JSON 应写出绑定错误")
	}
	if rec := post("/bad-void", `{`); rec.Body.Len() == 0 {
		t.Fatal("BindAndHandleVoid 非法 JSON 应写出绑定错误")
	}
	if rec := post("/bad-req", `{`); rec.Body.Len() == 0 {
		t.Fatal("BindAndHandleWithRequest 非法 JSON 应写出绑定错误")
	}
	if rec := get("/write"); !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("WriteSuccess 响应 %s", rec.Body.String())
	}
	if rec := get("/write-fail"); rec.Body.Len() == 0 {
		t.Fatal("WriteFailure 应写出响应")
	}
	if rec := get("/live"); !strings.Contains(rec.Body.String(), `"status":"ok"`) {
		t.Fatalf("consul 探针 %s", rec.Body.String())
	}
	if rec := get("/ready"); !strings.Contains(rec.Body.String(), "yomi") {
		t.Fatalf("运维探针 %s", rec.Body.String())
	}
}
