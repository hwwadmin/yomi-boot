package base

import (
	"time"

	"github.com/hwwadmin/yomi-boot/appctx"
	"github.com/hwwadmin/yomi-boot/capability"
	"github.com/hwwadmin/yomi-boot/masking"
)

var (
	Location = capability.Define[*time.Location]("app.location")
	Log      = capability.Define[capability.ContextBinder]("log.sink")
	App      = capability.Define[appctx.AppCtx]("app.info")
	Masking  = capability.Define[*masking.Service]("masking.service")
)
