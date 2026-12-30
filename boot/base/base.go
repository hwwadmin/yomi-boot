// Package base 提供 HTTP 服务与后台任务都能使用的基础插件。
package base

import "github.com/hwwadmin/yomi-boot/plugin"

// Definitions 返回应用信息、时区、脱敏和日志插件。
func Definitions() []plugin.Definition {
	return []plugin.Definition{AppDefinition(), LocationDefinition(), MaskingDefinition(), LogDefinition()}
}
