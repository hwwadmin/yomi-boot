package base

import (
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	App     = plugin.Define[appctx.AppCtx]("app.info")
	Masking = plugin.Define[*masking.Service]("masking.service")
)
