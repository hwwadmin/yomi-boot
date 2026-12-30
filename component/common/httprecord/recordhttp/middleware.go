// Package recordhttp 提供 HTTP 访问记录采集与处理能力
//
// @author zwei
package recordhttp

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/common/httprecord"
	"github.com/hwwadmin/yomi-boot/component/core/accesslog"
	"github.com/hwwadmin/yomi-boot/component/core/appctx"
	"github.com/hwwadmin/yomi-boot/component/core/errors"
	"github.com/hwwadmin/yomi-boot/component/core/handler"
	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/masking"
	"github.com/hwwadmin/yomi-boot/component/core/response"
	sharederr "github.com/hwwadmin/yomi-boot/component/core/shared/error"
	"github.com/hwwadmin/yomi-boot/component/core/traceid"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
	"github.com/hwwadmin/yomi-boot/component/core/utils/utf8util"
)

// truncatedSuffix 是请求体或响应体超出采集限制时的截断标记
const truncatedSuffix = "...[truncated]"

// requestBodyReadFailed 是采集请求体失败时写入记录的正文
const requestBodyReadFailed = "读body失败"

// Identity 在请求结束时读取用户和客户端信息。无鉴权的应用可以传 nil。
type Identity func(context.Context) (userID int64, clientType string)

// HttpRecordMiddleware 表示 HTTP 访问记录采集中间件实例
type HttpRecordMiddleware struct {
	identity Identity
	svc      accesslog.Service
	cfg      httprecord.Config
	app      appctx.AppCtx
	mask     *masking.Service
}

// Handler 返回当前中间件实例对应的 HTTP 中间件处理器
// 在请求前后采集访问信息，并在请求结束后调用 accesslog.Service 处理
func (m *HttpRecordMiddleware) Handler() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !m.cfg.MiddlewareEnabled || m.shouldSkip(req.URL.Path) {
				next.ServeHTTP(w, req)
				return
			}

			// 后置阶段 req.Context() 可能已被后续中间件（如 httpguard）取消，
			// 投递记录须使用进入时的请求上下文
			ctx := req.Context()
			req, current := httputil.Observe(req)
			status := &httputil.Writer{ResponseWriter: w}
			w = status

			start := time.Now()
			requestAt := start
			// 只在需要记录响应体时额外复制响应字节。
			var blw *bodyRecordWriter
			if m.cfg.RecordResponseBody {
				blw = newBodyRecordWriter(w, m.cfg.MaxResponseBodySizeOrDefault())
				w = blw
			}

			var requestBody string
			var requestBodyTruncated bool
			// multipart、图片、二进制与访问日志一样不读正文，避免把上传内容读进记录；请求元数据仍采集
			if m.cfg.RecordRequestBody && !omitBodyByContentType(req.Header.Get("Content-Type")) {
				var err error
				requestBody, requestBodyTruncated, err = readRequestBodyForRecord(req, m.cfg.MaxRequestBodySizeOrDefault())
				if err != nil {
					logger.Warn(ctx, "读取请求体失败", "error", err)
					handler.WriteBusinessError(w, req, errors.Sentinel(sharederr.ErrInvalidBody))
					m.safeInvoke(ctx, m.buildRecord(status, req, requestAt, time.Since(start), requestBody, false, blw))
					return
				}
				// 截断残片不是合法 JSON，无法按字段脱敏；为避免敏感字段原文落盘，截断时不记正文
				if requestBodyTruncated {
					requestBody = ""
				} else {
					requestBody = m.mask.MaskJSON(requestBody)
				}
			}

			next.ServeHTTP(w, req)

			record := m.buildRecord(status, current(), requestAt, time.Since(start), requestBody, requestBodyTruncated, blw)
			m.safeInvoke(ctx, record)
		})
	}
}

// shouldSkip 判断当前请求路径是否命中跳过采集配置
func (m *HttpRecordMiddleware) shouldSkip(requestPath string) bool {
	currentPath := normalizePath(requestPath)
	for _, skipPath := range m.cfg.SkipPaths {
		if normalizePath(skipPath) == currentPath {
			return true
		}
	}
	return false
}

// safeInvoke 安全调用 accesslog.Service，捕获 panic 防止影响 HTTP 主链路
func (m *HttpRecordMiddleware) safeInvoke(ctx context.Context, record *accesslog.Record) {
	defer func() {
		if r := recover(); r != nil {
			logger.Warn(ctx, "HTTP 访问记录处理 panic", "panic", r)
		}
	}()

	if record == nil || m.svc == nil {
		return
	}

	m.svc.Handle(ctx, record)
}

