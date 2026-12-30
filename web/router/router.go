package router

import (
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/hwwadmin/yomi-boot/web/httputil"
)

// Registrar 使用 ServeMux 模式注册路由。测试可用相同注册入口核对接口清单。
type Registrar interface {
	Routes(register func(string, http.HandlerFunc))
}

type Middleware = func(http.Handler) http.Handler

// NewRouter 在前缀匹配前执行中间件，鉴权及访问日志始终使用原请求路径。
func NewRouter(name string, registrars []Registrar, middlewares []Middleware, trustedProxies []string) (http.Handler, error) {
	proxies, err := httputil.TrustedProxies(trustedProxies)
	if err != nil {
		return nil, fmt.Errorf("配置可信代理失败: %w", err)
	}
	mux := http.NewServeMux()
	register := func(pattern string, handler http.HandlerFunc) { mux.HandleFunc(pattern, handler) }
	for _, reg := range registrars {
		if reg != nil {
			reg.Routes(register)
		}
	}
	var h http.Handler = mux
	prefix := strings.TrimRight(name, "/")
	if prefix != "" {
		if !strings.HasPrefix(prefix, "/") {
			prefix = "/" + prefix
		}
		h = mount(prefix, mux)
	}
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	if len(middlewares) == 0 {
		return proxies(h), nil
	}
	// 权限中间件需要在派发前拿到完整路由模板。仍由 ServeMux 执行方法匹配和参数提取。
	escapedPrefix := (&url.URL{Path: prefix}).EscapedPath()
	return proxies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Pattern = ""
		if prefix == "" {
			_, r.Pattern = mux.Handler(r)
		} else if strings.HasPrefix(r.URL.EscapedPath(), escapedPrefix+"/") {
			sub := subRequest(r, prefix, escapedPrefix)
			_, sub.Pattern = mux.Handler(sub)
			if route := httputil.Route(sub); route != "" {
				r.Pattern = prefix + route
			}
		}
		h.ServeHTTP(w, r)
	})), nil
}

func subRequest(r *http.Request, prefix, escapedPrefix string) *http.Request {
	sub := r.WithContext(r.Context())
	u := *r.URL
	u.Path = strings.TrimPrefix(u.Path, prefix)
	u.RawPath = strings.TrimPrefix(r.URL.EscapedPath(), escapedPrefix)
	sub.URL = &u
	return sub
}

// mount 仅去掉整个路径段。外层中间件按原始路径执行，内层 ServeMux 负责模式和路径参数。
func mount(prefix string, mux *http.ServeMux) http.Handler {
	escapedPrefix := (&url.URL{Path: prefix}).EscapedPath()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped := r.URL.EscapedPath()
		if escaped == escapedPrefix {
			target := url.URL{Path: prefix + "/", RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
			return
		}
		if !strings.HasPrefix(escaped, escapedPrefix+"/") {
			http.NotFound(w, r)
			return
		}
		sub := subRequest(r, prefix, escapedPrefix)
		out := &mountWriter{Writer: &httputil.Writer{ResponseWriter: w}, prefix: escapedPrefix, requestURL: *sub.URL}
		mux.ServeHTTP(out, sub)
		if route := httputil.Route(sub); route != "" {
			r.Pattern = prefix + route
		}
	})
}

// ServeMux 的规范路径重定向针对子路径生成。只给规范化或补尾斜杠的目标恢复前缀。
type mountWriter struct {
	*httputil.Writer
	prefix     string
	requestURL url.URL
}

func (w *mountWriter) WriteHeader(code int) {
	if !w.Written() && (code == http.StatusTemporaryRedirect || code == http.StatusMovedPermanently) {
		loc := w.Header().Get("Location")
		target, err := url.Parse(loc)
		if err == nil && strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") && target.RawQuery == w.requestURL.RawQuery {
			clean := path.Clean(w.requestURL.Path)
			if target.Path != w.requestURL.Path && (target.Path == clean || target.Path == clean+"/") {
				w.Header().Set("Location", w.prefix+loc)
			}
		}
	}
	w.Writer.WriteHeader(code)
}
