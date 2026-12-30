// 本地事务执行器的单元测试
//
// @author zwei

package tx

import (
	"context"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
)

// TestLocalRunner_Run_CommitAndRollback 验证事务提交与回滚行为
func TestLocalRunner_Run_CommitAndRollback(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	type countRow struct {
		C int64 `db:"c"`
	}

	runner := NewLocalRunner(poolDB)
	ctx := context.Background()

	err := runner.Run(ctx, func(txCtx context.Context) error {
		_, err := Exec(txCtx, poolDB).ExecContext(txCtx, "INSERT INTO tx_test_model VALUES(?,?)", 1, "committed")
		return err
	})
	if err != nil {
		t.Fatalf("提交事务失败: %v", err)
	}

	var committed countRow
	if err := poolDB.QueryRow("SELECT COUNT(*) AS c FROM tx_test_model WHERE id = ?", 1).Scan(&committed.C); err != nil {
		t.Fatalf("查询提交结果失败: %v", err)
	}
	if committed.C != 1 {
		t.Fatalf("提交后期望 1 条记录，实际 %d", committed.C)
	}

	rollbackErr := runner.Run(ctx, func(txCtx context.Context) error {
		if _, err := Exec(txCtx, poolDB).ExecContext(txCtx, "INSERT INTO tx_test_model VALUES(?,?)", 2, "rolled-back"); err != nil {
			return err
		}
		return context.Canceled
	})
	if rollbackErr == nil {
		t.Fatal("期望事务回滚返回错误")
	}

	var rolledBack countRow
	if err := poolDB.QueryRow("SELECT COUNT(*) AS c FROM tx_test_model WHERE id = ?", 2).Scan(&rolledBack.C); err != nil {
		t.Fatalf("查询回滚结果失败: %v", err)
	}
	if rolledBack.C != 0 {
		t.Fatalf("回滚后期望 0 条记录，实际 %d", rolledBack.C)
	}
}

// TestLocalRunner_Run_NestedCommit 验证嵌套 Run 复用同一事务，内外层写入随外层一并提交
func TestLocalRunner_Run_NestedCommit(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)
	ctx := context.Background()

	err := runner.Run(ctx, func(outerCtx context.Context) error {
		if _, err := Exec(outerCtx, poolDB).ExecContext(outerCtx, "INSERT INTO tx_test_model VALUES(?,?)", 11, "outer"); err != nil {
			return err
		}
		return runner.Run(outerCtx, func(innerCtx context.Context) error {
			_, err := Exec(innerCtx, poolDB).ExecContext(innerCtx, "INSERT INTO tx_test_model VALUES(?,?)", 12, "inner")
			return err
		})
	})
	if err != nil {
		t.Fatalf("嵌套事务提交失败: %v", err)
	}

	var count int64
	if err := poolDB.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1 AND id IN (?,?)", 11, 12).Scan(&count); err != nil {
		t.Fatalf("查询提交结果失败: %v", err)
	}
	if count != 2 {
		t.Fatalf("期望内外层各 1 条，实际 %d 条", count)
	}
}

// TestLocalRunner_Run_NestedRollback 验证嵌套 Run 不新开事务：外层回滚时内层写入一并回滚
func TestLocalRunner_Run_NestedRollback(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)
	ctx := context.Background()

	err := runner.Run(ctx, func(outerCtx context.Context) error {
		if _, err := Exec(outerCtx, poolDB).ExecContext(outerCtx, "INSERT INTO tx_test_model VALUES(?,?)", 21, "outer"); err != nil {
			return err
		}
		if err := runner.Run(outerCtx, func(innerCtx context.Context) error {
			_, err := Exec(innerCtx, poolDB).ExecContext(innerCtx, "INSERT INTO tx_test_model VALUES(?,?)", 22, "inner")
			return err
		}); err != nil {
			return err
		}
		return errors.New("外层主动回滚")
	})
	if err == nil {
		t.Fatal("外层返回错误时期望 Run 返回错误")
	}

	var count int64
	if err := poolDB.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1 AND id IN (?,?)", 21, 22).Scan(&count); err != nil {
		t.Fatalf("查询回滚结果失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("嵌套事务应随外层回滚，实际残留 %d 条", count)
	}
}

