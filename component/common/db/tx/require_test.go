package tx

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestRequireExactRoot(t *testing.T) {
	t.Run("mysql", func(t *testing.T) {
		db, cleanup := dbtest.New(t, dbtest.WithTables(txTestModel{}))
		t.Cleanup(cleanup)
		checkRequire(t, db)
	})
	t.Run("postgres", func(t *testing.T) {
		port, name, cleanup := dbtest.PostgresStartInfo(t)
		t.Cleanup(cleanup)
		dsn := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable", dbtest.Host, port, dbtest.PostgresUser, dbtest.PostgresPassword, name)
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		pool, err := db.DB()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := pool.Close(); err != nil {
				t.Error(err)
			}
		})
		if err = db.AutoMigrate(&txTestModel{}); err != nil {
			t.Fatal(err)
		}
		checkRequire(t, db)
	})
}

func checkRequire(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, ctx := range []context.Context{t.Context(), WithContext(t.Context(), db, db)} {
		if _, err := Require(ctx, db); !errors.Is(err, ErrTransactionRequired) {
			t.Fatalf("accepted ordinary connection: %v", err)
		}
	}
	rollback := errors.New("force rollback")
	err := NewLocalRunner(db).Run(t.Context(), func(ctx context.Context) error {
		if _, err := Require(ctx, db.Session(&gorm.Session{})); !errors.Is(err, ErrTransactionRequired) {
			return errors.New("accepted a derived root")
		}
		active, err := Require(ctx, db)
		if err != nil {
			return err
		}
		if err = active.Create(&txTestModel{ID: 42, Name: "rollback"}).Error; err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	var rows int64
	if err = db.Model(&txTestModel{}).Count(&rows).Error; err != nil || rows != 0 {
		t.Fatalf("rows=%d err=%v", rows, err)
	}
}
