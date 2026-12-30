package boot

import (
	"github.com/hwwadmin/yomi-boot/config"
	"github.com/hwwadmin/yomi-boot/web/middleware"
)

// CORSSectionKey 是 cors 配置段的根键。
const CORSSectionKey = "cors"

// CORSConfig 对应 YAML 中的 cors 配置段。
type CORSConfig struct {
	Enabled          *bool    `mapstructure:"enabled"`           // Enabled 是否启用 CORS，未配置默认 true
	AllowOrigins     []string `mapstructure:"allow_origins"`     // AllowOrigins 是允许的来源地址列表，* 表示允许所有来源
	AllowMethods     []string `mapstructure:"allow_methods"`     // AllowMethods 是允许的 HTTP 方法列表
	AllowHeaders     []string `mapstructure:"allow_headers"`     // AllowHeaders 是允许的请求头列表
	MaxAge           int      `mapstructure:"max_age"`           // MaxAge 是预检请求缓存秒数（Access-Control-Max-Age），0 表示默认 86400
	AllowCredentials bool     `mapstructure:"allow_credentials"` // AllowCredentials 是否允许携带凭证（Cookie 等）
}

// EnabledOrDefault 返回是否启用 CORS，未配置默认 true
func (c CORSConfig) EnabledOrDefault() bool {
	return config.BoolOr(c.Enabled, true)
}

// ToConfig 转换为运行时配置
func (c CORSConfig) ToConfig() middleware.CORSConfig {
	return middleware.CORSConfig{
		MiddlewareEnabled: c.Enabled,
		AllowOrigins:      c.AllowOrigins,
		AllowMethods:      c.AllowMethods,
		AllowHeaders:      c.AllowHeaders,
		MaxAge:            c.MaxAge,
		AllowCredentials:  c.AllowCredentials,
	}
}

// Validate 在启用时校验跨域配置。
func (c CORSConfig) Validate() error {
	if !c.EnabledOrDefault() {
		return nil
	}
	return c.ToConfig().Validate()
}
