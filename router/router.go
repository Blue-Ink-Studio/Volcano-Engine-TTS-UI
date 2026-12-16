package router

import (
	_ "embed"
	"net/http"
	"net/url"
	"strings"

	"github.com/gorilla/mux"
	"github.com/volcano-tts/tts-api/controller"
	"github.com/volcano-tts/tts-api/installer"
	"github.com/volcano-tts/tts-api/metrics"
	"github.com/volcano-tts/tts-api/middleware"
)

//go:embed health.html
var dashboardHTML []byte

//go:embed setup.html
var setupHTML []byte

//go:embed admin.html
var adminHTML []byte

//go:embed admin-login.html
var adminLoginHTML []byte

//go:embed change-password.html
var changePasswordHTML []byte

//go:embed admin-voices.html
var adminVoicesHTML []byte

//go:embed admin-settings.html
var adminSettingsHTML []byte

//go:embed admin-channels.html
var adminChannelsHTML []byte

//go:embed admin-users.html
var adminUsersHTML []byte

//go:embed admin-user.html
var adminUserHTML []byte

//go:embed admin-redemptions.html
var adminRedemptionsHTML []byte

//go:embed admin.css
var adminCSS []byte

//go:embed admin-shell.js
var adminShellJS []byte

// 前端依赖自托管(Vue / axios)。
//
// 为什么不用 CDN:曾经的页面直接引 cdn.bootcdn.net,一旦用户所在网络到该 CDN
// 不通(移动网络、内网、被墙的出口很常见),Vue 就没加载,整个页面退化成
// 把 `{{ loading ? '正在验证…' : '进入控制台' }}` 原样渲染的模板原文。
// 自托管后前端零外网依赖,离线/内网部署同样可用。
//
//go:embed vendor/vue.global.prod.js
var vendorVue []byte

//go:embed vendor/axios.min.js
var vendorAxios []byte

// STAGE4 新增页面资源。
//
//go:embed register.html
var registerHTML []byte

//go:embed portal.html
var portalHTML []byte

//go:embed portal-shell.js
var portalShellJS []byte

