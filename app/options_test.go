package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/task"
)

func TestManageRejectsInvalidRegistrationAndRollsBack(t *testing.T) {
	for _, name := range []string{"", "pool"} {
		t.Run(name, func(t *testing.T) {
			closed := false
			r := New(Options{}, func(_ context.Context, r *Runtime) error {
				r.Manage("pool", Hooks{Close: func(context.Context) error { closed = true; return nil }})
				r.Manage(name, Hooks{})
				return nil
			})
			if err := r.Run(t.Context()); !errors.Is(err, ErrContract) || !closed {
				t.Fatal(err, r.Snapshot())
			}
		})
	}
}

func TestIntakeBlockBudget(t *testing.T) {
	r := New(Options{ShutdownTimeout: 4 * time.Second}, func(_ context.Context, r *Runtime) error {
		for _, d := range []time.Duration{0, 3*time.Second - time.Nanosecond} {
			if err := r.ValidateIntakeBlock(d); err != nil {
				return err
			}
		}
		for _, d := range []time.Duration{-time.Second, 3 * time.Second, 4 * time.Second} {
			if !errors.Is(r.ValidateIntakeBlock(d), ErrConfig) {
				return errors.New("invalid intake deadline accepted")
			}
		}
		r.RequestStop(nil)
		return nil
	})
	if err := r.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// 模拟 Admin 的公共资源、两个队列和 HTTP 入口，核对各阶段的顺序及保护范围。
func TestProcessShutdown(t *testing.T) {
	t.Run("external busy", func(t *testing.T) {
		r := New(Options{}, func(_ context.Context, r *Runtime) error {
			r.Manage("db", Hooks{Close: func(context.Context) error { t.Error("closed protected db"); return nil }})
			r.Manage("http", Hooks{
				Entry: true,
				Start: func(_ context.Context, g task.Group) error {
					return g.Loop("serve", func(task.Work) error { r.RequestStop(ErrBusy); return nil })
				},
			})
			return nil
		})
		err := r.Run(t.Context())
		s := r.Snapshot()
		if !errors.Is(err, ErrBusy) || !protectedOnly(s, "db", "http") ||
			len(s.Blockers) != 1 || s.Blockers[0].Resource != "app" || s.Blockers[0].Phase != "stop" {
			t.Fatal(err, s)
		}
	})

	for _, busyAt := range []string{"normal", "stop.audit", "close.audit"} {
		t.Run(busyAt, func(t *testing.T) {
			var order []string
			hook := func(step string) func(context.Context) error {
				return func(context.Context) error {
					order = append(order, step)
					if step == busyAt {
						return ErrBusy
					}
					return nil
				}
			}
			r := New(Options{}, func(_ context.Context, r *Runtime) error {
				r.Manage("db", Hooks{Close: hook("close.db")})
				r.Manage("redis", Hooks{Close: hook("close.redis")})
				r.Manage("audit", Hooks{Drain: hook("drain.audit"), Stop: hook("stop.audit"), Close: hook("close.audit")})
				r.Manage("records", Hooks{Drain: hook("drain.records"), Stop: hook("stop.records"), Close: hook("close.records")})
				r.Manage("http", Hooks{
					Entry: true,
					Start: func(_ context.Context, g task.Group) error {
						return g.Loop("serve", func(task.Work) error { r.RequestStop(nil); return nil })
					},
					Drain: hook("drain.http"), Stop: hook("stop.http"), Close: hook("close.http"),
				})
				return nil
			})
			err := r.Run(t.Context())
			s := r.Snapshot()
			want := []string{"drain.http", "drain.records", "drain.audit", "stop.http", "stop.records", "stop.audit"}
			var protected []string
			if busyAt != "stop.audit" {
				want = append(want, "close.http", "close.records", "close.audit")
			}
			switch busyAt {
			case "normal":
				want = append(want, "close.redis", "close.db")
				if err != nil || len(s.Blockers) != 0 {
					t.Fatal(err, s)
				}
			case "stop.audit":
				protected = []string{"db", "redis", "audit", "records", "http"}
			case "close.audit":
				protected = []string{"db", "redis", "audit"}
				if s.Resources["http"] != Released || s.Resources["records"] != Released {
					t.Fatal(s)
				}
			}
			if busyAt != "normal" && (!errors.Is(err, ErrBusy) || len(s.Blockers) != 1 || s.Blockers[0].Resource != "audit") {
				t.Fatal(err, s)
			}
			if !slices.Equal(order, want) || !protectedOnly(s, protected...) {
				t.Fatal(order, err, s)
			}
		})
	}
}

func protectedOnly(s Snapshot, want ...string) bool {
	for id, status := range s.Resources {
		if (status == Protected) != slices.Contains(want, id) {
			return false
		}
	}
	for _, id := range want {
		if s.Resources[id] != Protected {
			return false
		}
	}
	return true
}
