package idempotency

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// guardNamespace 不访问数据库，也不把原始 DSN 或密码用于 Redis 键。
// 对无法识别的自定义连接保留分布式锁，跳过结果缓存，直接核对幂等表。
func guardNamespace(db *gorm.DB, explicit string) string {
	if name := strings.TrimSpace(explicit); name != "" {
		return namespaceID("domain", name)
	}
	if db == nil || db.Config == nil {
		return ""
	}
	switch d := db.Dialector.(type) {
	case *mysql.Dialector:
		if d.Config != nil && d.DSNConfig != nil && d.DSNConfig.DBName != "" {
			c := d.DSNConfig
			return namespaceID("mysql", c.Net, c.Addr, c.DBName)
		}
	case *postgres.Dialector:
		if d.Config != nil && d.DSN != "" {
			c, err := pgx.ParseConfig(d.DSN)
			if err == nil && c.Database != "" {
				return namespaceID("postgres", c.Host, strconv.Itoa(int(c.Port)), c.Database, c.User, c.RuntimeParams["search_path"])
			}
		}
	}
	return ""
}

func namespaceID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}
