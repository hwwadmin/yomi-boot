package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
)

type testUnit struct {
	init  func() error
	start func(plugin.Tasks) error
	check func(context.Context) error
	drain func() error
	close func() error
}

func (u *testUnit) Init(context.Context, plugin.Scope) error {
	if u.init != nil {
		return u.init()
	}
	return nil
}

func (u *testUnit) Start(_ context.Context, g plugin.Tasks) error {
	if u.start != nil {
		return u.start(g)
	}
	return nil
}

func (u *testUnit) Check(ctx context.Context) error {
	if u.check != nil {
		return u.check(ctx)
	}
	return nil
}

func (u *testUnit) Drain(context.Context) error {
	if u.drain != nil {
		return u.drain()
	}
	return nil
}

func (u *testUnit) Close(context.Context) error {
	if u.close != nil {
		return u.close()
	}
	return nil
}

func unit(id string, u plugin.Unit, after ...string) plugin.Definition {
	return plugin.Fixed(id, plugin.Spec{Mode: plugin.ModeEnabled, Advanced: plugin.AdvancedOptions{After: after}, New: func() plugin.Unit { return u }})
}

func workerUnit(id string, u plugin.Unit, after ...string) plugin.Definition {
	return plugin.Fixed(id, plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Advanced: plugin.AdvancedOptions{After: after}, New: func() plugin.Unit { return u }})
}

func closeBefore(d plugin.Definition, id string) plugin.Definition {
	spec, _ := d.Select(nil)
	spec.Advanced.CloseBefore = []string{id}
	return plugin.Fixed(d.ID, spec)
}

