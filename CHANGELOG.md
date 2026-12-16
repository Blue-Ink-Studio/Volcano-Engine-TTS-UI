# Changelog

本项目的所有重要变更都记录在本文档。版本号遵循 [SemVer](https://semver.org/)。

## [Unreleased]

## [0.3.2] - 2026-12-16

### 管理员代设的初始密码必须首登改密(schema v9)

新增用户时可以直接填初始密码 —— 这颗密码**管理员自己也知道**,该账号名下的调用
就无法归因到用户本人;而且没有任何机制要求用户改掉它,同一颗初始密码会被长期共用。

- `users` 补 `force_pw_change`(schema v9,`ensureColumn` 幂等,老库全为 0 不受影响)
- 建号带密码、管理员重置密码 → 置位;用户经 `POST /api/me/password` 自己改密 → 清零
- 登录响应与 `GET /api/me` 带 `must_change_password` / `force_pw_change`
- 会话层硬拦:标记未清时,除 `GET /api/me`、`POST /api/me/password`、
  `POST /api/auth/logout` 外一律 `403 password_change_required`(管理接口同样如此,
  所以"待改密"的账号连令牌都建不了)
- 新页面 `/change-password`:登录后自动落这里,改完按角色进 `/dashboard` 或 `/portal`;
  任何页面拉到 403 `password_change_required` 也会被送到这里
- 用户列表加「待改密」徽章,建号/重置弹窗文案写明"对方登录后必须先改密"
- 重置密码同时**停用该用户所有启用中的 API 令牌**(`tokens.status 1→2`),响应带
  `revoked_tokens` 条数 —— 只改密码不吊销令牌的话,泄露出去的 Key 继续能跑量,
  这次重置等于没做;令牌行保留不删,历史与对账不受影响
- 实测:建号带密码 → 登录 `must_change_password=true` → 业务接口 403 → 改密 200 →
  业务接口 200;管理员重置后再次 403

### 修复「点了登出还是登录状态」:登出改为表单整页提交

窄屏(`≤760px`)下 `admin.css` 会把 `.sidebar-foot` 整块隐藏,而刷新/登出按钮恰好
住在里面 —— 手机上进得去出不来。补入口时又踩到第二个坑:**登出本身不生效**。

根因是竞态,不是没绑事件:旧实现是 `clearKey()` 里 `fetch('/api/auth/logout')`
(未 await),紧接着 `location.href` 导航。导航会取消尚未完成的请求 ——
本机 localhost 请求早就发出去了,所以本地测"成功";经隧道/移动网络 RTT 一大,
POST 还没到服务端就被掐断,cookie 原样保留,人还在登录态。桌面按钮同样是这个写法,
只是平时没人细究。

- 登出入口改成 `<form method="post" action="/api/auth/logout?next=...">` 的 submit:
  提交本身就是导航,请求由浏览器保证送达,不存在被打断的窗口
- `LogoutHandler` 支持表单提交:清 cookie 后 `303` 回 `next`(`safeNextPath` 只认站内
  相对路径,挡掉 `//evil.com` 这类开放重定向);`Accept: application/json` 的调用
  保持原样返回 `{"ok":true}`,CLI/脚本不受影响
- 表单分支校验 `Sec-Fetch-Site`(只放行同源/直接访问):防止第三方页面用
  `<form action="https://站点/api/auth/logout">` 把用户踢下线
- 管理端底栏与门户底栏各加一项(桌面 `.foot-form`、手机 `.logout-form`,互斥显示);
  底栏从 7 项变 8 项后 320/360 会把「仪表盘」拆行,故文案 `nowrap`,`≤390px` 收紧
  内边距/字号/图标
- 实测(390/320 iframe):点「登出」→ iframe 落到 `/dashboard/login`,
  `document.cookie` 中的 `ttshub_sess` 消失,再访问 `/dashboard` 被 302 到
  `/login?next=%2Fdashboard`;`curl` 表单 POST 返回 `303` + 两条 `Max-Age=0` cookie

### 前端依赖自托管:去掉 Vue/axios 的 CDN 依赖

所有页面都从 `cdn.bootcdn.net` 引 Vue 与 axios。一旦用户所在网络到该 CDN 不通
(移动网络、内网、出口被拦都很常见),Vue 根本没加载,页面不会挂载,直接把模板原文
渲染给用户 —— 实测登录页上有人的按钮文字就是
`{{ loading ? '正在验证…' : '进入控制台' }}`,错误提示是 `{{ loginErr }}`。

- `router/vendor/` 新增 `vue.global.prod.js`(3.4.21) 与 `axios.min.js`(1.6.7),
  用 `go:embed` 打进二进制,经 `/static/vue.js`、`/static/axios.js` 输出
  (`/static/` 本来就是 InstallGuard 的放行口子,安装引导页同样能用)
- 12 个页面全部改为本地引用,前端零外网依赖,离线/内网部署不再白屏
- 所有 `#app` 加 `v-cloak`,`admin.css` 与 setup/health 的内联样式补
  `[v-cloak]{display:none}`:万一脚本真的没跑起来,宁可空白也不给用户看模板原文


### 删除 voices.resource_id:资源 ID 只归渠道凭据(schema v8)

这一列不只是"遗留展示",它还在**请求路径上覆盖渠道配置**:
`controller/tts.go` 里 `if v.ResourceID != "" { creds.Scope["resource_id"] = v.ResourceID }`。
STAGE6 把资源 ID 移到渠道凭据后,这句话变成:老音色里的 `seed-icl-2.0` 永远压过
渠道凭据里新填的 `seed-tts-2.0`,渠道改成普通线路也会被打回复刻线路,上游 55000000。

- 删除该覆盖(连同渠道测活时同款逻辑):资源 ID 只从渠道凭据读
- schema v8:`ALTER TABLE voices DROP COLUMN resource_id`,版本门控 + 先查 pragma,
  容错成幂等;删列不清数据(音色行保留)
- 连带删除:`store.Voice.ResourceID`、`VoiceInsert/VoiceUpdate` 读写、
  `AdminVoiceCreateRequest.resource_id`、`VoiceSpec.ResourceIDLabel`、
  音色页「资源 / 遗留」列与表单字段、`cmd/dumpdb` 的该列、废弃的
  `store.GetVoiceForTTS`(setting 接口早已不需要它)
- 测试:补 STAGE7 两条回归(删列后音色仍在、新写入不再需要该字段);
  修正 STAGE6 的版本回退写法(原来只删 7,库里记的是 8 会跳过重建)


### 清理:设置接口与适配器的死代码

上游凭证 / 资源 ID / 模型这些配置早已下放到渠道与音色,但设置接口还在收、还在存:

- `GET /api/settings` 不再返回 `api_key` / `api_key_set` / `default_resource_id` /
  `default_speaker` / `model` / `model_type` / `explicit_language` / `enable_subtitle`
  —— 这些字段运行时没有任何读取点,继续返回只会让调用方以为改了有用
- `PUT /api/settings` 同步收窄为 `default_format` / `sample_rate` / `allow_register` /
  `init_balance`;老脚本仍提交旧键时由 JSON 解码器静默忽略,不会让整次保存失败
- 删除 `PUT /api/settings/api-key` 与 `PUT /api/admin/settings/api-key` 两个端点
  (只为写一个没人读的 `api_key`,改成渠道凭据后完全冗余)
- 删除 `adapter/volcano.BuildRequest`:STAGE6 之后无任何调用者的过渡函数
- `docs/UI_HANDOFF.md` 标注为历史稿,并同步 `/api/settings` 的字段范围


### 火山适配器:明确支持「普通 TTS」与「声音复刻」两条线路

此前默认值、文案与请求组装都把火山当成"复刻专用":
`resource_id` 默认 `seed-icl-2.0`,help 写"大模型语音合成一般为 seed-icl-2.0"(错);
`model` 无条件透传,普通音色可能被喂到复刻子模型名。

- `ConfigSchema()`: `resource_id` 从文本框改为**下拉选择**——`seed-tts-2.0`(普通 TTS)/
  `seed-icl-2.0`(复刻),默认改为 `seed-tts-2.0`,help 说明"音色与资源必须匹配,
  混填会 55000000 resource ID is mismatched"
- 新增 `upstreamModelFor()`:`req_params.model` 只在复刻线路(`seed-icl*`)下发,
  空值补 `seed-tts-2.0-standard`;普通线路一律省略,交给上游取默认
- `VoiceSpec()`:Speaker 占位与帮助区分 `zh_female_*`(普通) 与 `S_*`(复刻)
- README:修正"本项目用复刻 2.0 固定 seed-icl-2.0"的表述,
  改为两条线路对照表 + 排错指引;顺带把过时的 4 步 setup 描述改掉

### 音色字段也交给适配器:火山不再硬编码

- `adapter/provider/voice.go`(新增):`VoiceSpec` + 可选接口 `VoiceSpecer`
  (`KeyLabel` / `KeyPlaceholder` / `KeyHelp` / `ModelLabel` / `ModelDefault` /
  `ResourceIDLabel` / `LanguageHint`),未实现时回退 `DefaultVoiceSpec()`
- `volcano` / `openai` / `azure` 各自实现 `VoiceSpec()`
- `GET /api/admin/providers` 增加 `voice_specs`,音色弹窗按「选中渠道的 provider」渲染:
  标签与占位随适配器变;`model_label` 为空则不渲染模型;`resource_id_label` 为空则不渲染资源 ID,
  提交时对应字段传空串(不再给非火山渠道写遗留值)
- 音色表表头改为「上游标识 / 资源(遗留) / 模型」,不再写死 Speaker

### 设置页去掉火山专属配置

- 删除「当前火山 API Key / 替换 API Key / 默认资源 ID / Model」四块 ——
  这些设置**运行时已无任何读取点**(渠道凭据才是唯一真源),留在页面上只会误导
- 卡片改名「全局默认」,只保留 `default_format` / `sample_rate` 两项;
  并给出「上游凭证已迁到渠道」的说明入口
- 概览页、健康页里"火山引擎上游"等文案改为中性表述

### 适配器配置清单:新建渠道不再靠人记键名

**问题**:管理端新建渠道只有「API Key」+「Scope」两个固定输入框,前端按 provider 硬编码提示
("火山填 seed-icl-2.0；Azure 填 region"),加一个上游就要改一次前端;Azure 还因为前端只给
`scope.resource_id`,靠 `NormalizeScope` 偷偷搬运才没炸。

**改法**:让适配器**自己声明**需要管理员填什么,前端照单渲染。

- `adapter/provider/schema.go`(新增):
  - `ConfigField{Key,Label,Type,Required,Placeholder,Default,Options,Help,Advanced}` +
    `FieldType`(`text` / `secret` / `url` / `number` / `select`)
  - `ConfigSchemaer` 是**可选**接口:不实现则回退 `DefaultConfigSchema()`
    (api_key + scope.resource_id),旧适配器与第三方适配器零改动可用
  - 键名约定:`api_key` → `Credentials.APIKey`;其它任意键 → `Credentials.Scope[Key]`。
    scope 本就是 `map[string]string`,**加一个维度 = 加一个 ConfigField**,不动库表 / 前端 / 主干
  - `ValidateConfig`(缺失必填返回 `*MissingConfigError`)、`PruneUnknown`(丢弃清单外的脏键)
- 三个适配器实现 `ConfigSchema()`:
  - `volcano`:`api_key`(secret,必填)、`resource_id`(必填,默认 `seed-icl-2.0`)
  - `openai`:`api_key`(secret,必填)、`base_url`(url,可选,高级)
  - `azure`:`api_key`(secret,必填)、`region`(必填)、`base_url`(url,可选,高级)
- `GET /api/admin/providers` 响应新增 `schemas`(全部已注册适配器的清单),
  `providers` 数组保持不变,老前端不受影响
- 建/改渠道时按清单校验必填项:缺失返回 **400 `missing_config`**,消息里带 `key` 与中文 `label`,
  不再等到第一次合成才 `503`
- **PATCH 凭据从"整体替换"改为"按字段合并"**:`api_key` 空 = 沿用旧密钥;
  scope 出现的键覆盖、空串删除、未出现的键保留 —— 换 region 不必重新输入一遍订阅密钥
- 前端渠道弹窗(`router/admin-channels.html`):
  - Provider 改为注册表下拉(不再手输)
  - 凭据区按 `schemas` 动态渲染,密钥字段是密码框 + 「显示/隐藏」切换,编辑时恒不回填
  - `url` 等宽显示、`select` 只选不填、`advanced` 加「高级」徽标、每项渲染适配器写的 `help`
  - 提交前按 `required` 先挡一遍,错误信息用中文标签而不是键名
- 文档:`docs/UPSTREAM_ADAPTER_GUIDE.md` 新增 §3.3「配置清单」(契约 / 键名映射 / 渲染规则 /
  编辑合并语义 / 新增适配器示例),§6 清单与 §9 索引同步更新

## [0.3.1] - 2026-12-15

> v0.3.0 之后的第一个正式版：**18 个提交**，数据库 schema 保持 v7，无需迁移。
> **破坏性变更**：`admin_key` 全部下线；`/api/setup` 不再接受 `token`；凭证从 JS 可读存储搬到
> HttpOnly Cookie —— 已登录用户升级后需要重新登录一次。
> ⚠️ 若从 v0.2.x 直接升级，请先读 [v0.3.0 的升级说明](#030---2026-11-22)。

### 界面：后台整体重做

- **前端 UI 全面重做**：对齐 STAGE5/6 后端契约
  - 登录页重做（账号密码 + 首次设密流程）；新增路由守卫，未登录不再先渲染空壳页面再跳转
  - 移动端：抽屉式侧栏、卡片式列表、行内操作收进图标菜单
  - 音色按 **id** 而不是 **name** 寻址（同名音色可跨渠道共存后，`name` 不再唯一）
  - 渠道内音色管理 + `GET /api/admin/providers` 动态填充 provider 下拉 + 渠道级默认音色 `default_voice`
  - 移除全局「默认音色」表单项（同名音色可属不同渠道，全局值无法定位到唯一行）；用户页 `role` 改下拉
  - 登录页 403 按 `error.code` 分流，不再把限流、未激活一律说成「账号被禁用」
- **新增 `GET /dashboard/redemptions` 充值码页面**（侧栏「充值码」，对应 §8.3 前端；后端接口自 0.3.0 已就绪）
  - 页头统计：总码数 / 未使用 / 已使用 / **未兑现面额**（未使用码面额合计，即尚未兑现的负债）
  - 批量生成弹窗：面额 + 数量（1~1000）+ 备注；生成结果一次性列出明文码，支持「复制全部 / 下载 CSV」
  - 列表：码、面额、状态、兑换人、兑换时间、备注、创建时间；按 全部 / 未使用 / 已使用 筛选 + 分页
  - 「复制本页未使用」一键取出当前页仍可分发的码，便于批量外发
  - 旧路径 `GET /admin/redemptions` → 301 `/dashboard/redemptions`
  - **`GET /api/admin/redemptions` 纯增量字段**：`items[].used_by_name`（`LEFT JOIN users`，
    未使用或用户已删除为 `null`）、`stats{total,unused,used,unused_quota}` 聚合快照；
    统计失败只记日志、退化为零值，不阻断列表

### 会话与鉴权

#### 修复

- **"每跳一个页面就要重新登录"**：根因是 JWT 存 `sessionStorage`，
  而 `sessionStorage` 按标签页隔离 —— 门户/后台被新标签页或应用内浏览器打开时读不到凭证。
  - 凭证改由服务端下发 `ttshub_session`（**HttpOnly** + `SameSite=Lax` + 24h，
    HTTPS 下自动 `Secure`），另发一个不含秘密的可读标记 `ttshub_sess=1` 供首帧判断
  - 前端不再读写任何 token 存储；`/dashboard*` 的 HTML 导航由服务端判定会话，
    未登录 302 `/login?next=`，非管理员 302 `/portal`
  - 新增 `POST /api/auth/logout`
  - 凭 cookie 的写请求增加 CSRF 同源校验（`Origin` / `Sec-Fetch-Site`），失败 403 `csrf_rejected`
- **改密后被自己踢下线**：`POST /api/me/password` 会 `token_version+1`，
  但新 token 只写在响应体里、没回写 cookie，浏览器继续带旧会话 → 下一个请求即 401。
  现在改密成功同时刷新会话 cookie。

#### 移除（破坏性）

- **`admin_key` 彻底移除**：管理接口只认账号 JWT，不再存在长期万能口令。
  - 删除路由 `PUT /api/admin/settings/admin-key`、`PUT /api/settings/admin-key`
  - 删除 `middleware.RequireAdmin` / `MatchesAdminKey` / `BearerTokenOf`（`admin_auth.go` 整文件移除）
  - 删除 `setting.GetAdminKeys` / `SetAdminKeys` / `GetAdminKeySource` 与启动摘要分支
  - `SettingsResponse` 不再返回 `admin_key` / `admin_key_set` / `admin_key_source`
  - 前端设置页移除 admin_key 展示与更新区块
  - 旧库 `settings.admin_key` 行不再被读取；可自行删除该行，不影响启动
- `POST /api/auth/setup-password` 只剩「本机」一条通道（原先另一条是携带 admin_key）；
  本机判定收紧为「socket 对端是回环 **且** 无任何转发头」——
  同机反代（nginx/caddy/cloudflared）会带转发头，公网请求不再被误判成本机（返回 403 而非 409）
- **安装令牌（`TTS_ADMIN_KEY` / 随机 token）彻底移除**：`/setup` 一次表单直接创建超管
  - `/api/setup` 请求体不再有 `token` 字段，不再校验任何安装凭证
  - 删除 `setting.InitSetupToken` / `setting.SetupToken` / 启动日志里那行"一次性安装 token"
  - 前端安装页从两步（令牌 → 超管）收敛为一步
  - 理由：云服务器场景安装页只能从公网访问，"仅本机/内网"限制用不上；而 token 打在启动日志里
    常被终端/日志面板吞掉。代价是安装窗口内任何能访问端口的人都能抢先建 owner，
    缓解方式是"装完再放开公网 / 被抢注就删实例重建"。

#### 新增

- **`tts-api` 运维子命令**（替代 admin_key 的"忘密码自救"）
  - `reset-password --user <名字> [--password <pwd>] [--db <path>]`：直接改库，
    自动 `token_version+1` 踢掉该账号全部旧会话；不给密码则生成 16 位随机口令并只打印一次
  - `list-users`：列出 id / 名称 / 角色 / 状态 / 是否已设密 / 令牌版本
  - `help`：用法与 docker 示例
  - docker 用法：`docker exec -it <容器名> ./tts-api reset-password --user owner`
- **`scripts/release-verify.sh`**：发版前本地验收脚本（27 项检查）
  - 静态检查（build / vet / gofmt 零容忍）
  - 单元测试 + 版本号注入验证
  - 端到端冒烟（setup → 登录 → 渠道 → 音色 → 计费 → SSRF → 级联删除 → 重启）
  - Docker 镜像构建与版本号校验（可选）
  - **发版前置检查**：能否打 tag / 工作区是否干净

### 依赖与工程

- **Go toolchain 1.26.11 → 1.26.12**：1.26.11 自身被 govulncheck 扫出三个可达的 stdlib 漏洞
  （`GO-2026-7052`、`GO-2026-7051` IDNA CPU、`GO-2026-7049` HTTPS proxy 连接池），
  均 fixed in 1.26.12；现在可达漏洞为 0。Dockerfile 基础镜像同步升级为 `golang:1.26.12-alpine`。
- **Docker 镜像版本号注入加固**（发版流水线）：
  - `git describe` 失败时不再静默写入空串（空 VERSION 会让镜像标签与 label 全部退化）
  - **tag 与代码一致性校验**：若当前 commit 没有 tag 指向它（describe 带 `-g<hash>` 或 `-dirty`），
    构建**直接失败** —— 避免产出"标签说 0.3.x、内容却是另一份代码"的镜像
  - 镜像 label / 镜像 tag / 二进制内 VERSION 三者口径统一；`ARG` 空值兜底 `${VERSION:-dev}`
- **`docker-compose.yml` 清理**：去掉已退役的 `TTS_ADMIN_KEY`、`OPENAI_TTS_API_KEY` 传参，
  环境变量只剩 DB 路径、端口、代理跳数、metrics 白名单四项。
- **仓库卫生**：`.gitignore` 补 `jwt_secret` 与 `.tts-fresh/` 等本地运行目录。
  此前有一次误提交把测试实例的 JWT secret 带进了历史，已用 amend 重写并强制推送清理，远端历史搜不到该值。
- **管理端侧边栏版本号**：改为异步回填 —— 此前 `mountShell` 拿到的是页面数据到达前的空快照
  （`slot.outerHTML` 一次性写 HTML），导致侧边栏版本号恒为占位文案。
- **文档**：README 新增「重置超级管理员(owner)密码」章节、管理页面表补 `redemptions`；
  CHANGELOG 按正式版合并重排（此前几个中间版本的草稿已并入本版）。

### 升级说明

1. **无数据库迁移**：schema 仍是 v7，无需重建音色；`settings.admin_key` 行留着也不会被读取。
2. 重新拉取镜像 `0.3.1`（或自行构建）即可；已登录用户需要重新登录一次。
3. `go.mod` 要求 Go **1.26.12+**：本地开发需升级 toolchain，或让 Go 自动下载（`GOTOOLCHAIN=auto`）。
4. 装了 `v0.3.1` 之前那个中间 tag 的实例：该 tag 已删除（本地 + 远端），请以本版为准重新拉取。

---

## [0.3.0] - 2026-11-22

### 多服务商聚合(渠道即模型)· 自助门户与计费 · 用户体系 · 安全加固

> 本版本包含 STAGE4 / STAGE5 / STAGE6 三个大块,以及一轮外部安全审计后的加固。
> **破坏性变更较多**,升级前请先读 [升级说明](#升级说明)。
>
> 契约文档:[STAGE4 门户与计费](docs/STAGE4_PORTAL_BILLING_PLAN.md) ·
> [STAGE5 Setup 与角色](docs/STAGE5_SETUP_ROLES_PLAN.md) ·
> [STAGE6 多服务商聚合](docs/STAGE6_MULTI_PROVIDER_PLAN.md)

#### 新增

**多服务商聚合(STAGE6)**

- **「渠道即模型」**:`channel.name` 就是 OpenAI 侧的 `model` 名(超管自定),
  渠道内的音色就是 `voice`。请求 `model=<渠道名>&voice=<渠道内音色>` → 精确命中渠道 → 合成。
- **OpenAI 适配器**(`adapter/openai`):支持 `tts-1` / `tts-1-hd`;
  对外 `ogg_opus` → 上游 `opus`(OpenAI 的 opus 即 OGG/Opus 容器);
  `aac`/`flac` 降级 mp3;固定 24kHz。
- **Azure Speech 适配器**(`adapter/azure`):SSML + `Ocp-Apim-Subscription-Key` + region;
  `wav` 取 `riff-24khz-16bit-mono-pcm`(已含 RIFF 头)、`pcm` 剥头、其余降级 mp3;固定 24kHz。
- **音色归属渠道**:`voices.channel_id` + 复合唯一 `(channel_id, name)`
  ⇒ **同名音色可跨渠道共存**;渠道级默认音色 `channels.default_voice`。
- `GET /api/admin/providers`:返回已注册的上游适配器名(渠道页 provider 下拉的数据源)。

**自助门户与计费(STAGE4)**

- **用户门户 `/portal`**:余额卡、令牌管理、用量与流水、充值码兑换。
- **钱包制计费**:扣费源从 `tokens.remain_quota` 迁到 **`users.balance`**;
  三段式 `预扣 → 结算 → 退款`;`usage.status` 单向状态机(0 预扣 / 1 结算 / 2 退款)。
- **用户 API Token**:库内只存 sha256 哈希,明文仅创建时一次性返回。
- 管理端:用户列表与详情、充值/扣款、重置密码、充值码生成与核销。

**用户体系(STAGE5)**

- **Setup 改版**:安装流程收敛为「注册超管」——`POST /api/setup` 只收
  `{token, admin:{name,password}}`,单事务创建 `role=owner` 的超管。
  渠道凭证与音色改为建站后在渠道管理页添加。
- **角色体系**:`role` ∈ `owner` / `admin` / `user` 是唯一真源;
  `is_admin` 列保留但**冻结**(运行期不再读)。owner 唯一且可转让(原子事务)。
- **分组埋点**:`users.user_group` 与 `channels.channel_group`(CSV 组集合)。
  **本期只落数据、不参与路由** —— 组隔离启用排在下期。

**工程与安全**

- **恢复 CI 质量门**(`ci.yml`):build / vet / **gofmt 零容忍** / test / **test -race**;
  测试源码**纳入版本管理**(此前被 `.gitignore` 排除,导致 CI 的 test 步骤空转)。
- **登录限流三层防护**:账号维度锁(5 次/15min)+ **IP 维度锁**(20 次/15min)+
  **容量与过期上限**(1 万条/表 + 后台定期清理)。
  原实现只有账号维度且 map 只增不减 ⇒ 既可被用来**锁死任意账号**,也能被海量随机用户名**撑爆内存**。
- **`base_url` SSRF 防护**:拒绝非 http(s) scheme、回环/私有/链路本地(含云元数据
  `169.254.169.254`)/组播地址;域名**解析 DNS 后再判定**。建渠道时校验 + adapter 运行时兜底。
- **管理/自助接口限流**:`/api/admin/*`、`/api/me/*`、`/api/auth/*` 走宽松限流(600 次/分钟/IP)。
- **全局 panic 恢复**:单次请求的 panic 不再终止整个进程(改为打日志 + 回 500)。
- **上游 Transport 统一**:三个 adapter 共用一份连接池与 TLS 握手超时配置。

#### 变更(Breaking Change)

- **`model` 成为 `/v1/audio/speech` 的必填参数**:
  不带 → `400 model_required`;未命中渠道 → `400 unknown_model`。
- **音色 CRUD 改按 id 寻址**:`DELETE/PATCH /api/voices/{name}` → `/{id}`。
  (同名音色跨渠道合法后,`name` 已无法定位唯一行。)
- **创建音色必须带 `channel_id`**:`POST /api/voices` 缺它 → `400 invalid_channel`。
- **废弃全局 `settings.default_speaker`**:改为渠道级 `channels.default_voice`。
  旧前端若仍提交该字段,**静默忽略 + WARN**(不报错)。
- **退役 `TTS_ADMIN_KEY` / `auth_key` / `OPENAI_TTS_API_KEY`**:业务凭证只来自用户自建令牌。
  (前提:当时无生产环境,故未做过渡兼容。)
- **`/health` 在 normal 模式不再返回 503**:此前因"全局 TTS 必填项"判定恒不成立而**永久 503**
  (K8s readiness / Docker HEALTHCHECK 恒红),现已改为只判 store 是否就绪。
- **`GET /api/admin/settings` 不再返回 `config_status`**(该字段只承载上面那个判定)。
- **`GET /api/setup/status` 转匿名**;`/api/setup/prefill` 移除。
- **数据库 schema v6 → v7**:`voices` 表**重建**(去掉表级 `UNIQUE(name)`、新增 `channel_id`),
  `channels` 新增 `default_voice`。
  ⚠️ **历史音色会被清空**(当时无生产环境),升级后需按渠道重建。

#### 修复

- 删渠道现在**级联删除**该渠道的音色(此前留下永远路由不到的孤儿行)。
- provider 的 `scope` 键名由 **adapter 自己**归一化(azure 的 `region` 不再被塞进 `resource_id`)。
- 管理端侧边栏的版本号显示(此前因 `mountShell` 拿到空快照而恒显示 `v—`)。
- Docker 镜像的版本号注入:补兜底(参数为空时不再写成空串)、
  补**tag 与代码一致性校验**(tag 被重写过时直接失败,不再产出"标签与内容不符"的镜像)、
  镜像 label 与 tag 的版本号口径统一。

#### 升级说明

1. **备份数据库**(`tts.db` 及 `-wal`/`-shm`)。
2. **升级二进制/镜像**。数据库 schema 会自动迁移到 v7。
3. ⚠️ **音色被清空**:到渠道管理页按渠道重建音色,并为每个渠道设置默认音色。
4. **建渠道时补齐凭据**:渠道的 `api_key` 与 `scope`(火山 `resource_id` / Azure `region`)。
5. **业务调用改带 `model`**:值为渠道名。
6. **前端**:旧前端调 `/api/voices/{name}` 会 404,需改用 `/{id}`。

---

## [0.2.4] - 2026-10-04

### 路由鉴权架构升级 · 健康/指标端点收口 · 管理入口迁移

> ⚠️ **本版本为破坏性变更版本**,升级前请阅读 [Release Notes](docs/RELEASE_NOTES_v0.3.0.md)。
>
> **版本号说明**:本次以 `0.2.4` 发布(按补丁号连续),但**语义上是破坏性变更** ——
> 未配凭证的部署会拒绝启动、匿名监控端点被收口、探针需改指 `/healthz`。
> 之所以不用 minor 号,是为了保持编号连续;后续 `0.2.x` 用于修复本版本暴露的问题。
>
> **阶段编号说明**:初版方案的"阶段 1(收紧鉴权)"与"阶段 2(收口端点)"属于同一次安全改造、
> 必须一起上线才有意义(只做前者是"有风险无收益"),故已**合并为现在的「阶段 1」**;
> 后续阶段依次顺延。下文的「阶段 N」均指合并后的编号。

#### 新增

- **管理入口迁移到 `/dashboard`**:`/dashboard`、`/dashboard/voices`、`/dashboard/settings`
  为新入口;详细状态页(原 `/dashboard` 的旧预览页)迁至 **`/dashboard/status`**,
  并在侧边栏新增「观测 → 详细状态」入口。`/admin` 及子路径 **301 永久重定向**到对应新路径。
- **API 路径分层**:`/api/admin/voices`、`/api/admin/settings`(含 `api-key` / `auth-key` / `admin-key`)
  为正式路径;**旧路径 `/api/voices`、`/api/settings` 保留为别名**(同一个 handler,不做重定向)。
  选别名而非 301/308 的原因:301 会把 POST/PUT/PATCH/DELETE 降级为 GET(RFC 7231)且被浏览器永久缓存,
  客户端察觉不到路径变化;308 虽保留方法但对脚本仍是行为变化。别名零往返、零破坏,老脚本完全无感。
- **`GET /healthz` 匿名存活探针**:只返回 `200` 与字面量 `ok`,**不含任何字段**。
  供 K8s liveness/readiness、Docker HEALTHCHECK、负载均衡健康检查使用 ——
  这些探针默认不带 `Authorization`,若继续指向 `/health` 会因鉴权而全部失败。
- **`GET /api/admin/health` 鉴权版详细健康数据**:与 `/api/admin/metrics` 风格一致,
  供管理面板与运维使用。
- **`METRICS_ALLOW_CIDR` 内网白名单**(逗号分隔 CIDR,支持裸 IP 自动补掩码):
  配置后在根路径注册 `/metrics`,仅放行白名单来源;**非白名单返回 404 而非 403**,
  不向扫描者确认端点存在。未配置时根路径 `/metrics` **完全不注册**。
- **独立管理凭证 `admin_key`(可选)**:管理接口凭证与业务调用凭证分离。
  取值优先级 `admin_key`(DB) → `auth_key`(DB) → `OPENAI_TTS_API_KEY`(env)。
  **不配置时行为与旧版完全一致**(回退用 `auth_key`),配置后业务 key 无法访问管理接口。
  新增 `PUT /api/admin/settings/admin-key`(及旧前缀别名)用于配置,
  凭证**只写不读**(`GET /api/admin/settings` 仅返回打码值与 `admin_key_set` / `admin_key_source`)。

#### 变更(Breaking Change)

- **`/health`、`/metrics`、`/dashboard` 不再匿名可读**:
  - `/health` → 鉴权(原匿名,泄漏版本 / commit / 内存 / goroutine / 配置错误文本)
  - `/dashboard` → 鉴权(原匿名,且它同时聚合 `/health` + `/metrics`,是单点泄漏最严重的端点)。
    对浏览器 HTML 请求做内容协商:返回页面外壳由前端显示登录视图;非 HTML 请求(脚本、抓取)无凭证一律 401。
  - 根路径 `/metrics` → 需要 `METRICS_ALLOW_CIDR`,否则 404
  - `/api/setup/status` → 鉴权(原本 normal 模式下仍匿名返回 `{installed, mode}`)
- **`RequireAdmin` 在凭证未配置时不再放行**。此前 `len(keys)==0` 直接放行,导致未配置凭证的
  部署上管理接口完全裸奔(也使得给 `/metrics`、`/health` 加鉴权的加固形同虚设)。现在该情况返回 **401**。
- **normal 模式下未配置任何管理凭证时服务拒绝启动**(fail-fast),启动摘要打印管理凭证来源。

> ⚠️ **升级提示**
> 1. 若部署未配置 `auth_key` / `admin_key` / `OPENAI_TTS_API_KEY` 中任何一个,升级后服务将拒绝启动。
> 2. K8s 探针 / Docker HEALTHCHECK 请改指 **`/healthz`**;Prometheus 请改用鉴权版
>    `/api/admin/metrics`,或配置 `METRICS_ALLOW_CIDR`。
> 3. `METRICS_ALLOW_CIDR` 在 Docker 中**不要填 `127.0.0.1/32`**(那是容器自身回环),
>    请填容器内网网段(如 `172.16.0.0/12`)。
> 4. 管理入口改为 **`/dashboard`**;旧 `/admin` 路径保留 301 重定向,书签与脚本请尽快迁移。
> 5. 管理 API 正式路径改为 **`/api/admin/*`**;旧 `/api/*` 路径仍可用(别名,非重定向),
>    计划在后续版本移除。

### 修复

- **指标空指针崩溃**: `metrics` 包的全局指标(`UpstreamTotal` 等)默认是 nil,只有 `main` 调过
  `metrics.Init()` 后才有值。任何**不经过 main** 的调用路径(直接调 handler、复用为库)都会在
  `controller/tts.go` → `adapter/volcano/synthesis.go` → `metrics.AdapterRecorder` 处 nil 解引用 panic。
  现在 `telemetry` 的 `Counter.Add` / `Gauge.Set` / `Gauge.Add` / `Histogram.Observe` 一律
  **空接收者安全**(nil 静默忽略),并在包注释里写成显式设计约定。
- **上游 client 空指针**: `volcano.(*HTTPClient).PostStream` 在 client 未初始化时 panic。
  现在返回错误,由 controller 归一成 5xx 并记日志——装配错误不该拖垮进程。

> 上面两个崩溃是**本地测试暴露出来的**:直接调用 handler 而不经过 `main` 的路径,
> 会跳过 `metrics.Init()` 与 `volcanoClient` 的赋值。生产二进制不受影响。

### 变更

- **测试源码不再入库**: `.gitignore` 恢复整体屏蔽 `*_test.go`。测试用例会暴露内部实现
  细节与断言,不作为交付物外流;测试文件保留在本地磁盘,由开发者自行执行
  `go test ./... -count=1`。
  ⚠️ 代价必须明确:仓库内**不提供自动化测试**,也没有自动化质量门。
  守行为回归只能靠开发者在本地(测试文件所在处)执行测试;
  CI 仅在发版打 tag 时构建 Docker 镜像。
- **文档订正**: `docs/UI_HANDOFF.md` 原为"单文件换皮"外包任务书,其中的
  "admin.html ≤ 35KB / setup.html ≤ 15KB / 只改两个 .html" 等约束在 admin 拆分多页后已作废,
  现标注为历史文档并补上当前真实文件结构与验收清单。

## [0.2.0] - 2026-08-30

### 新增

- **M0 · SQLite + store 包**: 引入 `modernc.org/sqlite` (无 CGO), 所有运行时配置 (settings + voices) 持久化到 SQLite
- **M1 · 安装流程**: 首次启动进入 `/setup` 向导, 通过 4 步表单收集凭证 + 默认音色 + 音色列表, 完成后写 `installed.lock` 锁定
  - 引导页无外部依赖: Vue 3.4 + axios 1.6 via bootcdn, `//go:embed` 进 binary
  - **自愈回退**: 检测到 DB 损坏自动备份 + 转 setup 模式 (不丢数据)
- **M2 · WebUI 后台**: `/admin` 单页 SPA, 含登录 / 仪表盘 / 音色管理 / 设置 / CORS 配置
  - 默认鉴权基于 `auth_key` (DB), 失败计数 + 限流
  - 浏览器安装修复: 同源请求跳过 CORS 校验, install 模式完全跳过 CORS
- **M3 · 全局设置 + 声音路由**:
  - `default_speaker` 是 voice **名字** (如 `chun`), 路由时查 voice 表拿到真 speaker ID (如 `S_G8tEKnaJ1`)
  - `/v1/audio/speech` 支持 `voice=<name>` 动态路由, 命中但 enabled=0 返回 403
  - 未知 voice 返回 400 `unknown_voice: '<name>'`
  - 禁用 voice 返回 403 `voice '<name>' is disabled`
- **OpenAI 端 key 走 DB**: `auth_key` 设置项, 不再依赖 `OPENAI_TTS_API_KEY` env
- **CORS 全 DB 化**: `cors_origins` / `cors_allow_all` 走 `/admin` 设置, install 模式跳过
- **CORS 修复**: 同源请求跳过 CORS 校验 (避免浏览器自家人拦自家人)
- **运营工具**: `cmd/dumpdb` — 离线 dump tts.db 的 settings + voices
- **fail-fast**: normal 模式下 TTS 配置损坏 → `log.Fatalf` 退出, 触发 K8s / Docker 重启
  - 配套 metric `tts_config_load_failures_total{mode="normal"}` 便于告警
  - `/health` body 加 `error` 字段直接展示失败原因
- **speaker ID 隐私保护**: 日志里 `telemetry.MaskSpeaker` (`S_G8****naJ1`); `/metrics` 标签用 `telemetry.SpeakerLabel` (sha1[:8])

### 修复

- **resource_id 覆盖**: `LoadRuntimeConfig` 之前用 voice 行的 `resource_id` 覆盖 settings 里的, 导致用户设的 `default_resource_id` 永远没机会生效。现在 settings 优先, voice 行的 resource_id 仅在 `voice=` 显式传时使用
- **默认值修正**: 把过时的 `volc.megatts.icl` / `volc.megatts.default` 全部改成 v3 API 2.0 复刻项目唯一合法的 `seed-icl-2.0`; 模型名统一 `seed-tts-2.0-standard`
- **log 格式一致**: voice 命中 log 跟合成 log 同样打码
- **setup UX 改进**: voice 行 `resource_id` 留空时, 自动用 settings 里的 `default_resource_id` 兜底, 避免 settings / voice 资源 ID 不一致导致 500
- **/admin dashboard banner 误报**: `reloadAll()` 加 `loadSettings()`, 避免 "CORS 未配置" 黄条永远显示

### 变更

- **.env.example 收敛**: 移除 `BYTEDANCE_TTS_*` 业务 env, 只留 4 个引导 env (`TTS_ADMIN_KEY` / `TTS_DB_PATH` / `PORT` / `OPENAI_TTS_API_KEY`); 业务配置走 WebUI
- **docker-compose**: 加 `tts-data` named volume 持久化 tts.db
- **Dockerfile**: 准备 `/data` 目录, appuser 可写, 解决 tts.db 落盘权限

## [0.1.0] - 初版

- 火山 TTS v3 → OpenAI 兼容 `/v1/audio/speech` 单二进制
- 配置全 env 驱动 (`BYTEDANCE_TTS_*` 11 个)
- 限流 / 鉴权 / Prometheus metrics / CORS / 反代 XFF 解析
