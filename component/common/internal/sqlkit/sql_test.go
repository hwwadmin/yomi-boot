package sqlkit

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/shared/enums"
	"github.com/hwwadmin/yomi-boot/internal/sqlmeta"
)

type logSink struct{ lines []string }

func (l *logSink) Log(_ context.Context, level logger.Level, msg string, args ...any) {
	l.lines = append(l.lines, string(level)+" "+msg+fmt.Sprint(args...))
}

func TestTraceAndBind(t *testing.T) {
	conn, err := sqlmeta.New(enums.Postgres, "host=localhost user=app dbname=test sslmode=disable", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	pool := sql.OpenDB(conn)
	defer func() { _ = pool.Close() }()
	query := Bind(pool, "SELECT * FROM test WHERE id=? AND token=?")
	if query != "SELECT * FROM test WHERE id=$1 AND token=$2" {
		t.Fatal(query)
	}
	sink := &logSink{}
	ctx := logger.Binding{Sink: sink}.BindContext(t.Context())
	trace(ctx, pool, time.Now(), query, 0, sql.ErrNoRows)
	trace(ctx, pool, time.Now(), query, 1, nil)
	trace(ctx, pool, time.Now().Add(-2*time.Second), query, 1, nil)
	trace(ctx, pool, time.Now(), query, 0, fmt.Errorf("sensitive bound value"))
	if len(sink.lines) != 2 || !strings.HasPrefix(sink.lines[0], "warn 慢 SQL") || !strings.HasPrefix(sink.lines[1], "error SQL 执行失败") || strings.Contains(sink.lines[1], "sensitive") {
		t.Fatal(sink.lines)
	}
}
