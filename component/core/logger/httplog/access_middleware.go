package httplog

import (
	"context"
	"math/rand"
	"net/http"
	"path"
	"runtime/debug"
	"strings"
	"time"

	"github.com/hwwadmin/yomi-boot/component/core/logger"
	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
)

// accessRandFloat64 采样用随机源，单测可替换
var accessRandFloat64 = rand.Float64

// Middleware 返回成对写入 access 文件的 HTTP 中间件（入站 / 出站各一条）
func Middleware(cfg logger.AccessConfig) func(http.Handler) http.Handler {
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = 8192
	}
	if cfg.MaxFieldBytes <= 0 {
		cfg.MaxFieldBytes = 1024
	}
	sampleRate := cfg.SampleRateOrDefault()
	skip := make(map[string]struct{}, len(cfg.SkipPaths))
	for _, p := range cfg.SkipPaths {
		skip[normalizePath(p)] = struct{}{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if !cfg.EnabledOrDefault() {
				next.ServeHTTP(w, req)
				return
			}
			reqPath := ""
			if req != nil && req.URL != nil {
				reqPath = req.URL.Path
			}
			if _, ok := skip[normalizePath(reqPath)]; ok {
				next.ServeHTTP(w, req)
				return
			}

			ctx := requestContext(req)
			mask := logger.Masking(ctx)
			method := ""
			var ua, query string
			if req != nil {
				method = req.Method
				ua = req.UserAgent()
				if req.URL != nil {
					query = mask.MaskQuery(req.URL.RawQuery)
				}
			}
			clientIP := httputil.ClientIP(req)

			reqBody := captureRequestBody(req, cfg, mask)
			var reqHeaders map[string]string
			if req != nil {
				reqHeaders = collectHeaders(req.Header, cfg, mask)
			}

			// —— 入站快照：先缓冲，不落盘 ——
			inboundKV := []any{
				"direction", logger.DirectionInbound,
				"method", method,
				"path", reqPath,
				"client_ip", clientIP,
			}
			if ua != "" {
				inboundKV = append(inboundKV, "user_agent", ua)
			}
			if query != "" {
				inboundKV = append(inboundKV, "query", query)
			}
			if reqBody.ContentType != "" {
				inboundKV = append(inboundKV, "request_content_type", reqBody.ContentType)
			}
			if reqBody.Bytes > 0 {
				inboundKV = append(inboundKV, "request_bytes", reqBody.Bytes)
			}
			if len(reqHeaders) > 0 {
				inboundKV = append(inboundKV, "request_headers", reqHeaders)
			}
			if reqBody.Value != "" {
				inboundKV = append(inboundKV, "request_body", reqBody.Value)
			}
			if reqBody.OmittedReason != "" {
				inboundKV = append(inboundKV, "body_omitted_reason", reqBody.OmittedReason)
			}

			blw := newAccessBodyWriter(w, cfg.MaxBodyBytes, cfg.RecordBody)
			req, current := httputil.Observe(req)
			start := time.Now()
			next.ServeHTTP(blw, req)
			req = current()

			// —— 出站快照 + 采样判定后成对落盘 ——
			// 出站段 panic 不上抛（响应已写出），但必须留痕，否则对应请求的 access 日志会无声缺失
			defer func() {
				if p := recover(); p != nil {
					logger.Error(ctx, "access 出站落盘 panic", "method", method, "path", reqPath, "panic", p, "stack", string(debug.Stack()))
				}
			}()

			route := httputil.Route(req)
			if route == "" {
				route = reqPath
			}
			status := blw.Status()
			if !blw.writeFailed && !shouldKeepAccess(status, sampleRate) {
				return
			}

			respCT := blw.Header().Get("Content-Type")
			respBody := blw.captureResult(cfg, mask, respCT)
			respHeaders := collectHeaders(blw.Header(), cfg, mask)

			outboundKV := []any{
				"direction", logger.DirectionOutbound,
				"method", method,
				"path", reqPath,
				"route", route,
				"status", status,
				"duration_ms", time.Since(start).Milliseconds(),
				"client_ip", clientIP,
			}
			if ua != "" {
				outboundKV = append(outboundKV, "user_agent", ua)
			}
			if query != "" {
				outboundKV = append(outboundKV, "query", query)
			}
			if respCT != "" {
				outboundKV = append(outboundKV, "response_content_type", respCT)
			}
			if blw.writeFailed {
				outboundKV = append(outboundKV, "response_write_failed", true)
			}
			if blw.Size() > 0 || blw.writeFailed {
				outboundKV = append(outboundKV, "response_bytes", max(blw.Size(), 0))
			}
			if len(respHeaders) > 0 {
				outboundKV = append(outboundKV, "response_headers", respHeaders)
			}
			if respBody.Value != "" {
				outboundKV = append(outboundKV, "response_body", respBody.Value)
			}
			if respBody.OmittedReason != "" {
				outboundKV = append(outboundKV, "body_omitted_reason", respBody.OmittedReason)
			}

			logger.Access(ctx, "http inbound", inboundKV...)
			logger.Access(requestContext(req), "http outbound", outboundKV...)
		})
	}
}

// requestContext 从 请求上下文取出请求 context，缺失时返回 Background
func requestContext(req *http.Request) context.Context {
	if req == nil {
		return context.Background()
	}
	return req.Context()
}

// normalizePath 规范化路径便于与 skip_paths 比对
func normalizePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return "/"
	}
	cleaned := path.Clean(p)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	return cleaned
}

// shouldKeepAccess 决定是否落盘：status>=400 必采；否则按 sample_rate
func shouldKeepAccess(status int, rate float64) bool {
	if status >= 400 {
		return true
	}
	return shouldSample(rate)
}

// shouldSample 按采样率决定是否记录成功请求；rate>=1 全量
func shouldSample(rate float64) bool {
	if rate >= 1 {
		return true
	}
	if rate <= 0 {
		return true
	}
	return accessRandFloat64() < rate
}
