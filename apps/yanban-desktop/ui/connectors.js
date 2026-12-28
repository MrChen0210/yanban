/* 连接器页（Go/Wails 版）：数据与状态全部来自后端 /migration/connectors，
 * 不再用 index.html 里写死的假状态（假「已连接」、900ms 假连接）。
 * 内置五家（GitHub/腾讯文档/QQ 邮箱/CloudBase/REA）后端均已真接通
 * （availability=available）：密钥字段可填、DPAPI 加密保存（留空不改
 * 已存密钥），可启用/停用，能授权的点「去授权」真打开授权页。
 * 后端若把某家标 coming_soon，前端明示「即将推出」、不能启用、
 * 密钥不收集（后端同样拒收）；目录还没读到时只标读取中/读取失败，
 * 不冒充「即将推出」。
 * 尺寸见 connectors.css，与插件页专家/技能同一套。 */
(() => {
  'use strict';
  const esc = (t) => String(t == null ? '' : t).replace(/[&<>"]/g,
    (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;' }[ch]));
  const ICON_KEY = { 'github': 'github', 'tencent-docs': 'txdoc', 'qq-mail': 'qqmail', 'tencent-cloudbase': 'cloudbase', 'rea-reverse': 'rea' };
  // REA 图标为研伴自绘（放大镜+二进制），不复制上游 Logo。
  const REA_ICON = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="#171717"/><circle cx="10.5" cy="10.5" r="5.5" fill="none" stroke="#fff" stroke-width="2"/><path d="M14.8 14.8 20 20" stroke="#fff" stroke-width="2" stroke-linecap="round"/><text x="10.5" y="13" font-size="6" fill="#fff" text-anchor="middle" font-family="monospace">01</text></svg>';
  // 图标逐个对齐：内置五家用各自品牌图标；自定义连接器没有官方图标时
  // 用名称首字彩色头像，绝不借别家图标张冠李戴、也不留空白。
  const letterIcon = (name) => {
    const ch = (String(name || '?').trim().charAt(0) || '?').toUpperCase();
    let h = 0; for (const c of String(name || '')) h = (h * 31 + c.codePointAt(0)) % 360;
    return '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="hsl(' +
      h + ',55%,45%)"/><text x="12" y="16.5" font-size="11" font-weight="600" fill="#fff" ' +
      'text-anchor="middle" font-family="system-ui,sans-serif">' + esc(ch) + '</text></svg>';
  };
  const iconOf = (c) => c.id === 'rea-reverse' ? REA_ICON
    : ((typeof CONN_ICONS !== 'undefined' && CONN_ICONS[ICON_KEY[c.id] || c.id]) || letterIcon(c.name));
  let cache = null;      // 后端目录（含每项配置状态），null=未读到
  let loadError = '';
  let loading = null;

  async function api(body) {
    const r = await fetch('/migration/connectors', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body)
    });
    const data = await r.json().catch(() => null);
    if (!r.ok) throw new Error((data && (data.error || data.reason)) || ('请求失败 ' + r.status));
    return data;
  }

  function syncPlusMenu() {
    // 输入框 + 菜单里的连接器行同样不许假装已连接/可切换。
    if (typeof PLUS_GROUPS !== 'undefined') {
      PLUS_GROUPS.forEach((g) => {
        if (g.id === 'connector') g.subs.forEach((e) => { e.status = 'connect'; });
      });
    }
    if (typeof refreshConnRows === 'function') refreshConnRows();
  }
  // + 菜单连接器行状态按后端真状态：即将推出/已连接/已配置/未配置。
  window.connStatusHtml = (entry) => {
    const norm = (s) => String(s || '').replace(/\s+/g, '');
    const c = (cache || []).find((x) => norm(x.name) === norm(entry && entry.name));
    if (!c) return '<span class="conn-soon">' + (loadError ? '读取失败' : '读取中…') + '</span>';
    if (c.availability !== 'available') return '<span class="conn-soon">即将推出</span>';
    if (c.enabled && c.authorized) return '<span class="conn-soon">已连接</span>';
    if (c.configured) return '<span class="conn-soon">已配置</span>';
    return '<span class="conn-soon">未配置</span>';
  };

  async function load(force) {
    if (loading && !force) return loading;
    if (loading) await loading.catch(() => {});
    loading = (async () => {
      try {
        const data = await api({ action: 'list' });
        cache = data.connectors || [];
        loadError = '';
      } catch (e) {
        loadError = String(e && e.message || e);
      } finally {
        loading = null;
        syncPlusMenu();
        if (window.state && state.view === 'plugins' &&
            typeof plugState !== 'undefined' && plugState.tab === 'connector' &&
            typeof renderPlugins === 'function') renderPlugins();
      }
    })();
    return loading;
  }
  window.__reloadConnectors = () => load(true);

  function hasSavedConfig(c) {
    return Object.values(c.values || {}).some((v) => String(v).trim() !== '');
  }
  function metaText(c) {
    if (c.availability !== 'available') {
      return '即将推出 · ' + (hasSavedConfig(c) ? '已保存配置' : '未配置');
    }
    return c.enabled ? '已连接 · 已启用' : c.configured ? '已配置 · 未启用' : '未配置';
  }

  function cardHtml(c) {
    const icon = iconOf(c);
    const soon = c.availability !== 'available'
      ? '<span class="cn-soon">即将推出</span>' : '';
    return '<article class="plug-item cn-item cn-card-v2' + (c.enabled && c.authorized ? ' cn-connected' : '') + '" data-connector-id="' + esc(c.id) +
      '" tabindex="0" role="button" aria-label="配置连接器「' + esc(c.name) + '」">' +
      '<span class="conn-tile" aria-hidden="true">' + icon + '</span>' +
      '<div class="plug-info"><div class="plug-name"><span>' + esc(c.name) + '</span>' + soon + '</div>' +
      '<div class="plug-desc">' + esc(c.description) + '</div>' +
      '<div class="plug-meta">' + esc(metaText(c)) + (c.custom ? ' · 自定义' : '') + '</div></div>' +
      '<div class="cn-side"><button type="button" class="cn-config-btn" data-conn-config="' +
      esc(c.id) + '">配置</button></div></article>';
  }

  // 覆盖 index.html 的假渲染：只画后端目录，读不到就如实说读不到。
  window.renderConnectors = function (q) {
    if (!cache) {
      load();
      return '<section><div class="cn-empty">' +
        (loadError ? '连接器目录读取失败：' + esc(loadError) + '。点其他页签再回来可重试。'
                   : '正在读取连接器目录…') + '</div></section>';
    }
    const items = cache.filter((c) =>
      !q || (c.name + c.description + c.id).toLowerCase().indexOf(q) !== -1);
    return '<section><div class="plug-grid">' +
      (items.length ? items.map(cardHtml).join('')
                    : '<div class="plug-empty">没有找到匹配的连接器</div>') +
      '</div></section>';
  };

  function find(idOrName) {
    return (cache || []).find((c) => c.id === idOrName || c.name === idOrName);
  }

  function fieldHtml(c, f) {
    const saved = (c.values || {})[f.key] || '';
    let control;
    if (f.type === 'select') {
      control = '<select data-cn-field="' + esc(f.key) + '">' +
        (saved ? '' : '<option value="">请选择</option>') +
        (f.options || []).map((o) =>
          '<option value="' + esc(o) + '"' + (o === saved ? ' selected' : '') + '>' +
          esc(o) + '</option>').join('') + '</select>';
    } else if (f.secret) {
      // 已真接通的连接器密钥可填（DPAPI 加密保存，留空不改已存密钥）；
      // 即将推出的后端拒收一切密钥（coming_soon_secret），前端同步禁用明说。
      const collectable = c.availability === 'available';
      const st = (c.secrets || {})[f.key];
      control = collectable
        ? '<input type="password" data-cn-field="' + esc(f.key) + '" data-cn-secret="1"' +
          ' placeholder="' + esc(st && st.set ? '已设置 ' + (st.mask || '') + '，留空不改' : '请输入，加密保存在本机') +
          '" autocomplete="off">'
        : '<input type="password" data-cn-field="' + esc(f.key) +
          '" disabled placeholder="即将推出，暂不收集" autocomplete="off">';
    } else {
      const type = f.type === 'email' ? 'email' : 'text';
      control = '<input type="' + type + '" data-cn-field="' + esc(f.key) +
        '" value="' + esc(saved) + '" placeholder="' + esc(f.placeholder || '') +
        '" autocomplete="off" spellcheck="false">';
    }
    return '<label class="cn-field"><span>' + esc(f.label) +
      (f.required ? '（必填）' : '') + '</span>' + control +
      (f.help ? '<small>' + esc(f.help) + '</small>' : '') + '</label>';
  }

  // 点卡片直接进配置：保存真落盘；OAuth 型另有「去授权」真跳转。
  window.openConnectorModal = async function (idOrName) {
    if (!cache) await load();
    const c = find(idOrName);
    if (!c) { if (typeof toast === 'function') toast('连接器目录还没读到，请稍后再试'); return; }
    const icon = iconOf(c);
    const soon = c.availability !== 'available';
    openPlugModal(
      '<div class="plug-modal-head cn-modal-head"><span class="conn-tile" aria-hidden="true">' +
      icon + '</span><div><h2>' + esc(c.name) +
      (soon ? ' <span class="cn-soon">即将推出</span>' : '') + '</h2>' +
      '<div class="plug-modal-meta">' + esc(metaText(c)) + '</div></div></div>' +
      (c.availability_note ? '<p class="cn-note">' + esc(c.availability_note) + '</p>' : '') +
      (c.id === 'rea-reverse'
        ? '<div class="cn-rea"><button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaDetect">检测工具</button> ' +
          '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaProbe">验证 MCP 连接</button> ' +
          '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnReaSkillInstall">安装内置技能</button>' +
          '<div class="cn-meta" id="cnReaOut" role="status">先确认用途并保存，再检测工具；只分析自有或已授权软件。</div></div>'
        : '') +
      '<form id="cnConfigForm">' + (c.fields || []).map((f) => fieldHtml(c, f)).join('') +
      '<p class="cn-error" id="cnConfigError" role="alert"></p>' +
      (c.tools && c.tools.length ? '<details class="cn-tools-box" id="cnToolsBox"><summary>测试调用工具（' + c.tools.length + ' 个）</summary>' +
        '<label class="cn-field"><span>选择工具</span><select id="cnToolSel">' +
        c.tools.map((t, i) => '<option value="' + i + '">' + esc(t.name) + '</option>').join('') + '</select></label>' +
        '<p class="cn-note" id="cnToolDesc"></p><div id="cnToolArgs"></div>' +
        '<div style="display:flex;gap:8px;margin:8px 0"><button type="button" class="btn btn-secondary btn-sm" id="cnToolRun">执行工具</button></div>' +
        '<pre class="cn-tool-out" id="cnToolOut" role="status">尚未执行</pre></details>' : '') +
      '<div class="plug-modal-actions">' +
      '<button type="button" class="plug-btn-ghost btn btn-secondary" data-plug-close>取消</button>' +
      (c.enabled || c.configured || hasSavedConfig(c) || Object.values(c.secrets || {}).some((s) => s && s.set)
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary cn-danger-btn" id="cnDisconnect">断开并清除凭据</button>' : '') +
      (c.custom ? '<button type="button" class="plug-btn-ghost btn btn-secondary cn-danger-btn" id="cnDeleteCustom">删除自定义</button>' : '') +
      (c.auth_type === 'oauth'
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnAuthorize">去授权</button>'
        : '') +
      (!soon
        ? '<button type="button" class="plug-btn-ghost btn btn-secondary" id="cnToggle">' +
          (c.enabled ? '停用' : '启用') + '</button>'
        : '') +
      '<button type="submit" class="plug-btn-primary btn btn-primary" data-plug-primary id="cnSave">保存配置</button>' +
      '</div></form>',
      '连接器「' + c.name + '」配置');
    const form = document.getElementById('cnConfigForm');
    const errBox = document.getElementById('cnConfigError');
    const collect = () => {
      const values = {};
      form.querySelectorAll('[data-cn-field]').forEach((input) => {
        if (input.disabled) return;
        const v = input.value.trim();
        // 密钥留空=不改已存密钥，绝不把空串发给后端（后端空串=清除）。
        if (input.dataset.cnSecret && v === '') return;
        values[input.dataset.cnField] = v;
      });
      return values;
    };
    const save = async () => {
      const r = await api({ action: 'configure', id: c.id, values: collect() });
      const i = cache.findIndex((x) => x.id === c.id);
      if (i >= 0 && r.connector) cache[i] = r.connector;
      return r.connector || c;
    };
    form.addEventListener('submit', async (e) => {
      e.preventDefault();
      errBox.textContent = '';
      try {
        await save();
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        if (typeof toast === 'function') {
          toast(soon ? '已保存「' + c.name + '」配置；该连接器即将推出，接通后可启用'
                     : '已保存「' + c.name + '」配置');
        }
      } catch (err) { errBox.textContent = String(err && err.message || err); }
    });
    const authBtn = document.getElementById('cnAuthorize');
    if (authBtn) authBtn.addEventListener('click', async () => {
      errBox.textContent = '';
      authBtn.disabled = true;
      try {
        await save(); // 先存刚填的 Client ID/AppID，授权跳转才用得上
        const r = await api({ action: 'authorize', id: c.id });
        if (!r.authorize_url) throw new Error('后端没有返回授权地址');
        window.open(r.authorize_url, '_blank');
        if (typeof toast === 'function') {
          toast('已打开「' + c.name + '」授权页' +
            (r.note ? '；' + r.note : ''));
        }
      } catch (err) {
        // 缺 Client ID/AppID 等真实原因直接摆在配置弹窗里，不装已授权。
        errBox.textContent = String(err && err.message || err);
      } finally { authBtn.disabled = false; }
    });
    // 已真接通的连接器可启用/停用；启用前先保存配置（后端校验必填）。
    const toggleBtn = document.getElementById('cnToggle');
    if (toggleBtn) toggleBtn.addEventListener('click', async () => {
      toggleBtn.disabled = true; errBox.textContent = '';
      try {
        await save();
        const r = await api({ action: 'toggle', id: c.id, enabled: !c.enabled });
        const i = cache.findIndex((x) => x.id === c.id);
        if (i >= 0 && r.connector) cache[i] = r.connector;
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        if (typeof toast === 'function') toast(r.connector && r.connector.enabled ? '已启用「' + c.name + '」' : '已停用「' + c.name + '」');
      } catch (err) { errBox.textContent = String(err && err.message || err); toggleBtn.disabled = false; }
    });
    // 断开并清除配置/DPAPI 密钥：后端 action=delete 删除配置与凭据，不删内置定义。
    const discBtn = document.getElementById('cnDisconnect');
    if (discBtn) discBtn.addEventListener('click', async () => {
      if (!window.confirm('确认断开「' + c.name + '」并清除本机已保存的配置与加密凭据？')) return;
      discBtn.disabled = true; errBox.textContent = '';
      try {
        await api({ action: 'delete', id: c.id });
        await load(true);
        closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        toast('已断开「' + c.name + '」并清除本机凭据');
      } catch (err) { errBox.textContent = '断开失败：' + String(err && err.message || err); discBtn.disabled = false; }
    });
    const delCustomBtn = document.getElementById('cnDeleteCustom');
    if (delCustomBtn) delCustomBtn.addEventListener('click', async () => {
      if (!window.confirm('确认删除自定义连接器「' + c.name + '」及其配置与凭据？')) return;
      delCustomBtn.disabled = true; errBox.textContent = '';
      try {
        const r = await fetch('/migration/ecosystem', {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ action: 'delete_connector', connector_id: c.id })
        });
        if (!r.ok) throw new Error((await r.text()).trim() || ('HTTP ' + r.status));
        await load(true); closePlugModal();
        if (typeof renderPlugins === 'function') renderPlugins();
        toast('已删除自定义连接器「' + c.name + '」');
      } catch (err) { errBox.textContent = '删除失败：' + String(err && err.message || err); delCustomBtn.disabled = false; }
    });
    const toolSel = document.getElementById('cnToolSel');
    if (toolSel) {
      const renderToolFields = () => {
        const t = (c.tools || [])[Number(toolSel.value)] || { params: {} };
        document.getElementById('cnToolDesc').textContent = t.description || '';
        const params = t.params && typeof t.params === 'object' ? Object.entries(t.params) : [];
        document.getElementById('cnToolArgs').innerHTML = params.length
          ? params.map(([k, spec]) => {
              const desc = spec && typeof spec === 'object' ? (spec.description || JSON.stringify(spec)) : String(spec || '');
              return '<label class="cn-field"><span>' + esc(k) + '</span><input type="text" data-ct-arg="' + esc(k) + '" placeholder="' + esc(desc) + '" autocomplete="off"></label>';
            }).join('')
          : '<p class="cn-note">该工具无需参数，可直接执行。</p>';
      };
      toolSel.addEventListener('change', renderToolFields);
      renderToolFields();
      document.getElementById('cnToolRun').addEventListener('click', async (ev) => {
        const runBtn = ev.currentTarget;
        const t = (c.tools || [])[Number(toolSel.value)];
        const args = {};
        document.querySelectorAll('#cnToolArgs [data-ct-arg]').forEach((inp) => {
          if (inp.value.trim() !== '') args[inp.dataset.ctArg] = inp.value;
        });
        runBtn.disabled = true; errBox.textContent = '';
        document.getElementById('cnToolOut').textContent = '正在调用 ' + (t && t.name || '') + '…';
        try {
          const r = await api({ action: 'call_tool', id: c.id, tool: t && t.name, args });
          const status = r && (r.status || '');
          const notDone = r && (r.ok === false || status === 'waiting_approval' || r.executed === false || r.pending_authorization);
          document.getElementById('cnToolOut').textContent =
            (notDone ? '【未执行完成】' : '【后端返回】') + '\n' + JSON.stringify(r, null, 2);
        } catch (err) {
          document.getElementById('cnToolOut').textContent = '调用失败：' + String(err && err.message || err);
        } finally { runBtn.disabled = false; }
      });
    }
    // REA：检测逐项列状态+安装引导；验证真启动 MCP 握手并报工具数。
    const reaOut = document.getElementById('cnReaOut');
    const reaApi = async (action) => {
      const r = await fetch('/migration/rea', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ action })
      });
      const data = await r.json().catch(() => null);
      if (!r.ok) throw new Error((data && data.error) || ('请求失败 ' + r.status));
      return data;
    };
    const detectBtn = document.getElementById('cnReaDetect');
    if (detectBtn) detectBtn.addEventListener('click', async () => {
      detectBtn.disabled = true; reaOut.textContent = '正在检测本机逆向工具…';
      try {
        const r = await reaApi('detect');
        reaOut.innerHTML = '<div>REA ' + esc(r.version) + ' · ' + esc(r.note) + '</div>' +
          (r.tools || []).map((t) =>
            '<div>' + (t.detected ? '已检测到' : '未检测到') + '：' + esc(t.name) +
            (t.version ? '（' + esc(t.version) + '）' : '') +
            (t.required ? ' · 必需' : ' · 按目标选装') + '</div>' +
            (t.detected ? '' : '<div>安装引导：' + esc(t.hint) + '（来源：' + esc(t.source) + '）</div>')
          ).join('');
      } catch (err) { reaOut.textContent = '检测失败：' + err.message; }
      finally { detectBtn.disabled = false; }
    });
    // 内置 REA 技能装进技能库（原独立旧页入口迁到这里，旧页已删）。
    const skillBtn = document.getElementById('cnReaSkillInstall');
    if (skillBtn) skillBtn.addEventListener('click', async () => {
      skillBtn.disabled = true; reaOut.textContent = '正在安装内置技能…';
      try {
        const r = await reaApi('skill-install');
        reaOut.textContent = (r.already_installed ? '已安装过。' : '已安装。') + (r.note || '');
      } catch (err) { reaOut.textContent = '安装失败：' + err.message; }
      finally { skillBtn.disabled = false; }
    });
    const probeBtn = document.getElementById('cnReaProbe');
    if (probeBtn) probeBtn.addEventListener('click', async () => {
      probeBtn.disabled = true;
      reaOut.textContent = '正在启动 REA MCP 并握手（首次运行要下载 rea-agents 包，可能要一两分钟）…';
      try {
        await save(); // 先存版本/引擎路径，握手才用得上
        const r = await reaApi('mcp-probe');
        reaOut.textContent = r.ok
          ? 'MCP 已真接通：' + r.server + ' ' + r.version + '，共 ' + r.tool_count +
            ' 个工具（如 ' + (r.sample_tools || []).slice(0, 5).join('、') + '）。' + r.note
          : 'MCP 未接通：' + (r.note || '握手未完成');
      } catch (err) { reaOut.textContent = 'MCP 验证失败：' + err.message; }
      finally { probeBtn.disabled = false; }
    });
  };

  // 捕获阶段拦截：卡片/配置按钮/+菜单连接器行都直达配置，
  // 不让 index.html 的假切换/假连接/选芯片逻辑先跑。
  document.addEventListener('click', (e) => {
    const btn = e.target.closest && e.target.closest('[data-conn-config]');
    const card = e.target.closest && e.target.closest('[data-connector-id]');
    const row = e.target.closest && e.target.closest('.conn-item');
    if (!btn && !card && !row) return;
    e.preventDefault();
    e.stopPropagation();
    const id = btn ? btn.dataset.connConfig
      : card ? card.dataset.connectorId
      : (row.querySelector('.conn-name') || {}).textContent;
    if (id) window.openConnectorModal(id);
  }, true);
  document.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' && e.key !== ' ') return;
    const card = e.target.closest && e.target.closest('[data-connector-id]');
    if (card && e.target === card) {
      e.preventDefault();
      window.openConnectorModal(card.dataset.connectorId);
    }
  });

  syncPlusMenu();
  load();
})();
