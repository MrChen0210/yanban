/* 腾讯云 SES 邮件工作台：收件箱（列表/搜索/未读/正文）+ 写邮件 + 收信回调地址配置。
 * 数据全部通过后端 /migration/connectors 的 call_tool 真调用 tencent-ses 连接器，不放假数据。
 */
(() => {
  'use strict';
  if (window.YanbanSesMail) return;
  const CID = 'tencent-ses';
  const ICON_SVG = '<svg viewBox="0 0 38 38" aria-hidden="true"><rect width="38" height="38" rx="10" fill="#2B6DE8"/><rect x="7" y="11" width="24" height="16" rx="3" fill="#fff"/><path d="M8.5 12.8 19 20.4l10.5-7.6" stroke="#2B6DE8" stroke-width="2" fill="none" stroke-linecap="round"/><circle cx="29.5" cy="10.5" r="4.8" fill="#FF7D00" stroke="#2B6DE8" stroke-width="1.5"/></svg>';

  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  const toastMsg = (m) => { if (typeof toast === 'function') toast(String(m)); };

  async function api(body) {
    const r = await fetch('/migration/connectors', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body), cache: 'no-store'
    });
    const data = await r.json().catch(() => null);
    if (!r.ok) throw new Error((data && (data.error || data.reason)) || ('请求失败 HTTP ' + r.status));
    return data;
  }

  async function callTool(tool, args, cid) {
    const r = await api({ action: 'call_tool', id: cid || CID, tool, args: args || {} });
    if (r && r.status === 'executed' && r.executed) return r.result || {};
    const err = new Error((r && (r.message || r.reason)) || '调用未完成');
    err.code = r && (r.status || r.reason || '');
    err.nextStep = r && r.next_step || '';
    err.raw = r;
    throw err;
  }

  function genToken() {
    const arr = new Uint8Array(24);
    if (window.crypto && window.crypto.getRandomValues) window.crypto.getRandomValues(arr);
    else for (let i = 0; i < arr.length; i++) arr[i] = Math.floor(Math.random() * 256);
    return Array.from(arr).map((b) => b.toString(16).padStart(2, '0')).join('');
  }

  function formatTime(ms) {
    if (!ms) return '';
    const d = new Date(Number(ms));
    const pad = (n) => String(n).padStart(2, '0');
    const now = new Date();
    const sameDay = d.toDateString() === now.toDateString();
    return sameDay ? pad(d.getHours()) + ':' + pad(d.getMinutes())
      : d.getFullYear() + '-' + pad(d.getMonth() + 1) + '-' + pad(d.getDate()) + ' ' + pad(d.getHours()) + ':' + pad(d.getMinutes());
  }

  function removeWide() {
    const pm = document.getElementById('plugModal');
    if (pm) pm.classList.remove('ses-wide');
  }

  function openConfigModal(cid) {
    removeWide();
    if (typeof window.openConnectorModal === 'function') window.openConnectorModal(CID);
  }

  // 首次连接/重新配置：带「随机生成令牌」按钮的友好表单。
  function openConnect(c) {
    removeWide();
    if (!c) return;
    const tokSet = !!(c.secrets && c.secrets.access_token && c.secrets.access_token.set);
    openPlugModal(
      '<div class="plug-modal-head"><span class="conn-tile" aria-hidden="true">' + ICON_SVG + '</span>' +
      '<div><h2>连接腾讯云 SES 邮件</h2><div class="plug-modal-meta">通过云端 yanbanSesMail 收发邮件 · 密钥由云端保管</div></div></div>' +
      '<p class="cn-note">桌面端只需保存一枚「邮箱访问令牌」（使用系统凭据库 DPAPI 加密），令牌需与云端环境变量 <b>MAIL_ACCESS_TOKEN</b> 一致。</p>' +
      '<form id="sesConnForm" class="cn-quick-form">' +
      '<label class="cn-field"><span>邮箱访问令牌（必填）</span>' +
      '<div class="ses-token-row"><input type="password" id="sesTokInput" data-cn-field="access_token" data-cn-secret="1" autocomplete="off" placeholder="' +
      (tokSet ? '已保存，留空保持不变' : '输入随机令牌，或点右侧生成') + '">' +
      '<button type="button" class="ses-btn" id="sesGenTokBtn">随机生成</button></div>' +
      '<small>随机生成后请同步写入云端 MAIL_ACCESS_TOKEN 环境变量；由部署助手配置时会自动完成这一步。</small></label>' +
      '<label class="cn-field"><span>默认发信地址（可选）</span><input type="text" id="sesFromInput" value="' + esc((c.values || {}).from_address || '') + '" placeholder="noreply@mail.hebiace.xyz" autocomplete="off" spellcheck="false"></label>' +
      '<label class="cn-field"><span>收信云服务地址（一般留空）</span><input type="text" id="sesEpInput" value="' + esc((c.values || {}).endpoint || '') + '" placeholder="留空用研伴默认 SES 云函数地址" autocomplete="off" spellcheck="false"></label>' +
      '<p class="cn-error" id="sesConnErr" role="alert"></p>' +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
      '<button type="submit" class="plug-btn-primary btn btn-primary" data-plug-primary id="sesConnSubmit">保存并连接</button></div></form>',
      '连接腾讯云 SES 邮件');
    const errBox = document.getElementById('sesConnErr');
    const genBtn = document.getElementById('sesGenTokBtn');
    if (genBtn) genBtn.addEventListener('click', () => {
      const inp = document.getElementById('sesTokInput');
      if (inp) { inp.value = genToken(); inp.type = 'text'; }
    });
    const form = document.getElementById('sesConnForm');
    if (form) form.addEventListener('submit', async (ev) => {
      ev.preventDefault();
      const btn = document.getElementById('sesConnSubmit');
      if (btn) btn.disabled = true;
      if (errBox) errBox.textContent = '';
      try {
        const values = {
          from_address: String((document.getElementById('sesFromInput') || {}).value || '').trim(),
          endpoint: String((document.getElementById('sesEpInput') || {}).value || '').trim()
        };
        const tok = String((document.getElementById('sesTokInput') || {}).value || '').trim();
        if (tok) values.access_token = tok;
        await api({ action: 'configure', id: CID, values });
        await api({ action: 'toggle', id: CID, enabled: true });
        if (typeof window.__reloadConnectors === 'function') await window.__reloadConnectors();
        if (typeof renderPlugins === 'function' && window.state && state.view === 'plugins') renderPlugins();
        toastMsg('已连接腾讯云 SES 邮件');
        const updated = await findConnector();
        openWorkbench(updated || c);
      } catch (e) {
        if (errBox) errBox.textContent = String(e && e.message || e);
        if (btn) btn.disabled = false;
      }
    });
  }

  async function findConnector() {
    try {
      const data = await api({ action: 'list' });
      return (data.connectors || []).find((x) => x.id === CID) || null;
    } catch (e) { return null; }
  }

  function copyText(text, okMsg) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(() => toastMsg(okMsg)).catch(() => fallbackCopy(text, okMsg));
    } else fallbackCopy(text, okMsg);
  }
  function fallbackCopy(text, okMsg) {
    const ta = document.createElement('textarea');
    ta.value = text; ta.style.position = 'fixed'; ta.style.opacity = '0';
    document.body.appendChild(ta); ta.select();
    try { document.execCommand('copy'); toastMsg(okMsg); } catch (e) { toastMsg('复制失败，请手动选择复制'); }
    ta.remove();
  }

  function openWorkbench(c) {
    removeWide();
    const cid = (c && c.id) || CID;
    const isSes = cid === 'tencent-ses';
    const st = { view: 'inbox', unreadOnly: false, keyword: '', cfg: null, loading: false };
    openPlugModal(
      '<div class="plug-modal-head ses-wb-head"><span class="conn-tile" aria-hidden="true">' + ICON_SVG + '</span>' +
      '<div class="ses-wb-title"><h2>腾讯云 SES 邮箱</h2><div class="plug-modal-meta" id="sesWbMeta">正在检查云端连接…</div></div>' +
      '<div class="ses-wb-head-acts"><button type="button" class="ses-btn" id="sesWbSettings">配置</button></div></div>' +
      '<div class="ses-wb-tabs" role="tablist">' +
      '<button type="button" class="ses-tab active" id="sesTabInbox" role="tab" aria-selected="true">收件箱</button>' +
      '<button type="button" class="ses-tab" id="sesTabCompose" role="tab" aria-selected="false">写邮件</button>' +
      '<button type="button" class="ses-btn ses-wb-refresh" id="sesWbRefresh">刷新</button></div>' +
      '<div id="sesWbBody" class="ses-wb-body"><div class="ses-empty">加载中…</div></div>',
      (isSes ? '腾讯云 SES 邮箱' : 'QQ 邮箱工作台'));
    const pm = document.getElementById('plugModal');
    if (pm) pm.classList.add('ses-wide');

    const metaEl = document.getElementById('sesWbMeta');
    const bodyEl = document.getElementById('sesWbBody');
    const tabInbox = document.getElementById('sesTabInbox');
    const tabCompose = document.getElementById('sesTabCompose');
    const refreshBtn = document.getElementById('sesWbRefresh');
    const settingsBtn = document.getElementById('sesWbSettings');
    if (settingsBtn) settingsBtn.addEventListener('click', () => openConfigModal(cid));

    function setActiveTab() {
      if (tabInbox) { tabInbox.classList.toggle('active', st.view === 'inbox'); tabInbox.setAttribute('aria-selected', st.view === 'inbox' ? 'true' : 'false'); }
      if (tabCompose) { tabCompose.classList.toggle('active', st.view === 'compose'); tabCompose.setAttribute('aria-selected', st.view === 'compose' ? 'true' : 'false'); }
    }

    async function refreshConfig() {
      try {
        if (!isSes) {
          const q = await callTool('check_connection', { mailbox: 'INBOX' }, cid);
          st.cfg = { qq: true, stats: { total: q.messages || 0, unread: 0 } };
          if (metaEl) metaEl.textContent = '邮箱已连接 · ' + ((c.values && c.values.email) || '') + ' · 收件箱约 ' + (q.messages || 0) + ' 封';
          return st.cfg;
        }
        st.cfg = await callTool('check_connection', {}, cid);
        if (metaEl) {
          const s = st.cfg.stats || {};
          metaEl.textContent = (st.cfg.sesConfigured ? '发信通道已配置' : '发信密钥未配置') +
            ' · 发件人 ' + (st.cfg.from || 'noreply@mail.hebiace.xyz') +
            (s.total != null ? ' · 收件箱 ' + (s.total || 0) + ' 封（未读 ' + (s.unread || 0) + '）' : '');
        }
      } catch (e) {
        st.cfg = null;
        if (metaEl) metaEl.textContent = '连接失败：' + (e.message || '无法连接');
      }
      return st.cfg;
    }

    function renderCallbackCard() {
      if (!isSes) return '<p class="cn-note">提示：点右上角「写邮件」从你的邮箱发信；若同时配置了腾讯云 SES 发信，外部回复会回到本邮箱，在这里查看。</p>';
      const url = st.cfg && st.cfg.callbackUrl || '';
      return '<details class="ses-cb-box"><summary>收信回调地址（粘贴到腾讯云 SES 控制台）</summary>' +
        '<div class="ses-cb-row"><input type="text" readonly value="' + esc(url) + '" id="sesCbUrlInput" aria-label="收信回调地址">' +
        '<button type="button" class="ses-btn" id="sesCopyCbBtn">复制</button></div>' +
        '<p class="ses-tip">路径：腾讯云 SES 控制台 → 邮件配置 → 回调配置 → <b>收信回调</b>，粘贴上方地址，投递格式选<b>「解析后的正文与附件」</b>（rawMode=1），并确认收信域名已完成 MX 验证（收信功能需账号在白名单内）。</p></details>';
    }

    async function loadInbox() {
      const listEl = document.getElementById('sesMailList');
      const countEl = document.getElementById('sesCountText');
      if (!listEl) return;
      if (st.loading) return;
      st.loading = true;
      listEl.innerHTML = '<div class="ses-empty">正在拉取收件箱…</div>';
      try {
        const data = await callTool('list_emails', { limit: 50, offset: 0, unread_only: st.unreadOnly, keyword: st.keyword }, cid);
        const items = data.items || [];
        if (countEl) countEl.textContent = '共 ' + (data.total || 0) + ' 封 · 未读 ' + (data.unread || 0) + ' 封';
        if (!items.length) {
          listEl.innerHTML = '<div class="ses-empty">暂无邮件。把收到的外部邮件发往已验证的收信地址，SES 推送后会出现在这里。</div>';
          return;
        }
        listEl.innerHTML = items.map((m) =>
          '<button type="button" class="ses-mail-row' + (m.read ? '' : ' is-unread') + '" data-ses-id="' + esc(m.id) + '">' +
          '<span class="ses-unread-dot" aria-hidden="true"></span>' +
          '<span class="ses-mail-main"><span class="ses-mail-subj">' + esc(m.subject || '(无主题)') + '</span>' +
          '<span class="ses-mail-snip">' + esc(m.snippet || '') + '</span></span>' +
          '<span class="ses-mail-side"><span class="ses-mail-from">' + esc(m.from || '') + '</span>' +
          '<span class="ses-mail-time">' + esc(formatTime(m.receivedAtMs)) + (m.attachmentCount ? ' · 附件' + m.attachmentCount : '') + '</span></span></button>'
        ).join('');
        listEl.querySelectorAll('[data-ses-id]').forEach((btn) => {
          btn.addEventListener('click', () => showMailDetail(btn.dataset.sesId));
        });
      } catch (e) {
        const next = e.nextStep ? '<div class="ses-tip">' + esc(e.nextStep) + '</div>' : '';
        listEl.innerHTML = '<div class="ses-error-banner">拉取失败：' + esc(e.message || e) + next +
          '<div style="margin-top:10px"><button type="button" class="ses-btn" id="sesRetryListBtn">重试</button> <button type="button" class="ses-btn" id="sesErrCfgBtn">检查令牌配置</button></div></div>';
        const rt = document.getElementById('sesRetryListBtn');
        if (rt) rt.addEventListener('click', () => loadInbox());
        const cf = document.getElementById('sesErrCfgBtn');
        if (cf) cf.addEventListener('click', () => openConfigModal(cid));
      } finally { st.loading = false; }
    }

    function renderInbox() {
      st.view = 'inbox';
      setActiveTab();
      bodyEl.innerHTML = renderCallbackCard() +
        '<div class="ses-filter-bar"><div class="ses-chip-group">' +
        '<button type="button" class="ses-chip' + (st.unreadOnly ? '' : ' active') + '" id="sesFilterAll">全部</button>' +
        '<button type="button" class="ses-chip' + (st.unreadOnly ? ' active' : '') + '" id="sesFilterUnread">仅未读</button></div>' +
        '<input type="text" id="sesKwInput" placeholder="搜索发件人/主题/正文" value="' + esc(st.keyword) + '" aria-label="搜索邮件">' +
        '<button type="button" class="ses-btn" id="sesKwBtn">查询</button></div>' +
        '<div class="ses-count-line" id="sesCountText">正在统计…</div>' +
        '<div class="ses-mail-list" id="sesMailList"></div>';
      const allB = document.getElementById('sesFilterAll');
      const unrB = document.getElementById('sesFilterUnread');
      if (allB) allB.addEventListener('click', () => { if (st.unreadOnly) { st.unreadOnly = false; renderInbox(); } });
      if (unrB) unrB.addEventListener('click', () => { if (!st.unreadOnly) { st.unreadOnly = true; renderInbox(); } });
      const kwI = document.getElementById('sesKwInput');
      const kwB = document.getElementById('sesKwBtn');
      const applyKw = () => { st.keyword = kwI ? kwI.value.trim() : ''; loadInbox(); };
      if (kwB) kwB.addEventListener('click', applyKw);
      if (kwI) kwI.addEventListener('keydown', (ev) => { if (ev.key === 'Enter') { ev.preventDefault(); applyKw(); } });
      const copyBtn = document.getElementById('sesCopyCbBtn');
      if (copyBtn) copyBtn.addEventListener('click', () => copyText(st.cfg && st.cfg.callbackUrl || '', '已复制收信回调地址'));
      loadInbox();
    }

    async function showMailDetail(id) {
      bodyEl.innerHTML = '<div class="ses-detail-bar"><button type="button" class="ses-btn" id="sesBackBtn">← 返回列表</button></div><div class="ses-empty">正在读取邮件正文…</div>';
      const back = document.getElementById('sesBackBtn');
      if (back) back.addEventListener('click', () => renderInbox());
      try {
        const data = await callTool('read_email', { id }, cid);
        const m = data.item || {};
        bodyEl.innerHTML = '<div class="ses-detail-bar"><button type="button" class="ses-btn" id="sesBackBtn2">← 返回列表</button>' +
          (m.hasHtml || m.html ? '<button type="button" class="ses-btn" id="sesToggleHtmlBtn">切换 HTML 排版</button>' : '') + '</div>' +
          '<div class="ses-detail-card"><h3 class="ses-detail-subj">' + esc(m.subject || '(无主题)') + '</h3>' +
          '<div class="ses-detail-meta">发件人：' + esc(m.from || '') + '<br>收件人：' + esc(m.to || '') + '<br>时间：' + esc(formatTime(m.receivedAtMs)) + '</div>' +
          (m.attachments && m.attachments.length ? '<div class="ses-att-list">附件：' + m.attachments.map((a) => esc(a.name || a.filename || '附件')).join('、') + '</div>' : '') +
          '<div class="ses-body-text" id="sesBodyText">' + esc(m.text || (m.html ? '（此邮件为 HTML 排版，可点击上方「切换 HTML 排版」查看）' : '(空正文)')) + '</div>' +
          '<div id="sesHtmlWrap" hidden></div></div>';
        const b2 = document.getElementById('sesBackBtn2');
        if (b2) b2.addEventListener('click', () => renderInbox());
        const tg = document.getElementById('sesToggleHtmlBtn');
        if (tg) tg.addEventListener('click', () => {
          const txt = document.getElementById('sesBodyText');
          const wrap = document.getElementById('sesHtmlWrap');
          if (!wrap || !txt) return;
          const showingHtml = !wrap.hidden;
          if (showingHtml) { wrap.hidden = true; txt.hidden = false; tg.textContent = '切换 HTML 排版'; return; }
          if (!wrap.firstChild) {
            const iframe = document.createElement('iframe');
            iframe.className = 'ses-html-frame';
            iframe.setAttribute('sandbox', '');
            iframe.setAttribute('referrerpolicy', 'no-referrer');
            iframe.srcdoc = String(m.html || '');
            wrap.appendChild(iframe);
          }
          wrap.hidden = false; txt.hidden = true;
          tg.textContent = '查看纯文本';
        });
        refreshConfig();
      } catch (e) {
        bodyEl.innerHTML = '<div class="ses-detail-bar"><button type="button" class="ses-btn" id="sesBackErrBtn">← 返回列表</button></div>' +
          '<div class="ses-error-banner">读取失败：' + esc(e.message || e) + '</div>';
        const b = document.getElementById('sesBackErrBtn');
        if (b) b.addEventListener('click', () => renderInbox());
      }
    }

    function renderCompose() {
      st.view = 'compose';
      setActiveTab();
      bodyEl.innerHTML = '<form id="sesComposeForm" class="ses-compose-form">' +
        '<label class="cn-field"><span>收件人邮箱（多个用逗号分隔）</span><input type="text" id="sesToInput" required placeholder="name@example.com" autocomplete="off" spellcheck="false"></label>' +
        '<label class="cn-field"><span>邮件主题</span><input type="text" id="sesSubjInput" maxlength="200" placeholder="请输入主题" autocomplete="off"></label>' +
        '<label class="cn-field"><span>正文</span><textarea id="sesBodyInput" rows="7" required placeholder="输入邮件正文…"></textarea></label>' +
        '<details class="ses-cb-box"><summary>高级选项（富文本 HTML / 回复地址）</summary>' +
        '<label class="cn-field"><span>HTML 正文（可选，填写后同时发送富文本版）</span><textarea id="sesHtmlInput" rows="4" placeholder="<p>HTML 内容</p>"></textarea></label>' +
        '<label class="cn-field"><span>回复地址 Reply-To（可选）</span><input type="text" id="sesReplyInput" placeholder="对方点回复时发到该邮箱；留空用云端默认"></label></details>' +
        '<div id="sesComposeMsg" class="ses-compose-msg" role="status"></div>' +
        '<div class="plug-modal-actions" style="justify-content:flex-end"><button type="submit" class="plug-btn-primary btn btn-primary" data-plug-primary id="sesSendBtn">发送邮件</button></div></form>';

      const form = document.getElementById('sesComposeForm');
      const msgBox = document.getElementById('sesComposeMsg');
      const sendBtn = document.getElementById('sesSendBtn');
      form.addEventListener('submit', async (ev) => {
        ev.preventDefault();
        const to = (document.getElementById('sesToInput') || {}).value.trim();
        const subject = (document.getElementById('sesSubjInput') || {}).value.trim();
        const text = (document.getElementById('sesBodyInput') || {}).value;
        const html = (document.getElementById('sesHtmlInput') || {}).value.trim();
        const replyTo = (document.getElementById('sesReplyInput') || {}).value.trim();
        if (!to) { msgBox.className = 'ses-compose-msg err'; msgBox.textContent = '请填写收件人邮箱'; return; }
        if (!text.trim() && !html) { msgBox.className = 'ses-compose-msg err'; msgBox.textContent = '正文不能为空'; return; }
        sendBtn.disabled = true;
        sendBtn.textContent = '正在发送…';
        msgBox.className = 'ses-compose-msg';
        msgBox.textContent = '正在通过云端 SES 通道发送，请稍候…';
        try {
          const args = { to, subject, body: text };
          if (html) args.html = html;
          if (replyTo) args.reply_to = replyTo;
          const r = await callTool('send_email', args, cid);
          msgBox.className = 'ses-compose-msg ok';
          msgBox.textContent = '已通过 SES 提交发送（MessageId: ' + (r.messageId || '已受理') + '）。邮件送达状态可在 SES 控制台查看。';
          toastMsg('邮件已提交发送');
          refreshConfig();
        } catch (e) {
          msgBox.className = 'ses-compose-msg err';
          if (e.code === 'waiting_approval') {
            msgBox.textContent = '写邮件属于写操作，当前权限档要求先审批：' + (e.message || '') + (e.nextStep ? '；' + e.nextStep : '');
          } else {
            msgBox.textContent = '发送未成功：' + (e.message || String(e)) + (e.nextStep ? '（建议：' + e.nextStep + '）' : '');
          }
        } finally {
          sendBtn.disabled = false;
          sendBtn.textContent = '发送邮件';
        }
      });
    }

    if (tabInbox) tabInbox.addEventListener('click', () => { if (st.view !== 'inbox') renderInbox(); });
    if (tabCompose) tabCompose.addEventListener('click', () => { if (st.view !== 'compose') renderCompose(); });
    if (refreshBtn) refreshBtn.addEventListener('click', async () => {
      await refreshConfig();
      if (st.view === 'inbox') loadInbox();
    });

    refreshConfig().then(() => renderInbox());
  }

  window.YanbanSesMail = { openWorkbench, openConnect, iconSvg: ICON_SVG, isSesCard: (id) => id === CID };
})();