// Setup 返回主路由。
// 中间件顺序(由外向内):
//
//	SecurityHeaders → InstallGuard → RateLimit → ConcurrencyLimit → Logger → handler
//
// 关键: InstallGuard 必须在 RateLimit 之前,避免安装模式被限流计数污染。
//
// /admin 和 /api/admin/* 都加 RequireAdmin;InstallGuard 不预先放行(让安装模式下
// 自动 302 跳 /setup,体验一致)。
func Setup() *mux.Router {
	r := mux.NewRouter()

	// STAGE6(P3-2):panic 恢复必须装在**最外层** —— 装在中间件链的最后
	// 只能兜住 handler 里的 panic,兜不住中间件自身的 panic。
	//
	// 效果:单次请求的 panic 不再终止整个进程(那会让所有在线用户的服务
	// 瞬间中断),只影响那一个请求 —— 打日志 + 回 500。
	r.Use(middleware.PanicRecovery)
	r.Use(middleware.SecurityHeaders)
	// STAGE5:setup 安装页复用管理端静态资源(/dashboard/admin.css)。InstallGuard 在 setup
	// 模式只放行 /setup、/api/setup、/static/,若不额外放行,安装页引用的 admin.css 会被 503。
	// 这里精确放行静态资源路径(无敏感信息);动态页面(/dashboard、/portal 等)仍被各自
	// handler 的鉴权中间件拦截,安装模式下照旧 302 跳 /setup。
	r.Use(middleware.InstallGuard(installer.GetMode,
		"/dashboard/admin.css", "/dashboard/admin-shell.js",
		"/admin/admin.css", "/admin/admin-shell.js",
		"/portal/admin.css", "/portal/admin-shell.js", "/portal/portal-shell.js",
	))
	r.Use(middleware.RateLimitWithMetrics)
	r.Use(middleware.ConcurrencyLimitWithMetrics)
	r.Use(middleware.Logger)

	// mux 路由未匹配时 NotFoundHandler 单独处理(不走 r.Use() 中间件链);
	// 安装模式 + 浏览器访问任意未注册路径 → 302 跳 /setup。
	r.NotFoundHandler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if installer.GetMode() == installer.ModeSetup && acceptsHTML(req.Header.Get("Accept")) {
			http.Redirect(w, req, "/setup", http.StatusFound)
			return
		}
		http.NotFound(w, req)
	})

	// 安装相关路由(InstallGuard 已在 setup 模式放行;完成后由 controller 二次校验 404)
	// /setup 页面本身:装完后必须不可用,否则用户敲 /setup 还会看到安装表单,容易误以为要重装。
	r.HandleFunc("/setup", func(w http.ResponseWriter, req *http.Request) {
		if installer.GetMode() == installer.ModeNormal {
			http.Redirect(w, req, "/dashboard", http.StatusFound) // v0.3.0: 管理入口迁至 /dashboard
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(setupHTML)
	}).Methods("GET")
	// v0.3.0:安装状态不再匿名暴露(原本 normal 模式下仍返回 {installed, mode})
	// STAGE5:/api/setup/status 改为**匿名**(契约 §7)—— setup.html 必须在未登录状态
	// 判模式;它只回 {installed, mode} 两个字段,不含任何敏感信息。
	r.HandleFunc("/api/setup/status", controller.SetupStatusHandler).Methods("GET")
	// /api/setup/prefill 已删除(STAGE5 §7):setup 不再有可预填的字段。
	r.HandleFunc("/api/setup", controller.SetupSubmitHandler).Methods("POST")

	// ===== v0.3.0 阶段 3:管理面板入口从 /admin 迁至 /dashboard =====
	//
	// 页面本身走 htmlAwareAdmin:浏览器请求(Accept: text/html)返回页面外壳,
	// 前端依据 sessionStorage 里的凭证显示登录视图;非 HTML 请求(脚本/抓取)强制鉴权。
	// 原因:SPA 的登录态存在 sessionStorage、不随请求发送,服务端无从判断是否已登录,
	// 一律 401 会把"打开 /dashboard 看到登录页"变成"打开 /dashboard 直接报错"。
	// 页面外壳不含任何数据,数据全部来自鉴权后的 /api/admin/* 接口。
	// /dashboard 是管理看板(admin.html,与 /dashboard/voices、/dashboard/settings 同属一套 SPA)。
	// 注意:拆分前的 /dashboard 曾是"服务状态预览页"(health.html),v0.3.0 起
	// 管理入口统一到 /dashboard,该预览页迁到 /dashboard/status 作为"详细状态"视图。
	r.Handle("/dashboard", htmlAwareAdmin(serveAdmin(adminHTML))).Methods("GET")
	r.Handle("/dashboard/voices", htmlAwareAdmin(serveAdmin(adminVoicesHTML))).Methods("GET")
	r.Handle("/dashboard/channels", htmlAwareAdmin(serveAdmin(adminChannelsHTML))).Methods("GET")
	// 阶段 3b:多用户管理(列表页 + 详情页?id=N)
	r.Handle("/dashboard/users", htmlAwareAdmin(serveAdmin(adminUsersHTML))).Methods("GET")
	r.Handle("/dashboard/user", htmlAwareAdmin(serveAdmin(adminUserHTML))).Methods("GET")
	// 充值码管理:批量生成 / 列表 / 明文码复制下载(对应 /api/admin/redemptions)
	r.Handle("/dashboard/redemptions", htmlAwareAdmin(serveAdmin(adminRedemptionsHTML))).Methods("GET")
	r.Handle("/dashboard/settings", htmlAwareAdmin(serveAdmin(adminSettingsHTML))).Methods("GET")
	r.Handle("/dashboard/status", htmlAwareAdmin(serveAdmin(dashboardHTML))).Methods("GET")
	// 登录页无数据,保持公开(否则无法登录)
	r.HandleFunc("/dashboard/login", serveAdmin(adminLoginHTML)).Methods("GET")

	// ===== STAGE4:统一登录页别名 + 注册页 + 普通用户门户 =====
	//
	// /login = /dashboard/login 的别名(决策 D15/D7):同一个升级后的双 tab 页面。
	r.HandleFunc("/login", serveAdmin(adminLoginHTML)).Methods("GET")
	// 强制改密页:密码是管理员代设的账号,登录后落在这里。
	// 页面壳公开(壳里无数据),真正的闸门在服务端 —— 未改密前所有业务接口 403。
	r.HandleFunc("/change-password", serveAdmin(changePasswordHTML)).Methods("GET")
	// 注册页公开:能否注册由 GET /api/auth/register-status 决定(决策 D22)。
	r.HandleFunc("/register", serveAdmin(registerHTML)).Methods("GET")
	// 门户页面壳公开(决策 X10):壳里不含任何数据,数据全部来自 JWT 网关后的
	// /api/me/*。理由与 /dashboard 相同 —— 登录态存 sessionStorage、不随请求发送,
	// 服务端无从判断是否已登录,强行 401 会把"打开页面看到登录视图"变成"打开就报错"。
	r.HandleFunc("/portal", serveAdmin(portalHTML)).Methods("GET")

	// 静态资源:迁到 /dashboard/ 下,同时**保留 /admin/ 旧路径为别名**,
	// 这样过渡期内新旧页面都能正确加载样式与脚本,不会出现"页面能开但丢样式"。
	serveCSS := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(adminCSS)
	}
	serveShellJS := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write(adminShellJS)
	}
	// 自托管前端依赖。/static/ 前缀本来就是 InstallGuard 的放行口子,
	// 所以安装引导页也能用同一份文件。
	r.HandleFunc("/static/vue.js", serveVendor(vendorVue)).Methods("GET")
	r.HandleFunc("/static/axios.js", serveVendor(vendorAxios)).Methods("GET")

	r.HandleFunc("/dashboard/admin.css", serveCSS).Methods("GET")
	r.HandleFunc("/dashboard/admin-shell.js", serveShellJS).Methods("GET")
	r.HandleFunc("/admin/admin.css", serveCSS).Methods("GET")
	r.HandleFunc("/admin/admin-shell.js", serveShellJS).Methods("GET")

	// STAGE4:门户侧静态资源。
	// portal.html / register.html 引用 /portal/admin.css,并与 admin 页共用
	// admin-shell.js(凭证槽、axios 实例、toast 只有一份实现,避免两套漂移)。
	r.HandleFunc("/portal/admin.css", serveCSS).Methods("GET")
	r.HandleFunc("/portal/admin-shell.js", serveShellJS).Methods("GET")
	r.HandleFunc("/portal/portal-shell.js", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		_, _ = w.Write(portalShellJS)
	}).Methods("GET")

	// 旧入口永久重定向(页面用 301 是正确的;API 路径**不用**重定向,见下方别名说明)
	r.HandleFunc("/admin", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/dashboard", http.StatusMovedPermanently)
	}).Methods("GET")
	r.HandleFunc("/admin/login", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/dashboard/login", http.StatusMovedPermanently)
	}).Methods("GET")
	r.HandleFunc("/admin/voices", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/dashboard/voices", http.StatusMovedPermanently)
	}).Methods("GET")
	r.HandleFunc("/admin/settings", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/dashboard/settings", http.StatusMovedPermanently)
	}).Methods("GET")
	r.HandleFunc("/admin/redemptions", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/dashboard/redemptions", http.StatusMovedPermanently)
	}).Methods("GET")

	// /api/admin/overview (鉴权)
	r.Handle("/api/admin/overview", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminOverviewHandler))).Methods("GET")
	// /api/admin/metrics (鉴权);返 Prometheus 文本
	r.Handle("/api/admin/metrics", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminMetricsHandler))).Methods("GET")
	// v0.3.0:详细健康数据的鉴权版(面板与运维用)。
	// 与根路径 /health 的区别:这里始终注册且强制鉴权;根路径 /health 默认 404。
	r.Handle("/api/admin/health", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.HealthHandler))).Methods("GET")

	// /api/voices 音色 CRUD (鉴权)
	//
	// ⚠️ v0.3.0 阶段 3 路径迁移:/api/admin/voices 是**正式路径**,
	// /api/voices 保留为**过渡期别名**(同一个 handler,不做重定向)。
	//
	// 为什么用别名而不是 301/308:
	//   - 301 会把 POST/PUT/PATCH/DELETE 降级成 GET(RFC 7231),且被浏览器永久缓存,
	//     客户端根本察觉不到路径变化,"过渡期"名存实亡
	//   - 308 能保留方法,但对非浏览器脚本仍是行为变化,且多一次往返
	//   - 别名让新旧路径都能直接用,零往返、零破坏,老脚本完全无感
	// 旧别名计划在后续版本移除。
	// STAGE6(M3):voice 改为**按 id** 寻址 —— 同名音色可属不同渠道,
	// `{name}` 已无法定位唯一行(契约 §8.1)。
	r.Handle("/api/admin/voices", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoicesListHandler))).Methods("GET")
	r.Handle("/api/admin/voices", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceCreateHandler))).Methods("POST")
	r.Handle("/api/admin/voices/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceDeleteHandler))).Methods("DELETE")
	r.Handle("/api/admin/voices/{id:[0-9]+}/toggle", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceToggleHandler))).Methods("PATCH")

	r.Handle("/api/voices", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoicesListHandler))).Methods("GET")
	r.Handle("/api/voices", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceCreateHandler))).Methods("POST")
	r.Handle("/api/voices/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceDeleteHandler))).Methods("DELETE")
	r.Handle("/api/voices/{id:[0-9]+}/toggle", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminVoiceToggleHandler))).Methods("PATCH")

	// STAGE6:已注册的上游适配器列表(渠道页 provider 下拉的数据源)。
	r.Handle("/api/admin/providers", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.AdminProvidersHandler))).Methods("GET")

	// /api/settings 全局设置 (鉴权) — M3
	// 同样:/api/admin/settings 为正式路径,/api/settings 为过渡期别名。
	r.Handle("/api/admin/settings", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.SettingsGetHandler))).Methods("GET")
	r.Handle("/api/admin/settings", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.SettingsUpdateHandler))).Methods("PUT")
	// STAGE5:`auth_key` 已退役(契约 §8)—— 它的两条写入路由(admin 前缀与过渡别名)一并下线。
	// 业务鉴权现在只看 tokens 表(用户自建令牌);管理鉴权只看 owner/admin 的 JWT。

	r.Handle("/api/settings", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.SettingsGetHandler))).Methods("GET")
	r.Handle("/api/settings", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.SettingsUpdateHandler))).Methods("PUT")
	// STAGE5:`/api/settings/auth-key` 同样已下线(auth_key 退役)。
	r.Handle("/api/settings/cors", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.SettingsCORSHandler))).Methods("PUT")

	// ===== 阶段 2:渠道管理接口(/api/admin/channels) =====
	// 全部套 RequireAdmin(401 code=admin_required,决策 #9);handler 内只关心业务逻辑
	r.Handle("/api/admin/channels", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsListHandler))).Methods("GET")
	r.Handle("/api/admin/channels", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsCreateHandler))).Methods("POST")
	r.Handle("/api/admin/channels/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsGetHandler))).Methods("GET")
	r.Handle("/api/admin/channels/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsUpdateHandler))).Methods("PATCH")
	r.Handle("/api/admin/channels/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsDeleteHandler))).Methods("DELETE")
	r.Handle("/api/admin/channels/{id:[0-9]+}/status", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsStatusHandler))).Methods("POST")
	r.Handle("/api/admin/channels/{id:[0-9]+}/test", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.ChannelsTestHandler))).Methods("POST")

	// ===== 阶段 3a/3b:用户 + 令牌 + 用量接口 =====
	// 阶段 3a 只读;3b 补齐写操作与令牌管理(全部 RequireAdmin)。
	// 注册顺序:更具体的子路径(/usage、/tokens)先注册,避免被 {id} 规则抢先匹配。
	r.Handle("/api/admin/users", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersListHandler))).Methods("GET")
	r.Handle("/api/admin/users", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersCreateHandler))).Methods("POST")
	r.Handle("/api/admin/users/{id:[0-9]+}/usage", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UserUsageHandler))).Methods("GET")
	r.Handle("/api/admin/users/{id:[0-9]+}/tokens", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.TokensListHandler))).Methods("GET")
	r.Handle("/api/admin/users/{id:[0-9]+}/tokens", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.TokensCreateHandler))).Methods("POST")
	r.Handle("/api/admin/users/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersGetHandler))).Methods("GET")
	r.Handle("/api/admin/users/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersUpdateHandler))).Methods("PATCH")
	r.Handle("/api/admin/users/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersDeleteHandler))).Methods("DELETE")
	// 令牌单独按 id 操作(挂在 user 下的只有 list/create)
	r.Handle("/api/admin/tokens/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.TokensUpdateHandler))).Methods("PATCH")
	r.Handle("/api/admin/tokens/{id:[0-9]+}", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.TokensDeleteHandler))).Methods("DELETE")

	// ===== STAGE4:认证接口(公开挂载,handler 内自行校验) =====
	//
	// register-status 是**公开只读**接口(决策 D22):登录/注册页要在未登录状态
	// 知道是否显示"注册"链接,但不能让它读到 settings 全表。
	r.HandleFunc("/api/auth/register-status", controller.RegisterStatusHandler).Methods("GET")
	r.HandleFunc("/api/auth/register", controller.RegisterHandler).Methods("POST")
	r.HandleFunc("/api/auth/login", controller.LoginHandler).Methods("POST")
	// 登出只清 cookie,不需要凭证——没登录的人调它也只是收到过期空 cookie。
	r.HandleFunc("/api/auth/logout", controller.LogoutHandler).Methods("POST")
	// setup-password 的通道校验(只允许本机 socket peer)在 handler 内完成,
	// 因此这里**不套** ValidateSession —— 目标用户此刻还没有可用凭证(决策 D23/D32)。
	r.HandleFunc("/api/auth/setup-password", controller.SetupPasswordHandler).Methods("POST")

	// ===== STAGE4:普通用户自助接口(仅 JWT,决策 #14) =====
	//
	// admin_key 已移除;admin 的 JWT 可用(决策 D28)。
	r.Handle("/api/me", requireSession(controller.MeHandler)).Methods("GET")
	r.Handle("/api/me/password", requireSession(controller.MePasswordHandler)).Methods("POST")
	r.Handle("/api/me/tokens", requireSession(controller.MeTokensListHandler)).Methods("GET")
	r.Handle("/api/me/tokens", requireSession(controller.MeTokensCreateHandler)).Methods("POST")
	r.Handle("/api/me/tokens/{id:[0-9]+}", requireSession(controller.MeTokensPatchHandler)).Methods("PATCH")
	r.Handle("/api/me/tokens/{id:[0-9]+}", requireSession(controller.MeTokensDeleteHandler)).Methods("DELETE")
	r.Handle("/api/me/usage", requireSession(controller.MeUsageHandler)).Methods("GET")
	r.Handle("/api/me/stats", requireSession(controller.MeStatsHandler)).Methods("GET")
	r.Handle("/api/me/balance/logs", requireSession(controller.MeBalanceLogsHandler)).Methods("GET")
	r.Handle("/api/me/redeem", requireSession(controller.MeRedeemHandler)).Methods("POST")

	// ===== STAGE4:管理端新增(统一走 RequireAdminOrJWT) =====
	r.Handle("/api/admin/users/{id:[0-9]+}/charge",
		middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersChargeHandler))).Methods("POST")
	r.Handle("/api/admin/users/{id:[0-9]+}/password-reset",
		middleware.RequireAdminOrJWT(http.HandlerFunc(controller.UsersPasswordResetHandler))).Methods("POST")
	r.Handle("/api/admin/redemptions",
		middleware.RequireAdminOrJWT(http.HandlerFunc(controller.RedemptionsCreateHandler))).Methods("POST")
	r.Handle("/api/admin/redemptions",
		middleware.RequireAdminOrJWT(http.HandlerFunc(controller.RedemptionsListHandler))).Methods("GET")

	// 业务路由
	r.HandleFunc("/v1/audio/speech", controller.OpenaiTTSHandler).Methods("POST", "OPTIONS")

	// v0.3.0 端点收口:
	//   /healthz        匿名存活探针,只回 "ok"(K8s probe / Docker HEALTHCHECK 用)
	//   /health         详细健康数据,**鉴权**(原本匿名,会泄漏版本/内存/配置错误文本)
	//   /dashboard      管理看板(**鉴权**,见上方阶段 3 的注册处)
	//   /api/admin/health 鉴权版详细健康数据(面板拉取用,风格与 /api/admin/* 一致)
	r.HandleFunc("/healthz", controller.HealthzHandler).Methods("GET")
	r.Handle("/health", middleware.RequireAdminOrJWT(http.HandlerFunc(controller.HealthHandler))).Methods("GET")
	r.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
		// 安装模式下,根路径跳 /setup
		if installer.GetMode() == installer.ModeSetup {
			http.Redirect(w, req, "/setup", http.StatusFound)
			return
		}
		// 正常模式:跳 /dashboard(v0.3.0 管理入口)
		http.Redirect(w, req, "/dashboard", http.StatusFound)
	}).Methods("GET")

	// 根路径 /metrics 与 /health 的机器访问:
	//   - 配置了 METRICS_ALLOW_CIDR → 注册 /metrics,包裹内网白名单(非白名单返回 404)
	//   - 未配置 → 根路径 /metrics **完全不注册**(访问 404),避免默认对外暴露
	// /health 已在上面按鉴权注册,不再提供匿名版本。
	if middleware.MetricsAllowListConfigured() {
		r.Handle("/metrics", middleware.MetricsIPAllowList(metrics.Meter.Handler())).Methods("GET")
	}

	return r
}

