// Package httpserver 将 net/http 监听器作为应用入口。无需引入标准插件集合。
package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var Handler = capability.Define[http.Handler]("http.handler")

// Listener 接收一个工厂，每次运行独占一个 server。实际端口可通过 Listen 回调在测试中注入。
type Listener struct {
	Server   *http.Server
	Listen   func(context.Context, string, string) (net.Listener, error)
	listener net.Listener
}

func (l *Listener) Init(_ context.Context, s plugin.Scope) error {
	if l.Server == nil {
		return errors.New("http: nil server")
	}
	h, err := plugin.Get(s, Handler)
	if err != nil {
		return err
	}
	l.Server.Handler = h
	return nil
}

func (l *Listener) Start(ctx context.Context, t plugin.Tasks) error {
	listen := l.Listen
	if listen == nil {
		listen = (&net.ListenConfig{}).Listen
	}
	ln, err := listen(ctx, "tcp", l.Server.Addr)
	if err != nil {
		return err
	}
	l.listener = ln
	return t.Serve("http", func(w plugin.Work) error {
		srv := l.Server
		handler := srv.Handler
		srv.BaseContext = func(net.Listener) context.Context { return w.Active }
		srv.Handler = http.HandlerFunc(func(out http.ResponseWriter, req *http.Request) {
			done, ok := w.Admit()
			if !ok {
				http.Error(out, http.StatusText(http.StatusServiceUnavailable), http.StatusServiceUnavailable)
				return
			}
			defer done()
			handler.ServeHTTP(out, req)
		})
		err := srv.Serve(ln)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	})
}

func (l *Listener) Drain(ctx context.Context) error {
	return l.Server.Shutdown(ctx)
}

func (l *Listener) Stop(context.Context) error {
	return l.Server.Close()
}

func (l *Listener) Close(context.Context) error {
	if l.listener == nil {
		return nil
	}
	err := l.listener.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Definition 只依赖一个标准库 Handler，业务路由可由任意提供者发布。
func Definition(newServer func() *http.Server) plugin.Definition {
	return plugin.Fixed("http.listen", Spec(newServer))
}

func Spec(newServer func() *http.Server) plugin.Spec {
	return plugin.Spec{
		Mode:     plugin.ModeEnabled,
		Entry:    plugin.Listener,
		Requires: []capability.Port{Handler.Port()},
		New:      func() plugin.Unit { return &Listener{Server: newServer()} },
	}
}
