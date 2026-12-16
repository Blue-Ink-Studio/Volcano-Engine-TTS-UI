// middleware/session.go — WebUI 会话鉴权中间件与身份上下文。
//
// 与业务线(API Key)严格分离(文档 §6 / §6.1):
//   - ValidateSession:只接受 JWT,服务 /api/me/*
//   - RequireAdminOrJWT:只接受 admin JWT(v0.3.1 起 admin_key 已移除),服务 /api/admin/* 与 /dashboard*
package middleware

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/volcano-tts/tts-api/store"
)

// SessionCaller 是**会话线**识别出的身份。
//
// 为什么不复用业务线的 Caller:Caller 带 TokenID,而 JWT 身份没有 token 概念。
// 若图省事把 JWT 身份塞进 Caller、让 TokenID 留 0,会撞上 billing.PreConsume 的
// `tokenID == 0` 校验,产生"看起来像 bug"的行为。两条线各用各的结构(§6.1)。
//
// STAGE5:角色以 **DB 里的 role 为准**(契约 §6.1)——
// resolveSession 每次请求都回查用户行,所以改角色**立即生效**;
// JWT claims 里的 is_admin 只作展示,不参与鉴权(勿改成按 claims 判权)。
type SessionCaller struct {
	UserID       int64
	Name         string
	Role         string // owner / admin / user
	IsAdmin      bool   // 派生:RoleIsAdmin(Role)
	TokenVersion int64
	// MustChangePassword 表示当前密码是管理员代设的(建号或重置)。
	// 会话维度的表现:除改密/登出/读身份外,一律 403 password_change_required。
	MustChangePassword bool
}

type sessionCtxKey struct{}

// WithSessionCaller 把会话身份塞进 ctx(由 ValidateSession / RequireAdminOrJWT 调用)。
func WithSessionCaller(ctx context.Context, c *SessionCaller) context.Context {
	return context.WithValue(ctx, sessionCtxKey{}, c)
}

// SessionCallerFromContext 取会话身份;nil 表示该请求未经会话鉴权。
func SessionCallerFromContext(ctx context.Context) *SessionCaller {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(sessionCtxKey{}).(*SessionCaller)
	return c
}

// sessionStore 由 main 启动期注入。
//
// 为什么用注入而不是让 middleware import controller:controller 已经 import
// middleware,反向依赖会形成 import cycle。
var sessionStore *store.Store

// SetSessionStore 注入会话鉴权所需的 store;main 启动期调用一次。
// 与 controller.SetAdminStore 并列。
func SetSessionStore(s *store.Store) { sessionStore = s }

// 会话鉴权失败的细分 code(文档 §6 / §17)。
const (
	SessionCodeRequired  = "session_required"
	SessionCodeInvalid   = "session_invalid"
	SessionCodeRevoked   = "session_revoked"
	SessionCodeDisabled  = "user_disabled"
	SessionCodeAdminOnly = "admin_required"
	// SessionCodePWChangeRequired:初始密码是管理员代设的,必须先自己改密。
	// 前端见到它统一跳 /change-password。
	SessionCodePWChangeRequired = "password_change_required"
)

// bearerToken 取 `Authorization: Bearer <tok>` 的值;非该形式返回 ""。
func bearerToken(r *http.Request) string {
	auth := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(auth, prefix) {
		return ""
	}
	return strings.TrimSpace(auth[len(prefix):])
}

// ---- Cookie 会话(前端凭证载体) ----
//
// 为什么要有 cookie:sessionStorage 按**标签页**隔离,门户/后台被应用内浏览器或
// 新标签打开时读不到凭证,表现为"每跳一个页面就要重新登录"。改为 HttpOnly cookie 后,
// 凭证随每一次导航自动发送,JS 既不需要也读不到它。
//
// 为什么还要一个可读的 ttshub_sess:Cookie 是 HttpOnly 的,JS 无法判断"我是不是已登录",
// 页面首帧守卫只能靠异步请求 /api/me,会闪一下空壳。放一个不含任何秘密的在线标记,
// 仅用于首帧判断;真伪仍由服务端对 ttshub_session 验签,伪造标记只会换来一次跳转。
const (
	SessionCookieName     = "ttshub_session"
	SessionPresenceCookie = "ttshub_sess"
)

