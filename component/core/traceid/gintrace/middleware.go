// Package gintrace 将 W3C 链路上下文接入 Gin。
package gintrace

import (
	"github.com/gin-gonic/gin"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
)

func Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request = traceid.StartRequest(c.Request, c.Writer.Header())
		c.Next()
	}
}

// GetTraceparent 从 Gin 请求上下文读取本跳 traceparent。
func GetTraceparent(c *gin.Context) string {
	if c == nil || c.Request == nil {
		return ""
	}
	return traceid.FromContext(c.Request.Context())
}
