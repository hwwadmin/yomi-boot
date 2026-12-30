// Package httputil 标准库 HTTP 请求相关的工具函数
//
// @author zwei
package httputil

import (
	"io"
	"math"
	"net/http"
	"strings"
)

// replayBody 保留未消费的前缀。多个中间件采集同一正文时可直接共用已读部分。
type replayBody struct {
	data []byte
	rest io.ReadCloser
}

func (b *replayBody) Read(p []byte) (int, error) {
	if len(b.data) > 0 {
		n := copy(p, b.data)
		b.data = b.data[n:]
		return n, nil
	}
	if b.rest == nil {
		return 0, io.EOF
	}
	return b.rest.Read(p)
}

func (b *replayBody) Close() error {
	if b.rest == nil {
		return nil
	}
	return b.rest.Close()
}

// ReadRequestBody 读取最多 limit+1 字节以识别截断，负值读取全部，零值跳过。
// 成功时自动还原正文。返回的切片只读，失败时返回已读前缀，调用方决定如何处理读取错误。
func ReadRequestBody(r *http.Request, limit int) ([]byte, error) {
	if r == nil || r.Body == nil || limit == 0 {
		return nil, nil
	}
	if body, ok := r.Body.(*replayBody); ok {
		if limit > 0 && len(body.data) > limit {
			return body.data[:limit+1], nil
		}
		if body.rest == nil {
			return body.data, nil
		}
	}
	original := r.Body
	var reader io.Reader = original
	if limit > 0 && int64(limit) < math.MaxInt64 {
		reader = io.LimitReader(original, int64(limit)+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		_ = original.Close()
		return data, err
	}
	if limit < 0 {
		limit = len(data)
	}
	ReplayRequestBody(r, original, data, limit)
	return data, nil
}

// ReplayRequestBody 完整读取后关闭原始正文，截断时保留剩余流并转交关闭责任。
func ReplayRequestBody(r *http.Request, original io.ReadCloser, recorded []byte, maxSize int) {
	if r == nil {
		return
	}
	if original == nil {
		r.Body = http.NoBody
		return
	}
	body := &replayBody{data: recorded}
	if len(recorded) > max(maxSize, 0) {
		body.rest = original
	} else {
		_ = original.Close()
		if len(recorded) == 0 {
			r.Body = http.NoBody
			return
		}
	}
	r.Body = body
}

// OmitBodyReason 根据 Content-Type 返回必须省略正文的原因；可记录时返回空
func OmitBodyReason(ct string) string {
	ct = strings.ToLower(ct)
	switch {
	case strings.HasPrefix(ct, "multipart/"):
		return "file_upload"
	case strings.HasPrefix(ct, "image/"):
		return "image_content"
	case strings.Contains(ct, "octet-stream"),
		strings.Contains(ct, "application/pdf"),
		strings.Contains(ct, "application/zip"),
		strings.Contains(ct, "application/vnd."):
		return "binary_content"
	default:
		return ""
	}
}
