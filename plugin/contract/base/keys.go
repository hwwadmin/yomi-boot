package base

import (
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/appctx"

	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Location = plugin.Define[*time.Location]("app.location")
	Log      = plugin.Define[plugin.ContextBinder]("log.sink")
	App      = plugin.Define[appctx.AppCtx]("app.info")
	Masking  = plugin.Define[*masking.Service]("masking.service")
)
