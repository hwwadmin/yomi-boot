package handler

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	sharederr "github.com/hwwadmin/yomi-boot/component/core/shared/error"
)

// BindJSON 绑定请求体 JSON，失败时写入业务异常并返回 false
func BindJSON(w http.ResponseWriter, req *http.Request, input any) bool {
	if err := bindSingleJSON(req, input); err != nil {
		WriteBusinessError(w, req, JSONBindError(err))
		return false
	}

	return true
}

// 只接受单个 JSON 文档，必须读到请求体末尾。
func bindSingleJSON(req *http.Request, input any) error {
	if req == nil || req.Body == nil {
		return errors.New("请求体为空")
	}
	decoder := json.NewDecoder(req.Body)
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
	return validateInput(input)
}

// Validate 可承载业务校验。保留原有请求结构中 required 非零值约束。
func validateInput(input any) error {
	if v, ok := input.(interface{ Validate() error }); ok {
		if err := v.Validate(); err != nil {
			return err
		}
	}
	return validateRequired(reflect.ValueOf(input), 0)
}

func validateRequired(v reflect.Value, depth int) error {
	if depth > 128 {
		return errors.New("请求结构嵌套过深")
	}
	for v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return nil
		}
		v = v.Elem()
	}
	if v.Kind() == reflect.Slice || v.Kind() == reflect.Array {
		for i := 0; i < v.Len(); i++ {
			if err := validateRequired(v.Index(i), depth+1); err != nil {
				return err
			}
		}
	}
	if v.Kind() != reflect.Struct {
		return nil
	}
	for i := 0; i < v.NumField(); i++ {
		field := v.Type().Field(i)
		tag := field.Tag.Get("binding")
		if !field.IsExported() || tag == "-" {
			continue
		}
		value := v.Field(i)
		if slices.Contains(strings.Split(tag, ","), "required") && value.IsZero() {
			return errors.Newf("缺少请求字段 %s", field.Name)
		}
		if value.Kind() == reflect.Struct || value.Kind() == reflect.Pointer || value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
			if err := validateRequired(value, depth+1); err != nil {
				return err
			}
		}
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
func Handle[T any](w http.ResponseWriter, req *http.Request, fn func(ctx context.Context) (T, error)) {
	output, err := fn(req.Context())
	if err != nil {
		WriteBusinessError(w, req, err)
		return
	}

	WriteSuccess(w, req, output)
}

// HandleVoid 执行无返回数据的用例并输出成功响应
func HandleVoid(w http.ResponseWriter, req *http.Request, fn func(ctx context.Context) error) {
	if err := fn(req.Context()); err != nil {
		WriteBusinessError(w, req, err)
		return
	}

	WriteSuccess(w, req, nil)
}

// BindAndHandle 绑定请求体后执行返回数据的用例并输出成功响应
func BindAndHandle[TIn any, TOut any](w http.ResponseWriter, req *http.Request, execute func(ctx context.Context, input *TIn) (TOut, error)) {
	var input TIn
	if !BindJSON(w, req, &input) {
		return
	}

	Handle(w, req, func(ctx context.Context) (TOut, error) {
		return execute(ctx, &input)
	})
}

// BindAndHandleVoid 绑定请求体后执行无返回数据的用例并输出成功响应
func BindAndHandleVoid[TIn any](w http.ResponseWriter, req *http.Request, execute func(ctx context.Context, input *TIn) error) {
	var input TIn
	if !BindJSON(w, req, &input) {
		return
	}

	HandleVoid(w, req, func(ctx context.Context) error {
		return execute(ctx, &input)
	})
}

// BindAndHandleWithRequest 绑定请求体后执行需要 HTTP 请求对象的用例并输出成功响应
func BindAndHandleWithRequest[TIn any, TOut any](w http.ResponseWriter, req *http.Request, execute func(ctx context.Context, req *http.Request, input *TIn) (TOut, error)) {
	var input TIn
	if !BindJSON(w, req, &input) {
		return
	}

	Handle(w, req, func(ctx context.Context) (TOut, error) {
		return execute(ctx, req, &input)
	})
}

// WriteSuccess 输出成功响应
func WriteSuccess(w http.ResponseWriter, req *http.Request, data any) {
	response.For(req).EncodeSuccess(w, req, data)
}

// WriteFailure 输出失败响应
func WriteFailure(w http.ResponseWriter, req *http.Request, err error) {
	WriteBusinessError(w, req, err)
}
