package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	sharederr "github.com/hwwadmin/yomi-boot/component/core/shared/error"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	ginjson "github.com/gin-gonic/gin/codec/json"
)

// BindJSON 绑定请求体 JSON，失败时写入业务异常并返回 false
func BindJSON(c *gin.Context, input any) bool {
	if err := bindSingleJSON(c.Request, input); err != nil {
		WriteBusinessError(c, JSONBindError(err))
		return false
	}

	return true
}

// 与 Gin 的 JSON 绑定使用相同的编解码器、选项和校验器，但必须读到请求体末尾。
func bindSingleJSON(req *http.Request, input any) error {
	if req == nil || req.Body == nil {
		return errors.New("请求体为空")
	}
	decoder := ginjson.API.NewDecoder(req.Body)
	if binding.EnableDecoderUseNumber {
		decoder.UseNumber()
	}
	if binding.EnableDecoderDisallowUnknownFields {
		decoder.DisallowUnknownFields()
	}
	if err := decoder.Decode(input); err != nil {
		return err
	}
	// 再解码一次可以同时检查解码器已预读的内容和底层读取错误（含请求超限）。
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("请求体只能包含一个 JSON 值")
		}
		return err
	}
	if binding.Validator != nil {
		return binding.Validator.ValidateStruct(input)
	}
	return nil
}

// JSONBindError 将 JSON 绑定错误映射为框架哨兵。对外 Error() 仍是哨兵，原因链保留字段路径。
func JSONBindError(err error) error {
	var maxBytesErr *http.MaxBytesError
	if errors.As(err, &maxBytesErr) {
		return errors.WithCode(sharederr.ErrRequestBodyTooLarge, err)
	}
	return errors.WithCode(sharederr.ErrInvalidBody, err)
}

// Handle 执行返回数据的用例并输出成功响应
func Handle[T any](c *gin.Context, fn func(ctx context.Context) (T, error)) {
	output, err := fn(c.Request.Context())
	if err != nil {
		WriteBusinessError(c, err)
		return
	}

	WriteSuccess(c, output)
}

// HandleVoid 执行无返回数据的用例并输出成功响应
func HandleVoid(c *gin.Context, fn func(ctx context.Context) error) {
	if err := fn(c.Request.Context()); err != nil {
		WriteBusinessError(c, err)
		return
	}

	WriteSuccess(c, nil)
}

// BindAndHandle 绑定请求体后执行返回数据的用例并输出成功响应
func BindAndHandle[TIn any, TOut any](c *gin.Context, execute func(ctx context.Context, input *TIn) (TOut, error)) {
	var input TIn
	if !BindJSON(c, &input) {
		return
	}

	Handle(c, func(ctx context.Context) (TOut, error) {
		return execute(ctx, &input)
	})
}

// BindAndHandleVoid 绑定请求体后执行无返回数据的用例并输出成功响应
func BindAndHandleVoid[TIn any](c *gin.Context, execute func(ctx context.Context, input *TIn) error) {
	var input TIn
	if !BindJSON(c, &input) {
		return
	}

	HandleVoid(c, func(ctx context.Context) error {
		return execute(ctx, &input)
	})
}

// BindAndHandleWithRequest 绑定请求体后执行需要 HTTP 请求对象的用例并输出成功响应
func BindAndHandleWithRequest[TIn any, TOut any](c *gin.Context, execute func(ctx context.Context, req *http.Request, input *TIn) (TOut, error)) {
	var input TIn
	if !BindJSON(c, &input) {
		return
	}

	Handle(c, func(ctx context.Context) (TOut, error) {
		return execute(ctx, c.Request, &input)
	})
}

// WriteSuccess 输出成功响应
func WriteSuccess(c *gin.Context, data any) {
	response.For(c).EncodeSuccess(c, data)
}

// WriteFailure 输出失败响应
func WriteFailure(c *gin.Context, err error) {
	WriteBusinessError(c, err)
}
