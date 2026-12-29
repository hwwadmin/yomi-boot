// Package lifecycle 编排 HTTP 服务进程生命周期
//
// Load → Init → Build 由 boot 完成；本包负责 Start → Ready → Serve → Drain → Stop → Release，
// 只处理阶段顺序、信号与优雅停机，不感知具体组件或业务。
//
// @author zwei
package lifecycle

import (
	"context"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/hwwadmin/yomi-boot/boot/banner"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
)

// Hook 是生命周期阶段钩子
type Hook = func(context.Context) error

// App 是一次 HTTP 服务进程的生命周期描述
type App struct {
	Name           string                      // Name 是服务名，仅用于日志；来自 app.name
	HTTPServer     *http.Server                // HTTPServer 是已装配但尚未监听的 HTTP 服务
	OnReady        []Hook                      // OnReady 在 HTTP 监听成功后按序执行，全部成功前业务请求返回 503
	OnDraining     []Hook                      // OnDraining 在停止接收新业务请求后、HTTP 停机前逆序执行，错误聚合返回；须尊重 ctx
	StopTimeout    time.Duration               // StopTimeout 是 Drain + HTTP Shutdown 的总预算
	ReleaseTimeout time.Duration               // ReleaseTimeout 是插件资源释放的总预算
	Release        func(context.Context) error // Release 在 HTTP 停止后释放基础设施资源
}

// Run 启动服务并阻塞至进程退出；factory 接收信号 ctx，启动期可随信号取消。
// 启动/运行失败时 panic。
func Run(factory func(context.Context) *App) {
	// 监听系统中断信号
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 打印banner
	banner.Banner()

	// 启动服务
	if err := RunContext(ctx, factory); err != nil {
		logger.ErrorWithoutCtx("服务运行失败", "error", err)
		panic(err)
	}
}
