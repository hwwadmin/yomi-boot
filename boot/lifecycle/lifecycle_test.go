package lifecycle

import (
	"context"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

func TestBusinessOnlyAfterAllReadyHooks(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail bool
	}{{"success", false}, {"failure", true}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			var calls atomic.Int32
			addr := make(chan string, 1)
			server := &http.Server{
				Addr: "127.0.0.1:0",
				BaseContext: func(l net.Listener) context.Context {
					addr <- l.Addr().String()
					return context.Background()
				},
				Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					calls.Add(1)
					w.WriteHeader(http.StatusCreated)
				}),
			}
			release := make(chan struct{})
			readyErr := errors.New("ready failed")
			app := &App{HTTPServer: server, OnReady: []Hook{
				func(context.Context) error { return nil },
				func(ctx context.Context) error {
					select {
					case <-release:
						if tc.fail {
							return readyErr
						}
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}}
			done := make(chan error, 1)
			go func() { done <- RunContext(ctx, func(context.Context) *App { return app }) }()
			var url string
			select {
			case host := <-addr:
				url = "http://" + host + "/business"
			case err := <-done:
				t.Fatalf("服务提前退出: %v", err)
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			client := &http.Client{Timeout: time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			status := func() int {
				resp, err := client.Get(url)
				if err != nil {
					t.Fatal(err)
				}
				_ = resp.Body.Close()
				return resp.StatusCode
			}
			if got := status(); got != http.StatusServiceUnavailable || calls.Load() != 0 {
				t.Fatalf("就绪前状态=%d，业务调用=%d", got, calls.Load())
			}
			close(release)
			if tc.fail {
				if err := <-done; !errors.Is(err, readyErr) || calls.Load() != 0 {
					t.Fatalf("启动失败: calls=%d err=%v", calls.Load(), err)
				}
				return
			}
			got := status()
			for got == http.StatusServiceUnavailable {
				if ctx.Err() != nil {
					t.Fatal(ctx.Err())
				}
				time.Sleep(time.Millisecond)
				got = status()
			}
			cancel()
			if err := <-done; err != nil || got != http.StatusCreated || calls.Load() != 1 {
				t.Fatalf("就绪后: status=%d calls=%d err=%v", got, calls.Load(), err)
			}
		})
	}
}

func TestDrainErrorsSurviveShutdownAndRelease(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	first, second, release := errors.New("first"), errors.New("second"), errors.New("release")
	app := &App{
		HTTPServer: &http.Server{Addr: "127.0.0.1:0"},
		OnReady:    []Hook{func(context.Context) error { cancel(); return nil }},
		OnDraining: []Hook{func(context.Context) error { return first }, func(context.Context) error { return second }},
		Release:    func(context.Context) error { return release },
	}
	err := RunContext(ctx, func(context.Context) *App { return app })
	for _, want := range []error{first, second, release} {
		if !errors.Is(err, want) {
			t.Fatalf("返回错误缺少 %v: %v", want, err)
		}
	}
}

// TestRunContextPhases 验证 Start → Ready → Drain → Release 的阶段顺序
func TestRunContextPhases(t *testing.T) {
	var events []string
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := &App{
		Name:       "test",
		HTTPServer: &http.Server{Addr: "127.0.0.1:0", Handler: http.NewServeMux()},
		OnReady: []Hook{
			func(context.Context) error {
				events = append(events, "ready")
				cancel()
				return nil
			},
		},
		OnDraining: []Hook{
			func(context.Context) error {
				events = append(events, "drain-1")
				return nil
			},
			func(context.Context) error {
				events = append(events, "drain-2")
				return nil
			},
		},
		StopTimeout: time.Second,
		Release: func(context.Context) error {
			events = append(events, "release")
			return nil
		},
	}

	if err := RunContext(ctx, func(context.Context) *App { return app }); err != nil {
		t.Fatalf("RunContext 返回错误: %v", err)
	}

	want := []string{"ready", "drain-2", "drain-1", "release"}
	if !slices.Equal(events, want) {
		t.Fatalf("阶段顺序 = %v, want %v", events, want)
	}
}

// TestRunContextReadyFailure 验证 Ready 失败时仍执行 Drain 与 Release
func TestRunContextReadyFailure(t *testing.T) {
	var events []string
	app := &App{
		Name:       "test",
		HTTPServer: &http.Server{Addr: "127.0.0.1:0", Handler: http.NewServeMux()},
		OnReady: []Hook{
			func(context.Context) error {
				events = append(events, "ready")
				return errors.New("ready failed")
			},
		},
		OnDraining: []Hook{
			func(context.Context) error {
				events = append(events, "drain")
				return nil
			},
		},
		StopTimeout: time.Second,
		Release: func(context.Context) error {
			events = append(events, "release")
			return nil
		},
	}

	if err := RunContext(context.Background(), func(context.Context) *App { return app }); err == nil {
		t.Fatal("Ready 失败时 RunContext 应返回错误")
	}

	want := []string{"ready", "drain", "release"}
	if !slices.Equal(events, want) {
		t.Fatalf("阶段顺序 = %v, want %v", events, want)
	}
}

// TestRunContextBindFailure 验证监听失败时执行 Release
func TestRunContextBindFailure(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	defer func() { _ = listener.Close() }()

	released := false
	app := &App{
		Name:       "test",
		HTTPServer: &http.Server{Addr: listener.Addr().String(), Handler: http.NewServeMux()},
		Release: func(context.Context) error {
			released = true
			return nil
		},
	}

	if err := RunContext(context.Background(), func(context.Context) *App { return app }); err == nil {
		t.Fatal("端口被占用时 RunContext 应返回错误")
	}
	if !released {
		t.Fatal("监听失败后 Release 未执行")
	}
}

