package idempotency

import (
	"database/sql"
	"strings"

	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

// 外部连接池没有可信元数据时，仅保留分布式锁，不跨库复用缓存。
func guardNamespace(pool *sql.DB, explicit string) string {
	if name := strings.TrimSpace(explicit); name != "" {
		return sqlmeta.Namespace("domain", name)
	}
	return sqlmeta.Info(pool).Namespace
}
