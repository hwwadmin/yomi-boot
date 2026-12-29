package auth

import (
	"github.com/hwwadmin/yomi-boot/component/common/redisratelimit"
	"github.com/hwwadmin/yomi-boot/component/common/token"
	"github.com/hwwadmin/yomi-boot/plugin"
)

var (
	Token    = plugin.Define[token.TokenService]("token.service")
	Limit    = plugin.Define[redisratelimit.LimitService]("limit.service")
	Enforced = plugin.Define[redisratelimit.LimitService]("limit.enforced")
)
