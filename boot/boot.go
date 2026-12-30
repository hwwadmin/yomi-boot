// Package boot 提供标准 HTTP 应用预设。纯 Worker 和精简服务直接使用 app。
package boot

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/internal/banner"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/web"
)

// New 返回尚未冻结的标准装配。应用须提供 web.Routes，其他节点按需替换或移除。
func New(opts app.Options) (*app.Builder, error) {
	b := app.New(opts)
	if err := b.Section(
		base.AppSection, base.MaskingSection, base.HTTPLogSection(web.Layers),
		web.ConfigSection, CORSSection(web.Layers),
	); err != nil {
		return nil, err
	}
	if err := b.Use(base.Definitions()...); err != nil {
		return nil, err
	}
	if err := b.Use(standardMiddleware()...); err != nil {
		return nil, err
	}
	engine := web.Engine()
	engine.Context = []capability.Key[capability.ContextBinder]{base.Log}
	if err := b.Use(engine, web.Listener()); err != nil {
		return nil, err
	}
	return b, nil
}

// Run 在进程入口监听退出信号，启动失败、常驻任务退出和清理错误均返回调用方。
func Run(defs ...plugin.Definition) error {
	b, err := New(app.Options{})
	if err != nil {
		return err
	}
	if err = b.Use(defs...); err != nil {
		return err
	}
	return Serve(b)
}

func Serve(b *app.Builder) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	r, err := b.Build(ctx)
	if err != nil {
		return err
	}
	banner.Banner()
	return r.Run(ctx)
}
