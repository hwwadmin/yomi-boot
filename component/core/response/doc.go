// Package response 定义 HTTP 响应编码和业务码解析契约。
// 响应处理器和访问记录通过 For 取得同一个请求级编码器。
// 标准应用在 server.Routing.Encoder 指定实现，独立 HTTP 服务可以安装 Middleware。
package response
