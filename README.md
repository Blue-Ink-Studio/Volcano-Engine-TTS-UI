# 字节火山引擎 TTS v3 → OpenAI 兼容接口

将火山引擎 TTS v3 API 封装为 OpenAI 兼容的 `/v1/audio/speech` 端点,自带引导式安装、WebUI 后台、SQLite 持久化、Prometheus 观测。单二进制,无外部服务依赖。

## 特性

- 完全兼容 OpenAI `/v1/audio/speech` API
- **引导式安装**: 首次启动自动进入 `/setup` 向导,无需手写 env
- **WebUI 后台** `/dashboard`: 音色管理 / 全局设置 / CORS 配置 / 鉴权
- **音色库**: 多 voice 动态路由,未知 / 禁用 voice 返回明确错误
- **多格式输出**: mp3 / ogg_opus / pcm / wav (内部转 pcm + 本地拼头) / aac / flac
- **鉴权 + 限流**: API Key 校验, IP 速率限制, 全局并发限制
- **管理入口只有账号登录**(v0.3.1): 管理接口只认 owner/admin 的 JWT,业务调用 Key 无法访问管理接口;`admin_key` 已移除
- **观测**: Prometheus 文本格式 + 服务状态, **默认无匿名监控端点**(v0.3.0 起)
  - `/healthz` 匿名存活探针(不含任何字段)· `/api/admin/metrics` 与 `/api/admin/health` 需鉴权
  - 根路径 `/metrics` 默认 404,需 `METRICS_ALLOW_CIDR` 内网白名单才注册
- **跨平台**: Windows / Linux / macOS / Docker

## 快速开始

### 1. 编译

```bash
go build -o tts-api .
```

### 2. 启动

```bash
# 默认: 端口 8080, 监听 localhost
./tts-api
```

启动后浏览器打开 `http://localhost:8080/setup`,一步创建超级管理员(owner)账号;
之后到 `/dashboard/channels` 添加上游渠道(选适配器 → 按它声明的清单填凭据),
再到 `/dashboard/voices` 给渠道加音色。

完成后自动跳转到 `/dashboard`,从这里登录管理。

### 3. 调用

```bash
curl -X POST http://localhost:8080/v1/audio/speech \
  -H "Authorization: Bearer <装时设的 OpenAI key>" \
  -H "Content-Type: application/json" \
  -d '{"model":"tts-1","input":"你好,世界","voice":"chun"}' \
  -o output.mp3
```

## 环境变量

**启动引导变量(STAGE5 起只剩路径/端口,不再有凭证类变量)**:

| 变量 | 必设 | 用途 |
|---|---|---|
| `TTS_DB_PATH` | ✗ | DB 路径,默认 `./tts.db` |
| `PORT` | ✗ | 监听端口,默认 `8080` |
| `TTS_JWT_SECRET_PATH` | ✗ | JWT 会话密钥**文件路径**,默认跟 DB 同目录 |
| ~~`TTS_ADMIN_KEY`~~ | — | **已彻底移除**。安装流程不再需要任何令牌,配了也不读 |
| ~~`OPENAI_TTS_API_KEY`~~ | — | **STAGE5 已退役**。业务凭证改为逐用户的 token(门户自建) |

v0.3.0 新增(均可选):

| 变量 | 用途 |
|---|---|
| `METRICS_ALLOW_CIDR` | 根路径 `/metrics` 的内网 CIDR 白名单(逗号分隔)。不配则根路径完全不注册 |

> ✅ **不再有"缺凭证就拒绝启动"的行为。**
>
> 旧版(v0.3.0~STAGE4)在 normal 模式下若 `admin_key` / `auth_key` / `OPENAI_TTS_API_KEY`
> 全为空会 `Fatal` 退出。现在管理入口是 **owner 账号 + JWT**,凭证不再是启动前提,
> 该 fail-fast 已删除(它会与"setup 只创建超管、渠道与凭证全部推迟到建站后"冲突,
> 造成"装完重启即起不来"的死锁)。
>
> ⚠️ **v0.3.1 起 `admin_key` 已彻底移除**:管理接口只认账号 JWT,不存在任何长期万能口令。
> owner 忘密码时在**服务器本机**执行 `tts-api reset-password --user <用户名>`(直接改库 + 踢掉全部旧会话)。

