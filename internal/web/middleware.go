package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"

	"github.com/lingeringdawn/ldfrp-panel/internal/auth"
	"github.com/lingeringdawn/ldfrp-panel/internal/store"
)

// sessionCookie 是会话 cookie 的名字。
const sessionCookie = "ldfrp_sid"

// contextKey 避免与其他包的 context 键冲突。
type contextKey string

const (
	ctxSession contextKey = "session"
	ctxUser    contextKey = "user"
)

// middleware 是标准的处理器装饰器。
type middleware func(http.Handler) http.Handler

// chain 按书写顺序套中间件：第一个最外层。
func chain(h http.Handler, mws ...middleware) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}

	return h
}

// recoverer 兜住处理器里的 panic。
//
// 没有它的话一个 nil 解引用会让整个进程退出，所有在线连接一起断。
func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				s.log.Error("处理器 panic",
					"path", r.URL.Path,
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)

				http.Error(w, "服务器内部错误", http.StatusInternalServerError)
			}
		}()

		next.ServeHTTP(w, r)
	})
}

// securityHeaders 加一组基础安全响应头。
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()

		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "SAMEORIGIN")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		// 模板里的样式与脚本都是同源或内联，这里不允许外部脚本
		h.Set("Content-Security-Policy",
			"default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; "+
				"script-src 'self' 'unsafe-inline'; connect-src 'self'; form-action 'self'; "+
				"frame-ancestors 'self'; base-uri 'none'")

		if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		next.ServeHTTP(w, r)
	})
}

// requestLog 记录慢请求和错误，正常请求只记 debug。
func (s *Server) requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()

		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)

		elapsed := time.Since(start)

		// 静态资源和健康检查太吵，跳过
		if strings.HasPrefix(r.URL.Path, "/static/") || r.URL.Path == "/healthz" {
			return
		}

		level := "debug"

		switch {
		case rec.status >= 500:
			level = "error"
		case rec.status >= 400:
			level = "warn"
		case elapsed > 500*time.Millisecond:
			level = "warn"
		}

		args := []any{
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"ms", elapsed.Milliseconds(),
		}

		switch level {
		case "error":
			s.log.Error("请求失败", args...)
		case "warn":
			s.log.Warn("请求异常", args...)
		default:
			s.log.Debug("请求", args...)
		}
	})
}

// loadSession 解析会话并挂到 context 上。
//
// 这里不强制登录：公开页面也要能读到 CSRF token。
func (s *Server) loadSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()

		cookie, err := r.Cookie(sessionCookie)

		if err == nil && cookie.Value != "" {
			sess, err := s.sessions.Lookup(ctx, cookie.Value)

			switch {
			case err == nil:
				user, uerr := s.users.FindByID(ctx, sess.UserID)

				// 待审核的账号也放行：他要能进来看「等待放行」那几个字，
				// 否则登录成功却立刻被踢回登录页，只会反复试。
				if uerr == nil && user.Status != store.StatusDisabled {
					ctx = context.WithValue(ctx, ctxSession, sess)
					ctx = context.WithValue(ctx, ctxUser, user)
				} else {
					// 账号被停用：会话立刻作废
					_ = s.sessions.Destroy(ctx, sess.ID)
					s.clearSessionCookie(w)
				}
			case !errors.Is(err, sql.ErrNoRows):
				s.log.Warn("读取会话失败", "err", err)
			}
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireUser 保证只有登录用户能进入。
func (s *Server) requireUser(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if sessionFrom(r) == nil {
			// 记下来，登录后跳回原页面
			target := r.URL.RequestURI()

			if target == "/" {
				target = ""
			}

			http.Redirect(w, r, "/login"+queryNext(target), http.StatusSeeOther)

			return
		}

		h(w, r)
	}
}

// requireAdmin 在 requireUser 之上再校验管理员权限。
func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r)

		if user == nil || !s.groups.IsAdmin(r.Context(), user.GroupName) {
			http.Error(w, "需要管理员权限", http.StatusForbidden)

			return
		}

		h(w, r)
	})
}

// ---- context 取值 ----

func sessionFrom(r *http.Request) *auth.Session {
	sess, _ := r.Context().Value(ctxSession).(*auth.Session)

	return sess
}

func userFrom(r *http.Request) *store.User {
	u, _ := r.Context().Value(ctxUser).(*store.User)

	return u
}

// ---- cookie 辅助 ----

func (s *Server) setSessionCookie(w http.ResponseWriter, id string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    id,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   !s.cfg.Insecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   !s.cfg.Insecure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ---- 小工具 ----

// statusRecorder 记录响应状态码，日志与错误统计用。
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if r.wrote {
		return
	}

	r.status = code
	r.wrote = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wrote {
		r.status = http.StatusOK
		r.wrote = true
	}

	return r.ResponseWriter.Write(b)
}

// Flush 让 SSE 能穿透本包装器。
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// clientIP 取真实来源 IP，兼容反向代理。
func clientIP(r *http.Request) string {
	if v := r.Header.Get("CF-Connecting-IP"); v != "" {
		return v
	}

	if v := r.Header.Get("X-Real-IP"); v != "" {
		return v
	}

	if v := r.Header.Get("X-Forwarded-For"); v != "" {
		if i := strings.IndexByte(v, ','); i > 0 {
			return strings.TrimSpace(v[:i])
		}

		return strings.TrimSpace(v)
	}

	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}

	return host
}

func queryNext(target string) string {
	if target == "" {
		return ""
	}

	return "?next=" + url.QueryEscape(target)
}

// requireEndUser 只放行普通用户。
//
// 管理员的职责是管理：节点、用户、配额、自检。
// 它不使用隧道功能，所以 /tunnels 和 /devices 对它没有意义——
// 让管理员进去只会看到一个空列表和一堆与自己无关的引导。
func (s *Server) requireEndUser(h http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		user := userFrom(r)

		if user != nil && s.groups.IsAdmin(r.Context(), user.GroupName) {
			http.Redirect(w, r, "/", http.StatusSeeOther)

			return
		}

		h(w, r)
	})
}