package database

import (
	"database/sql"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/plugin"
)

// Source 只暴露查询事务所需的根和方言，连接池生命周期归提供者。
type Source struct {
	Root    *sql.DB
	Dialect enums.DbType
}

var (
	Primary = plugin.Define[Source]("db.primary")
	Tx      = plugin.Define[tx.Executor]("tx.primary")
)