**所有业务配置**(`api_key` / `default_resource_id` / `default_speaker` / `default_format` / `sample_rate` / `model` / `model_type` / `explicit_language` / `enable_subtitle` / `timeout` / `cors_origins` / `cors_allow_all` / `trusted_proxy_hops`) — 全部在 `/dashboard` 设置,持久化到 SQLite。管理凭证不在这张表里:它只来自账号登录。

> **STAGE5 起 `auth_key` 已退役**(连同它的两条写入路由)。渠道凭证属于**渠道级**配置,
> 在 `/dashboard` → 渠道管理里逐渠道配置,不再有"全局 api_key"。

env 仍可作为 fallback 读(老用户兼容),但**新用户应通过 WebUI 配**。

## WebUI 使用

### `/setup` 首次安装

**一次表单，不需要任何令牌**：填超管用户名（防撞库）+ 口令（≥8 位）→ 提交 →
写入 DB（`role=owner`,`balance=0`）→ 自动跳 `/login` → 首页若无渠道会提示「请到渠道管理添加」。

> 为什么没有安装令牌：云服务器场景下安装页只能从公网访问，"仅本机/内网"的限制用不上；
> 而把一次性 token 打在启动日志里，很多终端（Web 控制台、跳板机、容器日志面板）会把它截断或吞掉，
> 运维体验很差。因此设计上**不再有安装期凭证**：`/setup` 与 `/api/setup` 只在
> `installed.lock` 不存在时可用，装完立刻永久 404。
>
> 代价是：**实例首次启动到完成安装之间的窗口，任何能访问端口的人都能抢先创建 owner**。
> 决定这样做的前提是"抢注成本 = 删实例重建"——所以请**装完再放开公网**，或至少装完立即检查
> owner 是不是你创建的；被别人抢注就删掉容器与数据卷重来（数据卷名 `tts-api-data`）。

> **STAGE5 起 setup 不再要求填写任何渠道凭证或音色。**
> 本系统是多渠道 hub,建站阶段不应该绑死某一个上游的 `api_key` + 音色 ——
> 装完后到 `/dashboard` → **渠道管理**逐渠道添加(凭证 + 该渠道支持的音色)即可。
>
> **装完请务必做一件事**:加一个渠道(否则 `/v1/audio/speech` 会返 `503 no_channel`)。
>
> 忘密码不用配任何应急口令:在服务器本机执行 `tts-api reset-password --user <用户名>`
> (docker:`docker exec -it <容器名> ./tts-api reset-password --user owner`)。
>
> 超管初始余额为 **0**:调用计费走余额,需要先给自己充值(生成充值码或直接改余额)。

### `/dashboard` 日常管理

| Tab | 用途 |
|---|---|
| 仪表盘 | 进程状态 / 内存 / 启动时长 / 配置检查 |
| 音色管理 | CRUD 音色: 名称 / speaker / 资源 ID / 模型 / 语言 / 启用 / 描述 |
| 设置 | 全局设置: 上游 API Key / 默认资源 ID / 格式 / 采样率 / 子模型 / CORS(访问鉴权卡片已移除,密码重置见「重置超级管理员密码」) |
| 渠道管理 | 多渠道 CRUD: 凭证 / 支持的音色 / 优先级 / 权重 / 启用 / 渠道分组(`channel_group`) |
| CORS | 白名单 (逗号分隔) 或 `*` 模式 |
| 退出 | 清除 session |

修改设置后**自动 reload**,不需重启服务。

**初始密码一律强制改密**:新建用户时若代填了初始密码,或管理员执行了「重置密码」,
该账号会被标记为「待改密」(用户列表可见)。该用户登录后只能进 `/change-password`,
改密成功之前所有业务接口返回 `403 password_change_required` —— 管理员知道的密码
不足以占据这个账号,调用也无法被归因到管理者身上。用户自己改完密码后标记自动清除。

「重置密码」会一次断掉三条线:已登录设备(会话)、该用户所有启用中的 API 令牌
(`tokens.status` 置 2,旧 Key 立即返回 `403 token_disabled`)、以及下次登录必须先改密。
重置弹窗会告诉你吊销了几个令牌。

