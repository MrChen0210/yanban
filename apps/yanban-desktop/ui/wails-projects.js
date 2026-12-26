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
  const style = document.createElement("style"); style.textContent = 'html[data-yanban-wails="projects"] #sidebar, html[data-yanban-wails="projects"] .topbar, html[data-yanban-wails="projects"] #scroll > :not(#projectsPage) {display:none!important} html[data-yanban-wails="projects"] :is(#projectsPage,#projOverlay,#confirmOverlay) {zoom:var(--wails-preview-scale,1)}'; document.head.appendChild(style);
  document.addEventListener('DOMContentLoaded', () => {
    const page = document.getElementById('projectsPage');
    if (!page) return;
    const note = document.createElement('p'); note.className = 'yb-preview-links';
    note.textContent = 'Go + Wails \u5f00\u53d1\u9884\u89c8\uff1a\u4ec5\u9879\u76ee\u7ba1\u7406\u548c\u5916\u89c2\u8bbe\u7f6e\u3002 ';
    const link = document.createElement('a');
    link.href = './wails-cloud.html';
    link.textContent = '\u5916\u89c2\u8bbe\u7f6e';
    note.appendChild(link);
    const chatLink = document.createElement("a"); chatLink.href = "./wails-chat.html"; chatLink.textContent = "\u4f1a\u8bdd\u9884\u89c8"; note.append(" | ", chatLink);
    const roomLink = document.createElement("a"); roomLink.href = "./wails-room.html"; roomLink.textContent = "\u52a9\u7406\u534f\u4f5c"; note.append(" | ", roomLink);
    page.prepend(note);
    const media = matchMedia("(prefers-color-scheme: dark)"); window.__yanbanWails.invoke("preferences_get").then(prefs => { const apply = () => { const html = document.documentElement; const theme = prefs.appearance === "system" ? (media.matches ? "dark" : "light") : prefs.appearance; html.dataset.theme = theme; html.style.colorScheme = theme; html.dataset.fontStep = String(prefs.font_scale); html.style.setProperty("--wails-preview-scale", [0.87,0.94,1,1.07,1.16,1.29][prefs.font_scale - 1]); }; apply(); if (prefs.appearance === "system") media.addEventListener("change", apply); }).catch(error => window.toast?.(String(error)));
    window.openProjects?.(); Promise.all([window.__yanbanWails.invoke("preferences_get"),window.__yanbanWails.invoke("project_list")]).then(()=>requestAnimationFrame(()=>requestAnimationFrame(()=>{if(page.isConnected&&page.classList.contains("on")) fetch("/migration/app-ready",{method:"POST",headers:{"Content-Type":"application/json"},body:"{}"}).catch(()=>{});}))).catch(()=>{});
  }, {once:true});
})();
