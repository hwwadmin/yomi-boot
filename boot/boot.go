// Package boot 提供标准 HTTP 应用预设。纯 Worker 和精简服务直接使用 app。
package boot

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/boot/base"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/web"
)

// Config 在应用基础配置上增加 HTTP 监听和跨域配置。
type Config struct {
	base.Config
	HTTP web.BootConfig
	CORS CORSConfig
}

// Sections 将标准配置段绑定到当前实例，可追加业务配置段传给 config.Load。
func (c *Config) Sections() []config.Section {
	return append(c.Config.Sections(),
		config.Bind(web.SectionKey, &c.HTTP),
		config.Bind(CORSSectionKey, &c.CORS),
	)
}

// Serve 运行应用并监听中断信号和 SIGTERM，停机完成后返回 Run 的结果。
func Serve(r *app.Runtime) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	Banner()
	return r.Run(ctx)
}
