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
    if (!reply.ok) throw new Error(({400:invalid, 409:duplicate})[reply.status] || ioError);
    return reply.json();
  };
  window.__yanbanWails = {
    invoke(command, args) {
      if (command === 'preferences_get') return request('/migration/preferences');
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
