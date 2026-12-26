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
    const media = matchMedia("(prefers-color-scheme: dark)"); window.__yanbanWails.invoke("preferences_get").then(prefs => { const apply = () => { const html = document.documentElement; const theme = prefs.appearance === "system" ? (media.matches ? "dark" : "light") : prefs.appearance; html.dataset.theme = theme; html.style.colorScheme = theme; html.dataset.fontStep = String(prefs.font_scale); html.style.setProperty("--wails-preview-scale", [0.87,0.94,1,1.07,1.16,1.29][prefs.font_scale - 1]); }; apply(); if (prefs.appearance === "system") media.addEventListener("change", apply); }).catch(error => window.toast?.(String(error)));
    Promise.all([window.__yanbanWails.invoke("preferences_get"),window.__yanbanWails.invoke("project_list")]).then(()=>requestAnimationFrame(()=>requestAnimationFrame(()=>{if(page.isConnected) fetch("/migration/app-ready",{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"}).catch(()=>{});}))).catch(()=>{});
    const bv=document.getElementById('brandVersion'); if(bv)bv.textContent='1.3.18';
    const nav=document.getElementById('nav');
    if(nav&&!nav.querySelector('[data-wails-nav]')){
      const items=[['chat','对话','./wails-chat.html'],['schedule','定时任务','./wails-schedule.html'],['usage','使用情况','./wails-usage.html'],['provider','模型设置','./wails-provider.html'],['magpie','Magpie','./wails-magpie.html'],['cloud','外观设置','./wails-cloud.html']];
      const paths={chat:'<path d="M21 12a8 8 0 0 1-8 8H4l2-3a8 8 0 1 1 15-5z"/>',schedule:'<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',usage:'<path d="M4 20V10M10 20V4M16 20v-8M21 20H3"/>',provider:'<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M9 9h6v6H9z"/>',magpie:'<path d="M4 17c5 0 12-6 14-13-6 1-12 6-13 11M4 17l-1 4 4-2"/>',cloud:'<circle cx="12" cy="12" r="4"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3"/>'};
      for(const [id,label,href] of items){const a=document.createElement('a');a.className='nav-item';a.dataset.wailsNav=id;a.href=href;a.style.textDecoration='none';a.innerHTML='<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round">'+paths[id]+'</svg><span>'+label+'</span>';a.style.height='36px';a.style.boxSizing='border-box';nav.appendChild(a);}
    }
  }, {once:true});
})();