func build(t *testing.T, o Options, defs ...plugin.Definition) *Runtime {
	t.Helper()
	b := New(o)
	if err := b.Use(defs...); err != nil {
		t.Fatal(err)
	}
	r, err := b.Build(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func wait(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("timeout")
	}
}

func TestMaintenanceTaskIsNotAnEntry(t *testing.T) {
	var constructed bool
	maintenance := plugin.Fixed("writer", plugin.Spec{Mode: plugin.ModeEnabled, New: func() plugin.Unit {
		constructed = true
		return &testUnit{start: func(g plugin.Tasks) error {
			return g.Serve("flush", func(w plugin.Work) error { <-w.Intake.Done(); return nil })
		}}
	}})
	r := build(t, Options{}, maintenance)
	if err := r.Run(t.Context()); !errors.Is(err, ErrConfig) || !errors.Is(r.Wait(t.Context()), ErrConfig) {
		t.Fatalf("missing entry not rejected: %v", err)
	}
	s := r.Snapshot()
	if constructed || s.State != Failed || s.Ready || s.Admitting || len(s.History) != 0 || s.Resources["writer"] != NotAcquired {
		t.Fatalf("invalid plan executed: constructed=%v snapshot=%+v", constructed, s)
	}
}

func TestOptInResourceRuntime(t *testing.T) {
	var r *Runtime
	ready := false
	maintenance := unit("maintenance", &testUnit{start: func(g plugin.Tasks) error {
		return g.Loop("flush", func(plugin.Work) error {
			ready = r.Snapshot().Ready
			r.RequestStop(nil)
			return nil
		})
	}})
	r = build(t, Options{AllowNoEntry: true}, maintenance)
	if err := r.Run(t.Context()); err != nil || !ready || r.Snapshot().Resources["maintenance"] != Released {
		t.Fatal(ready, err, r.Snapshot())
	}
}

func TestPartialInitRollback(t *testing.T) {
	var closed []string
	cause := errors.New("init failed")
	cleanup := errors.New("close failed")
	for _, panics := range []bool{false, true} {
		closed = nil
		a := unit("a", &testUnit{close: func() error { closed = append(closed, "a"); return nil }})
		b := unit("b", &testUnit{init: func() error {
			if panics {
				panic(cause)
			}
			return cause
		}, close: func() error { closed = append(closed, "b"); return cleanup }}, "a")
		r := build(t, Options{AllowNoEntry: true}, a, closeBefore(b, "a"))
		err := r.Run(t.Context())
		if !errors.Is(err, cause) || !errors.Is(err, cleanup) || !slices.Equal(closed, []string{"b", "a"}) {
			t.Fatalf("%v %v", err, closed)
		}
	}
}

func TestHTTPAndWorkerGate(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			addr := make(chan string, 1)
			checking, release, ran, draining, resume := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			bad := errors.New("not ready")
			listener := &httpserver.Listener{Server: &http.Server{}, Listen: func(ctx context.Context, network, _ string) (net.Listener, error) {
				ln, err := (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
				if err == nil {
					addr <- ln.Addr().String()
				}
				return ln, err
			}}
			held, finishRequest := make(chan struct{}), make(chan struct{})
			handler := plugin.Fixed("handler", plugin.Value(httpserver.Handler, nil, func(context.Context, plugin.Scope) (http.Handler, error) {
				return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path == "/hold" {
						close(held)
						<-finishRequest
					}
					w.WriteHeader(204)
				}), nil
			}, nil))
			server := plugin.Fixed("http", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Listener, Requires: []capability.Port{httpserver.Handler.Port()}, New: func() plugin.Unit { return listener }})
			other := unit("worker", &testUnit{
				start: func(g plugin.Tasks) error {
					return g.Loop("consumer", func(w plugin.Work) error { close(ran); <-w.Intake.Done(); return nil })
				},
				check: func(ctx context.Context) error {
					close(checking)
					select {
					case <-release:
					case <-ctx.Done():
						return ctx.Err()
					}
					if fail {
						return bad
					}
					return nil
				},
				drain: func() error { close(draining); <-resume; return nil },
			}, "http")
			r := build(t, Options{}, server, handler, other)
			go func() { _ = r.Run(t.Context()) }()
			wait(t, checking)
			url := "http://" + <-addr
			assertStatus := func(want int) {
				client := http.Client{Timeout: time.Second}
				res, err := client.Get(url)
				if err != nil {
					t.Fatal(err)
				}
				_ = res.Body.Close()
				if res.StatusCode != want {
					t.Fatalf("status=%d expected=%d", res.StatusCode, want)
				}
			}
			assertStatus(503)
			select {
			case <-ran:
				t.Fatal("worker before ready")
			default:
			}
			close(release)
			if fail {
				wait(t, r.done)
				if !errors.Is(r.Wait(t.Context()), bad) {
					t.Fatal("lost check failure")
				}
				select {
				case <-ran:
					t.Fatal("worker ran after failed check")
				default:
				}
				return
			}
			wait(t, ran)
			assertStatus(204)
			completed := make(chan error, 1)
			go func() {
				c := http.Client{Timeout: 3 * time.Second}
				response, err := c.Get(url + "/hold")
				if err == nil {
					_ = response.Body.Close()
				}
				completed <- err
			}()
			wait(t, held)
			var wg sync.WaitGroup
			for range 10 {
				wg.Go(func() { r.RequestStop(nil) })
			}
			wg.Wait()
			wait(t, draining)
			assertStatus(503)
			close(finishRequest)
			if err := <-completed; err != nil {
				t.Fatal(err)
			}
			close(resume)
			wait(t, r.done)
			if err := r.Wait(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := r.Run(t.Context()); !errors.Is(err, ErrState) {
				t.Fatal(err)
			}
		})
	}
}

