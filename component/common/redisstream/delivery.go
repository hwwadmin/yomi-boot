package redisstream

import (
	"context"

	redisv9 "github.com/redis/go-redis/v9"
)

// XACK 只校验 ID，不能区分已被重新认领的投递。以消费者和 PEL 投递次数共同标识一次投递。
type delivery struct {
	id      string
	attempt int64
}

// 在同一个 Redis 脚本中检查归属并完成写操作，避免检查后又被 XAUTOCLAIM。
// ARGV[1:2] 为消费组和消费者，0 表示已确认或不再属于当前消费者。
const deliveryLua = `
local function attempt(id)
    local p = redis.call('XPENDING', KEYS[1], ARGV[1], id, id, 1)
    if #p == 1 and p[1][2] == ARGV[2] then
        return p[1][4]
    end
    return 0
end
`

var readAttempts = redisv9.NewScript(deliveryLua + `
local counts = {}
for i = 3, #ARGV do
    counts[i - 2] = attempt(ARGV[i])
end
return counts
`)

var ackDeliveries = redisv9.NewScript(deliveryLua + `
local n = 0
for i = 3, #ARGV, 2 do
    local current = attempt(ARGV[i])
    if current > 0 and current == tonumber(ARGV[i+1]) then
        n = n + redis.call('XACK', KEYS[1], ARGV[1], ARGV[i])
    end
end
return n
`)

var deadLetter = redisv9.NewScript(deliveryLua + `
local current = attempt(ARGV[3])
if current == 0 or current ~= tonumber(ARGV[4]) then return 0 end
redis.call('XADD', KEYS[2], unpack(ARGV, 5))
return redis.call('XACK', KEYS[1], ARGV[1], ARGV[3])
`)

// 在 Handler 执行前一次读出整批代次，避免逐条往返。
func (c *consumer) deliveryAttempts(ctx context.Context, messages []redisv9.XMessage) ([]int64, error) {
	args := make([]any, 2, len(messages)+2)
	args[0], args[1] = c.cfg.group, c.cfg.consumer
	for _, msg := range messages {
		args = append(args, msg.ID)
	}
	return readAttempts.Run(ctx, c.reader(), []string{c.cfg.streamKey}, args...).Int64Slice()
}
