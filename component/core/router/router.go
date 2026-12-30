package router

import (
	"fmt"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/hwwadmin/yomi-boot/component/core/utils/httputil"
)

type Registrar interface{ Routes(*http.ServeMux) }

type Middleware = func(http.Handler) http.Handler

// NewRouter 在前缀匹配前执行中间件，鉴权及访问日志始终使用原请求路径。
func NewRouter(name string, registrars []Registrar, middlewares []Middleware, trustedProxies []string) (http.Handler, error) {
	proxies, err := httputil.TrustedProxies(trustedProxies)
	if err != nil {
		return nil, fmt.Errorf("配置可信代理失败: %w", err)
	}
	mux := http.NewServeMux()
	for _, reg := range registrars {
		if reg != nil {
			reg.Routes(mux)
		}
	}
	var h http.Handler = mux
	if prefix := strings.TrimRight(name, "/"); prefix != "" {
		if !strings.HasPrefix(prefix, "/") {
			prefix = "/" + prefix
		}
		h = mount(prefix, mux)
	}
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	return proxies(h), nil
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
		sub := r.WithContext(r.Context())
		u := *r.URL
		u.Path = strings.TrimPrefix(u.Path, prefix)
		u.RawPath = strings.TrimPrefix(escaped, escapedPrefix)
		sub.URL = &u
		out := &mountWriter{Writer: &httputil.Writer{ResponseWriter: w}, prefix: escapedPrefix, requestURL: u}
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
