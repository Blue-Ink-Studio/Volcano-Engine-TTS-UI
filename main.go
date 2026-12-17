package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/volcano-tts/tts-api/controller"
	// 空导入注册上游适配器:新增上游只需在此加一行,主干零改动。
	// STAGE6:注册上游适配器(空导入,各自 init() 里 provider.Register)。
	// 新增上游 = 写一个 adapter 包 + 在这里加一行。
	_ "github.com/volcano-tts/tts-api/adapter/azure"
	_ "github.com/volcano-tts/tts-api/adapter/openai"
	"github.com/volcano-tts/tts-api/adapter/route"
	_ "github.com/volcano-tts/tts-api/adapter/volcano"
	"github.com/volcano-tts/tts-api/installer"
	"github.com/volcano-tts/tts-api/metrics"
	"github.com/volcano-tts/tts-api/middleware"
	"github.com/volcano-tts/tts-api/router"
	"github.com/volcano-tts/tts-api/setting"
	"github.com/volcano-tts/tts-api/telemetry"
)

// ttsDBPath 返回数据库/lock 所在路径;空时落到当前目录的 tts.db。
func ttsDBPath() string {
	if p := os.Getenv("TTS_DB_PATH"); p != "" {
		return p
	}
	return "tts.db"
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	log.SetPrefix("[TTS-Server] ")

	// 0) 运维子命令(reset-password / list-users):只动库,不起服务。
	if runCLI(os.Args[1:]) {
		return
	}

	// 1) 加载引导环境变量(PORT / TTS_DB_PATH 等;TTS_ADMIN_KEY 与 OPENAI_TTS_API_KEY 均已退役)
	// 注: Auth.APIKeys 在 InitAllConfigs 里先读 env,后被 LoadRuntimeConfig 覆盖为 DB 值。
	setting.InitAllConfigs()
	metrics.Init()
	middleware.InitRateLimiter()
	// v0.3.0:根路径 /metrics 的内网白名单(未配置则根路径完全不注册)
	middleware.InitMetricsAllowList()
	// STAGE6:启动登录失败记录的后台清理协程。
	// 没有它,攻击者打一轮就停的话,那些 map 条目会一直留在内存里
	// (惰性清理只在"有新失败进来"时触发)⇒ 内存不回落。
	controller.StartLoginCleanup(nil)

	// 2) 启动期关键步骤:打开/建库 → 检测 lock → 判定模式
	dbPath := ttsDBPath()
	if err := installer.EnsureDBDir(dbPath); err != nil {
		log.Fatalf("FATAL: cannot create db dir: %v", err)
	}
	st, res, err := installer.Detect(dbPath)
	if err != nil {
		log.Fatalf("FATAL: installer detect failed: %v", err)
	}
	if res.Corrupted {
		log.Printf("[main] 注意: 启动时检测到 db 损坏并已自愈回退(备份=%s)", res.BackupTo)
	}

	// 3) 注入 setup/admin 控制器需要的句柄(M1+M2)
	controller.SetSetupState(st, dbPath)
	controller.SetAdminStore(st)
	controller.SetMetricsTextWriter(func(w http.ResponseWriter) error {
		metrics.Meter.Handler().ServeHTTP(w, &http.Request{})
		return nil
	})

	// 3.1) 阶段 1/2:多渠道路由器注入。
	//   - 严格版(决策 B):任一条 FromStoreChannel 错即 log.Fatalf,启动期 fail-fast
	//   - 加载成功但列表为空 → 仍注入 router,但 router.Empty()=true,
	//     controller 走"零渠道兜底",行为=阶段 0(向后兼容验收硬要求)
	if st != nil {
		routerChs, err := controller.LoadChannelsFromStoreStrict()
		if err != nil {
			log.Fatalf("FATAL: load channels failed: %v", err)
		}
		controller.SetRouter(route.NewRouter(routerChs))
		log.Printf("[main] 多渠道路由已注入: 共 %d 条 (enabled=%d)",
			len(routerChs), controller.CountEnabledChannels(routerChs))
	}

	// 4) M3: 从 store 加载运行时配置(默认格式/采样率/超时/全局调音参数)
	// 必须在 LogStartupSummary 之前,这样日志显示的是真实状态。
	//
	// STAGE6:这里**不存在"失败"概念了**。
	//
	// 旧的失败条件是"api_key / default_resource_id / default_speaker 三项必填"
	// (STAGE5 起 setup 不再写它们,所以它恒为失败),且失败会让 /health 永久 503。
	// 渠道化之后凭证在渠道里,加载运行时配置只剩"读几个默认值",读失败按默认值兜底即可。
	if st != nil {
		if err := setting.LoadRuntimeConfig(st); err != nil {
			mode := installer.GetMode()
			modeName := "setup"
			if mode == installer.ModeNormal {
				modeName = "normal"
			}
			metrics.ConfigLoadFailures.Inc(telemetry.Labels{"mode": modeName})
			// 真·读库失败(不是"缺配置")才走到这里:降级用内置默认值,不阻断启动。
			log.Printf("[main][WARN] 读取运行时配置失败(mode=%s,已回退内置默认值,不阻断启动): %v",
				modeName, err)
		} else {
			log.Printf("[main] 运行时配置已加载(默认格式=%s 默认采样率=%d 超时=%v;凭证由渠道自带)",
				setting.GetDefaultFormat(), setting.GetDefaultSampleRate(), setting.GetTTSTimeout())
		}
	}

	// 4.5)【STAGE5 已移除】阶段 3a 的 "seed 旧 key" 步骤。
	//
	// OPENAI_TTS_API_KEY 已退役(契约 §8),不再把 env 里的 key 变成 tokens 行;
	// 业务调用方一律用门户自建的用户 token。
	//
	// ⚠️ 为什么是"整段移除"而不是"靠 GetAuthAPIKeys() 为空自然 no-op":
	// 遗留的 env 会让 seed 凭空造出一个 `default` 用户 + unlimited token,
	// 而随后的 owner 保障逻辑会围绕这个"多出来的管理员候选"产生意外分配。
	// 与环境无关地移除这一整段,行为才可预测。

	// 4.6) STAGE4:JWT secret 初始化 + 初始安全策略(D21/D24/D30/X19)
	//
	// 顺序很关键:
	//   - JWT secret 必须 **fail-fast**:带着不可用的 secret 继续服务,会让所有
	//     登录请求在签发/校验时静默失败,表现为"谁都登不进来"且原因难查。
	//   - 安全策略必须**在 seed 之后**执行 —— 全新安装时 default 用户此刻才存在,
	//     migrate() 阶段它还不存在,所以策略不能写在迁移里(见 store.EnforceInitialSecurityPolicy)。
	if err := middleware.InitJWTSecret(dbPath); err != nil {
		log.Fatalf("[main][FATAL] JWT secret 初始化失败: %v", err)
	}
	middleware.SetSessionStore(st)
	if st != nil {
		if err := st.EnforceInitialSecurityPolicy(); err != nil {
			log.Printf("[main][WARN] 初始安全策略执行失败(不阻断启动): %v", err)
		}
	}

	// 5) 启动摘要日志(此时 Auth.APIKeys 已是 DB 值,日志反映真实状态)
	setting.LogStartupSummary()

	// 5.1) STAGE5(契约 §3):这里**不再 fail-fast**。
	//
	// STAGE5 起管理入口只有一条路:**账号 + JWT**。历史上留过一个 admin_key
	// 作为"运维后门",v0.3.1 起彻底移除 —— 它的两条用途都已有更好的替代:
	//   - owner 忘密码  → 本机跑 `tts-api reset-password --user <name>`
	//   - 脚本调管理接口 → 用账号登录换 JWT(与浏览器同一条路径)
	// 移除动机:多一个长期有效、可被写进脚本/截图/日志的万能凭证,收益远小于风险;
	// 而且管理接口的鉴权口径会因为"这条旁路"而分裂(改密踢人踢不掉它)。
	//
	// 因此这里不再做任何"管理凭证缺失"的告警:没有密码账号才是问题,
	// 那个场景由启动摘要里的可登录 owner 检查覆盖。
	log.Printf("[main] 管理入口: owner 账号 + JWT(admin_key 已移除;密码找回用 reset-password 子命令)")

	log.Printf("[main] 当前模式: %s (db=%s lock=%s)", res.Mode, dbPath, res.LockPath)

	controller.InitController()
	controller.SetStartTime(time.Now())

	r := router.Setup()

	server := &http.Server{
		Addr:         ":" + setting.Server.Port,
		Handler:      middleware.CORS(r),
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 120 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		if installer.GetMode() == installer.ModeSetup {
			log.Printf("Starting TTS Server in SETUP mode")
			log.Printf("Open browser to http://localhost:%s/setup to install", setting.Server.Port)
		} else {
			log.Printf("Starting ByteDance TTS to OpenAI API Adapter Server")
			log.Printf("Listening on port: %s", setting.Server.Port)
			log.Printf("OpenAI TTS endpoint: http://localhost:%s/v1/audio/speech", setting.Server.Port)
			// 管理入口在 v0.3.0 已迁至 /dashboard;/admin 是保留的 301 永久重定向别名。
			// 日志直接打新路径,省掉一次跳转。
			log.Printf("Admin WebUI: http://localhost:%s/dashboard", setting.Server.Port)
		}
		log.Printf("Health check(匿名存活探针): http://localhost:%s/healthz", setting.Server.Port)
		if middleware.MetricsAllowListConfigured() {
			log.Printf("Metrics(内网白名单): http://localhost:%s/metrics", setting.Server.Port)
		} else {
			log.Printf("Metrics: 根路径 /metrics 未注册(未配置 METRICS_ALLOW_CIDR);请用鉴权版 /api/admin/metrics")
		}
		log.Printf("详细健康数据(鉴权): http://localhost:%s/api/admin/health", setting.Server.Port)

		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server failed to start: %v", err)
		}
	}()

	<-quit
	log.Println("Shutting down server...")

	// 关闭 db 连接(仅当 st 非 nil 时)
	if st != nil {
		_ = st.Close()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := server.Shutdown(ctx); err != nil {
		log.Printf("Server forced to shutdown: %v", err)
	} else {
		log.Println("Server exited gracefully")
	}
}
