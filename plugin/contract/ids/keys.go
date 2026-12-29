package ids

import (
	"github.com/hwwadmin/yomi-boot/component/common/snowflake"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var Primary = plugin.Define[snowflake.Generator]("id.primary")
