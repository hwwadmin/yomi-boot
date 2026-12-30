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

	"github.com/hwwadmin/yomi-boot/task"
	"github.com/hwwadmin/yomi-boot/web/httpserver"
)

type testResource struct {
	name  string
	hooks Hooks
}

func unit(name string, h Hooks) *testResource {
	return &testResource{name: name, hooks: h}
}

func workerUnit(name string, h Hooks) *testResource {
	h.Entry = true
	return unit(name, h)
}

func listenerHooks(l *httpserver.Listener) Hooks {
	return Hooks{Start: l.Start, Drain: l.Drain, Stop: l.Stop, Close: l.Close}
}

func resourceUnit(name string, closeFn func() error) *testResource {
	return unit(name, Hooks{Close: func(context.Context) error { return closeFn() }})
}

func build(t *testing.T, o Options, items ...*testResource) *Runtime {
	t.Helper()
	return New(o, func(_ context.Context, r *Runtime) error {
		for _, item := range items {
			r.Manage(item.name, item.hooks)
		}
		return nil
	})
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
	var started bool
	maintenance := unit("writer", Hooks{Start: func(_ context.Context, g task.Group) error { started = true; return nil }})
	r := build(t, Options{}, maintenance)
	if err := r.Run(t.Context()); !errors.Is(err, ErrConfig) || !errors.Is(r.Wait(t.Context()), ErrConfig) {
		t.Fatalf("missing entry not rejected: %v", err)
	}
	s := r.Snapshot()
	if started || s.State != Stopped || !errors.Is(s.Err, ErrConfig) || s.Resources["writer"] != Released {
		t.Fatalf("invalid entry started: started=%v snapshot=%+v", started, s)
	}
}

func TestEntryRequiresTask(t *testing.T) {
	r := build(t, Options{}, workerUnit("empty", Hooks{Start: func(context.Context, task.Group) error { return nil }}))
	err := r.Run(t.Context())
	le, ok := errors.AsType[*LifecycleError](err)
	if !errors.Is(err, ErrContract) || !ok || le.Resource != "empty" || le.Phase != "start" || r.Snapshot().Resources["empty"] != Released {
		t.Fatal(err, r.Snapshot())
	}
}

