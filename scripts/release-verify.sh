#!/usr/bin/env bash
# ============================================================================
# release-verify.sh —— 发版前本地验收脚本
#
# 用途:在**打 tag 之前**把镜像/二进制验证完,避免出现"打完 tag 发现有 bug
#       → 重打 tag"的情况(重打 tag 会让同一个版本号下堆积多份不同代码的镜像)。
#
# 用法:
#   ./scripts/release-verify.sh              # 完整验收
#   ./scripts/release-verify.sh --quick      # 跳过端到端冒烟,只跑静态检查
#   ./scripts/release-verify.sh --skip-e2e   # 同上
#
# 退出码:0 = 全部通过;非 0 = 有失败项(发版前请勿打 tag)
#
# 依赖:go / curl / (可选)docker
# ============================================================================
set -uo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

# ---- 配置 ----
PORT="${VERIFY_PORT:-18999}"
WORKDIR="${VERIFY_WORKDIR:-$(mktemp -d)}"
DB_PATH="$WORKDIR/tts.db"
JWT_PATH="$WORKDIR/jwt_secret"
BIN="$WORKDIR/tts-api"
LOG="$WORKDIR/server.log"
BASE="http://127.0.0.1:$PORT"

SKIP_E2E=0
for arg in "$@"; do
  case "$arg" in
    --quick|--skip-e2e) SKIP_E2E=1 ;;
    *) echo "未知参数: $arg" >&2; exit 2 ;;
  esac
done

PASS=0; FAIL=0; SKIP=0
ok()   { PASS=$((PASS+1)); printf '  \033[32m[PASS]\033[0m %s\n' "$1"; }
bad()  { FAIL=$((FAIL+1)); printf '  \033[31m[FAIL]\033[0m %s\n     %s\n' "$1" "${2:-}"; }
skip() { SKIP=$((SKIP+1)); printf '  \033[33m[SKIP]\033[0m %s\n' "$1"; }
sec()  { printf '\n\033[1m== %s ==\033[0m\n' "$1"; }

