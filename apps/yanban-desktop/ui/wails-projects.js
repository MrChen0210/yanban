(() => {
  'use strict';
  if (window.__TAURI__ || new URLSearchParams(location.search).get('runtime') !== 'wails') return;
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
    invoke(command, args = {}) {
      if (command === 'preferences_get') return request('/migration/preferences');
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
      if (!commands.has(command)) return Promise.reject(new Error(unavailable));
      return request('/migration/projects', {
        method:'POST', headers:{'Content-Type':'application/json'},
        body:JSON.stringify({...args, action:commands.get(command)})
      });
    }
  };
  document.documentElement.dataset.yanbanWails = 'projects'; document.documentElement.dataset.ybPage = 'projects';
  document.addEventListener('DOMContentLoaded', () => {
    const page = document.getElementById('projectsPage');
    if (!page) return;
    const media = matchMedia("(prefers-color-scheme: dark)"); window.__yanbanWails.invoke("preferences_get").then(prefs => { const apply = () => { const html = document.documentElement; const theme = prefs.appearance === "system" ? (media.matches ? "dark" : "light") : prefs.appearance; html.dataset.theme = theme; html.style.colorScheme = theme; const step = Math.max(1, Math.min(6, Number(prefs.font_scale) || 3)); const scale = [0.87,0.94,1,1.07,1.16,1.29][step - 1]; html.dataset.fontStep = String(step); html.style.setProperty("--font-scale", String(scale)); document.documentElement.style.zoom = String(scale); }; apply(); if (prefs.appearance === "system") media.addEventListener("change", apply); }).catch(error => window.toast?.(String(error)));
    Promise.all([window.__yanbanWails.invoke("preferences_get"),window.__yanbanWails.invoke("project_list")]).then(()=>requestAnimationFrame(()=>requestAnimationFrame(()=>{if(page.isConnected) fetch("/migration/app-ready",{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"}).catch(()=>{});}))).catch(()=>{});
  }, {once:true});
})();