func TestBlockedTaskProtectsDependencies(t *testing.T) {
	var closed []string
	resource := func(id string) plugin.Definition {
		return unit(id, &testUnit{close: func() error { closed = append(closed, id); return nil }})
	}
	active, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	key := capability.Define[int]("data")
	db := plugin.Fixed("db", plugin.Value(key, nil, func(context.Context, plugin.Scope) (int, error) { return 1, nil }, func(context.Context, int) error { closed = append(closed, "db"); return nil }))
	worker := &testUnit{start: func(t plugin.Tasks) error {
		return t.Loop("job", func(w plugin.Work) error {
			done, ok := w.Admit()
			if !ok {
				return ErrState
			}
			defer done()
			close(active)
			<-unblock
			return nil
		})
	}}
	stuck := plugin.Fixed("writer", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Worker, Requires: []capability.Port{key.Port()}, Advanced: plugin.AdvancedOptions{After: []string{"other"}}, New: func() plugin.Unit { return worker }})
	r := build(t, Options{ShutdownTimeout: 200 * time.Millisecond}, db, resource("other"), stuck)
	go func() { _ = r.Run(t.Context()) }()
	wait(t, active)
	r.RequestStop(nil)
	wait(t, r.done)
	if !errors.Is(r.Wait(t.Context()), ErrBusy) || !slices.Equal(closed, []string{"other"}) || len(r.Snapshot().Busy) != 2 {
		t.Fatalf("%+v closed=%v", r.Snapshot(), closed)
	}
}

func TestUnexpectedTaskExit(t *testing.T) {
	failure := errors.New("lost consumer")
	for name, job := range map[string]func(plugin.Work) error{
		"return": func(plugin.Work) error { return nil },
		"error":  func(plugin.Work) error { return failure },
		"panic":  func(plugin.Work) error { panic("crash") },
	} {
		t.Run(name, func(t *testing.T) {
			r := build(t, Options{}, workerUnit("worker", &testUnit{start: func(g plugin.Tasks) error { return g.Loop("job", job) }}))
			if err := r.Run(t.Context()); !errors.Is(err, ErrTaskExited) || (name == "error" && !errors.Is(err, failure)) || r.Snapshot().Ready {
				t.Fatal(err, r.Snapshot())
			}
		})
	}
}

func TestStopDuringCheckDoesNotOpen(t *testing.T) {
	checking, ran, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	closed := make(chan struct{})
	u := &testUnit{
		start: func(g plugin.Tasks) error {
			return g.Loop("blocked", func(plugin.Work) error { close(ran); return nil })
		},
		check: func(ctx context.Context) error { close(checking); <-ctx.Done(); <-release; return nil },
		close: func() error { close(closed); return nil },
	}
	r := build(t, Options{}, workerUnit("writer", u))
	go func() { _ = r.Run(t.Context()) }()
	wait(t, checking)
	r.RequestStop(nil)
	waiter, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Wait(waiter); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter: %v", err)
	}
	select {
	case <-closed:
		t.Fatal("close concurrent with check")
	default:
	}
	close(release)
	wait(t, r.done)
	if err := r.Wait(waiter); err != nil {
		t.Fatal(err)
	}
	wait(t, closed)
	select {
	case <-ran:
		t.Fatal("loop entered after stop")
	default:
	}
}

func TestLateInitCannotPublish(t *testing.T) {
	key := capability.Define[string]("late")
	unblock, closed := make(chan struct{}), make(chan struct{})
	published := make(chan error, 1)
	spec := plugin.Spec{Mode: plugin.ModeEnabled, Provides: []capability.Port{key.Port()}, New: func() plugin.Unit {
		return &plugin.Resource{Open: func(ctx context.Context, s plugin.Scope) error {
			<-ctx.Done()
			<-unblock
			published <- plugin.Provide(s, key, "value")
			return nil
		}, Release: func(context.Context) error { close(closed); return nil }}
	}}
	r := build(t, Options{AllowNoEntry: true, StartupTimeout: 100 * time.Millisecond, ShutdownTimeout: 200 * time.Millisecond}, plugin.Fixed("late", spec))
	err := r.Run(t.Context())
	close(unblock)
	if !errors.Is(err, ErrBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case err := <-published:
		if !errors.Is(err, ErrState) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("init did not resume")
	}
	select {
	case <-closed:
		t.Fatal("unsafe close")
	default:
	}
}