// htmlAwareAdmin 给**浏览器直接访问的管理页面**套鉴权,但对 HTML 请求做内容协商:
//
//   - Accept 含 text/html(地址栏打开、点链接)→ 照常返回页面外壳。
//     此时不做 401:因为前端登录态存在 sessionStorage,**不会随请求发送**,
//     服务端无从判断是否已登录;强行 401 会让"打开 /dashboard 看到登录页"
//     这一现有体验变成"打开 /dashboard 直接报错"。
//     页面外壳本身不含任何数据,数据全部来自鉴权后的 /api/admin/* 接口。
//   - 其它(脚本、curl、抓取工具)→ 强制 RequireAdmin,无凭证 401。
//
// 这样既堵住了"匿名抓取健康数据",又不破坏 SPA 的登录流程。
func htmlAwareAdmin(html http.Handler) http.Handler {
	guarded := middleware.RequireAdminOrJWT(html)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if acceptsHTML(r.Header.Get("Accept")) {
			// 浏览器导航:凭 cookie 在服务端直接判定,失效就 302 去登录页。
			// 改造前这里无条件放行 HTML,再由页面里的 JS 守卫跳转 —— 用户会先看到空壳。
			if sc, _, _ := middleware.AuthenticateSession(r); sc == nil {
				target := r.URL.RequestURI()
				http.Redirect(w, r, "/login?next="+url.QueryEscape(target), http.StatusFound)
				return
			} else if !sc.IsAdmin {
				// 有会话但不是管理员:后台进不去,去门户
				http.Redirect(w, r, "/portal", http.StatusFound)
				return
			}
			html.ServeHTTP(w, r)
			return
		}
		guarded.ServeHTTP(w, r)
	})
}

