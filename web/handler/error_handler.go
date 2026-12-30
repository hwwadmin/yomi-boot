package handler

import (
	"context"
	"net/http"

	"github.com/hwwadmin/yomi-boot/errs"
	"github.com/hwwadmin/yomi-boot/logger"
	"github.com/hwwadmin/yomi-boot/web/httputil"
	"github.com/hwwadmin/yomi-boot/web/response"
)

// WriteBusinessError 输出失败响应
func WriteBusinessError(w http.ResponseWriter, req *http.Request, err error) {
	WriteBusinessErrorWithFallback(w, req, err, nil)
}

// WriteBusinessErrorWithFallback 输出失败响应；无法识别的 err 在提供 fallback 时改用 fallback
func WriteBusinessErrorWithFallback(w http.ResponseWriter, req *http.Request, err error, fallback error) {
	out := normalizeFailure(err, fallback)
	logFailure(req, out)
	response.For(req).EncodeFailure(w, req, out)
}

// LogRequestError 记录接口请求异常日志
func LogRequestError(req *http.Request, err error) {
	if err == nil {
		return
	}
	logFailure(req, normalizeFailure(err, nil))
}

// normalizeFailure 将超时/超限等收成框架哨兵供对外 code 使用。
// 哨兵不携带原错误；这里用 errs.WithCode 保住原因链，日志仍打收口前的错误。
func normalizeFailure(err, fallback error) error {
	if err == nil {
		if fallback != nil {
			return errs.Sentinel(fallback)
		}
		return errs.Sentinel(errs.ErrInternal)
	}

	if errs.Is(err, context.DeadlineExceeded) {
		return errs.WithCode(errs.ErrRequestTimeout, err)
	}
	var maxBytesErr *http.MaxBytesError
	if errs.As(err, &maxBytesErr) {
		return errs.WithCode(errs.ErrRequestBodyTooLarge, err)
	}

	var biz *errs.BizError
	if errs.As(err, &biz) {
		return err
	}

	if fallback != nil && !errs.Is(err, fallback) {
		return errs.WithCode(fallback, err)
	}

	return err
}

// logFailure 记录接口失败日志，附带请求信息、业务码与堆栈。
// 收口为哨兵时，error/stack 打原始原因，code 仍为对外哨兵。
func logFailure(req *http.Request, err error) {
	if err == nil {
		return
	}

	logged := err
	sentinel, cause, collapsed := errs.PublicCode(err)
	if collapsed && cause != nil {
		logged = cause
	}

	keysAndValues := []any{
		"error", logged,
		"stack", errs.Stack(logged),
	}
	var biz *errs.BizError
	if errs.As(logged, &biz) {
		keysAndValues = append(keysAndValues, "code", biz.Code, "message", biz.Message)
	} else if collapsed && sentinel != nil {
		if code := sentinel.Error(); code != "" && code != logged.Error() {
			keysAndValues = append(keysAndValues, "code", code)
		}
	}

	logCtx := context.Background()
	if r := req; r != nil {
		logCtx = r.Context()
		keysAndValues = append([]any{
			"method", r.Method,
			"path", r.URL.Path,
			"clientIP", httputil.ClientIP(req),
		}, keysAndValues...)
		if r.URL.RawQuery != "" {
			keysAndValues = append(keysAndValues, "query", logger.Masking(logCtx).MaskQuery(r.URL.RawQuery))
		}
	}
	logger.Error(logCtx, "接口请求异常", keysAndValues...)
}
