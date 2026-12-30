// Package httpserver 将 net/http 监听器作为应用入口。可直接使用已有的 Handler。
package httpserver

import (
	"context"
	"errors"
	"net"
	"net/http"

	"github.com/hwwadmin/yomi-boot/task"
)

// Listener 使用已设置 Handler 的独立 HTTP 服务。测试可指定 Listen 以复用预留端口。
type Listener struct {
	Server   *http.Server
	Listen   func(context.Context, string, string) (net.Listener, error)
	listener net.Listener
}

func (l *Listener) Start(ctx context.Context, t task.Group) error {
	if l.Server == nil || l.Server.Handler == nil {
		return errors.New("http: missing server or handler")
	}
	listen := l.Listen
	if listen == nil {
		listen = (&net.ListenConfig{}).Listen
	}
	ln, err := listen(ctx, "tcp", l.Server.Addr)
	if err != nil {
		return err
	}
	l.listener = ln
	return t.Serve("http", func(w task.Work) error {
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
