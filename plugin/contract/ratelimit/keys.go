package ratelimit

import (
	"github.com/hwwadmin/yomi-boot/component/common/redisratelimit"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Limit    = plugin.Define[redisratelimit.LimitService]("limit.service")
	Enforced = plugin.Define[redisratelimit.LimitService]("limit.enforced")
)
