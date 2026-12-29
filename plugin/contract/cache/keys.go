package cache

import (
	"github.com/hwwadmin/yomi-boot/component/common/distlock"
	"github.com/hwwadmin/yomi-boot/component/common/redis"
	"github.com/hwwadmin/yomi-boot/plugin"
	redisv9 "github.com/redis/go-redis/v9"
)

var (
	Client  = plugin.Define[*redisv9.Client]("redis.client")
	Service = plugin.Define[redis.RedisService]("redis.service")
	Locks   = plugin.Define[distlock.DistLockFactory]("lock.factory")
)
