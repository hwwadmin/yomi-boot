package dbplugin

import (
	"context"
	"fmt"

	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
)

const TxName = "tx"

func TxDefinition() plugin.Definition {
	return plugin.Configured(TxName, SectionKey, func(c *BootConfig) plugin.Spec {
		if !c.EnabledOrDefault() {
			return plugin.Disabled(SectionKey + ".enabled=false")
		}
		return LocalTx()
	}).ActivatedBy()
}

// LocalTx 为自定义数据源创建本地事务执行器。数据源所有者负责管理连接池。
func LocalTx() plugin.Spec {
	return plugin.Value(database.Tx, []plugin.Port{database.Primary.Port()}, func(_ context.Context, s plugin.Scope) (tx.Executor, error) {
		src := plugin.MustGet(s, database.Primary)
		root := src.Root
		if root == nil || root.Config == nil || root.Statement == nil ||
			root.Dialector == nil || root.Statement.ConnPool == nil || tx.IsTransaction(root) {
			return nil, fmt.Errorf("tx: invalid database root")
		}
		if (src.Dialect != enums.MySQL && src.Dialect != enums.Postgres) || root.Name() != string(src.Dialect) {
			return nil, fmt.Errorf("tx: declared dialect %q does not match supported source %q", src.Dialect, root.Name())
		}
		return tx.NewLocalRunner(root), nil
	}, nil)
}
