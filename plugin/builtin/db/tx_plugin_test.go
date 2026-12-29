package dbplugin

import (
	"context"
	"errors"
	"testing"

	"github.com/hwwadmin/yomi-boot/boot/app"
	"github.com/hwwadmin/yomi-boot/component/common/db/dbtest"
	"github.com/hwwadmin/yomi-boot/component/common/db/tx"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/plugin"
	"github.com/hwwadmin/yomi-boot/plugin/contract/database"
)

func TestLocalTxUsesBorrowedSource(t *testing.T) {
	root, cleanup := dbtest.New(t)
	defer cleanup()
	pool, err := root.DB()
	if err != nil {
		t.Fatal(err)
	}

	for _, dialect := range []enums.DbType{enums.MySQL, enums.Postgres} {
		t.Run(string(dialect), func(t *testing.T) {
			b := app.New(app.Options{AllowNoEntry: true})
			if err := b.Use(Definition(), TxDefinition()); err != nil {
				t.Fatal(err)
			}
			source := plugin.Value(database.Primary, nil, func(context.Context, plugin.Scope) (database.Source, error) {
				return database.Source{Root: root, Dialect: dialect}, nil
			}, nil)
			if err := b.Replace(DBName, plugin.Fixed(DBName, source)); err != nil {
				t.Fatal(err)
			}
			if err := b.Replace(TxName, plugin.Fixed(TxName, LocalTx())); err != nil {
				t.Fatal(err)
			}
			rollback := errors.New("intentional rollback")
			probe := &plugin.Resource{Open: func(ctx context.Context, s plugin.Scope) error {
				executor := plugin.MustGet(s, database.Tx)
				return executor.Run(ctx, func(ctx context.Context) error {
					if _, err := tx.Require(ctx, root); err != nil {
						return err
					}
					return rollback
				})
			}}
			if err := b.Use(plugin.Fixed("probe", plugin.Spec{Enabled: true, Requires: []plugin.Port{database.Tx.Port()}, New: func() plugin.Unit { return probe }})); err != nil {
				t.Fatal(err)
			}
			r, err := b.Build(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			err = r.Run(t.Context())
			var failure *app.LifecycleError
			if !errors.As(err, &failure) {
				t.Fatal(err)
			}
			if dialect == enums.MySQL && !errors.Is(err, rollback) {
				t.Fatal(err)
			}
			if dialect == enums.Postgres && failure.PluginID != TxName {
				t.Fatalf("expected dialect mismatch, got %v", err)
			}
			if err = pool.PingContext(t.Context()); err != nil {
				t.Fatalf("borrowed pool closed: %v", err)
			}
		})
	}
}