// TestExec_AppliesCallerCtxInsideTx 验证事务内 Exec 使用调用方 ctx：已取消的 ctx 不得写库
func TestExec_AppliesCallerCtxInsideTx(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)

	err := runner.Run(context.Background(), func(txCtx context.Context) error {
		canceled, cancel := context.WithCancel(txCtx)
		cancel()
		_, err := Exec(canceled, poolDB).ExecContext(canceled, "INSERT INTO tx_test_model VALUES(?,?)", 31, "canceled")
		return err
	})
	if err == nil {
		t.Fatal("事务内使用已取消的 ctx 仍写入成功")
	}

	var count int64
	if err := poolDB.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1 AND id = ?", 31).Scan(&count); err != nil {
		t.Fatalf("查询回滚结果失败: %v", err)
	}
	if count != 0 {
		t.Fatalf("已取消 ctx 不应落库，实际 %d 条", count)
	}
}

// TestLocalRunner_RunAutonomous_OuterRollbackKeepsWrite 验证自治事务独立提交：外层回滚不撤销自治写入
func TestLocalRunner_RunAutonomous_OuterRollbackKeepsWrite(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)
	ctx := context.Background()

	err := runner.Run(ctx, func(txCtx context.Context) error {
		if _, err := Exec(txCtx, poolDB).ExecContext(txCtx, "INSERT INTO tx_test_model VALUES(?,?)", 41, "outer"); err != nil {
			return err
		}
		if err := runner.RunAutonomous(txCtx, 0, func(actx context.Context) error {
			_, err := Exec(actx, poolDB).ExecContext(actx, "INSERT INTO tx_test_model VALUES(?,?)", 42, "autonomous")
			return err
		}); err != nil {
			return err
		}
		return errors.New("外层主动回滚")
	})
	if err == nil {
		t.Fatal("外层返回错误时期望 Run 返回错误")
	}

	var rows []txTestModel
	if err := dbtest.Read(poolDB, &rows, "1=1 AND id IN (?,?)", 41, 42); err != nil {
		t.Fatalf("查询结果失败: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != 42 {
		t.Fatalf("期望仅保留自治写入 42，实际 %+v", rows)
	}
}

// TestLocalRunner_RunAutonomous_IgnoresCanceledCtx 验证自治事务不随调用方取消：取消后仍提交
func TestLocalRunner_RunAutonomous_IgnoresCanceledCtx(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)

	err := runner.Run(context.Background(), func(txCtx context.Context) error {
		canceled, cancel := context.WithCancel(txCtx)
		cancel()
		return runner.RunAutonomous(canceled, 0, func(actx context.Context) error {
			_, err := Exec(actx, poolDB).ExecContext(actx, "INSERT INTO tx_test_model VALUES(?,?)", 51, "autonomous")
			return err
		})
	})
	if err != nil {
		t.Fatalf("自治事务不应受调用方取消影响: %v", err)
	}

	var count int64
	if err := poolDB.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1 AND id = ?", 51).Scan(&count); err != nil {
		t.Fatalf("查询结果失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("期望自治写入落库，实际 %d 条", count)
	}
}