// buildRecord 根据 请求上下文与采集结果组装访问记录快照
func (m *HttpRecordMiddleware) buildRecord(
	w *httputil.Writer, req *http.Request,
	requestAt time.Time,
	duration time.Duration,
	requestBody string,
	requestBodyTruncated bool,
	blw *bodyRecordWriter,
) *accesslog.Record {
	r := req
	skipResponseBody := blw == nil || blw.skipped || omitBodyByContentType(w.Header().Get("Content-Type"))
	truncated := blw != nil && blw.truncated && !skipResponseBody
	record := &accesslog.Record{
		ServiceType:           m.serviceType(),
		ServiceVersion:        m.serviceVersion(),
		TraceParent:           traceid.FromContext(req.Context()),
		RequestAt:             requestAt,
		Duration:              duration,
		Method:                r.Method,
		Path:                  r.URL.Path,
		Route:                 httputil.Route(req),
		ClientIP:              httputil.ClientIP(req),
		UserAgent:             r.UserAgent(),
		RequestBody:           requestBody,
		RequestBodyTruncated:  requestBodyTruncated,
		StatusCode:            w.Status(),
		ResponseBodyTruncated: truncated,
		ResponseWriteFailed:   blw != nil && blw.writeFailed,
	}

	if r.URL.RawQuery != "" {
		record.Query = m.mask.MaskQuery(r.URL.RawQuery)
	}

	record.RequestHeaders = collectRequestHeaders(r, m.mask)

	if m.identity != nil {
		record.UserID, record.ClientType = m.identity(r.Context())
	}

	// 截断残片不是合法 JSON，无法按字段脱敏；为避免敏感字段原文落盘，截断时不记正文。
	// multipart、图片、二进制不记正文，与访问日志一致
	if blw != nil && !blw.writeFailed && !blw.truncated && !skipResponseBody {
		record.ResponseBody = m.mask.MaskJSON(blw.recordedBody())
	}

	if record.ResponseBody != "" {
		record.BizCode, record.BizMsg = parseBizResponse(req, record.ResponseBody)
	}

	if record.StatusCode == 0 {
		record.StatusCode = http.StatusOK
	}

	return record
}

// serviceType 返回当前服务类型
func (m *HttpRecordMiddleware) serviceType() string {
	return m.app.Name()
}

// serviceVersion 返回当前服务版本号
func (m *HttpRecordMiddleware) serviceVersion() string {
	return m.app.Version()
}

// omitBodyByContentType 判断该 Content-Type 是否不采集正文。
// 范围与访问日志一致：multipart、图片，以及 octet-stream、pdf、zip、vnd 二进制。
func omitBodyByContentType(contentType string) bool {
	ct := strings.ToLower(contentType)
	switch {
	case strings.HasPrefix(ct, "multipart/"), strings.HasPrefix(ct, "image/"):
		return true
	case strings.Contains(ct, "octet-stream"),
		strings.Contains(ct, "application/pdf"),
		strings.Contains(ct, "application/zip"),
		strings.Contains(ct, "application/vnd."):
		return true
	default:
		return false
	}
}

// normalizePath 规范化请求路径，便于与 skip_paths 配置比对
func normalizePath(requestPath string) string {
	currentPath := path.Clean(strings.TrimSpace(requestPath))
	if currentPath == "." || currentPath == "/" {
		return "/"
	}
	return currentPath
}

// readRequestBodyForRecord 读取并还原请求体，返回用于记录输出的内容、是否截断，以及读取错误。
// maxSize == utf8util.Unlimited 时读取完整 body；否则仅读取 maxSize+1 字节用于判断是否截断。
// 读取失败时关闭 original 并返回错误，不把 body 替换成 http.NoBody。
func readRequestBodyForRecord(r *http.Request, maxSize int) (string, bool, error) {
	if r == nil || r.Body == nil {
		return "", false, nil
	}
	if maxSize == 0 {
		return "", false, nil
	}

	original := r.Body
	var recorded []byte
	var err error
	replayMax := maxSize
	if maxSize < 0 {
		recorded, err = io.ReadAll(original)
		replayMax = len(recorded)
	} else {
		recorded, err = io.ReadAll(io.LimitReader(original, int64(maxSize)+1))
	}
	if err != nil {
		_ = original.Close()
		return requestBodyReadFailed, false, err
	}
	httputil.ReplayRequestBody(r, original, recorded, replayMax)

	if len(recorded) == 0 {
		return "", false, nil
	}

	cut, truncated := utf8util.Cut(recorded, maxSize)
	if truncated {
		return string(cut) + truncatedSuffix, true, nil
	}
	return string(cut), false, nil
}

