// Package pprof 提供独立 debug 端口的性能剖析 HTTP 服务
//
// @author zwei
package pprof

import (
	"context"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

const readHeaderTimeout = 5 * time.Second

// Server 是 pprof 调试服务句柄
type Server struct {
	server   *http.Server
	listener net.Listener
}

// Start 启动 pprof 服务并返回句柄。
func Start(cfg Config) (*Server, error) {
	s, err := Listen(context.Background(), cfg)
	if err != nil {
		return nil, err
	}
	go func() {
		if err := s.Serve(); err != nil {
			logger.ErrorWithoutCtx("pprof 服务运行失败", "error", err)
		}
	}()
	return s, nil
}

// Listen 只绑定端口，调用方负责驱动 Serve 与 Stop。
func Listen(ctx context.Context, cfg Config) (*Server, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}

	addr := cfg.ListenAddr()
	mux := http.NewServeMux()
	registerRoutes(mux)

	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		return nil, errors.Wrap(err, "pprof 监听失败")
	}

	server := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: readHeaderTimeout,
	}
	return &Server{server: server, listener: listener}, nil
}

func (s *Server) Serve() error {
	err := s.server.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *Server) Close() error {
	err := s.listener.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// MustStart 启动 pprof 服务并返回句柄；启动失败时 log + panic
func MustStart(cfg Config) *Server {
	server, err := Start(cfg)
	if err != nil {
		logger.ErrorWithoutCtx("pprof 启动失败", "error", err)
		panic(err)
	}
	return server
}

// Addr 返回实际监听地址；未启动时返回 nil
func (s *Server) Addr() net.Addr {
	if s == nil || s.listener == nil {
		return nil
	}
	return s.listener.Addr()
}

// Stop 优雅停止 pprof 服务，超时后强制关闭
func (s *Server) Stop(ctx context.Context) error {
	if s == nil || s.server == nil {
		return nil
	}
	if err := s.server.Shutdown(ctx); err != nil {
		_ = s.server.Close()
		return err
	}
	return nil
}

// registerRoutes 注册 pprof 调试路由
func registerRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
}