cleanup() {
  if [ -n "${SERVER_PID:-}" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
  if [ "${KEEP_WORKDIR:-0}" != "1" ]; then rm -rf "$WORKDIR"; fi
}
trap cleanup EXIT

# ---- HTTP helper ----
# 用 curl 而不是解析 JSON 库:避免依赖 python/jq。
# 返回 "<http_code>\n<body>"
http() {
  local method="$1" path="$2" body="${3:-}" token="${4:-}"
  local args=(-sS -o "$WORKDIR/resp.body" -w '%{http_code}' -X "$method" "$BASE$path")
  [ -n "$token" ] && args+=(-H "Authorization: Bearer $token")
  if [ -n "$body" ]; then
    args+=(-H 'Content-Type: application/json' --data-binary "$body")
  fi
  local code
  code="$(curl "${args[@]}" 2>/dev/null || echo 000)"
  printf '%s\n' "$code"
}

body() { cat "$WORKDIR/resp.body" 2>/dev/null; }

# ============================================================================
sec "0. 环境"
# ============================================================================
command -v go >/dev/null 2>&1 || { echo "需要 go"; exit 2; }
echo "  go: $(go version)"
echo "  工作目录: $WORKDIR"

# ============================================================================
sec "1. 静态检查(build / vet / gofmt)"
# ============================================================================
if go build ./... 2>"$WORKDIR/build.err"; then
  ok "go build ./..."
else
  bad "go build ./..." "$(head -5 "$WORKDIR/build.err")"
fi

if go vet ./... 2>"$WORKDIR/vet.err"; then
  ok "go vet ./..."
else
  bad "go vet ./..." "$(head -5 "$WORKDIR/vet.err")"
fi

# gofmt 判定。
#
# ⚠️ 跨平台陷阱:Windows 工作区是 CRLF,`gofmt -l` 会把**每个**文件都报出来
# (CRLF 本身不是格式问题),但 CI(Linux checkout = LF)不会。
# 所以这里不能直接用 `gofmt -l .` 的原始输出,必须**先把 CRLF 视作 LF**再判。
#
# 做法:逐个文件把 CRLF 换成 LF 写到临时文件,再跑 gofmt -l。
# 代价是慢一点(几十个文件),但判定结果与 CI 完全一致。
UNFORMATTED=""
while IFS= read -r f; do
  [ -f "$f" ] || continue
  tmpf="$WORKDIR/gofmtchk.go"
  tr -d '\r' < "$f" > "$tmpf" 2>/dev/null || continue
  if [ -n "$(gofmt -l "$tmpf" 2>/dev/null)" ]; then
    UNFORMATTED="$UNFORMATTED$f"$'\n'
  fi
done < <(find . -name '*.go' -not -path './vendor/*' -not -name '*_test.go' 2>/dev/null)

if [ -z "$UNFORMATTED" ]; then
  ok "gofmt 零容忍(CRLF 归一后判定,与 CI 一致)"
else
  bad "gofmt 未格式化" "$(echo "$UNFORMATTED" | head -10 | tr '\n' ' ')"
fi

# ============================================================================
sec "2. 单元测试"
# ============================================================================
if go test ./... -count=1 >"$WORKDIR/test.log" 2>&1; then
  # 用 -v 跑一次拿到用例数(非 -v 模式没有 "--- PASS" 行)
  NPASS="$(go test ./... -count=1 -v 2>/dev/null | grep -c '^--- PASS' || true)"
  ok "go test ./... (${NPASS} 个用例)"
else
  bad "go test ./..." "$(tail -10 "$WORKDIR/test.log")"
fi

# ============================================================================
sec "3. 版本号注入(模拟 CI 的 ldflags)"
# ============================================================================
# 这是本次发版的核心检查点:确认"版本号能正确注入二进制"。
DESCRIBE="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
echo "  git describe = $DESCRIBE"
echo "  git commit   = $COMMIT"

# ⚠️ 关键检查:当前 commit 上有没有 tag 指向它。
# 没有的话(带 -g<hash> 或 -dirty),说明这个 commit **不能**被打 tag ——
# 现在打 tag 之后若再重打,就会重现"同一版本号多份镜像"的问题。
#
# 这里**只提示不失败**:日常开发中 develop 上本来就没有 tag 指向当前 commit。
# 是否"可以打 tag"是**发版决策**,由 §6 在最后统一判定。
case "$DESCRIBE" in
  *-g[0-9a-f]*|*-dirty)
    echo "  ℹ️  当前 commit 尚未被 tag 指向(describe='$DESCRIBE')"
    echo "     日常开发正常;发版时需先打 tag 再重跑本脚本(见 §6)"
    ;;
  *)
    echo "  ✓ 当前 commit 已被 tag 指向($DESCRIBE)"
    ;;
esac

go build -ldflags "-X github.com/volcano-tts/tts-api/version.Version=${DESCRIBE} -X github.com/volcano-tts/tts-api/version.Commit=${COMMIT}" \
  -o "$BIN" . 2>"$WORKDIR/ld.err" \
  && ok "带 ldflags 构建成功" \
  || bad "带 ldflags 构建失败" "$(head -5 "$WORKDIR/ld.err")"

if [ -f "$BIN" ]; then
  if strings "$BIN" 2>/dev/null | grep -qF "$DESCRIBE" || grep -qaF "$DESCRIBE" "$BIN"; then
    ok "二进制内含版本串 $DESCRIBE"
  else
    bad "二进制内找不到版本串" "期望包含: $DESCRIBE"
  fi
fi

# ============================================================================
sec "4. 端到端冒烟"
# ============================================================================
if [ "$SKIP_E2E" = "1" ]; then
  skip "端到端冒烟(--skip-e2e)"
