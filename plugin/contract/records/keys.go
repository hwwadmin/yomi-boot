package records

import (
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Service = plugin.Define[accesslog.Service]("record.service")
	Handler = plugin.Define[accesslog.Handler]("record.handler")
)
