package dbtest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync"

	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

// 仅测试连接池在实际 SQL 执行边界注入故障或同步并发操作。
type observer struct {
	driver.Driver
	mu     sync.RWMutex
	before func(context.Context, string) error
}

type watchedConnector struct {
	driver.Connector
	watch *observer
}

type watchedConn struct {
	driver.Conn
	watch *observer
}

func (c watchedConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return watchedConn{conn, c.watch}, nil
}

func (o *observer) run(ctx context.Context, q string) error {
	o.mu.RLock()
	f := o.before
	o.mu.RUnlock()
	if f != nil {
		return f(ctx, q)
	}
	return nil
}

func (c watchedConn) ExecContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Result, error) {
	if err := c.watch.run(ctx, q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.ExecerContext).ExecContext(ctx, q, args)
}

func (c watchedConn) QueryContext(ctx context.Context, q string, args []driver.NamedValue) (driver.Rows, error) {
	if err := c.watch.run(ctx, q); err != nil {
		return nil, err
	}
	return c.Conn.(driver.QueryerContext).QueryContext(ctx, q, args)
}

func (c watchedConn) BeginTx(ctx context.Context, opt driver.TxOptions) (driver.Tx, error) {
	return c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opt)
}

func (c watchedConn) Ping(ctx context.Context) error { return c.Conn.(driver.Pinger).Ping(ctx) }

func (c watchedConn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c watchedConn) IsValid() bool { return c.Conn.(driver.Validator).IsValid() }

func (c watchedConn) CheckNamedValue(v *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(v)
}

func BeforeSQL(pool *sql.DB, f func(context.Context, string) error) {
	watch := pool.Driver().(*sqlmeta.Driver).Driver.(*observer)
	watch.mu.Lock()
	defer watch.mu.Unlock()
	prev := watch.before
	watch.before = func(ctx context.Context, q string) error {
		if prev != nil {
			if err := prev(ctx, q); err != nil {
				return err
			}
		}
		return f(ctx, q)
	}
}

func openClient(port int, name string) (*sql.DB, error) {
	c, err := sqlmeta.New(enums.MySQL, dsn(port, name), 0)
	if err != nil {
		return nil, err
	}
	watch := &observer{Driver: c.Info.Driver}
	c.Info.Driver = watch
	c.Connector = watchedConnector{c.Connector, watch}
	return sql.OpenDB(c), nil
}