// bodyRecordWriter 包装 http.ResponseWriter，在写回客户端的同时采集响应体
type bodyRecordWriter struct {
	*httputil.Writer
	body        bytes.Buffer // body 是已采集的响应体内容
	maxSize     int          // maxSize 是响应体记录最大采集字节数；<0 表示不截断
	truncated   bool         // truncated 表示响应体是否因超出限制被截断
	skipped     bool         // skipped 表示按 Content-Type 跳过正文采集
	writeFailed bool         // 任一写入失败后，已采集的前缀不能用作完整业务响应
}

// newBodyRecordWriter 创建带响应体采集能力的 ResponseWriter 包装器
func newBodyRecordWriter(writer http.ResponseWriter, maxSize int) *bodyRecordWriter {
	return &bodyRecordWriter{
		Writer:  &httputil.Writer{ResponseWriter: writer},
		maxSize: maxSize,
	}
}

// Write 写入响应字节并同步采集记录内容
func (w *bodyRecordWriter) Write(b []byte) (int, error) {
	n, err := w.Writer.Write(b)
	if err != nil || n != len(b) {
		w.writeFailed = true
	} else if !w.writeFailed {
		w.capture(b)
	}
	return n, err
}

// WriteString 写入响应字符串并同步采集记录内容
func (w *bodyRecordWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

// capture 按 maxSize 限制采集响应体片段；maxSize < 0 表示不截断。
// multipart、图片、二进制不采集，客户端仍收到完整写出内容
func (w *bodyRecordWriter) capture(b []byte) {
	if w.skipped || w.truncated {
		return
	}
	if omitBodyByContentType(w.Header().Get("Content-Type")) {
		w.skipped = true
		return
	}
	if w.maxSize < 0 {
		_, _ = w.body.Write(b)
		return
	}
	if w.maxSize == 0 {
		return
	}

	remain := w.maxSize - w.body.Len()
	if remain <= 0 {
		w.truncated = true
		return
	}

	if len(b) > remain {
		_, _ = w.body.Write(b[:remain])
		w.truncated = true
		return
	}

	_, _ = w.body.Write(b)
}

// recordedBody 返回已采集响应体的合法 UTF-8 快照（超限时回退到字符边界）
func (w *bodyRecordWriter) recordedBody() string {
	if w == nil || w.maxSize == 0 {
		return ""
	}
	cut, _ := utf8util.Cut(w.body.Bytes(), w.maxSize)
	return string(cut)
}

// collectRequestHeaders 收集请求头，敏感键经注入的脱敏服务处理
func collectRequestHeaders(r *http.Request, mask *masking.Service) map[string]string {
	if r == nil || len(r.Header) == 0 {
		return nil
	}

	headers := make(map[string]string, len(r.Header))
	for key, values := range r.Header {
		if len(values) == 0 {
			continue
		}
		value := strings.Join(values, ",")
		if mask.ShouldMask(key) {
			value = mask.Mask(key, value)
		}
		headers[key] = value
	}
	return headers
}

// parseBizResponse 从响应 JSON 中解析业务 code 与 msg（经已注册 Encoder.Parse）
func parseBizResponse(req *http.Request, body string) (code, msg string) {
	parsed, ok := response.For(req).Parse([]byte(body))
	if !ok {
		return "", ""
	}
	return parsed.Code, parsed.Msg
}

// Middleware 返回基于 accesslog.Service 与配置注入的 HTTP 中间件（func(http.Handler) http.Handler）
// svc 为可选依赖（为 nil 时跳过记录处理），app 为必填依赖缺失时启动期 fail-fast，
// mask 为注入的统一脱敏服务；是否调用脱敏由 cfg.MaskSensitive 在组件内聚判定
func Middleware(svc accesslog.Service, cfg httprecord.Config, app appctx.AppCtx, mask *masking.Service, identity Identity) func(http.Handler) http.Handler {
	if app == nil {
		panic("httprecord: Middleware app 不能为 nil")
	}
	// 脱敏开关内聚在组件：关闭时不持有脱敏服务，各采集面全部原文直出
	if !cfg.MaskSensitive {
		mask = nil
	}
	return (&HttpRecordMiddleware{
		identity: identity,
		svc:      svc,
		cfg:      cfg,
		app:      app,
		mask:     mask,
	}).Handler()
}