// TestRunContextNilApp 验证 factory 返回 nil 时返回错误
func TestRunContextNilApp(t *testing.T) {
	if err := RunContext(context.Background(), func(context.Context) *App { return nil }); err == nil {
		t.Fatal("App 为 nil 时应返回错误")
	}
}

// TestRunContextReleaseError 验证 Release 错误会从 RunContext 返回
func TestRunContextReleaseError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	app := &App{
		Name:       "test",
		HTTPServer: &http.Server{Addr: "127.0.0.1:0", Handler: http.NewServeMux()},
		OnReady: []Hook{
			func(context.Context) error {
				cancel()
				return nil
			},
		},
		StopTimeout: time.Second,
		Release: func(context.Context) error {
			return errors.New("release failed")
		},
	}

	err := RunContext(ctx, func(context.Context) *App { return app })
	if err == nil || !strings.Contains(err.Error(), "release failed") {
		t.Fatalf("RunContext 应返回 Release 错误，实际 %v", err)
	}
}

// TestRunContextFactoryReceivesContext 验证 factory 收到调用方 ctx
func TestRunContextFactoryReceivesContext(t *testing.T) {
	type ctxKey struct{}

	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), ctxKey{}, "value"))
	defer cancel()

	app := &App{
		Name:       "test",
		HTTPServer: &http.Server{Addr: "127.0.0.1:0", Handler: http.NewServeMux()},
		OnReady: []Hook{
			func(context.Context) error {
				cancel()
				return nil
			},
		},
		StopTimeout: time.Second,
		Release: func(context.Context) error {
			return nil
		},
	}

	var got string
	err := RunContext(ctx, func(factoryCtx context.Context) *App {
		got, _ = factoryCtx.Value(ctxKey{}).(string)
		return app
	})
	if err != nil {
		t.Fatalf("RunContext 返回错误: %v", err)
	}
	if got != "value" {
		t.Fatalf("factory ctx value = %q, want %q", got, "value")
	}
}

// TestRunContextCanceledBeforeFactory 验证 ctx 已取消时不构建 App
func TestRunContextCanceledBeforeFactory(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	called := false
	if err := RunContext(ctx, func(context.Context) *App {
		called = true
		return nil
	}); err != nil {
		t.Fatalf("RunContext 返回错误: %v", err)
	}
	if called {
		t.Fatal("ctx 已取消时不应调用 factory")
	}
}

func TestRunContextReleasePanicPreservesDrainError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	drainErr := errors.New("drain fault")
	calls := 0
	app := &App{
		HTTPServer: &http.Server{Addr: "127.0.0.1:0"},
		OnReady:    []Hook{func(context.Context) error { cancel(); return nil }},
		OnDraining: []Hook{func(context.Context) error { return drainErr }},
		Release:    func(context.Context) error { calls++; panic("release fault") },
	}
	err := RunContext(ctx, func(context.Context) *App { return app })
	if calls != 1 || !errors.Is(err, drainErr) || !strings.Contains(err.Error(), "release fault") {
		t.Fatalf("释放次数或聚合错误不符: calls=%d err=%v", calls, err)
	}
}

func TestReadyCancellationSkipsLaterHooksAndDrains(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var steps []string
	step := func(name string) Hook {
		return func(context.Context) error { steps = append(steps, name); return nil }
	}
	app := &App{
		HTTPServer: &http.Server{Addr: "127.0.0.1:0"},
		OnReady: []Hook{
			func(context.Context) error { steps = append(steps, "cancel"); cancel(); return nil },
			step("should-not-run"),
		},
		OnDraining: []Hook{step("drain")}, Release: step("release"),
	}
	if err := RunContext(ctx, func(context.Context) *App { return app }); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(steps, []string{"cancel", "drain", "release"}) {
		t.Fatalf("取消后的生命周期顺序错误: %v", steps)
	}
}

func TestDrainingRejectsNewRequestsBeforeHooksFinish(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	addr := make(chan string, 1)
	draining, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	server := &http.Server{
		Addr:        "127.0.0.1:0",
		BaseContext: func(l net.Listener) context.Context { addr <- l.Addr().String(); return context.Background() },
		Handler:     http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls.Add(1); w.WriteHeader(http.StatusNoContent) }),
	}
	app := &App{HTTPServer: server, StopTimeout: 3 * time.Second, OnDraining: []Hook{func(stop context.Context) error {
		close(draining)
		select {
		case <-finish:
			return nil
		case <-stop.Done():
			return stop.Err()
		}
	}}}
	done := make(chan error, 1)
	go func() { done <- RunContext(ctx, func(context.Context) *App { return app }) }()
	var url string
	select {
	case host := <-addr:
		url = "http://" + host + "/business"
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	client := &http.Client{Timeout: time.Second}
	defer client.CloseIdleConnections()
	get := func() int {
		t.Helper()
		resp, err := client.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	for get() == http.StatusServiceUnavailable {
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-draining:
	case err := <-done:
		t.Fatalf("排空阶段提前结束: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("未进入排空阶段")
	}
	status := get()
	close(finish)
	if err := <-done; err != nil || status != http.StatusServiceUnavailable || calls.Load() != 1 {
		t.Fatalf("排空时仍接单: status=%d calls=%d err=%v", status, calls.Load(), err)
	}
}