func TestPartialInitRollback(t *testing.T) {
	var closed []string
	cause := errors.New("init failed")
	cleanup := errors.New("close failed")
	for _, panics := range []bool{false, true} {
		closed = nil
		r := New(Options{}, func(_ context.Context, r *Runtime) error {
			r.Manage("a", Hooks{Close: func(context.Context) error { closed = append(closed, "a"); return nil }})
			r.Manage("b", Hooks{Close: func(context.Context) error { closed = append(closed, "b"); return cleanup }})
			if panics {
				panic(cause)
			}
			return cause
		})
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
			starting, release, ran, draining, resume := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
			bad := errors.New("not ready")
			listener := &httpserver.Listener{Server: &http.Server{}, Listen: func(ctx context.Context, network, _ string) (net.Listener, error) {
				ln, err := (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
				if err == nil {
					addr <- ln.Addr().String()
				}
				return ln, err
			}}
			held, finishRequest := make(chan struct{}), make(chan struct{})
			listener.Server.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == "/hold" {
					close(held)
					<-finishRequest
				}
				w.WriteHeader(204)
			})
			server := workerUnit("http", listenerHooks(listener))
			other := unit("worker", Hooks{
				Start: func(ctx context.Context, g task.Group) error {
					if err := g.Loop("consumer", func(w task.Work) error { close(ran); <-w.Intake.Done(); return nil }); err != nil {
						return err
					}
					close(starting)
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
				Drain: func(context.Context) error { close(draining); <-resume; return nil },
			})
			r := build(t, Options{}, server, other)
			go func() { _ = r.Run(t.Context()) }()
			wait(t, starting)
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
					t.Fatal("lost start failure")
				}
				select {
				case <-ran:
					t.Fatal("worker ran after failed start")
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
			// 仍有请求在执行，所有 Drain 都必须等待，但新请求已经拒绝。
			assertStatus(503)
			select {
			case <-draining:
				t.Fatal("queue started draining while a request was still active")
			default:
			}
			close(finishRequest)
			if err := <-completed; err != nil {
				t.Fatal(err)
			}
			wait(t, draining)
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

func TestBlockedTaskProtectsAllResources(t *testing.T) {
	var closed []string
	resource := func(id string) *testResource {
		return unit(id, Hooks{Close: func(context.Context) error { closed = append(closed, id); return nil }})
	}
	active, unblock := make(chan struct{}), make(chan struct{})
	defer close(unblock)
	db := resource("db")
	worker := Hooks{Start: func(_ context.Context, t task.Group) error {
		return t.Loop("job", func(w task.Work) error {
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
	stuck := workerUnit("writer", worker)
	r := build(t, Options{ShutdownTimeout: 200 * time.Millisecond}, db, resource("other"), stuck)
	go func() { _ = r.Run(t.Context()) }()
	wait(t, active)
	r.RequestStop(nil)
	wait(t, r.done)
	if !errors.Is(r.Wait(t.Context()), ErrBusy) || len(closed) != 0 || !protectedOnly(r.Snapshot(), "db", "other", "writer") {
		t.Fatalf("%+v closed=%v", r.Snapshot(), closed)
	}
}

func TestUnexpectedTaskExit(t *testing.T) {
	failure := errors.New("lost consumer")
	for name, job := range map[string]func(task.Work) error{
		"return": func(task.Work) error { return nil },
		"error":  func(task.Work) error { return failure },
		"panic":  func(task.Work) error { panic("crash") },
	} {
		t.Run(name, func(t *testing.T) {
			r := build(t, Options{}, workerUnit("worker", Hooks{Start: func(_ context.Context, g task.Group) error { return g.Loop("job", job) }}))
			if err := r.Run(t.Context()); !errors.Is(err, ErrTaskExited) || (name == "error" && !errors.Is(err, failure)) || r.Snapshot().State == Running {
				t.Fatal(err, r.Snapshot())
			}
		})
	}
}

func TestStopDuringStartDoesNotOpen(t *testing.T) {
	starting, ran, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	closed := make(chan struct{})
	u := Hooks{
		Start: func(ctx context.Context, g task.Group) error {
			if err := g.Loop("blocked", func(task.Work) error { close(ran); return nil }); err != nil {
				return err
			}
			close(starting)
			<-ctx.Done()
			<-release
			return nil
		},
		Close: func(context.Context) error { close(closed); return nil },
	}
	r := build(t, Options{}, workerUnit("writer", u))
	go func() { _ = r.Run(t.Context()) }()
	wait(t, starting)
	r.RequestStop(nil)
	waiter, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Wait(waiter); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter: %v", err)
	}
	select {
	case <-closed:
		t.Fatal("close concurrent with start")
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

func TestLateSetupCannotRegister(t *testing.T) {
	unblock, closed := make(chan struct{}), make(chan struct{})
	late := make(chan any, 1)
	r := New(Options{StartupTimeout: 100 * time.Millisecond, ShutdownTimeout: 200 * time.Millisecond}, func(ctx context.Context, r *Runtime) error {
		r.Manage("first", Hooks{Close: func(context.Context) error { close(closed); return nil }})
		<-ctx.Done()
		<-unblock
		defer func() { late <- recover() }()
		r.Manage("late", Hooks{})
		return nil
	})
	err := r.Run(t.Context())
	close(unblock)
	if !errors.Is(err, ErrBusy) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	select {
	case got := <-late:
		if got != ErrState {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("setup did not resume")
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
	base := resourceUnit("base", func() error { order = append(order, "base"); return nil })
	worker := workerUnit("consumer", Hooks{Start: func(_ context.Context, g task.Group) error {
		if err := g.Serve("serve", func(w task.Work) error { <-w.Active.Done(); return nil }); err != nil {
			return err
		}
		panic(failed)
	}, Close: func(context.Context) error { order = append(order, "consumer"); return cleanup }})
	r := build(t, Options{}, base, worker)
	err := r.Run(t.Context())
	if !errors.Is(err, failed) || !errors.Is(err, cleanup) || !slices.Equal(order, []string{"consumer", "base"}) {
		t.Fatalf("%v: %v", order, err)
	}
	if s := r.Snapshot(); s.State != Stopped || s.Tasks["consumer"] != 0 || s.Resources["consumer"] != ReleaseFailed {
		t.Fatal(s)
	}
}

func TestInflightHTTPFinishesBeforeDatabaseClose(t *testing.T) {
	address := make(chan string, 1)
	entered, resume := make(chan struct{}), make(chan struct{})
	var order []string
	db := resourceUnit("db", func() error { order = append(order, "close"); return nil })
	handler := http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
		close(entered)
		<-resume
		if req.Context().Err() != nil {
			t.Error("in-flight request canceled during drain")
		}
		order = append(order, "write")
		out.WriteHeader(http.StatusNoContent)
	})
	ln := &httpserver.Listener{Server: &http.Server{}, Listen: func(ctx context.Context, network, _ string) (net.Listener, error) {
		l, err := (&net.ListenConfig{}).Listen(ctx, network, "127.0.0.1:0")
		if err == nil {
			address <- l.Addr().String()
		}
		return l, err
	}}
	ln.Server.Handler = handler
	server := workerUnit("http", listenerHooks(ln))
	ready := make(chan struct{})
	observer := unit("watcher", Hooks{Start: func(_ context.Context, g task.Group) error {
		return g.Loop("wait", func(w task.Work) error { close(ready); <-w.Intake.Done(); return nil })
	}})
	r := build(t, Options{}, db, server, observer)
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
