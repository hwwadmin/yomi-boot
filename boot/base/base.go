// Package base 创建应用私有的时区、脱敏服务和日志实例。
package base

import (
	"context"
	"time"

	"github.com/hwwadmin/yomi-boot/app"
	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/masking"
)

// Config 包含 HTTP 服务和后台任务共用的基础配置。
type Config struct {
	App     AppConfig
	Masking MaskingConfig
	Log     LogConfig
}

// Sections 将 app、masking 和 log 配置段绑定到当前实例。
func (c *Config) Sections() []config.Section {
	return []config.Section{
		config.Bind(AppSectionKey, &c.App),
		config.Bind(MaskingSectionKey, &c.Masking),
		config.Bind(LogSectionKey, &c.Log),
	}
}

// Services 保存当前应用独享的实例，不修改进程默认值。
type Services struct {
	App      appctx.AppCtx
	Location *time.Location
	Masking  *masking.Service
	Log      *logger.Logger
}

// Open 在应用的启动函数中创建基础服务，日志由 Runtime 负责关闭。
func Open(ctx context.Context, r *app.Runtime, c Config) (*Services, error) {
	info := c.App.ToConfig()
	loc, err := appctx.LoadTimezone(info.Timezone)
	if err != nil {
		return nil, err
	}
	masks, err := masking.New(c.Masking.ToConfig())
	if err != nil {
		return nil, err
	}

	logConfig := c.Log.ToConfig()
	logConfig.Timezone = loc.String()
	log, err := logger.New(info.Name, info.Env, logConfig, masks)
	if err != nil {
		return nil, err
	}
	r.Manage("logger", app.Hooks{
		Close: func(context.Context) error { return log.Close() },
	})
	logger.Info(log.BindContext(ctx), "脱敏策略已注册", "strategies", masking.RegisteredStrategies())

	return &Services{
		App:      appctx.NewAppCtx(info.Name, info.Env, info.Version),
		Location: loc,
		Masking:  masks,
		Log:      log,
	}, nil
}
