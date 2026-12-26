(() => {
 const root=document.documentElement;
 const routes=[
  ['projects','\u9879\u76ee','./index.html?runtime=wails'],
  ['chat','\u5bf9\u8bdd','./wails-chat.html'],
  ['room','\u52a9\u7406\u534f\u4f5c','./wails-room.html'],
  ['plugins','\u63d2\u4ef6','./wails-plugins.html'],
  ['artifacts','\u4ea7\u7269','./wails-artifacts.html'],
  ['schedule','\u5b9a\u65f6\u4efb\u52a1','./wails-schedule.html'],
  ['knowledge','\u77e5\u8bc6\u5e93','./wails-knowledge.html'],
  ['usage','\u4f7f\u7528\u60c5\u51b5','./wails-usage.html'],
  ['provider','\u6a21\u578b\u8bbe\u7f6e','./wails-provider.html'],
  ['magpie','Magpie','./wails-magpie.html'],
  ['cloud','\u5916\u89c2\u8bbe\u7f6e','./wails-cloud.html']
 ];

 const ICONS={
  projects:'<rect x="3" y="4" width="18" height="16" rx="2"/><path d="M3 9h18M8 9v11"/>',
  chat:'<path d="M21 12a8 8 0 0 1-8 8H4l2-3a8 8 0 1 1 15-5z"/>',
  room:'<circle cx="9" cy="8" r="3.5"/><path d="M2.5 20c.8-3.2 3.4-5 6.5-5s5.7 1.8 6.5 5M16 5.5a3.5 3.5 0 0 1 0 6.4M18.5 15.3c1.6.7 2.7 2.2 3.1 4.2"/>',
  plugins:'<path d="M9 3v5M15 3v5M6 8h12v4a6 6 0 0 1-12 0zM12 18v3"/>',
  artifacts:'<path d="M12 3l8 4.5v9L12 21l-8-4.5v-9zM12 12l8-4.5M12 12L4 7.5M12 12v9"/>',
  schedule:'<circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/>',
  knowledge:'<path d="M4 5a2 2 0 0 1 2-2h13v16H6a2 2 0 0 0-2 2zM4 19a2 2 0 0 1 2-2h13"/>',
  usage:'<path d="M4 20V10M10 20V4M16 20v-8M21 20H3"/>',
  provider:'<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M9 9h6v6H9zM9 1v3M15 1v3M9 20v3M15 20v3M1 9h3M1 15h3M20 9h3M20 15h3"/>',
  magpie:'<path d="M4 17c5 0 12-6 14-13-6 1-12 6-13 11M4 17l-1 4 4-2M8 13c2 2 5 3 8 2"/>',
  cloud:'<circle cx="12" cy="12" r="4"/><path d="M12 2v3M12 19v3M2 12h3M19 12h3M4.5 4.5l2 2M17.5 17.5l2 2M19.5 4.5l-2 2M6.5 17.5l-2 2"/>'
 };
 const icon=id=>'<svg width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">'+(ICONS[id]||'')+'</svg>';
 if(!routes.some(([id])=>id===root.dataset.ybPage)||document.getElementById('yb-nav'))return;
 const nav=document.createElement('nav');nav.id='yb-nav';nav.setAttribute('aria-label','\u7814\u4f34\u4e3b\u5bfc\u822a');
 const brand=document.createElement('div');brand.className='yb-brand';brand.innerHTML='<img class="yb-brand-icon" src="./yanban-icon.png" alt=""><span class="yb-brand-text"><span class="yb-brand-name">\u7814\u4f34</span><span class="yb-brand-version" data-yanban-version="">…</span></span>';nav.append(brand);
 for(const [id,title,href] of routes){
  const a=document.createElement('a');a.href=href;a.className='yb-destination';a.innerHTML=icon(id)+'<span>'+title+'</span>';a.dataset.destination=id;
  if(id===root.dataset.ybPage)a.setAttribute('aria-current','page');nav.append(a);
 }
 const footer=document.createElement('small');footer.className='yb-footer';footer.textContent='研伴 …';footer.dataset.yanbanVersion='footer';nav.append(footer);
 if(root.dataset.ybPage!=='projects'){
  const main=document.createElement('main');main.className='yb-content';
  for(const node of Array.from(document.body.childNodes)){
   if(node.nodeType===1&&!['SCRIPT','STYLE','LINK'].includes(node.tagName))main.append(node);
  }
  document.body.prepend(main);
 }
 document.body.prepend(nav);
 fetch('/migration/update',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'status'}),cache:'no-store'}).then(r=>r.ok?r.json():null).then(s=>{if(!s||!s.current_version)return;document.querySelectorAll('[data-yanban-version]').forEach(el=>{el.textContent=el.dataset.yanbanVersion==='footer'?'研伴 '+s.current_version:s.current_version;});}).catch(()=>{});
 if(root.dataset.ybPage!=='projects'&&root.dataset.ybPage!=='cloud'){
  const preference=matchMedia('(prefers-color-scheme: dark)');
  fetch('/migration/preferences',{cache:'no-store'}).then(r=>r.ok?r.json():null).then(cfg=>{
   if(!cfg)return;
   const draw=()=>{root.dataset.theme=cfg.appearance==='system'?(preference.matches?'dark':'light'):cfg.appearance;
    const step=Math.max(1,Math.min(6,Number(cfg.font_scale)||3));const scale=[0.87,0.94,1,1.07,1.16,1.29][step-1];
    root.dataset.fontStep=String(step);root.style.setProperty('--font-scale',String(scale));document.documentElement.style.zoom=String(scale);};
   draw();if(cfg.appearance==='system')preference.addEventListener('change',draw);
  }).catch(()=>{});
 }
})();

