/* admin 共享脚本 — 多个 admin-* 页面共用
   加载方式: <script src="/dashboard/admin-shell.js"></script>
   暴露到 window.admin: { http, getKey, setKey, clearKey, toast, dismissToast, mountShell,
                           login, formatUptime, shortPath, formatBytes, formatStart, escapeHTML, icon }
   用法:
     const { http, toast, mountShell } = window.admin;
     const { apiKey, overview } = mountShell({ activeNav: 'voices' });

   契约注意(勿动):
     - axios 实例 baseURL='/api' + withCredentials(cookie 会话) + 响应 401 清会话
     - 会话凭证是服务端下发的 HttpOnly cookie 'ttshub_session',
       JS 只能看到 'ttshub_sess=1' 这个在线标记
     - window.admin 上原有方法名与行为
     - login() 走 GET /me 验证
   视觉改造:TTSHub 悬浮侧栏 / 移动端底部导航 / toast 视觉；icon() 为新增辅助(只增不减)。
*/
(function () {
    // === 会话态:凭证在 HttpOnly cookie 里,JS 只读一个"是否在线"标记 ===
    // 历史包袱说明:0.3.x 之前把 JWT 放 sessionStorage。sessionStorage 按标签页隔离,
    // 门户/后台被新标签或应用内浏览器打开时读不到 → 表现为"每跳一个页面就要重新登录"。
    // 现在凭证由服务端写入 HttpOnly cookie,导航时浏览器自动携带,JS 既不需要也不该碰它。
    // ttshub_sess 是不含秘密的在线标记,只用于首帧判断;真伪由服务端对 ttshub_session 验签。
    const PRESENCE_COOKIE = 'ttshub_sess';
    const hasSession = () => document.cookie.split(';').some(s => s.trim() === PRESENCE_COOKIE + '=1');
    const getKey = () => (hasSession() ? 'cookie' : '');
    // 保留旧接口形状(各页面仍调用),但不再把凭证写进任何 JS 存储。
    const setKey = () => {};
    const clearKey = () => {
        // 服务端清 cookie 才算真登出;失败也不能卡住 UI 跳转。
        try {
            fetch('/api/auth/logout', { method: 'POST', credentials: 'include' }).catch(() => {});
        } catch (e) {}
    };

    // postLogout 用表单提交做整页导航,而不是 fetch + location.href。
    //
    // 区别是致命的:fetch 是异步的,紧接着的导航会取消还没完成的请求 ——
    // 本机 localhost 请求早发出去了所以看着没问题,经隧道/移动网络就变成
    // "点了登出,服务端没收到 POST,cookie 还在,人仍处于登录态"。
    // 表单 submit 本身就是导航,请求由浏览器保证送达。
    const postLogout = (next) => {
        const f = document.createElement('form');
        f.method = 'post';
        f.action = '/api/auth/logout?next=' + encodeURIComponent(next || '/dashboard/login');
        document.body.appendChild(f);
        f.submit();
    };

    // === HTTP client(401 自动清会话,业务层 redirect 到登录)===  [契约:勿动]
    // withCredentials:让 cookie 随 /api/* 一起发;不再注入 Authorization 头。
    const http = axios.create({ baseURL: '/api', withCredentials: true });
    // 有些 401 是业务语义而不是会话失效(典型:改密的「原密码不正确」)。
    // 这类请求期间临时屏蔽 401 的统一登出处理,否则用户打错一次旧密码就被踢。
    let suppress401 = 0;
    const beginCredProtect = () => {
        suppress401++;
        return () => { suppress401 = Math.max(0, suppress401 - 1); };
    };
    http.interceptors.response.use(r => r, err => {
        // 403 password_change_required:当前密码是管理员代设的,服务端只放行改密。
        // 任何页面拉到这个 code 都直接送去改密页,不给"页面空着但不知道为啥"的体验。
        if (err.response && err.response.status === 403 &&
            err.response.data && err.response.data.error &&
            err.response.data.error.code === 'password_change_required') {
            if (location.pathname !== '/change-password') location.replace('/change-password');
            return Promise.reject(err);
        }
        if (err.response && err.response.status === 401 && suppress401 === 0) {
            clearKey();
            // 会话失效(JWT 过期/被吊销)统一回登录页,避免页面停在"加载失败"状态。
            // 登录页自身的 401(密码错误)不跳转,由表单处理。
            const p = location.pathname;
            const onLoginPage = p === '/login' || p === '/dashboard/login';
            // 门户 / 注册页有自己的 401 处置(X23:门户跳 /login),不在这里抢跳
            const onPortalOrRegister = p.startsWith('/portal') || p.startsWith('/register');
            const onSetupPage = p.startsWith('/setup');
            if (!onLoginPage && !onPortalOrRegister && !onSetupPage) {
                // 带上来源路径,登录后由登录页回跳,不再一律落到 /dashboard
                const back = location.pathname + location.search;
                location.href = '/dashboard/login?expired=1&next=' + encodeURIComponent(back);
            }
        }
        return Promise.reject(err);
    });

    // === HTML escape(toast msg 兜底)===
    const escapeHTML = (s) => String(s).replace(/[&<>"']/g, c => ({
        '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
    }[c]));

    // === 内联 SVG 图标集(只增不改契约)===
    // 用法: icon('grid') -> 返回 svg 字符串;各页面可 v-html 或直接写进模板。
    const ICONS = {
        grid:    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>',
        wave:    '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12h2l2-6 3 12 3-9 2 6 2-3h4"/></svg>',
        sliders: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><line x1="4" y1="7" x2="20" y2="7"/><line x1="4" y1="17" x2="20" y2="17"/><circle cx="9" cy="7" r="2.2" fill="currentColor" stroke="none"/><circle cx="15" cy="17" r="2.2" fill="currentColor" stroke="none"/></svg>',
        pulse:   '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12h4l2.5-7 4 14 2.5-7H21"/></svg>',
        refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a9 9 0 1 1-2.64-6.36"/><polyline points="21 3 21 9 15 9"/></svg>',
        logout:  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M9 21H5a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h4"/><polyline points="16 17 21 12 16 7"/><line x1="21" y1="12" x2="9" y2="12"/></svg>',
        layers:  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M12 3l9 4.5-9 4.5-9-4.5L12 3z"/><path d="M3 12l9 4.5 9-4.5"/><path d="M3 16.5L12 21l9-4.5"/></svg>',
        users:   '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="9" cy="8" r="3.4"/><path d="M2.8 20c0-3.4 2.8-5.6 6.2-5.6s6.2 2.2 6.2 5.6"/><path d="M16.5 4.6a3.4 3.4 0 0 1 0 6.8"/><path d="M18 14.7c2 .7 3.4 2.4 3.4 4.8"/></svg>',
        portal:  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 4h6v6"/><path d="M20 4l-8.5 8.5"/><path d="M18 14v5a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V7a1 1 0 0 1 1-1h5"/></svg>',
        ticket:  '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 9V7a1 1 0 0 1 1-1h16a1 1 0 0 1 1 1v2a2.5 2.5 0 0 0 0 6v2a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1v-2a2.5 2.5 0 0 0 0-6z"/><path d="M9 8v1.5M9 12v1.5M9 16v1"/></svg>',
    };
    const icon = (name) => ICONS[name] || '';

    // === Toasts(全局单例)===
    let toasts = [];
    let toastSeq = 0;
    let toastStackEl = null;
    const ensureToastStack = () => {
        if (toastStackEl) return toastStackEl;
        toastStackEl = document.createElement('div');
        toastStackEl.className = 'toast-stack';
        document.body.appendChild(toastStackEl);
        return toastStackEl;
    };
    const renderToasts = () => {
        const stack = ensureToastStack();
        stack.innerHTML = toasts.map(t => `
            <div class="toast toast-${t.type}">
                <span class="toast-icon">${t.type === 'ok' ? '✓' : t.type === 'err' ? '!' : '⚠'}</span>
                <span class="toast-msg">${escapeHTML(t.msg)}</span>
                <button class="toast-close" data-id="${t.id}" aria-label="关闭">×</button>
            </div>
        `).join('');
        stack.querySelectorAll('.toast-close').forEach(btn => {
            btn.addEventListener('click', () => dismissToast(Number(btn.dataset.id)));
        });
    };
    const toast = (type, msg, ttl) => {
        const id = ++toastSeq;
        toasts.push({ id, type, msg });
        renderToasts();
        if (ttl !== 0) setTimeout(() => dismissToast(id), ttl || 3200);
    };
    const dismissToast = (id) => {
        toasts = toasts.filter(t => t.id !== id);
        renderToasts();
    };

    // === format helpers ===
    const formatUptime = (s) => {
        if (!s) return '—';
        const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60);
        return h > 0 ? `${h}h ${m}m` : `${m}m`;
    };
    const shortPath = (p) => p ? p.split(/[\\/]/).pop() : '';
    const formatBytes = (n) => {
        if (n === null || n === undefined) return '—';
        if (n < 1024) return n + ' B';
        if (n < 1024 * 1024) return (n / 1024).toFixed(1) + ' KB';
        return (n / 1024 / 1024).toFixed(2) + ' MB';
    };
    const formatStart = (iso) => {
        if (!iso) return '—';
        try {
            const d = new Date(iso);
            const pad = (n) => String(n).padStart(2, '0');
            return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
        } catch (e) { return '—'; }
    };
    // 门户页仍在用：带秒版本的时间格式化
    const formatRFC3339 = (iso, withSeconds) => {
        if (!iso) return '—';
        const d = new Date(iso);
        if (isNaN(d.getTime())) return '—';
        const pad = (n) => String(n).padStart(2, '0');
        const base = `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(d.getMinutes())}`;
        return withSeconds ? `${base}:${pad(d.getSeconds())}` : base;
    };
    const formatInt = (n) => (n === null || n === undefined || n === '') ? '—' : Number(n).toLocaleString('zh-CN');

    // === 主题接口（向后兼容）===
    // 新版设计只有浅色一套，不切换主题；这里保留同名接口，避免门户页调用报错。
    const THEME_KEY = 'ttsTheme';
    const getThemePref = () => { try { return localStorage.getItem(THEME_KEY) || 'auto'; } catch (e) { return 'auto'; } };
    const setThemePref = (v) => { try { localStorage.setItem(THEME_KEY, v); } catch (e) {} };
    const resolveTheme = () => 'light';
    const applyTheme = () => { document.documentElement.setAttribute('data-theme', 'light'); };

    // === Sidebar 渲染(每个 admin-* 页面共用)===
    // 占位符 <aside id="admin-sidebar"></aside> 由 shell 填入。
    // options: { activeNav: 'dashboard' | 'voices' | 'settings' | 'status',
    //            overview, voiceCount, corsConfigured, onReload, onLogout }
    const mountShell = (options = {}) => {
        const slot = document.getElementById('admin-sidebar');
        if (!slot) return {};
        const activeNav = options.activeNav || '';
        const ov = options.overview || {};
        const voiceCount = options.voiceCount != null ? options.voiceCount : '';
        const userCount = options.userCount != null ? options.userCount : '';
        const channelCount = options.channelCount != null ? options.channelCount : '';
        // 三态：undefined=当前页不知道(不画点)、false=未配置(画点)、true=已配置
    const corsConfigured = options.corsConfigured;
        slot.outerHTML = `
<aside class="sidebar" aria-label="管理后台导航">
    <div class="brand">
        <div class="brand-logo" aria-hidden="true">
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"><path d="M3 12h2l2-6 3 12 3-9 2 6 2-3h4"/></svg>
        </div>
        <div>
            <div class="brand-name">TTSHub <span class="status-dot" title="服务运行中"></span></div>
            <div class="brand-version">${ov.version ? 'v' + escapeHTML(ov.version) + ' · ' + escapeHTML(ov.mode || '') : 'TTS CONSOLE'}</div>
        </div>
    </div>
    <div class="workspace-switch">
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7"><path d="M12 3l8 4.5v9L12 21l-8-4.5v-9L12 3z"/><path d="M4 7.5l8 4.5 8-4.5M12 12v9"/></svg>
        <span>语音服务工作区</span><b>PROD</b>
    </div>
    <nav class="nav">
        <div class="nav-group">
            <div class="nav-label">概览</div>
            <a class="nav-item${activeNav === 'dashboard' ? ' active' : ''}" href="/dashboard">
                <span class="nav-icon">${icon('grid')}</span><span>仪表盘</span>
            </a>
        </div>
        <div class="nav-group">
            <div class="nav-label">管理</div>
            <a class="nav-item${activeNav === 'voices' ? ' active' : ''}" href="/dashboard/voices">
                <span class="nav-icon">${icon('wave')}</span><span>音色</span>
                <span class="nav-badge">${voiceCount}</span>
            </a>
            <a class="nav-item${activeNav === 'channels' ? ' active' : ''}" href="/dashboard/channels">
                <span class="nav-icon">${icon('layers')}</span><span>渠道</span>
                <span class="nav-badge">${channelCount}</span>
            </a>
            <a class="nav-item${activeNav === 'users' ? ' active' : ''}" href="/dashboard/users">
                <span class="nav-icon">${icon('users')}</span><span>用户</span>
                <span class="nav-badge">${userCount}</span>
            </a>
            <a class="nav-item${activeNav === 'redemptions' ? ' active' : ''}" href="/dashboard/redemptions">
                <span class="nav-icon">${icon('ticket')}</span><span>充值码</span>
            </a>
            <a class="nav-item${activeNav === 'settings' ? ' active' : ''}" href="/dashboard/settings">
                <span class="nav-icon">${icon('sliders')}</span><span>设置</span>
                ${corsConfigured === false ? '<span class="nav-dot" title="CORS 未配置"></span>' : ''}
            </a>
        </div>
        <div class="nav-group">
            <div class="nav-label">观测</div>
            <a class="nav-item${activeNav === 'status' ? ' active' : ''}" href="/dashboard/status">
                <span class="nav-icon">${icon('pulse')}</span><span>状态</span>
            </a>
        </div>
        <!-- 窄屏专用:桌面端登出在 .sidebar-foot,而移动端整块被隐藏
             (bottom bar 只有 70px),不给这条入口就等于没地方退出。
             必须是 form 提交:登出要「先清 cookie 再离开页面」,
             fetch + 导航的写法在慢网下请求会被导航取消,人还留在登录态。 -->
        <form class="logout-form" method="post" action="/api/auth/logout?next=%2Fdashboard%2Flogin">
            <button type="submit" class="nav-item">
                <span class="nav-icon">${icon('logout')}</span><span>登出</span>
            </button>
        </form>
    </nav>
    <!-- 同标签页跳转:凭证存在 sessionStorage,按标签页隔离,
         用 target="_blank" 开新标签会拿不到凭证,表现为"已登录还要再登一次" -->
    <a class="nav-item portal-link" href="/portal">
        <span class="nav-icon">${icon('portal')}</span><span>自助门户</span>
    </a>
    <div class="sidebar-foot">
        <button class="btn-icon" id="btn-reload" title="刷新">${icon('refresh')}<span>刷新</span></button>
        <form class="foot-form" method="post" action="/api/auth/logout?next=%2Fdashboard%2Flogin">
            <button type="submit" class="btn-icon" id="btn-logout" title="登出">${icon('logout')}<span>登出</span></button>
        </form>
    </div>
</aside>`;
        const btnReload = document.getElementById('btn-reload');
        if (btnReload) btnReload.addEventListener('click', () => {
            if (typeof options.onReload === 'function') options.onReload();
            else location.reload();
        });
        // 登出按钮是 <form method="post"> 的 submit,不再绑 click:
        // 清 cookie 必须由浏览器整页提交完成,JS 在这里做的任何事都可能被导航打断。

        // ★ STAGE6:回填侧边栏版本号。
        //
        // 问题:mountShell 的调用方通常在**页面数据到达之前**就调用它
        // (各页面:mountShell({overview: overview.value}) 而 overview.value
        // 此时还是 {}),而 slot.outerHTML = `...` 是一次性写 HTML ——
        // 之后 overview.value 更新了,这一行也不会变。
        //
        // 修法:shell 自己拉一次概览并回填。不依赖调用方的时序,
        // 且对所有 admin 页面通用(voices/channels/users/settings… 都能拿到版本号)。
        //
        // 失败时静默 —— 版本号是锦上添花,拉不到不该影响页面其它部分。
        const fillVersion = async () => {
            try {
                const ov = (await http.get('/admin/overview')).data || {};
                const el = document.querySelector('#admin-sidebar-panel .brand-version');
                if (el && ov.version) {
                    el.textContent = 'v' + escapeHTML(ov.version) + ' · ' + escapeHTML(ov.mode || '');
                }
            } catch (e) {
                // 未登录 / 无权限 / 网络问题:静默,侧边栏保持默认文案
            }
        };
        fillVersion();
        return {};
    };

    // 数据到位后回填侧栏「设置」的未配置提示点（mountShell 只渲染一次）
    const setCorsConfigured = (configured) => {
        const link = document.querySelector('.sidebar .nav-item[href="/dashboard/settings"]');
        if (!link) return;
        const dot = link.querySelector('.nav-dot');
        if (configured) {
            if (dot) dot.remove();
        } else if (!dot) {
            const el = document.createElement('span');
            el.className = 'nav-dot';
            el.title = 'CORS 未配置';
            link.appendChild(el);
        }
    };

    // === Login helper(login 页用)===
    // STAGE5:改为账号密码登录 POST /api/auth/login -> {token, is_admin, name}
    //   - 账号未设密时后端 200 {need_setup_password:true},不签发凭证 -> 原样返回给页面处理
    //   - 成功:服务端已在响应里 Set-Cookie(ttshub_session HttpOnly + ttshub_sess 标记),
    //     前端**不再保存 token**,直接跳转即可。
    const login = async (name, password) => {
        const r = await http.post('/auth/login', {
            name: String(name || '').trim(),
            password: String(password || ''),
        });
        const data = r.data || {};
        if (data.need_setup_password) return data;
        if (!data.token) throw new Error('登录响应缺少 token');
        return data;
    };

    // 暴露(原有方法全部保留,新增 icon 辅助)
    window.admin = {
        http, getKey, setKey, clearKey, hasSession, beginCredProtect,
        // 旧命名兼容：凭证槽 Cred / Key 两套别名指向同一会话状态
        getCred: getKey, setCred: setKey, clearCred: clearKey,
        toast, dismissToast,
        mountShell, login, setCorsConfigured,
        logout: () => { postLogout('/dashboard/login'); },
        formatUptime, shortPath, formatBytes, formatStart, formatRFC3339, formatInt,
        escapeHTML,
        getThemePref, setThemePref, resolveTheme, applyTheme,
        icon,
    };
})();
