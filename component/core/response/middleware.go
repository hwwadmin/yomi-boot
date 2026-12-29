package response

import "github.com/gin-gonic/gin"

type encoderKey struct{}

// Middleware 将本应用的编码器绑定给请求，响应写入和记录解析使用同一实例。
func Middleware(enc Encoder) gin.HandlerFunc {
	if enc == nil {
		enc = DefaultEncoder{}
	}
	return func(c *gin.Context) {
		c.Set(encoderKey{}, enc)
		c.Next()
	}
}

// For 返回当前请求的编码器。没有安装中间件时使用 DefaultEncoder。
func For(c *gin.Context) Encoder {
	if c != nil {
		if value, ok := c.Get(encoderKey{}); ok {
			return value.(Encoder)
		}
	}
	return DefaultEncoder{}
}