else
  TTS_DB_PATH="$DB_PATH" PORT="$PORT" TTS_JWT_SECRET_PATH="$JWT_PATH" \
    "$BIN" >"$LOG" 2>&1 &
  SERVER_PID=$!

  # 等启动
  READY=0
  for _ in $(seq 1 40); do
    sleep 0.3
    if curl -sS -o /dev/null "$BASE/healthz" 2>/dev/null; then READY=1; break; fi
  done
  if [ "$READY" = "1" ]; then
    ok "服务启动(/healthz 可达)"
  else
    bad "服务启动失败" "$(tail -10 "$LOG")"
  fi

  if [ "$READY" = "1" ]; then
    # --- setup 建超管(v0.3.1 起安装不再需要 token,请求体只收 admin)---
    CODE="$(http POST /api/setup '{"admin":{"name":"boss","password":"verify123456"}}')"
    if [ "$CODE" = "200" ]; then ok "setup 建超管(无安装令牌)"; else bad "setup 失败" "code=$CODE body=$(body)"; fi

    # --- 装完 /setup 必须关停(重放安装 = 抢注)---
    CODE="$(http POST /api/setup '{"admin":{"name":"boss2","password":"verify123456"}}')"
    if [ "$CODE" = "404" ]; then ok "装完 /api/setup 返回 404"; else bad "装完 /api/setup 仍可访问" "code=$CODE"; fi

    # --- 登录 ---
    CODE="$(http POST /api/auth/login '{"name":"boss","password":"verify123456"}')"
    JWT="$(body | sed -n 's/.*"token":"\([^"]*\)".*/\1/p')"
    if [ "$CODE" = "200" ] && [ -n "$JWT" ]; then ok "超管登录"; else bad "登录失败" "code=$CODE body=$(body)"; fi

    # --- /health 必须是 200(STAGE5 遗留 bug 的回归点)---
    CODE="$(http GET /api/admin/health "" "$JWT")"
    if [ "$CODE" = "200" ]; then ok "/health 返回 200"; else bad "/health 非 200" "code=$CODE body=$(body)"; fi

    # --- overview 必须带版本号 ---
    CODE="$(http GET /api/admin/overview "" "$JWT")"
    if [ "$CODE" = "200" ] && body | grep -qF "$DESCRIBE"; then
      ok "/api/admin/overview 返回版本号 $DESCRIBE"
    else
      bad "overview 版本号不对" "code=$CODE body=$(body | head -c 200)"
    fi

    # --- providers ---
    CODE="$(http GET /api/admin/providers "" "$JWT")"
    if [ "$CODE" = "200" ] && body | grep -q 'openai'; then
      ok "/api/admin/providers 含 openai"
    else
      bad "providers 异常" "code=$CODE body=$(body)"
    fi

    # --- 业务令牌 ---
    CODE="$(http POST /api/me/tokens '{"name":"verify"}' "$JWT")"
    BIZKEY="$(body | sed -n 's/.*"key":"\([^"]*\)".*/\1/p')"
    if [ "$CODE" = "201" ] && [ -n "$BIZKEY" ]; then ok "创建业务令牌"; else bad "建令牌失败" "code=$CODE body=$(body)"; fi

    # --- 无 model → 400 model_required ---
    # ⚠️ 必须在**建渠道之后**才测:STAGE6 的判定顺序是
    #    no_channel(503) → model_required(400),零渠道时先报 503。
    #    这里先建渠道(见下),再回来测这两条。
    # --- 未知 model → 400 unknown_model ---(同上,建渠道之后测)

    # --- 建渠道 + 同名音色跨渠道 ---
    CODE="$(http POST /api/admin/channels '{"name":"verify-volcano","provider":"volcano","credentials":{"api_key":"fake"}}' "$JWT")"
    CH1="$(body | sed -n 's/.*"id":\([0-9]*\).*/\1/p')"
    CODE="$(http POST /api/admin/channels '{"name":"verify-openai","provider":"openai","credentials":{"api_key":"fake"}}' "$JWT")"
    CH2="$(body | sed -n 's/.*"id":\([0-9]*\).*/\1/p')"
    if [ -n "$CH1" ] && [ -n "$CH2" ]; then ok "建两个渠道"; else bad "建渠道失败" "body=$(body)"; fi

    CODE="$(http POST /api/voices "{\"channel_id\":$CH1,\"name\":\"alloy\",\"speaker\":\"a1\"}" "$JWT")"
    [ "$CODE" = "201" ] && ok "渠道1 建音色 alloy" || bad "渠道1 建音色失败" "code=$CODE body=$(body)"

    CODE="$(http POST /api/voices "{\"channel_id\":$CH2,\"name\":\"alloy\",\"speaker\":\"a2\"}" "$JWT")"
    if [ "$CODE" = "201" ]; then
      ok "同名音色跨渠道共存(STAGE6 核心目标)"
    else
      bad "同名跨渠道失败" "code=$CODE body=$(body)"
    fi

    CODE="$(http POST /api/voices "{\"channel_id\":$CH1,\"name\":\"alloy\",\"speaker\":\"a3\"}" "$JWT")"
    if [ "$CODE" = "409" ] && body | grep -q 'voice_duplicate'; then
      ok "同渠道同名 → 409 voice_duplicate"
    else
      bad "同渠道重名判定不对" "code=$CODE body=$(body)"
    fi

    # --- 有渠道后再测 model 相关错误码(零渠道时先报 503 no_channel)---
    CODE="$(http POST /v1/audio/speech '{"input":"hi"}' "$BIZKEY")"
    if [ "$CODE" = "400" ] && body | grep -q 'model_required'; then
      ok "无 model → 400 model_required"
    else
      bad "无 model 判定不对" "code=$CODE body=$(body)"
    fi

    CODE="$(http POST /v1/audio/speech '{"input":"hi","model":"no-such-model"}' "$BIZKEY")"
    if [ "$CODE" = "400" ] && body | grep -q 'unknown_model'; then
      ok "未知 model → 400 unknown_model"
    else
      bad "未知 model 判定不对" "code=$CODE body=$(body)"
    fi

    # --- 渠道内无该 voice → 400 unknown_voice ---
    CODE="$(http POST /v1/audio/speech '{"input":"hi","model":"verify-volcano","voice":"no-such-voice"}' "$BIZKEY")"
    if [ "$CODE" = "400" ] && body | grep -q 'unknown_voice'; then
      ok "渠道内无该 voice → 400 unknown_voice"
    else
      bad "unknown_voice 判定不对" "code=$CODE body=$(body)"
    fi

    # --- 非法 base_url(SSRF 防护)→ 400 ---
    CODE="$(http POST /api/admin/channels '{"name":"verify-ssrf","provider":"openai","credentials":{"api_key":"k","scope":{"base_url":"http://169.254.169.254/latest"}}}' "$JWT")"
    if [ "$CODE" = "400" ]; then
      ok "SSRF base_url 被拒(云元数据地址)"
    else
      bad "SSRF 防护未生效" "code=$CODE body=$(body)"
    fi

    # --- 删渠道应级联删音色 ---
    #
    # ⚠️ bash 优先级坑:`! body | grep -q X` 会被解析成 `(! body) | grep -q X`,
    #    而**不是** `! (body | grep -q X)` —— 断言会整个反过来。
    #    所以这里必须先把结果存进变量,再判断。
    CODE="$(http DELETE "/api/admin/channels/$CH1" "" "$JWT")"
    http GET /api/voices "" "$JWT" >/dev/null
    VOICES_BODY="$(body)"
    if [ "$CODE" = "200" ] || [ "$CODE" = "204" ]; then
      if echo "$VOICES_BODY" | grep -q "\"channel_id\":$CH1"; then
        bad "级联删除未生效" "渠道 $CH1 已删,但其音色仍在:$VOICES_BODY"
      else
        ok "删渠道级联删音色"
      fi
    else
      bad "删渠道失败" "code=$CODE body=$VOICES_BODY"
    fi

    # --- 重启后仍正常(normal 模式不死锁)---
    kill "$SERVER_PID" 2>/dev/null; wait "$SERVER_PID" 2>/dev/null
    TTS_DB_PATH="$DB_PATH" PORT="$PORT" TTS_JWT_SECRET_PATH="$JWT_PATH" \
      "$BIN" >>"$LOG" 2>&1 &
    SERVER_PID=$!
    READY=0
    for _ in $(seq 1 40); do
      sleep 0.3
      if curl -sS -o /dev/null "$BASE/healthz" 2>/dev/null; then READY=1; break; fi
    done
    if [ "$READY" = "1" ]; then
      ok "重启后正常启动(H1 死锁回归点)"
      CODE="$(http GET /api/admin/health "" "$JWT")"
      [ "$CODE" = "200" ] && ok "重启后 /health 仍 200" || bad "重启后 /health 非 200" "code=$CODE"
    else
      bad "重启后起不来" "$(tail -15 "$LOG")"
    fi
  fi
fi

# ============================================================================
sec "5. Docker 镜像(可选)"
# ============================================================================
if ! command -v docker >/dev/null 2>&1; then
  skip "Docker 未安装"
elif ! docker info >/dev/null 2>&1; then
  skip "Docker daemon 未运行"
else
  echo "  用与 CI 相同的参数构建,验证版本号注入..."
  if docker build \
      --build-arg "VERSION=$DESCRIBE" \
      --build-arg "COMMIT=$COMMIT" \
      -t "ttshub:verify" . >"$WORKDIR/docker.log" 2>&1; then
    ok "docker build 成功"
    OUT="$(docker run --rm --entrypoint sh ttshub:verify -c './tts-api --version 2>/dev/null || strings ./tts-api | grep -m1 "$DESCRIBE"' 2>/dev/null || true)"
    if echo "$OUT" | grep -qF "$DESCRIBE"; then
      ok "镜像内版本号正确($DESCRIBE)"
    else
      bad "镜像内版本号不对" "期望含 $DESCRIBE;输出: $(echo "$OUT" | head -c 200)"
    fi
    # 检查 label
    LABELS="$(docker image inspect ttshub:verify --format '{{index .Config.Labels "org.opencontainers.image.version"}}' 2>/dev/null || true)"
    if [ "$LABELS" = "$DESCRIBE" ]; then
      ok "镜像 label 版本号一致"
    else
      bad "镜像 label 不一致" "label=$LABELS 期望=$DESCRIBE"
    fi
  else
    bad "docker build 失败" "$(tail -10 "$WORKDIR/docker.log")"
  fi
fi

# ============================================================================
sec "6. 发版前置检查(能否打 tag)"
# ============================================================================
case "$DESCRIBE" in
  *-g[0-9a-f]*|*-dirty)
    if [ "${VERIFY_ALLOW_UNTAGGED:-0}" = "1" ]; then
      skip "当前 commit 未打 tag(VERIFY_ALLOW_UNTAGGED=1 已允许)"
    else
      bad "当前 commit 未打 tag" "$DESCRIBE —— 打 tag 后重跑本脚本即可验证 tag 指向的代码"
    fi
    ;;
  *)
    ok "当前 commit 已被 tag 指向 —— 可以发版"
    ;;
esac

# 检查:工作区是否干净(有未提交改动时打的 tag 不含这些改动)
if [ -n "$(git status --porcelain 2>/dev/null | grep -v '^?? ' || true)" ]; then
  bad "工作区有未提交改动" "$(git status --porcelain | head -5 | tr '\n' ' ')"
else
  ok "工作区干净(已跟踪文件无未提交改动)"
fi

# 提醒:tag 是否已存在于远端(重打 tag 是历史上出问题的地方)
if [ -n "${VERIFY_TAG:-}" ]; then
  if git rev-parse "$VERIFY_TAG" >/dev/null 2>&1; then
    bad "tag $VERIFY_TAG 已存在" "请用**新**的递增版本号,不要重打同名 tag(重打会让同一版本号堆积多份镜像)"
  else
    ok "tag $VERIFY_TAG 不存在,可以打"
  fi
fi

# ============================================================================
printf '\n\033[1m== 结果 ==\033[0m\n'
printf '  通过 %d  失败 %d  跳过 %d\n' "$PASS" "$FAIL" "$SKIP"
if [ "$FAIL" -gt 0 ]; then
  printf '\n\033[31m验收未通过 —— 请勿打 tag。\033[0m\n'
  exit 1
fi
printf '\n\033[32m验收全部通过。\033[0m\n'
if echo "$DESCRIBE" | grep -qE '\-g[0-9a-f]|\-dirty'; then
  printf '  当前 commit 还没打 tag。发版流程:\n'
  printf '    1. git tag -a v<版本> -m "说明"\n'
  printf '    2. git push origin v<版本>\n'
  printf '    3. 重跑本脚本(VERIFY_TAG=v<版本>)确认 tag 指向的代码全绿\n'
else
  printf '  可以发版了。\n'
fi
printf '  ⚠️ 打 tag 后**不要重打** —— 重打会让同一版本号下堆积多份不同代码的镜像。\n'
