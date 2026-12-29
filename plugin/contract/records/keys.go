package records

import (
	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Service = plugin.Define[httprecord.HttpRecordService]("record.service")
	Handler = plugin.Define[httprecord.RecordHandler]("record.handler")
)