// isHTTPSRequest 判断当前请求是否走 HTTPS(含反代转发)。
func isHTTPSRequest(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// SetSessionCookie 写入会话 cookie 与在线标记;maxAge 秒,<=0 用 JWT 有效期。
func SetSessionCookie(w http.ResponseWriter, r *http.Request, token string, maxAge int) {
	if maxAge <= 0 {
		maxAge = int(JWTTTL / time.Second)
	}
	secure := isHTTPSRequest(r)
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookieName,
		Value:    token,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	http.SetCookie(w, &http.Cookie{
		Name:     SessionPresenceCookie,
		Value:    "1",
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: false,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

// ClearSessionCookie 清除会话 cookie 与在线标记。
func ClearSessionCookie(w http.ResponseWriter, r *http.Request) {
	secure := isHTTPSRequest(r)
	for _, n := range []string{SessionCookieName, SessionPresenceCookie} {
		http.SetCookie(w, &http.Cookie{
			Name:     n,
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			HttpOnly: n == SessionCookieName,
			Secure:   secure,
			SameSite: http.SameSiteLaxMode,
		})
	}
}

// sessionTokenOf 取本次请求的会话凭证:优先 Authorization 头,其次 cookie。
// 头优先是有意的——脚本/CLI 带 Bearer 时行为与改造前完全一致。
func sessionTokenOf(r *http.Request) string {
	if t := bearerToken(r); t != "" {
		return t
	}
	if c, err := r.Cookie(SessionCookieName); err == nil {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

// cookieAuthCSRFSafe 判断"凭 cookie 鉴权的写请求"是否同源。
//
// cookie 会随跨站请求自动携带,所以写操作必须验来源。两道判据:
//   - Origin 存在(浏览器对跨站写请求一定会带):必须与 Host 同源
//   - Origin 缺失时看 Sec-Fetch-Site:只放行 same-origin / same-site / none
//
// 两者都缺失(老客户端、非浏览器)时放行:这类请求本来就不带 cookie。
func cookieAuthCSRFSafe(r *http.Request) bool {
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return false
		}
		return strings.EqualFold(u.Host, r.Host)
	}
	if sf := r.Header.Get("Sec-Fetch-Site"); sf != "" {
		switch sf {
		case "same-origin", "same-site", "none":
			return true
		}
		return false
	}
	return true
}

// isSafeMethod 只读方法不需要 CSRF 校验。
func isSafeMethod(m string) bool {
	switch m {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return true
	}
	return false
}

// csrfBlocked 在"凭 cookie 鉴权的写请求"上做来源校验。
func csrfBlocked(w http.ResponseWriter, r *http.Request) bool {
	if isSafeMethod(r.Method) || bearerToken(r) != "" {
		return false
	}
	if cookieAuthCSRFSafe(r) {
		return false
	}
	log.Printf("[session_auth] 拒绝跨站写请求 - 路径=%s Origin=%s Host=%s", r.URL.Path, r.Header.Get("Origin"), r.Host)
	SendJSONError(w, http.StatusForbidden, "cross-site request rejected", "authentication_error", "csrf_rejected")
	return true
}

// resolveSession 校验 JWT 并回查数据库状态,返回会话身份。
// 失败时返回 (nil, HTTP 状态, 错误码)。
//
// 校验链:JWT 可解析 → user 存在 → status=1 → token_version 匹配(改密踢旧,D9)。
func resolveSession(r *http.Request) (*SessionCaller, int, string) {
	raw := sessionTokenOf(r)
	if raw == "" {
		return nil, http.StatusUnauthorized, SessionCodeRequired
	}
	claims, err := ParseSessionToken(raw)
	if err != nil {
		return nil, http.StatusUnauthorized, SessionCodeInvalid
	}
	uid := claims.UserID()
	if uid == 0 {
		return nil, http.StatusUnauthorized, SessionCodeInvalid
	}
	if sessionStore == nil {
		return nil, http.StatusServiceUnavailable, "db_not_ready"
	}
	u, err := sessionStore.UserGet(uid)
	if err != nil {
		return nil, http.StatusUnauthorized, SessionCodeInvalid
	}
	if u.Status != 1 {
		return nil, http.StatusForbidden, SessionCodeDisabled
	}
	if u.TokenVersion != claims.Ver {
		return nil, http.StatusUnauthorized, SessionCodeRevoked
	}
	return &SessionCaller{
		UserID:             u.ID,
		Name:               u.Name,
		Role:               u.Role,
		IsAdmin:            u.IsAdmin, // store 层已按 role 派生
		TokenVersion:       u.TokenVersion,
		MustChangePassword: u.ForcePWChange,
	}, 0, ""
}

// sessionMessage 给出与 code 匹配的英文 message(前端主要读 code,message 便于日志/排查)。
func sessionMessage(code string) string {
	switch code {
	case SessionCodeRequired:
		return "session token required"
	case SessionCodeRevoked:
		return "session revoked; please sign in again"
	case SessionCodeDisabled:
		return "user disabled"
	case SessionCodeAdminOnly:
		return "admin privilege required"
	case SessionCodePWChangeRequired:
		return "password must be changed before using this account"
	default:
		return "invalid session token"
	}
}

// denySession 写统一错误体(形状与 SendJSONError 一致)。
func denySession(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	log.Printf("[session_auth] 拒绝 - 路径=%s 客户端=%s code=%s", r.URL.Path, GetClientIP(r), code)
	SendJSONError(w, status, message, "authentication_error", code)
}

// AuthenticateSession 是 resolveSession 的导出形态,供 router 在**服务端**判定
// "这次页面导航到底有没有有效会话",从而直接 302,不必把空壳 HTML 发给浏览器再靠 JS 跳。
func AuthenticateSession(r *http.Request) (*SessionCaller, int, string) {
	return resolveSession(r)
}

// ValidateSession 是 /api/me/* 的鉴权中间件:**只接受 JWT**。
// admin_key 在此不可用(决策 #14);admin 的 JWT 可用(决策 D28)。
func ValidateSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if csrfBlocked(w, r) {
			return
		}
		sc, status, code := resolveSession(r)
		if sc == nil {
			denySession(w, r, status, code, sessionMessage(code))
			return
		}
		if pwChangeBlocked(w, r, sc) {
			return
		}
		next.ServeHTTP(w, r.WithContext(WithSessionCaller(r.Context(), sc)))
	})
}

// pwChangeBlocked 拦住「密码还是管理员给的」的会话。
//
// 只放行三条路:读自己的身份(GET /api/me)、改密(POST /api/me/password)、
// 登出(POST /api/auth/logout)。其余(建令牌、调 TTS、进管理页、改余额…)
// 全部 403 password_change_required —— 换句话说,这颗账号在改密之前没有实际能力,
// 被第三人拿去也调不了任何东西。
//
// 页面壳(/dashboard、/portal)不经过这两个中间件,所以用户能看到页面骨架,
// 但页面里每个数据请求都会被拦下,前端据此跳 /change-password。
func pwChangeBlocked(w http.ResponseWriter, r *http.Request, sc *SessionCaller) bool {
	if sc == nil || !sc.MustChangePassword {
		return false
	}
	switch r.URL.Path {
	case "/api/auth/logout", "/api/me/password":
		return false
	case "/api/me":
		return r.Method != http.MethodGet
	}
	denySession(w, r, http.StatusForbidden, SessionCodePWChangeRequired, sessionMessage(SessionCodePWChangeRequired))
	return true
}

// RequireAdminOrJWT 是管理接口(/api/admin/*、/dashboard*)的统一鉴权层(决策 #16)。
//
// 判定顺序:只认 JWT(会话线)。**admin_key 旁路已在 v0.3.1 移除** ——
// 那条路只在"运维手里有一把长期万能口令"时才有用,代价却是鉴权口径分裂:
// 改密踢人(token_version)踢不掉它,审计也分不清是谁在操作。
// 现在唯一的救援入口是本机的 `tts-api reset-password`(见 main_cli.go)。
//
//   - 合法 JWT 且 is_admin=true → 放行(身份进 ctx)
//   - 合法 JWT 但 is_admin=false → 403 admin_required(凭证有效、权限不够;不是 401)
//   - 合法 JWT 但用户被禁用 / 被改密踢旧 → 明确回报 user_disabled / session_revoked
//   - 无凭证或不合法 → 401 admin_required(code 沿用,前端零改动)
func RequireAdminOrJWT(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		if csrfBlocked(w, r) {
			return
		}

		sc, status, code := resolveSession(r)
		if sc != nil && pwChangeBlocked(w, r, sc) {
			return
		}
		switch {
		case sc != nil && sc.IsAdmin:
			next.ServeHTTP(w, r.WithContext(WithSessionCaller(r.Context(), sc)))
			return
		case sc != nil:
			denySession(w, r, http.StatusForbidden, SessionCodeAdminOnly, sessionMessage(SessionCodeAdminOnly))
			return
		default:
			denySession(w, r, status, code, sessionMessage(code))
			return
		}
	})
}