### 客户端可见错误

| 场景 | HTTP | Body code | message |
|---|---|---|---|
| 缺少 Authorization | 401 | `invalid_api_key` | Invalid API key provided. |
| 音色不存在 | 400 | `unknown_voice` | `unknown voice: 'alloy'` |
| 音色被 admin 禁用 | 403 | `voice_disabled` | `voice 'chun' is disabled` |
| 无可用渠道(未配置或全部禁用) | 503 | `no_channel` | no available channel; add one on the channel management page |
| 余额不足 / 已欠费 | 402 | `insufficient_balance` / `balance_negative` | — |

> ⚠️ **必须按 `code` 分支,不要按 HTTP 状态码分支**:`no_channel` 与 `db_not_ready`
> **同为 503** 但语义完全不同。完整错误码总表见
> [docs/STAGE4_PORTAL_BILLING_PLAN.md](docs/STAGE4_PORTAL_BILLING_PLAN.md) §17 / §17.1。

## 重置超级管理员(owner)密码

管理入口只有「账号 + JWT」,**没有任何万能口令**(v0.3.1 起 `admin_key` 已移除)。
owner 忘记密码时,只能**到服务器本机**执行运维子命令直接改库:

```bash
# 1) 看有哪些账号、谁还没设密码
./tts-api list-users --db /data/tts.db

# 2) 重置为指定密码
./tts-api reset-password --user owner --password '你的新密码'

# 3) 或者不传密码:生成 16 位随机口令,只打印这一次
./tts-api reset-password --user owner
```

Docker 部署(容器名按 `docker-compose.yml` 实际值替换):

```bash
docker exec -it tts-api ./tts-api list-users --db /data/tts.db
docker exec -it tts-api ./tts-api reset-password --user owner --password '你的新密码'
```

`--db` 省略时取 `TTS_DB_PATH` 环境变量,再省略则用当前目录的 `tts.db`;
路径不存在会直接报错,不会在错目录里新建一个空库。

**执行后会发生什么**

- 密码哈希直接写入库(`bcrypt`),同时 `token_version + 1`
- 该账号**此前签发的所有 JWT 立即失效**——所有设备上的旧登录态被踢,需要用新密码重新登录
- 不影响其它账号,也不影响业务侧的 `/v1/audio/speech` 令牌

**它为什么比 admin_key 安全**

一次性、必须能登上机器、用完不留常驻凭证;不会被写进脚本、截图或日志长期复用,
也不能绕过"改密即踢会话"这条链路。

> 设置页不再提供任何密码重置或管理凭证的入口——这类操作只存在于本机命令行。

## API 端点

### `POST /v1/audio/speech`

OpenAI 兼容,鉴权 `Authorization: Bearer <OPENAI_TTS_API_KEY>`(若已设)。

请求体:

```json
{
  "model": "tts-1",          // 兼容字段,实际不影响
  "input": "你好,世界",     // 必填,要合成的文本
  "voice": "chun",           // 选填: 装时设的 voice 名称,留空走 default_speaker
  "response_format": "mp3",  // 选填: mp3 / opus / wav / pcm / aac / flac
  "speed": 1.0               // 选填: 0.25 ~ 4.0,实际 0.5 ~ 2.0 生效
}
```

格式映射:

| OpenAI `response_format` | 上游实际 | Content-Type |
|---|---|---|
| `mp3` (默认) | mp3 | `audio/mpeg` |
| `opus` | ogg_opus | `audio/ogg` |
| `wav` | pcm → 本地拼 wav header | `audio/wav` |
| `pcm` | pcm | `audio/pcm` |
| `aac` / `flac` | mp3 (降级) | `audio/mpeg` |

### `GET /healthz`

**无鉴权**。存活探针,**只返回 `200` 与字面量 `ok`,不含任何字段**。

供 K8s `livenessProbe`/`readinessProbe`、Docker `HEALTHCHECK`、负载均衡健康检查使用 ——
这些探针默认不带 `Authorization`,不能指向需要鉴权的 `/health`。

```bash
curl http://localhost:8080/healthz
# ok
```

