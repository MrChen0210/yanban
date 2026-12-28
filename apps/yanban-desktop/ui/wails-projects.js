(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const commands = new Map([
    ['project_list', 'list'], ['project_create', 'create'],
    ['project_update', 'update'], ['project_delete', 'delete']
  ]);
  const unavailable = '\u6b64\u529f\u80fd\u5c1a\u672a\u8fc1\u79fb';
  const duplicate = '\u9879\u76ee\u540d\u79f0\u91cd\u590d\u6216\u6570\u91cf\u5df2\u8fbe\u4e0a\u9650';
  const invalid = '\u9879\u76ee\u5185\u5bb9\u4e0d\u7b26\u5408\u8981\u6c42';
  const ioError = '\u65e0\u6cd5\u8bfb\u5199\u672c\u5730\u6570\u636e';
  const request = async (path, options) => {
    const reply = await fetch(path, options);
    const data = await reply.json().catch(() => ({}));
    if (!reply.ok) throw new Error((data && (data.error || data.message)) || ({400:invalid, 409:duplicate})[reply.status] || ioError);
    return data;
  };
  // 记忆页真读写：POST /migration/memory actions list/write/update/
  // delete/import。返回形状容错归一成 task6 记忆弹窗要的
  // [{id, content, pending}]，读不到就报错，不编造记忆条目。
  const memoryRecord = (item) => {
    if (typeof item === 'string') return { id: item, content: item, pending: false };
    if (!item || typeof item !== 'object') return null;
    const content = item.content ?? item.text ?? item.value ?? item.memory ?? '';
    if (!String(content).trim()) return null;
    return { ...item, id: item.id ?? item.key ?? item.uuid ?? content, content: String(content),
      pending: !!(item.pending || item.conflict || item.status === 'pending') };
  };
  const memoryList = (raw) => {
    const list = Array.isArray(raw) ? raw : (raw && (raw.items || raw.memories || raw.records || raw.data)) || [];
    return (Array.isArray(list) ? list : []).map(memoryRecord).filter(Boolean);
  };
  const memoryCall = async (action, args = {}) => {
    const raw = await request('/migration/memory', {
      method:'POST', headers:{'Content-Type':'application/json'},
      body:JSON.stringify({ ...args, action })
    });
    if (action === 'list' || action === 'import') return memoryList(raw);
    return raw;
  };
  window.__yanbanWails = {
    async invoke(command, args = {}) {
      if (command === 'preferences_get') return request('/migration/preferences');
      if (command === 'preferences_set') {
        // 设置页整包保存：Go /migration/preferences PUT 部分合并落盘，
        // 回读完整设置（含全部开关），重启后保持。
        return request('/migration/preferences', {
          method:'PUT', headers:{'Content-Type':'application/json'},
          body:JSON.stringify(args.value || {})
        });
      }
      if (command === 'economy_apply') {
        // 经济模式真生效：从后端真模型目录挑免费/低价通道设为默认模型。
        const raw = await request('/migration/models').catch(() => null);
        const list = Array.isArray(raw) ? raw : (raw && (raw.models || raw.items || raw.data)) || [];
        const entries = [];
        for (const item of list) {
          if (!item) continue;
          if (Array.isArray(item.models)) {
            for (const m of item.models) entries.push({ channel: item.id || item.channel_id || '', id: typeof m === 'string' ? m : (m.id || m.model_id || m.name || ''), free: !!(m && (m.free || m.is_free)) });
          } else {
            entries.push({ channel: item.channel || item.provider || '', id: item.id || item.model_id || item.name || '', free: !!(item.free || item.is_free) });
          }
        }
        const usable = entries.filter((e) => e.id);
        const pick = usable.find((e) => e.free) ||
          usable.find((e) => /magpie/i.test(e.channel + ' ' + e.id)) ||
          usable.find((e) => /free|flash|mini|lite/i.test(e.id));
        if (!pick) throw new Error('还没有已接通的免费/低价模型，经济模式未切换默认模型');
        let prefs = {};
        try { prefs = JSON.parse(localStorage.getItem('yanban-preferences') || '{}'); } catch {}
        prefs.default_channel = pick.channel || prefs.default_channel || '';
        prefs.default_model = pick.id;
        try { localStorage.setItem('yanban-preferences', JSON.stringify(prefs)); } catch {}
        if (window.__refreshModelCatalog) await window.__refreshModelCatalog().catch(() => {});
        return { message: '经济模式已开启，默认模型已切到 ' + pick.id };
      }
      if (command === 'knowledge_status') {
        return request('/migration/knowledge', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'status' })
        });
      }
      if (command === 'knowledge_set_auto_ingest') {
        const r = await request('/migration/knowledge', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'auto_ingest_set', enabled: !!args.enabled })
        });
        return !!r.auto_ingest;
      }
      if (command === 'redaction_log_list') {
        return request('/migration/redact', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'log_list', limit: args.limit || 50 })
        });
      }
      if (command === 'redaction_words_get') {
        return request('/migration/redact', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'words_get' })
        });
      }
      if (command === 'redaction_words_set') {
        return request('/migration/redact', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'words_set', words: args.words || [] })
        });
      }
      if (command === 'data_export' || command === 'data_export_dialog') {
        // 自选位置：填完整 .zip 路径后真导出到该路径；取消抛「未选择」
        // 让界面如实报已取消，不悄悄改导出到默认位置。
        let outPath = '';
        if (command === 'data_export_dialog') {
          const name = String(args.defaultFileName || '研伴备份.zip');
          if (typeof window.showModal !== 'function') {
            throw new Error('自选位置输入框未就绪；可先用默认位置导出，再移动备份文件');
          }
          const answer = await window.showModal({
            title: '导出到自选位置',
            text: '填写备份压缩包的完整保存路径（.zip 结尾），例如 D:\\备份\\' + name,
            input: true, placeholder: 'D:\\备份\\' + name, okText: '导出到这里',
          });
          if (answer === null || answer === undefined || !String(answer).trim()) {
            throw new Error('未选择保存位置，已取消导出');
          }
          outPath = String(answer).trim();
          if (!/\.zip$/i.test(outPath)) throw new Error('保存路径须以 .zip 结尾：' + outPath);
        }
        const r = await request('/migration/ecosystem', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify(outPath ? { action:'export_user_data', out_path: outPath } : { action:'export_user_data' })
        });
        const path = r.path || r.out_path || (r.manifest && r.manifest.path) || outPath;
        if (!path) throw new Error('导出完成但后端未返回路径');
        return path;
      }
      if (command === 'data_clear') {
        return request('/migration/ecosystem', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'clear_user_data', confirm: !!args.confirm })
        });
      }
      if (command === 'memory_conflict_resolve') {
        // 保留本机版本 = 以当前内容真写回共享记忆库。
        return memoryCall('update', { id: args.id, content: args.content ?? '', text: args.content ?? '' });
      }
      if (command === 'memory_list') return memoryCall('list');
      if (command === 'memory_write' || command === 'memory_add') {
        return memoryCall('write', { content: args.content ?? args.text ?? '', text: args.text ?? args.content ?? '' });
      }
      if (command === 'memory_update') {
        return memoryCall('update', { id: args.id, content: args.content ?? '', text: args.content ?? '' });
      }
      if (command === 'memory_delete') return memoryCall('delete', { id: args.id });
      if (command === 'memory_import') {
        const lines = Array.isArray(args.lines) ? args.lines : [];
        return memoryCall('import', { lines, items: lines });
      }
      if (command === 'redaction_preview') {
        // 数据管理页「试一试脱敏」接 Go /migration/redact 真脱敏；
        // mapping 含原值不回给界面，只回 masked 与按类型计数。
        return request('/migration/redact', {
          method:'POST', headers:{'Content-Type':'application/json'},
          body:JSON.stringify({ action:'mask', text: args.text ?? '' })
        }).then((r) => {
          const counts = {};
          Object.keys((r && r.mapping) || {}).forEach((k) => {
            const label = k.replace(/^\[|\]$/g, '').replace(/_\d+$/, '');
            counts[label] = (counts[label] || 0) + 1;
          });
          return { masked: (r && r.masked) || '', counts: Object.entries(counts) };
        });
      }
      if (!commands.has(command)) return Promise.reject(new Error(unavailable));
      return request('/migration/projects', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({...args, action:commands.get(command)})
      });
    }
  };
  // 项目列表统一到后端：旧版 localStorage 项目（yanban-projects-v1）
  // 启动时逐个迁进 project_create（同名已存在视为已迁），全部处理完
  // 清除本地键；迁移失败保留本地键下次重试，不丢数据、不双写。
  async function migrateLegacyProjects() {
    let legacy = [];
    try { legacy = JSON.parse(localStorage.getItem('yanban-projects-v1') || '[]') || []; } catch { legacy = []; }
    if (!Array.isArray(legacy) || !legacy.length) {
      try { localStorage.removeItem('yanban-projects-v1'); } catch {}
      return;
    }
    const existing = await window.__yanbanWails.invoke('project_list');
    const names = new Set((existing || []).map((pr) => String(pr.name || '').trim()));
    for (const item of legacy) {
      const name = String((item && item.name) || '').trim();
      if (!name || names.has(name)) continue;
      await window.__yanbanWails.invoke('project_create', {
        name, description: String(item.desc || item.description || ''), instructions: String(item.instructions || ''),
      });
      names.add(name);
    }
    try { localStorage.removeItem('yanban-projects-v1'); } catch {}
  }
  migrateLegacyProjects().catch(() => { /* 保留本地键，下次启动重试 */ });
  document.documentElement.dataset.yanbanWails = 'projects'; document.documentElement.dataset.ybPage = 'projects';
  document.addEventListener('DOMContentLoaded', () => {
    const page = document.getElementById('projectsPage');
    if (!page) return;
    const media = matchMedia("(prefers-color-scheme: dark)"); window.__yanbanWails.invoke("preferences_get").then(prefs => { const apply = () => { const html = document.documentElement; const theme = prefs.appearance === "system" ? (media.matches ? "dark" : "light") : prefs.appearance; html.dataset.theme = theme; html.style.colorScheme = theme; const step = Math.max(1, Math.min(6, Number(prefs.font_scale) || 3)); const scale = [0.87,0.94,1,1.07,1.16,1.29][step - 1]; html.dataset.fontStep = String(step); html.style.setProperty("--font-scale", String(scale)); document.documentElement.style.zoom = String(scale); }; apply(); if (prefs.appearance === "system") media.addEventListener("change", apply); }).catch(error => window.toast?.(String(error)));
    Promise.all([window.__yanbanWails.invoke("preferences_get"),window.__yanbanWails.invoke("project_list")]).then(()=>requestAnimationFrame(()=>requestAnimationFrame(()=>{if(page.isConnected) fetch("/migration/app-ready",{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"}).catch(()=>{});}))).catch(()=>{});
  }, {once:true});

  // 对话自动入库：开启时每轮对话完成后把整段对话以固定文件名
  // import 进知识库（后端同名自动更新去重）；失败如实提示，不假装入库。
  let autoIngestBusy = false;
  window.addEventListener('yanban:task-done', async (event) => {
    const detail = (event && event.detail) || {};
    if (!detail.ok || !detail.convId || autoIngestBusy) return;
    autoIngestBusy = true;
    try {
      const st = await request('/migration/knowledge', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({ action:'status' })
      }).catch(() => null);
      if (!st || !st.auto_ingest) return;
      const conv = await request('/migration/chat', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({ action:'get', id: detail.convId })
      });
      const messages = (conv && conv.messages) || [];
      if (!messages.length) return;
      const title = String(conv.title || detail.title || '未命名对话').trim();
      const lines = ['# ' + title, ''];
      for (const m of messages) {
        lines.push(m.role === 'user' ? '## 主人' : '## 研伴', '', String(m.content || ''), '');
      }
      const bytes = new TextEncoder().encode(lines.join('\n'));
      let bin = '';
      for (let i = 0; i < bytes.length; i += 0x8000) {
        bin += String.fromCharCode.apply(null, bytes.subarray(i, i + 0x8000));
      }
      await request('/migration/knowledge', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({
          action:'import',
          name: '对话自动入库-' + String(detail.convId).slice(0, 12) + '.md',
          data_base64: btoa(bin),
        })
      });
    } catch (error) {
      if (typeof window.toast === 'function') {
        window.toast('对话自动入库失败：' + String(error && error.message || error));
      }
    } finally { autoIngestBusy = false; }
  });
})();