// RequireOwnerForRequest 是 **owner 权限的字段级判定入口**(STAGE5 定案 A2)。
//
// 为什么不写成中间件:本期唯一需要 owner 权限的操作是"把某人转让为 owner",
// 而它发生在**多用途端点** `PATCH /api/admin/users/{id}` 里 —— 该端点同时要允许
// admin 改 `user_group` / 把用户提为 admin。若给整个端点挂 RequireOwner,
// admin 连改 user_group 都会被 403,直接违反权限矩阵。
//
// 因此语义集中在这里、由 handler **按字段条件调用**:
//
//	admin_key 通道(通过 RequireAdminOrJWT 后 ctx 里没有 SessionCaller)⇒ 等价 owner,放行;
//	会话线 ⇒ 必须 role == 'owner'。
func RequireOwnerForRequest(r *http.Request) bool {
	sc := SessionCallerFromContext(r.Context())
	return sc == nil || sc.Role == store.RoleOwner
}

// IsLocalRequest 判断请求是否来自**本机**(决策 D32,用于首次设密通道)。
// ⚠️ 只读 socket peer(r.RemoteAddr),**绝不用** GetClientIP:
// 它在默认启发式模式下会解析 X-Forwarded-For,并在链上全是私网时兜底采信
// X-Real-IP;精确模式下按跳数回走且不过滤回环 —— 两条路都可能让攻击者
// 伪造出 127.0.0.1,从而绕过"仅本机可首次设密"的限制。
//
// 同机反代(nginx / caddy / cloudflared 与 tts-api 跑在同一台机器)时,所有公网请求的
// RemoteAddr 都是回环地址 —— 只看 RemoteAddr 会把"公网请求"误判成"本机"。
// v0.3.1 起 admin_key 已移除,这个端点成了未设密账号的唯一入口,不能再留这个口子:
// 只要出现任何转发类请求头,就一律按**非本机**处理(本地运维直接 curl 不会带这些头)。
func IsLocalRequest(r *http.Request) bool {
	for _, h := range []string{
		"X-Forwarded-For", "X-Real-IP", "X-Forwarded-Host",
		"X-Forwarded-Proto", "Forwarded", "CF-Connecting-IP", "True-Client-IP",
	} {
		if strings.TrimSpace(r.Header.Get(h)) != "" {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(strings.TrimSpace(host))
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}