### `GET /health`(v0.3.0 起需鉴权)

**需管理员会话**(登录态 cookie,或 `Authorization: Bearer <账号登录换来的 JWT>`)。返回完整健康数据:

```json
{
  "status": "ok",                            // ok | not_installed | configuration_error
  "service": "ByteDance TTS to OpenAI API Adapter",
  "version": "v0.3.0",
  "commit": "abc1234",
  "uptime": "3600 seconds",
  "start_time": "2026-10-04T00:00:00Z",
  "memory": { "heap_alloc": 0, "heap_inuse": 0, "goroutines": 0 },
  "config_status": {
    "all_required_vars_set": true,
    "config_error": false,
    "error": "..."                           // 仅在 config_error=true 时出现
  },
  "installed": true,
  "mode": "normal"
}
```

- 正常: HTTP 200, `status: "ok"`
- 未安装: HTTP 200, `status: "not_installed"`
- 配置损坏: HTTP 503, `status: "configuration_error"`, `error` 字段有原因
- 无凭证: HTTP **401**

> v0.3.0 之前本端点是匿名的,会泄漏版本、commit、运行时长、内存与配置错误文本,现已收口。
> 管理面板内使用鉴权版 **`GET /api/admin/health`**(返回同样的数据)。

### `GET /metrics`

**默认不注册**(访问 404)。两种使用方式:

1. **配置 `METRICS_ALLOW_CIDR`**(内网 CIDR 白名单,逗号分隔):
   根路径 `/metrics` 仅对白名单来源开放,**非白名单返回 404**(不是 403,避免确认端点存在)。
   ```bash
   METRICS_ALLOW_CIDR=10.0.0.0/8,172.16.0.0/12
   ```
   ⚠️ Docker 部署请填**容器内网网段**,不要填 `127.0.0.1/32`(那是容器自身回环)。
2. **使用鉴权版 `GET /api/admin/metrics`**,带 `Authorization: Bearer <管理凭证>`。
   Prometheus 侧需配 `authorization: { credentials: <管理凭证> }`。

