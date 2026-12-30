# 标准库迁移说明

这次升级改变了 HTTP 和数据库公开接口。使用旧接口的应用要同步修改源码。已有数据库表可以继续使用，事件和幂等组件沿用 [MySQL](../sql/mysql) 和 [PostgreSQL](../sql/pgsql) 的建表脚本。

## 路由与请求

| 调用位置 | 升级后的用法 |
| --- | --- |
| 路由注册 | 实现 `Routes(mux *http.ServeMux)`。使用 `mux.HandleFunc("GET /orders/{id}", getOrder)`，通过 `r.PathValue("id")` 读取参数 |
| 处理器 | 接受 `w http.ResponseWriter, r *http.Request`。业务上下文用 `r.Context()` |
| 中间件 | 返回 `func(http.Handler) http.Handler`。放行时调用 `next.ServeHTTP(w, r)`，提前响应后直接 `return` |
| 响应编码 | `response.For(r)` 取得编码器。`EncodeSuccess` 和 `EncodeFailure` 的前两个参数为 `w, r` |
| 访问日志、链路、访问记录 | 分别使用 `component/core/logger/httplog`、`component/core/traceid/httptrace`、`component/common/httprecord/recordhttp` |
| 客户端地址 | 使用 `component/core/utils/httputil.ClientIP(r)`，只有显式可信的代理可以提供转发地址 |

`ServeMux` 使用标准库的匹配规则。`GET` 同时匹配 `HEAD`，以斜杠结尾的模式匹配子树，精确匹配根路径使用 `/{$}`。升级时检查匿名路径、路由冲突和尾斜杠行为。完整例子见 [HTTP 服务和中间件](http.md)。

`handler.BindJSON(w, r, &input)` 接受单个 JSON 文档。仅兼容 `binding:"required"` 的非零值检查。其他字段约束、跨字段校验和业务规则请实现 `Validate() error`，校验失败会返回 `INVALID_BODY`。不要依赖未支持的标签进行输入校验。

## SQL 与事务

从 `db.Conn.DB()` 或 `database.Source.Root` 取得 `*sql.DB`。所有参与同一事务的仓储必须复用同一个指针。`tx.Exec` 返回 `tx.DBTX`，可直接使用 `ExecContext`、`QueryContext` 和 `QueryRowContext`。下面的业务查询使用 MySQL 占位符，PostgreSQL 使用 `$1`、`$2`。

```go
func markPaid(ctx context.Context, pool *sql.DB, runner tx.Runner, id int64) error {
    return runner.Run(ctx, func(ctx context.Context) error {
        _, err := tx.Exec(ctx, pool).ExecContext(ctx,
            "UPDATE orders SET paid = ? WHERE id = ?", true, id)
        return err
    })
}
```

事件和幂等模型的软删除字段 `DeleteTime` 使用 `*time.Time`，`nil` 表示未删除。写入时请提供主键，正式表结构没有自增主键。

必须在事务内执行的写入先调用 `tx.Require(ctx, pool)`。自定义事务执行器仅绑定从这个池开启的 `*sql.Tx`，并自行负责提交或回滚。已有外层事务调用 `ExecuteInTx`。详细约束见[组件使用注意事项](operations.md)。

数据库驱动仍使用 MySQL 驱动和 pgx 的标准库适配器。框架仓储记录执行失败和慢查询，不拼接绑定参数。业务直接调用 `database/sql` 时自行配置查询观测。外部连接池使用幂等结果缓存时，建议用 `NewGuardWithNamespace` 指定每个业务库的稳定名称。

测试用 `dbtest.New(t, dbtest.WithSQLFiles(...))` 创建独立数据库，返回连接池和清理函数。测试表结构由显式 SQL 定义。

## 日志

`logger.Info`、`logger.Error`、`logger.Access`、`logger.Binding` 等应用接口保持不变。底层使用 `log/slog`，文件仍分流写入 JSON。控制台使用标准文本格式，按原有彩色格式解析控制台的采集脚本需要调整。