// acceptsHTML 在 router 包内复刻,middleware 包的版本未导出。
// 用途:NotFoundHandler 判断浏览器 Accept。
func acceptsHTML(accept string) bool {
	if accept == "" {
		return false
	}
	for _, part := range strings.Split(accept, ",") {
		mt := strings.TrimSpace(part)
		if mt == "" {
			continue
		}
		if idx := strings.Index(mt, ";"); idx >= 0 {
			mt = strings.TrimSpace(mt[:idx])
		}
		mt = strings.ToLower(mt)
		if mt == "text/html" || mt == "text/*" {
			return true
		}
	}
	return false
}

// requireSession 是 /api/me/* 的挂载糖:统一套 ValidateSession(仅 JWT,决策 #14)。
//
// 单列一个函数是为了让 10 条自助路由的注册保持单行,避免重复 4 段,也避免
// 将来有人误把某一条改成 RequireAdminOrJWT(那会让管理员拿到用户数据)。
func requireSession(h http.HandlerFunc) http.Handler {
	return middleware.ValidateSession(h)
}

// serveAdmin 返回一个把 embed 的 HTML bytes 以 text/html 写出的 handler。
// 抽出来只为让 /admin/voices 等多条路由的注册保持单行,避免重复 4 段。
// serveVendor 输出自托管的前端依赖;文件名不带版本号,所以用天级缓存 + 校验头。
func serveVendor(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		_, _ = w.Write(body)
	}
}

func serveAdmin(body []byte) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(body)
	}
}