func TestStartPanicAndJoinedFailure(t *testing.T) {
	failed := errors.New("failed start")
	cleanup := errors.New("failed close")
	var order []string
	r := build(t, Options{}, unit("base", &testUnit{close: func() error { order = append(order, "base"); return nil }}),
		closeBefore(workerUnit("consumer", &testUnit{start: func(g plugin.Tasks) error {
			if err := g.Serve("serve", func(w plugin.Work) error { <-w.Active.Done(); return nil }); err != nil {
				return err
			}
			panic(failed)
		}, close: func() error { order = append(order, "consumer"); return cleanup }}, "base"), "base"))
	err := r.Run(t.Context())
	if !errors.Is(err, failed) || !errors.Is(err, cleanup) || !slices.Equal(order, []string{"consumer", "base"}) {
		t.Fatalf("%v: %v", order, err)
	}
	if s := r.Snapshot(); s.State != Failed || s.Tasks["consumer"] != 0 || s.Phases["consumer"] != "close.failed" {
		t.Fatal(s)
	}
}

func TestInflightHTTPFinishesBeforeDatabaseClose(t *testing.T) {
	address := make(chan string, 1)
	entered, resume := make(chan struct{}), make(chan struct{})
	var order []string
	db := unit("db", &testUnit{close: func() error { order = append(order, "close"); return nil }})
	spec := plugin.Value(httpserver.Handler, nil, func(context.Context, plugin.Scope) (http.Handler, error) {
		return http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
			close(entered)
			<-resume
			if req.Context().Err() != nil {
				t.Error("in-flight request canceled during drain")
			}
			order = append(order, "write")
			out.WriteHeader(http.StatusNoContent)
		}), nil
	}, nil)
	spec.Advanced.After = []string{"db"}
	spec.Advanced.CloseBefore = []string{"db"}
	ln := &httpserver.Listener{Server: &http.Server{}, Listen: func(ctx context.Context, network, _ string) (net.Listener, error) {
		l, err := (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
		if err == nil {
			address <- l.Addr().String()
		}
		return l, err
	}}
	server := plugin.Fixed("http", plugin.Spec{Mode: plugin.ModeEnabled, Entry: plugin.Listener, Requires: []capability.Port{httpserver.Handler.Port()}, New: func() plugin.Unit { return ln }})
	ready := make(chan struct{})
	observer := unit("watcher", &testUnit{start: func(g plugin.Tasks) error {
		return g.Loop("wait", func(w plugin.Work) error { close(ready); <-w.Intake.Done(); return nil })
	}})
	r := build(t, Options{}, server, plugin.Fixed("routes", spec), db, observer)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	go func() { _ = r.Run(ctx) }()
	wait(t, ready)
	url := "http://" + <-address
	client := http.Client{Timeout: 3 * time.Second}
	request := func() int {
		res, err := client.Get(url)
		if err != nil {
			t.Error(err)
			return 0
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	result := make(chan int, 1)
	go func() { result <- request() }()
	wait(t, entered)
	r.RequestStop(nil)
	if status := request(); status != http.StatusServiceUnavailable {
		t.Errorf("second status=%d", status)
	}
	if n := r.Snapshot().Inflight["http"]; n != 1 {
		t.Errorf("inflight=%d", n)
	}
	close(resume)
	if status := <-result; status != http.StatusNoContent {
		t.Errorf("first status=%d", status)
	}
	if err := r.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(order, []string{"write", "close"}) {
		t.Fatal(order)
	}
}

func TestObserverBackpressureDoesNotBlockShutdown(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	var defs []plugin.Definition
	for i := range 24 {
		defs = append(defs, unit(fmt.Sprintf("resource-%d", i), &testUnit{}))
	}
	cause := errors.New("startup check failed")
	defs = append(defs, unit("last", &testUnit{check: func(context.Context) error { return cause }}))
	r := build(t, Options{AllowNoEntry: true, Observer: func(Event) { <-release }}, defs...)
	if err := r.Run(t.Context()); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	s := r.Snapshot()
	if s.Ready || s.DroppedEvents == 0 || len(s.History) != 4*len(defs) {
		t.Fatal(s)
	}
	s.History[0].PluginID = "other"
	if r.Snapshot().History[0].PluginID == "other" {
		t.Fatal("snapshot is mutable")
	}
}
