package storage

import (
	"github.com/hwwadmin/yomi-boot/component/common/oss"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var Primary = plugin.Define[oss.Storage]("storage.primary")
