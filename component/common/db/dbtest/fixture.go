package dbtest

import (
	"database/sql"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

type table interface{ TableName() string }

// Fixture helpers use db tags on the framework test models. Schema comes from sql/mysql and sql/pgsql.
func fields(v reflect.Value, scan bool) ([]string, []any) {
	var columns []string
	var args []any
	for i := 0; i < v.NumField(); i++ {
		col := v.Type().Field(i).Tag.Get("db")
		if col == "" {
			continue
		}
		f := v.Field(i)
		if scan {
			args = append(args, f.Addr().Interface())
		} else {
			if f.IsZero() && (col == "create_time" || col == "update_time") {
				f.Set(reflect.ValueOf(time.Now()))
			}
			if f.IsZero() && col == "status" {
				continue
			}
			args = append(args, f.Interface())
		}
		columns = append(columns, col)
	}
	return columns, args
}

func Insert(pool *sql.DB, value any) error {
	v := reflect.ValueOf(value).Elem()
	if v.Kind() == reflect.Slice {
		for i := 0; i < v.Len(); i++ {
			row := v.Index(i)
			if row.Kind() != reflect.Pointer {
				row = row.Addr()
			}
			if err := Insert(pool, row.Interface()); err != nil {
				return err
			}
		}
		return nil
	}
	columns, args := fields(v, false)
	placeholders := make([]string, len(columns))
	pg := sqlmeta.Info(pool).Dialect == enums.Postgres
	for i := range placeholders {
		placeholders[i] = "?"
		if pg {
			placeholders[i] = fmt.Sprint("$", i+1)
		}
	}
	q := "INSERT INTO " + value.(table).TableName() + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Join(placeholders, ",") + ")"
	_, err := pool.Exec(q, args...)
	return err
}

// Read queries stored rows independently of the repository code under test.
func Read(pool *sql.DB, dest any, where string, args ...any) error {
	v := reflect.ValueOf(dest).Elem()
	multi := v.Kind() == reflect.Slice
	typ := v.Type()
	if multi {
		typ = typ.Elem()
		v.SetZero()
	}
	item := reflect.New(typ).Elem()
	columns, _ := fields(item, true)
	q := "SELECT " + strings.Join(columns, ",") + " FROM " + item.Interface().(table).TableName() + " WHERE " + where + " ORDER BY id"
	if !multi {
		q += " LIMIT 1"
	}
	if sqlmeta.Info(pool).Dialect == enums.Postgres {
		for i := range args {
			q = strings.Replace(q, "?", fmt.Sprint("$", i+1), 1)
		}
	}
	rows, err := pool.Query(q, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		row := reflect.New(typ).Elem()
		_, args := fields(row, true)
		if err := rows.Scan(args...); err != nil {
			return err
		}
		if !multi {
			v.Set(row)
			return nil
		}
		v.Set(reflect.Append(v, row))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !multi {
		return sql.ErrNoRows
	}
	return nil
}

func OtherPool(t testing.TB) *sql.DB {
	t.Helper()
	pool, cleanup := New(t)
	t.Cleanup(cleanup)
	return pool
}

func SoftDelete(pool *sql.DB, table string, id int64) error {
	q := "UPDATE " + table + " SET delete_time=CURRENT_TIMESTAMP WHERE id="
	if sqlmeta.Info(pool).Dialect == enums.Postgres {
		q += "$1"
	} else {
		q += "?"
	}
	_, err := pool.Exec(q, id)
	return err
}
