// HTTP 访问记录中间件上下文传递的回归测试
//
// @author zwei
package recordhttp

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/httpguard"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/logger/httplog"
	"github.com/hwwadmin/yomi-boot/component/core/router"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/component/core/traceid/httptrace"
	"github.com/hwwadmin/yomi-boot/internal/httptestutil"
)

// ctxCaptureService 记录投递时收到的上下文状态
type ctxCaptureService struct {
	mu      sync.Mutex
	ctxErr  error
	traceID string
}

// Handle 记录 ctx 的取消状态与链路 ID
func (s *ctxCaptureService) Handle(ctx context.Context, _ *accesslog.Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ctxErr = ctx.Err()
	s.traceID = traceid.FromContext(ctx)
}

// TestMiddlewareHandleContextAlive 验证后置采集投递使用未被后续中间件取消的请求上下文
func TestMiddlewareHandleContextAlive(t *testing.T) {
	svc := &ctxCaptureService{}
	app := appctx.NewAppCtx("svc", "dev", "v1")
	engine := httptestutil.New()
	engine.Use(httptrace.Middleware())
	engine.Use(Middleware(svc, httprecord.Config{MiddlewareEnabled: true}, app, nil, nil))
	engine.Use(httpguard.Middleware(router.Config{Port: 8080, ReadTimeoutSeconds: 10, WriteTimeoutSeconds: 15}))
	engine.HandleFunc("GET /x", func(w http.ResponseWriter, req *http.Request) { _, _ = io.WriteString(w, "ok") })

	engine.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/x", nil))

	svc.mu.Lock()
	defer svc.mu.Unlock()
	if svc.ctxErr != nil {
		t.Fatalf("Handle 收到的 ctx 已结束: %v", svc.ctxErr)
	}
	if svc.traceID == "" {
		t.Fatal("Handle 收到的 ctx 缺少 traceparent")
	}
}

type testAuth struct{ token.TokenService }

func (testAuth) Validate(context.Context, string) (*token.TokenSession, error) {
	return &token.TokenSession{UserID: 482}, nil
}

type orderAPI struct{}

func (orderAPI) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, r.PathValue("id"))
	})
}

func TestRecordSeesAuthenticatedRouteWithoutMutatingCaller(t *testing.T) {
	svc := &recorderService{}
	h, err := router.NewRouter("/api", []router.Registrar{orderAPI{}}, []router.Middleware{
		Middleware(svc, httprecord.Config{MiddlewareEnabled: true, RecordResponseBody: true}, stubApp{}, nil, token.SessionIdentity),
		httplog.Middleware(logger.AccessConfig{}),
		httpguard.Middleware(router.Config{WriteTimeoutSeconds: 10}),
		token.Middleware(testAuth{}, token.Config{MiddlewareEnabled: true}),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/api/orders/36", nil)
	req.Header.Set("Authorization", "Bearer test")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	records := svc.snapshot()
	if len(records) != 1 || records[0].UserID != 482 || records[0].Route != "/api/orders/{id}" || records[0].Path != "/api/orders/36" || records[0].ResponseBody != "36" || out.Body.String() != "36" {
		t.Fatalf("records=%+v response=%s", records, out.Body)
	}
	if _, ok := token.SessionFromContext(req.Context()); ok || req.Context().Err() != nil {
		t.Fatal("caller inherited downstream context")
	}
}
