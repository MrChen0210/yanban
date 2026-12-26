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
 if(!routes.some(([id])=>id===root.dataset.ybPage)||document.getElementById('yb-nav'))return;
 const nav=document.createElement('nav');nav.id='yb-nav';nav.setAttribute('aria-label','\u7814\u4f34\u4e3b\u5bfc\u822a');
 const brand=document.createElement('div');brand.className='yb-brand';brand.textContent='\u7814\u4f34';nav.append(brand);
 for(const [id,title,href] of routes){
  const a=document.createElement('a');a.href=href;a.className='yb-destination';a.textContent=title;a.dataset.destination=id;
  if(id===root.dataset.ybPage)a.setAttribute('aria-current','page');nav.append(a);
 }
 const footer=document.createElement('small');footer.className='yb-footer';footer.textContent='Go + Wails \u9884\u89c8';nav.append(footer);
 if(root.dataset.ybPage!=='projects'){
  const main=document.createElement('main');main.className='yb-content';
  for(const node of Array.from(document.body.childNodes)){
   if(node.nodeType===1&&!['SCRIPT','STYLE','LINK'].includes(node.tagName))main.append(node);
  }
  document.body.prepend(main);
 }
 document.body.prepend(nav);
 if(root.dataset.ybPage!=='projects'&&root.dataset.ybPage!=='cloud'){
  const preference=matchMedia('(prefers-color-scheme: dark)');
  fetch('/migration/preferences',{cache:'no-store'}).then(r=>r.ok?r.json():null).then(cfg=>{
   if(!cfg)return;
   const draw=()=>{root.dataset.theme=cfg.appearance==='system'?(preference.matches?'dark':'light'):cfg.appearance;};
   draw();if(cfg.appearance==='system')preference.addEventListener('change',draw);
  }).catch(()=>{});
 }
})();