Prometheus 文本格式。主要指标见 [观测 / Metrics](#观测--metrics)。

### 管理页面与安装页

| 路径 | 说明 | 鉴权 |
|---|---|---|
| `GET /dashboard` | 管理看板 | 需鉴权(浏览器请求返回页面外壳,数据走 API) |
| `GET /dashboard/voices` | 音色管理 | 同上 |
| `GET /dashboard/channels` | 渠道管理 | 同上 |
| `GET /dashboard/users` | 用户管理 | 同上 |
| `GET /dashboard/redemptions` | 充值码管理(批量生成 / 列表 / 复制下载) | 同上 |
| `GET /dashboard/settings` | 全局设置 | 同上 |
| `GET /dashboard/status` | 详细服务状态(健康 + 指标看板) | 同上 |
| `GET /dashboard/login` | 登录页 | **公开**(否则无法登录) |
| `GET /setup` | 引导式安装页 | 无鉴权,装完自动跳转 |
| `GET /admin` 等旧路径 | 301 永久重定向到对应 `/dashboard/*` | — |

> **为什么页面是"需鉴权"却又能直接打开?** 浏览器的 `Accept` 含 `text/html` 时返回页面外壳,
> 由前端根据 `sessionStorage` 里的凭证决定显示登录视图;非 HTML 请求(脚本、抓取工具)
> 无凭证一律 401。页面外壳不含任何数据,数据全部来自鉴权后的 `/api/admin/*` 接口。

## 老用户迁移 (从 v0.1.0 → v0.2.0)

v0.1.0 用 env 配 11 个 `BYTEDANCE_TTS_*` 变量。v0.2.0 起改 WebUI:

| 旧 env | v0.2.0 配置入口 |
|---|---|
| `BYTEDANCE_TTS_API_KEY` | `/dashboard` 设置 → API Key |
| `BYTEDANCE_TTS_RESOURCE_ID` | `/dashboard` 设置 → 默认资源 ID |
| `BYTEDANCE_TTS_SPEAKER` | `/dashboard` 设置 → 默认音色 (填 voice **名字**,不是 speaker ID) |
| `BYTEDANCE_TTS_FORMAT` | `/dashboard` 设置 → 默认格式 |
| `BYTEDANCE_TTS_SAMPLE_RATE` | `/dashboard` 设置 → 采样率 |
| `BYTEDANCE_TTS_BIT_RATE` | `/dashboard` 设置 → MP3 比特率 |
| `BYTEDANCE_TTS_MODEL` | `/dashboard` 设置 → 子模型 |
| `BYTEDANCE_TTS_MODEL_TYPE` | `/dashboard` 设置 → 模型类型 |
| `BYTEDANCE_TTS_EXPLICIT_LANGUAGE` | `/dashboard` 设置 → 显式语言 |
| `BYTEDANCE_TTS_ENABLE_SUBTITLE` | `/dashboard` 设置 → 启用字级时间戳 |
| `BYTEDANCE_TTS_TIMEOUT` | (保留 env 暂未搬 DB) |
| `ALLOWED_ORIGINS` | `/dashboard` → CORS → 跨域白名单 |
| `OPENAI_TTS_API_KEY` | `/dashboard` 设置 → OpenAI 端鉴权 key |

**逐步迁移建议**:

1. 装 v0.2.0,启动时**不**带任何 `BYTEDANCE_TTS_*` env
2. 浏览器 `/setup`, 把原 env 里的值填到对应字段
3. 验证 `/v1/audio/speech` 正常
4. 下次部署可彻底删 env

**临时兼容**: 老 env 仍可作为 DB 缺失时的 fallback(为 0 重启零配置启动保留),但**不推荐生产用**。

## 资源 ID (重要)

V3 API **只允许两个资源 ID**:

| Resource ID | 说明 |
|---|---|
| `seed-tts-2.0` | 豆包语音合成大模型 2.0 (普通 TTS) |
| `seed-icl-2.0` | 豆包声音复刻大模型 2.0 (复刻 2.0) |

`volc.megatts.icl` / `volc.megatts.default` 等是 **1.0 API** 的资源 / 服务品类编码,**不是 v3 API 2.0 的合法资源 ID**。

**两条线路都支持,取决于你填哪个资源 ID**(v3 端点、namespace 完全一样,只是音色池不同):

| 资源 ID | 用哪类音色 | 典型 speaker |
|---|---|---|
| `seed-tts-2.0` | 豆包语音合成大模型 2.0,控制台音色库自带的音色 | `zh_female_*` 之类 |
| `seed-icl-2.0` | 声音复刻大模型 2.0,克隆出来的音色 | `S_G8tEKnaJ1` |

普通音色配 `seed-icl-2.0`、复刻音色配 `seed-tts-2.0`,都会返回 `code=55000000 resource ID is mismatched`。

模型名 `seed-tts-2.0-standard` 只在**复刻线路**下发(复刻音色需要指定子模型);
普通 TTS 请求里不带 `model`,交给上游用默认值 —— 适配器已按资源 ID 自动收敛,不用手动管。

## 观测 / Metrics

Prometheus 文本格式,无鉴权。可直接被 Prometheus 抓取或浏览器查看。

主要指标:

| 指标 | 类型 | 标签 | 说明 |
|---|---|---|---|
| `tts_request_total` | counter | status, format, speaker, model | /v1/audio/speech 请求数 |
| `tts_request_duration_seconds` | histogram | status, format | 端到端延迟 |
| `tts_upstream_total` | counter | status, format, model, speaker | 上游调用数 |
| `tts_upstream_duration_seconds` | histogram | status, format | 上游调用耗时 |
| `tts_upstream_first_byte_seconds` | histogram | format | TTFB |
| `tts_upstream_chunks_total` | counter | format | 收到的音频 chunk 数 |
| `tts_upstream_audio_bytes_total` | counter | format | 实际返回字节数 |
| `tts_upstream_errors_total` | counter | code | 上游错误 (聚合到 transport/client/server/upstream) |
| `tts_usage_text_words_total` | counter | model | 上游计费字符数 |
| `tts_concurrency_active` | gauge |  | 当前在飞请求数 |
| `tts_concurrency_rejected_total` | counter |  | 并发上限拒绝数 |
| `tts_ratelimit_rejected_total` | counter |  | 速率限制拒绝数 |
| `tts_auth_failed_total` | counter |  | API Key 鉴权失败数 |
| `tts_config_load_failures_total` | counter | mode | TTS 启动配置加载失败数 (告警用) |

**注意**: `speaker` 标签是 `sha1(speaker)[:8]` 哈希值,不是明文,保护火山复刻音色 ID 隐私。

### 告警示例

```yaml
- alert: TTSConfigLoadFailure
  expr: rate(tts_config_load_failures_total{mode="normal"}[5m]) > 0
  for: 1m
  labels: { severity: critical }
  annotations:
    summary: TTS service cannot start due to invalid config
```

## 公网部署安全清单

### 凭据落盘与文件权限(STAGE6)

> **上游 API Key 在 SQLite 里是明文**(`channels.credentials_json` 列)。
> 这是**有意为之**的取舍:渠道凭据需要在管理端**回显**(`GET` 时打码显示 `***`,
> 但编辑时要能保留原值),而且本项目只面向私有部署。
>
> 但"磁盘可读 = 拿到所有上游账号"这件事必须被正视:

```bash
# 1) 数据库文件权限收紧到仅属主可读写
chmod 600 /path/to/tts.db
chmod 600 /path/to/tts.db-wal /path/to/tts.db-shm 2>/dev/null

# 2) 备份文件同样要收紧(备份往往比原库更松)
chmod 600 /path/to/backup/*.db

# 3) 容器部署:用 volume 挂载到独立目录,不要把 db 目录挂到宿主机公共路径
```

**配套建议**:
- 宿主机上跑服务的**用户**应当是专用低权限用户(不要用 root);
- 定期轮换上游 API Key(渠道管理页改完即生效);
- 管理入口没有长期万能凭证,数据库文件里只有账号的 `password_hash` 和 JWT secret,
  但这两者泄露同样等于丢管理权,按同样的标准保护 `tts.db` 与 `jwt_secret`。

### 内网出站防护(STAGE6)

渠道的 `base_url`(用于 OpenAI 兼容上游 / 自建上游)会**由服务器主动发起 HTTP 请求**。
为防止把服务器当成 SSRF 跳板访问内网,已内置校验:

- scheme 只允许 `http` / `https`;
- 拒绝回环、私有网段、链路本地(含云元数据 `169.254.169.254`)、组播、保留地址;
- 域名会**解析 DNS 后再判定**(挡住"域名指向内网"的情况)。

> ⚠️ 已知局限:DNS rebinding 的时间窗(校验时解析一次、请求时又解析一次,
> 中间 DNS 可能变化)未做防护 —— 彻底解决需要把校验时的 IP 钉进连接。
> 对本项目的威胁模型(私有部署 + 管理员配渠道)而言,现有防护已挡住绝大多数场景。

### 认证接口的限流

`/api/auth/*`、`/api/admin/*`、`/api/me/*` 都有**每 IP 限流**;
登录失败另有**账号维度 + IP 维度**双重锁定:

- 同一账号连续 5 次失败 → 该账号锁 15 分钟;
- 同一 IP 累计 20 次失败(不论打哪个账号)→ 该 IP 锁 15 分钟。

> ⚠️ **同机反代部署时务必设置 `TRUSTED_PROXY_HOPS`**(可信反代跳数),
> 否则所有用户的限流会共用"反代 IP"这一个桶,一个用户输错就可能把全站锁住。

### 公网直接暴露时的鉴权

公网直接暴露 (`:8080` 可被互联网任意访问) 时,**至少满足以下两条之一**:

1. **前置反代承担鉴权** (nginx / caddy / Cloudflare Access)
   - 反代层做 basic auth / mTLS / Cloudflare Access 等任一方案
   - 反代**仅**把鉴权后的请求转发到 `:8080`

> ⚠️ v0.3.0~STAGE4 的 `OPENAI_TTS_API_KEY` **已于 STAGE5 退役** ——
> 业务凭证现在只来自用户自建的令牌(`tokens` 表),没有"全局 key"这回事。
> 也就是说:**公网暴露时必须靠反代鉴权 + 用户令牌**,没有第二条免鉴权通路。

### STAGE4(自助门户 + 计费)新增的三条必做项

> 这一版引入了 WebUI 账号体系与钱包计费,以下三条**不是可选项**。

1. **首次部署必须先给 `default` 账号设密**。
   全新安装时 `default` 账号**没有密码**,此时它会处于"待设密"状态:
   登录只会返回 `need_setup_password`,**不会签发任何凭证**(这是刻意的安全设计)。
   请从**服务器本机**执行:
   ```bash
   curl -X POST http://127.0.0.1:8080/api/auth/setup-password \
        -H 'Content-Type: application/json' \
        -d '{"name":"default","password":"<强密码>"}'
   ```
   远程场景没有第二条通道了(v0.3.1 移除了 `admin_key`),
   请在服务器本机执行 `tts-api reset-password --user default` 直接改库并踢掉旧会话。
   设密前,系统会自动把「自由注册」关闭并打 WARN 日志 —— 这是防止
   "空密码管理员 + 开放注册"这一攻击面组合。
   ⚠️ 注意:本机判定 = **socket 对端是回环** 且 **请求里没有任何转发头**
   (`X-Forwarded-For` / `X-Real-IP` / `Forwarded` / `CF-Connecting-IP` …)。
   同机反代(nginx/caddy/cloudflared 与 tts-api 在同一台机器)会带上转发头,
   因此公网经反代打进来一律 403,不会被误判成本机。

2. **注册默认是关闭的**,需管理员显式开启。
   `/dashboard/settings` → 「允许自由注册」(或 `PUT /api/admin/settings {"allow_register":true}`)。
   可同时设置「注册赠送额度」`init_balance`(默认 0)。

3. **从 3b 升级时必须先给存量用户充值**。
   计费的扣费源已从 `tokens.remain_quota` 迁到 **`users.balance`**,而 3b 时代
   从未有过"充值"概念 ⇒ 存量用户的 `balance` 从 0 起步,**其旧 token 调用会直接 402**。
   升级后请先逐个充值(管理后台用户列表的「充值」按钮,或
   `POST /api/admin/users/{id}/charge {"delta":N}`)再放流量。
   另外:`users.balance` 允许被"结算补扣"扣成**负数**,负数即**欠费停服**,
   直到充值使余额恢复(`balance >= 本次预扣额`)才自动放行;
   **欠费状态下用户仍可登录门户并兑换充值码自救**。

### v0.3.0 起各端点的暴露面

v0.3.0 已把健康与指标端点收口,**默认不再有匿名可读的监控端点**:

| 端点 | 默认状态 | 说明 |
|---|---|---|
| `/healthz` | **匿名可读** | 只回 `200 ok`,**不含任何字段**,专供探针 |
| `/health` | 需鉴权 | 完整健康数据 |
| `/metrics`(根路径) | **默认 404** | 需 `METRICS_ALLOW_CIDR` 才注册 |
| `/dashboard/*` | 需鉴权 | 管理面板(HTML 请求返回外壳,数据走 API) |
| `/api/admin/*` | 需鉴权 | 管理 API(含 `/api/admin/health`、`/api/admin/metrics`) |
| `/api/public/*` | 无鉴权 | 预留空壳,当前无业务 |

因此反代**只需**确保业务与管理接口不被匿名滥用;监控端点已由应用自身把关:

```nginx
# 若未配 METRICS_ALLOW_CIDR,根路径 /metrics 本就 404,无需额外规则。
# 若希望 Prometheus 走根路径,建议在应用侧配 METRICS_ALLOW_CIDR,而不是在反代做白名单。
location /dashboard { auth_basic "admin"; auth_basic_user_file /etc/nginx/.htpasswd; }
```

> ⚠️ **探针必须指向 `/healthz`**。K8s `livenessProbe`/`readinessProbe`、Docker `HEALTHCHECK`
> 默认不带 `Authorization`,若仍指向 `/health` 会一律 401,导致 Pod 反复重启 / 容器被判不健康。

## 部署

### Docker

```bash
# 一般不需要业务 env:安装直接在 /setup 页面完成,业务配置走 WebUI
docker compose up -d
```

`docker-compose.yml` 已配 named volume `tts-api-data` 挂载到容器 `/data`,DB 与 lock 文件持久化,容器重启不丢配置。
其 `healthcheck` 已使用 `/healthz`。

### Linux Systemd

只需要 `PORT` / `TTS_DB_PATH` 这类引导变量;`TTS_ADMIN_KEY` 已退役,不要再用。

## 架构

| 包 | 职责 |
|---|---|
| `main.go` | 启动入口,模式检测 (setup/normal),fail-fast |
| `installer/` | 启动期模式检测,DB 自愈回退 |
| `setting/` | 全局配置 (TTSOptions / Auth / CORS) + 启动汇总 |
| `store/` | SQLite 数据访问 (settings / voices) + 自愈 |
| `controller/` | /v1/audio/speech、/healthz、/health、/setup、/dashboard、/api/setup、/api/admin/* |
| `middleware/` | SecurityHeaders, CORS, 鉴权, 限流, 并发, 日志, 客户端 IP 提取, install 模式守卫 |
| `router/` | 路由注册 |
| `adapter/volcano/` | 火山 v3 HTTP Chunked 客户端 |
| `telemetry/` | Counter / Gauge / Histogram + Prometheus 文本导出 |
| `metrics/` | TTS 业务指标注册 |
| `cmd/dumpdb/` | ops 工具: dump tts.db |
| `dto/` | 请求/响应类型 |
| `common/` | 常量 + 调试日志 |

## 常见问题

### 1. `code=55000000 resource ID is mismatched`

资源 / 音色不匹配。修复:
1. 火山控制台 → 语音技术 → 你的应用 → 资源管理
2. 用控制台在线体验/调试同一对 `BYTEDANCE_TTS_RESOURCE_ID` + 音色
3. 控制台能合成的组合才是正确的
4. v3 API 只有 `seed-tts-2.0`(普通) 与 `seed-icl-2.0`(复刻) 两个合法值,不要填 `volc.megatts.icl`
5. 复刻音色 (speaker `S_` 开头) 用 `seed-icl-2.0`,普通音色用 `seed-tts-2.0`;确认对应 Resource ID 已开通

### 2. `code=45000030 requested resource not granted`

账号未开通该资源。控制台 → 资源管理 → 申请开通。

### 3. 资源 ID 该填什么

看你的音色从哪来:

- 控制台音色库自带(普通 TTS) → `seed-tts-2.0`
- 声音复刻接口克隆的(Speaker 是 `S_` 开头) → `seed-icl-2.0`

`volc.megatts.icl` 是 1.0 服务品类编码,v3 用不了。

### 4. WAV 格式音频播放异常

流式场景下火山 API 的 wav 格式每个 chunk 都返回完整 wav header,拼接后损坏。本项目已自动处理:选择 wav 输出时,内部用 pcm 格式请求 API,本地拼装标准 wav header。如仍有问题,改用 `mp3`。

### 5. PowerShell 下 `curl` 解释错

PowerShell 里 `curl` 是 `Invoke-WebRequest` 的别名。**必须写 `curl.exe`**:

```powershell
curl.exe -X POST "http://localhost:8080/v1/audio/speech" -H "Content-Type: application/json" --data-binary "@body.json"
```

JSON 用单引号包,或写到文件用 `--data-binary "@file.json"`。

### 6. 修改端口

```bash
PORT=8081 ./tts-api
```

或 `.env` 里改 `PORT=8081`。

## 技术支持

如有问题,请检查:
1. 服务启动后日志第一段 "环境配置汇总" — 火山必填项是否全 ✓
2. `/healthz` 返回 `ok`(存活);详细状态用鉴权接口 `/api/admin/health`,应返回 `status: "ok"` 且 `config_error: false`
3. `/dashboard` → 设置 tab 检查 API Key / 默认资源 ID / 默认音色
4. `/dashboard` → 音色 tab 检查 voice 是否启用
5. 火山控制台 → 在线体验同一对 resource + speaker 能合成
6. 客户端请求 URL 是否以 https:// 开头 (公网)
7. `/dashboard` → 设置 → CORS 检查白名单含前端完整 origin

## 许可证

本项目采用非商业用途许可协议。详细条款请参阅 [LICENSE](LICENSE) 文件。
