package tx

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
)

func TestRequireExactRoot(t *testing.T) {
	t.Run("mysql", func(t *testing.T) {
		db, cleanup := dbtest.New(t, dbtest.WithSQL("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"))
		t.Cleanup(cleanup)
		checkRequire(t, db)
	})
	t.Run("postgres", func(t *testing.T) {
		port, name, cleanup := dbtest.PostgresStartInfo(t)
		t.Cleanup(cleanup)
		dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", dbtest.Host, port, dbtest.PostgresUser, dbtest.PostgresPassword, name)
		db, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatal(err)
		}
		pool := db
		t.Cleanup(func() {
			if err := pool.Close(); err != nil {
				t.Error(err)
			}
		})
		if _, err = db.Exec("CREATE TABLE tx_test_model(id BIGINT PRIMARY KEY,name varchar(80))"); err != nil {
			t.Fatal(err)
		}
		checkRequire(t, db)
	})
}

func checkRequire(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, ctx := range []context.Context{t.Context(), WithContext(t.Context(), db, nil)} {
		if _, err := Require(ctx, db); !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("accepted ordinary connection: %v", err)
		}
	}
	other := dbtest.OtherPool(t)
	rollback := errors.New("force rollback")
	err := NewLocalRunner(db).Run(t.Context(), func(ctx context.Context) error {
		if _, err := Require(ctx, other); !errors.Is(err, ErrTransactionRequired) {
			return errors.New("accepted a derived root")
		}
		active, err := Require(ctx, db)
		if err != nil {
			return err
		}
		if _, err = active.ExecContext(ctx, "INSERT INTO tx_test_model VALUES(42,'rollback')"); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var rows int64
	if err = db.QueryRow("SELECT COUNT(*) FROM tx_test_model WHERE 1=1").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows=%d err=%v", rows, err)
	}
}
