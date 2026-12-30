// Package logger 提供控制台及分级文件日志、异步写入、滚动清理和脱敏。
// New 创建独立实例，BindContext 将其绑定到应用上下文，Close 排空并释放实例。
// HTTP 访问日志由 web/middleware 的 AccessLog 接入。
package logger