// SQL 事务对象不能作为根连接池，自治事务必须拥有独立的 *sql.Tx。
func TestLocalRunnerAutonomousHasOwnTransaction(t *testing.T) {
	pool, done := dbtest.New(t)
	defer done()
	runner := NewLocalRunner(pool)
	err := runner.Run(t.Context(), func(ctx context.Context) error {
		outer, err := Require(ctx, pool)
		if err != nil {
			return err
		}
		return runner.RunAutonomous(ctx, 0, func(inner context.Context) error {
			active, err := Require(inner, pool)
			if err != nil {
				return err
			}
			if active == outer {
				t.Fatal("自治事务复用了外层事务")
			}
			return nil
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

// TestExec_ScopesTransactionByRoot 验证事务按数据源根句柄隔离：A 库事务不会被 B 库读取
func TestExec_ScopesTransactionByRoot(t *testing.T) {
	poolA, cleanupA := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanupA()
	poolB, cleanupB := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanupB()

	runnerA := NewLocalRunner(poolA)

	err := runnerA.Run(context.Background(), func(txCtx context.Context) error {
		if _, ok := FromContext(txCtx, poolB); ok {
			t.Fatal("B 库不应读到 A 库的事务")
		}
		if _, ok := FromContext(txCtx, poolA); !ok {
			t.Fatal("A 库应读到自己的事务")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("事务执行失败: %v", err)
	}
}

// TestExec_OutsideTxWritesOnRoot 验证不在事务中时 Exec 直接使用数据源根句柄
func TestExec_OutsideTxWritesOnRoot(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	if _, err := Exec(context.Background(), poolDB).ExecContext(context.Background(), "INSERT INTO tx_test_model VALUES(?,?)", 61, "outside"); err != nil {
		t.Fatalf("事务外写入失败: %v", err)
	}

	var count int64
	if err := poolDB.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1 AND id = ?", 61).Scan(&count); err != nil {
		t.Fatalf("查询写入结果失败: %v", err)
	}
	if count != 1 {
		t.Fatalf("期望事务外写入 1 条，实际 %d", count)
	}
}

// txTestModel 本地事务执行器单测用 SQL 模型
type txTestModel struct {
	ID   int64  `db:"id"`
	Name string `db:"name"`
}

// TableName 返回事务单测表名
func (txTestModel) TableName() string {
	return "tx_test_model"
}

// TestLocalRunner_InTx 验证事务绑定标记在事务内外的报告结果
func TestLocalRunner_InTx(t *testing.T) {
	poolDB, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer cleanup()

	runner := NewLocalRunner(poolDB)
	ctx := context.Background()
	if runner.InTx(ctx) {
		t.Fatal("事务外 InTx 应返回 false")
	}
	err := runner.Run(ctx, func(txCtx context.Context) error {
		if !runner.InTx(txCtx) {
			t.Fatal("事务回调内 InTx 应返回 true")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("执行事务失败: %v", err)
	}
}

// TestNewLocalRunner_PanicsOnNil 验证 root 为 nil 时 Fail Fast
func TestNewLocalRunner_PanicsOnNil(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("root 为 nil 应 panic")
		}
	}()
	NewLocalRunner(nil)
}

// TestLocalRunner_RunAutonomous_NilStatement 验证未绑定连接池时自治事务报错
func TestLocalRunner_RunAutonomous_NilStatement(t *testing.T) {
	runner := &LocalRunner{root: nil}
	err := runner.RunAutonomous(context.Background(), 0, func(context.Context) error { return nil })
	if err == nil {
		t.Fatal("未绑定连接池应返回错误")
	}
}

func TestPoolBindingIsolatesPools(t *testing.T) {
	root, done := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer done()
	other, closeOther := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
	defer closeOther()
	alias := root
	ctx := context.Background()
	if HasPoolBinding(ctx, root) {
		t.Fatal("裸上下文不应有绑定")
	}
	if err := NewLocalRunner(root).Run(ctx, func(outer context.Context) error {
		if !HasPoolBinding(outer, alias) || HasPoolBinding(outer, other) {
			t.Fatal("相同句柄与独立连接池判定错误")
		}
		if _, ok := FromContext(outer, alias); !ok {
			t.Fatal("同一根句柄应复用事务")
		}
		return NewLocalRunner(other).Run(outer, func(inner context.Context) error {
			if !HasPoolBinding(inner, alias) || !HasPoolBinding(inner, other) {
				t.Fatal("多数据源绑定互相覆盖")
			}
			return nil
		})
	}); err != nil {
		t.Fatal(err)
	}
}
