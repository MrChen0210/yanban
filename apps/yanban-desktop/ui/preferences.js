// UI rendering only. Source catalogues, validation and preferences belong to Rust.
(() => {
  const $=id=>document.getElementById(id),invoke=(c,p)=>window.__TAURI__.core.invoke(c,p);
  const el=(tag,cls,text)=>{const x=document.createElement(tag);if(cls)x.className=cls;if(text!==undefined)x.textContent=text;return x;};
  let registry={channels:[]},prefs=null,choice=null,focusedChannel='xingchi',focusedModel='',busy=false,saving=Promise.resolve();
  const labels={unconfigured:'未配置',available:'可用',unavailable:'不可达',not_installed:'未安装',not_logged_in:'未登录',error:'异常',unsupported:'缺少接缝',platform_blocked:'平台限制',blocked:'阻塞'};
  const paths={star:'M12 2l2.8 6.2L22 11l-7.2 2.8L12 21l-2.8-7.2L2 11l7.2-2.8Z',gateway:'M4 5h16v5H4zM4 14h16v5H4zM8 8h.1M8 17h.1',codex:'M8 6L2 12l6 6M16 6l6 6-6 6M14 3l-4 18',orbit:'M20 4C9-1-1 14 5 20S26 10 20 4ZM5 4c-4 5 8 18 14 16M9 9l6 6',spark:'M12 2v20M2 12h20M5 5l14 14M5 19L19 5',grid:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',cloud:'M7 18h11a4 4 0 0 0 1-8 7 7 0 0 0-13-1 4.5 4.5 0 0 0 1 9Z',local:'M3 4h18v13H3zM8 21h8M12 17v4'};
  function mark(c){const x=el('span','channel-mark');x.setAttribute('aria-hidden','true');const svg=document.createElementNS('http://www.w3.org/2000/svg','svg');svg.setAttribute('viewBox','0 0 24 24');const p=document.createElementNS(svg.namespaceURI,'path');p.setAttribute('d',paths[c?.icon]||paths.cloud);svg.append(p);x.append(svg);return x;}
  const usable=c=>c.enabled&&c.status==='available';
  function channels(){return registry.channels||[];}
  function options(){return channels().flatMap(c=>c.models.length?c.models.flatMap(m=>(m.efforts.length?m.efforts:[{value:null}]).map(e=>({channel:c.id,model:m.id,effort:e.value,label:`${m.name} · ${e.value||'未提供等级'} · ${c.name}`,disabled:!usable(c)}))):[{channel:c.id,model:'',label:`${c.name} · ${labels[c.status]||c.status}`,disabled:true}]);}
  function value(x){return `${x.channel}|${x.model}|${x.effort||''}`;}
  function parse(v){const [channel,model,effort]=v.split('|');return {channel,model,effort:effort||null};}
  function fallback(){const o=options();return o.find(x=>!x.disabled&&x.channel==='xingchi'&&x.effort==='persistent')||o.find(x=>!x.disabled)||null;}
  function currentChoice(){return choice||fallback();}
  function sync(){
    const x=currentChoice();if(!x){$('picker-label').textContent=busy?'探测模型中…':'选择模型';return;}
    const c=channels().find(c=>c.id===x.channel);$('picker-label').textContent=`${x.model}${x.effort?' · '+x.effort:''}`;
    $('model').value=value(x);modelChoice=value(x);
    $('picker-trigger').title=`${c?.name||x.channel} · ${x.model} · ${x.effort||'来源未提供等级'}`;
  }
  function applyPrefs(){if(!prefs)return;let theme=prefs.appearance;if(theme==='system')theme=matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';document.documentElement.dataset.theme=theme;document.documentElement.style.setProperty('--reading-size',prefs.text_size==='large'?'18px':'15px');$('appearance').value=prefs.appearance;for(const b of themes.children)b.setAttribute('aria-pressed',String(b.value===prefs.appearance));$('preference-size').value=prefs.text_size;$('preference-shortcut').value=prefs.send_shortcut;$('preference-timeout').value=prefs.timeout_seconds;}
  function change(mutator){saving=saving.catch(()=>{}).then(async()=>{const next=JSON.parse(JSON.stringify(prefs));mutator(next);try{prefs=await invoke('save_preferences',{value:next});applyPrefs();$('settings-save-status').textContent='已保存到本机 · 重启后生效保持';}catch(e){$('settings-save-status').textContent=String(e);throw e;}});return saving;}
  async function choose(c,m,e){if(!usable(c))return;const prev=choice;const next={channel:c.id,model:m.id,effort:e};try{
    if(current?.current_task_id&&['running','queued','paused'].includes(current.state)){
      const s=await invoke('switch_task_model',{taskId:current.current_task_id,channelId:c.id,model:m.id,reasoningEffort:e});renderSession(s,true);notice(s.pending_model?'已保存模型和等级，当前请求完成后下一轮生效':'已切换，任务下一轮使用新模型和等级');
    }
    choice=next;sync();renderPicker();await change(p=>{p.default_channel=c.id;p.default_model=m.id;p.default_effort=e;});
  }catch(err){choice=prev;sync();notice(String(err));}}
  const picker=el('div','model-picker');picker.id='model-picker';picker.innerHTML='<button id="picker-trigger" class="picker-trigger" aria-haspopup="dialog" aria-expanded="false"><span id="picker-label" class="picker-label">探测模型中…</span></button><section id="picker-popup" class="picker-popup hidden" role="dialog" aria-label="智能体、模型与思考等级"><div class="picker-head"><strong>选择模型</strong><button id="picker-settings">管理通道</button></div><div class="picker-body"><div id="provider-rail" class="provider-rail" role="tablist" aria-label="智能体与通道"></div><div id="picker-detail" class="picker-detail"></div></div><div class="picker-footer"><span id="picker-switch-note">选择本次任务的模型与等级</span><button id="picker-refresh">重新探测</button></div></section>';
  $('composer-model-picker').append(picker);
  function renderPicker(){
    const rail=$('provider-rail');rail.replaceChildren();
    for(const c of channels()){
      const b=el('button','provider-icon'+(c.id===focusedChannel?' selected':'')+(!usable(c)?' unavailable':''));b.id='provider-'+c.id.split(':').join('-');b.title=`${c.name} · ${labels[c.status]||c.status}`;b.setAttribute('role','tab');b.setAttribute('aria-label',b.title);b.setAttribute('aria-selected',String(c.id===focusedChannel));b.append(mark(c),el('span','provider-name',c.name));b.onclick=()=>{focusedChannel=c.id;focusedModel='';renderPicker();};rail.append(b);
    }
    const d=$('picker-detail');d.replaceChildren();const c=channels().find(c=>c.id===focusedChannel);if(!c){d.append(el('p','empty-levels',busy?'正在读取真实通道目录…':'点击重新探测获取通道状态'));return;}
    d.append(el('h3',null,c.name),el('p','channel-state',`${c.enabled?'':'已停用 · '}${labels[c.status]||c.status} · ${c.detail}`));
    const list=el('div','picker-model-list');d.append(list);
    let selected=c.models.find(m=>m.id===focusedModel)||c.models.find(m=>m.id===currentChoice()?.model)||c.models[0];
    for(const m of c.models){const b=el('button','picker-model-item'+(selected?.id===m.id?' selected':''));b.disabled=!usable(c);b.append(el('span',null,m.name),el('small',null,selected?.id===m.id?'✓':''));b.title=m.id;b.onclick=()=>{focusedModel=m.id;const e=currentChoice()?.model===m.id&&currentChoice()?.channel===c.id?currentChoice().effort:m.efforts.find(e=>e.value==='persistent')?.value||m.default_effort||m.efforts[0]?.value||null;choose(c,m,e);};list.append(b);}
    d.append(el('p','effort-caption','思考等级 · 来源原值'));
    const levels=el('div','effort-list');levels.id='picker-levels';d.append(levels);
    if(selected?.efforts.length){for(const e of selected.efforts){const b=el('button','effort-option'+(currentChoice()?.channel===c.id&&currentChoice()?.model===selected.id&&currentChoice()?.effort===e.value?' selected':''),e.value);b.disabled=!usable(c);b.title=e.description;b.onclick=()=>choose(c,selected,e.value);levels.append(b);}d.append(el('p','picker-source',selected.effort_source));}
    else levels.append(el('p','empty-levels',selected?'来源未提供等级 · 此通道发送时不附加思考参数':'无模型目录，无法读取等级；安装/登录并探测后显示来源原值'));
    d.append(el('p','picker-source',c.catalogue_source||c.guidance));if(!usable(c)){const b=el('button','text-button','前往配置 / 安装指引');b.onclick=()=>openSettings(c.kind==='cli'?'cli':'channels');d.append(b);}
    $('picker-switch-note').textContent=current?.pending_model?`下一轮：${current.pending_model} · ${current.pending_effort||'无等级'}`:['running','queued','paused'].includes(current?.state)?'切换应用于当前任务下一轮；已发出的请求继续完成':'选择本次任务的模型与等级';
  }
  function togglePicker(open){$('picker-popup').classList.toggle('hidden',!open);$('picker-trigger').setAttribute('aria-expanded',String(open));if(open){focusedChannel=currentChoice()?.channel||'xingchi';renderPicker();$('provider-rail').querySelector('.selected')?.scrollIntoView({block:'nearest'});$('picker-detail').querySelector('.picker-model-item.selected')?.scrollIntoView({block:'nearest'});$('picker-detail').querySelector('.picker-model-item.selected')?.scrollIntoView({block:'nearest'});}}
  $('picker-trigger').onclick=()=>togglePicker($('picker-popup').classList.contains('hidden'));$('picker-settings').onclick=()=>{togglePicker(false);openSettings('channels');};
  $('picker-refresh').onclick=()=>discover();document.addEventListener('click',e=>{if(!e.composedPath().includes(picker))togglePicker(false);});
  const sections=[['general','通用'],['appearance','外观'],['channels','模型通道'],['cli','智能体 CLI'],['ecosystem','生态管理'],['schedule','定时'],['library','资料库'],['usage','用量'],['updates','更新'],['pairing','配对总控'],['sync','数据同步'],['about','关于']];
  const glyphs={
    search:'M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5 6 6', close:'M5 5l14 14M19 5 5 19', next:'m9 5 7 7-7 7',
    general:'M3 7h4m5 0h9M3 17h10m5 0h3M12 7a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0Zm6 10a2.5 2.5 0 1 1-5 0 2.5 2.5 0 1 1 5 0Z',
    appearance:'M12 3a9 9 0 0 0 0 18c2.1 0 2.6-1.1 1.8-2.8-1-2 .3-3.2 2.2-3.2h1a4 4 0 0 0 4-4c0-4.6-4.4-8-9-8Zm-5 8h.5M10 7.5h.5M15 8h.5M17 11h.5',
    channels:'m12 3 10 5-10 5L2 8Zm-9 9.5 9 4.5 9-4.5M3 17l9 4.5 9-4.5',
    cli:'M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Zm2 5 3 3-3 3m6 0h4',
    ecosystem:'M4 4h6v6H4zm10 10h6v6h-6zM4 14h6v6H4zm13-11v8m-4-4h8',
    updates:'M12 3v12m-5-5 5 5 5-5M4 15v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3',
    pairing:'m10 8 3-3a4.2 4.2 0 1 1 6 6l-3 3m-2 2-3 3a4.2 4.2 0 1 1-6-6l3-3m0 6 8-8',
    sync:'M4 10a8 8 0 0 1 13.6-3.6L20 9m0-5v5h-5m5 5a8 8 0 0 1-13.6 3.6L4 15m0 5v-5h5',
    about:'M21 12a9 9 0 1 1-18 0 9 9 0 1 1 18 0ZM12 11v6m0-10v.5',
    system:'M3 4h18v13H3zM12 17v4m-4 0h8', light:'M16.5 12a4.5 4.5 0 1 1-9 0 4.5 4.5 0 1 1 9 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5',
    dark:'M20 15A9 9 0 0 1 9 4a8.6 8.6 0 1 0 11 11Z'
  };
  // Only local, static icon keys are used here. Reuse the workbench symbols where available.
  function icon(id){
    const body=glyphs[id]?'<path d="'+glyphs[id]+'"/>':'<use href="#nav-'+id+'-icon"/>';
    return '<svg class="settings-icon" viewBox="0 0 24 24" aria-hidden="true">'+body+'</svg>';
  }
  const overlay=el('div','settings-overlay hidden');overlay.id='settings-overlay';overlay.setAttribute('role','dialog');overlay.setAttribute('aria-modal','true');overlay.setAttribute('aria-labelledby','settings-title');
  overlay.innerHTML=`<div class="settings-window">
    <header class="settings-top">
      <span class="settings-brand"><svg class="leaf" viewBox="0 0 52 52" aria-hidden="true"><use href="#yanban-leaf"/></svg>设置</span>
      <p id="settings-save-status" class="settings-save-status" role="status">偏好保存在本机</p>
      <button id="settings-close" class="settings-close" aria-label="关闭设置" title="关闭设置 (Esc)">${icon('close')}</button>
    </header>
    <aside class="settings-navigation">
      <label class="settings-search">${icon('search')}<input id="settings-search" type="search" placeholder="搜索设置" aria-label="搜索设置分区"></label>
      <nav id="settings-navigation" aria-label="设置分区"></nav>
      <p id="settings-no-match" role="status" hidden>未找到相关分区</p>
      <p class="settings-key"><span>Ctrl + Shift + ,</span><span>Esc 关闭</span></p>
    </aside>
    <div id="settings-scroll" class="settings-scroll"><h1 id="settings-title">通用</h1></div>
  </div>`;
  document.body.append(overlay);const pages={};let activeSettings='general',portal=null,previousFocus=null,previousScrolls=[];
  const search=$('settings-search');
  const keywords={general:'快捷键 发送 超时',appearance:'文字 大小 主题 深色 浅色',channels:'星驰 Magpie 网关 API',cli:'Codex Antigravity agy Claude Code WorkBuddy 路径',ecosystem:'技能 专家 连接器',schedule:'任务',library:'文本',usage:'额度',updates:'版本',pairing:'Muse 令牌 小豆 MCP 助理 扫码 中继 解绑'};
  for(const [id,name] of sections){
    const b=el('button','settings-nav-button',name);b.id='settings-nav-'+id;
    b.insertAdjacentHTML('afterbegin',icon(id));b.onclick=()=>showSettings(id);
    $('settings-navigation').append(b);
    const p=el('section','preferences-page hidden');p.id='preferences-'+id;p.setAttribute('aria-label',name);
    pages[id]=p;$('settings-scroll').append(p);
  }
  function filterSections(){
    const q=search.value.trim().toLowerCase();let found=false;
    for(const [id,name] of sections){
      const b=$('settings-nav-'+id);
      b.hidden=!(name+' '+(keywords[id]||'')).toLowerCase().includes(q);
      b.classList.toggle('start-group',!q&&['channels','ecosystem','updates'].includes(id));
      if(!b.hidden)found=true;
    }
    $('settings-no-match').hidden=found;
  }
  search.oninput=filterSections;
  search.onkeydown=e=>{if(e.key==='Enter'&&!e.isComposing)$('settings-navigation').querySelector('button:not([hidden])')?.click();};
  filterSections();
  const describe=(id,text)=>pages[id].append(el('p','preferences-description',text));
  describe('general','按照你的习惯发送任务。每次请求都有超时；CLI、直连与网关共用三任务并发队列。');
  pages.general.insertAdjacentHTML('beforeend','<div class="setting-row"><span>发送快捷键<small>输入框即时生效；Shift+Enter 始终换行</small></span><select id="preference-shortcut"><option value="enter">Enter 发送</option><option value="ctrl_enter">Ctrl+Enter 发送</option></select></div><div class="setting-row"><span>模型任务超时<small>10–300 秒；到期中止请求或 CLI 进程</small></span><label><input id="preference-timeout" type="number" min="10" max="300" step="1" aria-label="模型任务超时秒数"> 秒</label></div>');
  describe('appearance','淡蓝桌面布局与研伴蓝。外观和对话文字大小会保存到本机。');
  const appearance=$('appearance');appearance.append(new Option('跟随系统','system'));pages.appearance.append(appearance.closest('.setting-row'));
  const themes=el('div','theme-options');themes.setAttribute('role','group');themes.setAttribute('aria-label','外观');
  for(const value of ['system','light','dark']){
    const button=el('button');button.value=value;button.innerHTML=icon(value);
    button.title=appearance.querySelector('option[value="'+value+'"]').textContent;
    button.setAttribute('aria-label',button.title);
    button.onclick=()=>{appearance.value=value;appearance.dispatchEvent(new Event('change'));};
    themes.append(button);
  }
  appearance.hidden=true;appearance.after(themes);
  pages.appearance.insertAdjacentHTML('beforeend','<div class="setting-row"><span>对话文字<small>调整对话正文与输入框</small></span><select id="preference-size"><option value="normal">标准</option><option value="large">较大</option></select></div>');
  describe('channels','模型来自各自真实目录；提供方与模型分层。没有报告思考等级时明确显示“未提供等级”。启停仅影响此通道。');
  describe('cli','自动发现 PATH 与已知安装路径，也可以指定可执行文件。版本、授权和模型目录分别探测；测试连接会真实运行一轮任务。');
  for(const id of ['channels','cli']){
    const tools=el('div','settings-actions');
    const refresh=el('button','text-button','重新探测全部');refresh.id='registry-refresh-'+id;
    refresh.onclick=()=>discover();tools.append(refresh);
    if(id==='cli'){
      const link=el('button','settings-link','星驰与 Magpie 通道');
      link.insertAdjacentHTML('beforeend',icon('next'));link.onclick=()=>showSettings('channels');tools.append(link);
    }
    const root=el('div');root.id='registry-'+id;pages[id].append(tools,root);
  }
  pages.channels.append($('magpie-config').closest('.settings-card'));
  describe('ecosystem','保留专家单选、技能多选及连接器真实状态；从这里进入已验收的管理页面。');
  function entry(root,title,desc,click,id){const b=el('button','settings-entry');if(id)b.id=id;const text=el('span');text.append(el('strong',null,title),el('small',null,desc));b.append(text);b.insertAdjacentHTML('beforeend',icon('next'));b.onclick=click;root.append(b);return b;}
  entry(pages.ecosystem,'专家与专家团','单选专家、自定义专家及组团',()=>{closeSettings();openPanel('ecosystem');},'settings-experts');
  entry(pages.ecosystem,'技能库','多选技能、安装与启停',()=>{closeSettings();openPanel('skills');window.SkillHub.show();},'settings-skills');
  entry(pages.ecosystem,'连接器','探测、授权及真实工具状态',()=>{closeSettings();openPanel('connectors');window.ConnectorHub.show();},'settings-connectors');
  window.mountPairing(pages.pairing);
  window.__TAURI__.event.listen('paired-action',async ({payload})=>{
    if(['set_preference','set_channel_enabled','set_default_model','discover_models'].includes(payload)){
      await window.ModelUI.syncRegistry();applyPrefs();
    }
    if(payload.includes('task')||payload==='recent_action')renderSession(await invoke('session_state'),true);
    if(payload.includes('skill')||payload.includes('expert')||payload.includes('connector'))await refreshApp();
  });
  describe('updates','仅接收通过 Muse 验证的版本。配置通道后，启动时和每小时自动检查并下载。');pages.updates.append($('update-status').closest('.settings-card'));
  describe('sync','任务、生态、通道选择和偏好使用同一 Rust 数据契约。跨设备同步传输及冲突处理尚未实现。');pages.sync.append(el('p','exception-note','本机持久化已启用；Windows/Android 使用相同 schema。CLI 路径、凭据环境变量及本机地址不进入便携设置。当前没有可启用的云同步服务，因此这里不提供无效开关。'));
  const aboutBrand=el('div','about-brand');
  aboutBrand.innerHTML='<svg class="leaf" viewBox="0 0 52 52" aria-hidden="true"><use href="#yanban-leaf"/></svg>';
  const aboutVersion=el('p','preferences-description','研伴 · Rust 共用核心');
  aboutBrand.append(aboutVersion);
  pages.about.append(aboutBrand);
  invoke('update_status').then(s=>{aboutVersion.textContent='研伴 '+s.current_version+' · '+s.channel+' · Rust 共用核心';}).catch(()=>{});
  pages.about.append(el('p','exception-note','模型选择器与整页设置采用独立实现的 DOM、CSS 和 SVG。未使用 WorkBuddy / Claude 的代码、图标或素材。图标以提供方/通道形状表达，尚未取得可分发的原版提供方图标。Android 原生桌面 CLI 受沙箱限制，缺少远端执行接缝时明确阻塞。'));
  function releasePortal(){if(!portal)return;portal.parent.insertBefore(portal.node,portal.next);portal.node.classList.toggle('hidden',portal.hidden);portal=null;window.UsagePage?.leave();}
  async function showSettings(id){
    releasePortal();activeSettings=id;
    if(search.value){search.value='';filterSections();}
    for(const [key,p]of Object.entries(pages)){
      p.classList.toggle('hidden',key!==id);
      const button=$('settings-nav-'+key);
      button.classList.toggle('selected',key===id);
      if(key===id)button.setAttribute('aria-current','page');else button.removeAttribute('aria-current');
    }
    $('settings-nav-'+id).scrollIntoView({block:'nearest'});
    $('settings-title').textContent=sections.find(x=>x[0]===id)[1];$('settings-scroll').scrollTop=0;
    if(['schedule','library','usage'].includes(id)){const node=$('panel-'+id);portal={node,parent:node.parentNode,next:node.nextSibling,hidden:node.classList.contains('hidden')};pages[id].classList.add('settings-portal');pages[id].append(node);node.classList.remove('hidden');if(id==='schedule')await loadSchedules();if(id==='library')await loadLibrary($('library-search').value);if(id==='usage')await window.UsagePage.enter();}
    if(id==='channels'||id==='cli')renderRegistry();if(id==='pairing'){window.PairingPage.open();await refreshApp();renderMuse();}applyPrefs();
  }
  async function openSettings(id=activeSettings){togglePicker(false);if(overlay.classList.contains('hidden')){previousFocus=document.activeElement;previousScrolls=[...$('app').querySelectorAll('#sidebar,#task-list,#stream,#page-panel,#expert-viewport,#expert-categories,#context-panel,.dir-categories,.reasoning-body,.rich-text pre,.rich-text table')].filter(x=>x.scrollTop||x.scrollLeft).map(node=>({node,top:node.scrollTop,left:node.scrollLeft}));$('app').inert=true;overlay.classList.remove('hidden');document.body.classList.add('settings-dialog-open');}await showSettings(id);$('settings-close').focus();}
  function closeSettings(){releasePortal();search.value='';filterSections();overlay.classList.add('hidden');document.body.classList.remove('settings-dialog-open');$('app').inert=false;previousFocus?.focus({preventScroll:true});for(const {node,top,left}of previousScrolls){node.scrollTop=top;node.scrollLeft=left;}}
  $('settings-close').onclick=closeSettings;overlay.onclick=e=>{if(e.target===overlay)closeSettings();};
  document.addEventListener('keydown',e=>{if(e.ctrlKey&&e.shiftKey&&(e.code==='Comma'||e.key===',')){e.preventDefault();openSettings();}else if(e.key==='Escape'){if(!overlay.classList.contains('hidden')){e.preventDefault();closeSettings();}else togglePicker(false);}else if(e.key==='Tab'&&!overlay.classList.contains('hidden')){const a=[...overlay.querySelectorAll('button,input,select,textarea,a[href]')].filter(x=>!x.disabled&&x.getClientRects().length);if(e.shiftKey&&document.activeElement===a[0]){e.preventDefault();a[a.length-1]?.focus();}else if(!e.shiftKey&&document.activeElement===a[a.length-1]){e.preventDefault();a[0]?.focus();}}});
  $('appearance').onchange=()=>change(p=>{p.appearance=$('appearance').value;});$('preference-size').onchange=()=>change(p=>{p.text_size=$('preference-size').value;});$('preference-shortcut').onchange=()=>change(p=>{p.send_shortcut=$('preference-shortcut').value;});$('preference-timeout').onchange=()=>change(p=>{p.timeout_seconds=Number($('preference-timeout').value);});
  async function renderRegistry(){
    for(const id of ['channels','cli'])$('registry-'+id).replaceChildren();
    for(const c of channels()){
      const card=el('section','registry-card');card.id='registry-card-'+c.id.split(':').join('-');const head=el('div','registry-card-head');const strong=el('strong',null,c.name);const label=el('label');const enabled=el('input');enabled.type='checkbox';enabled.setAttribute('role','switch');enabled.checked=c.enabled;enabled.id='channel-enabled-'+c.id.split(':').join('-');enabled.setAttribute('aria-label','启用 '+c.name);enabled.onchange=()=>change(p=>{p.channels[c.id]={enabled:enabled.checked,executable:'',endpoint:'',key_env:'',...p.channels[c.id],enabled:enabled.checked};}).then(()=>{c.enabled=enabled.checked;renderModelSelects();sync();renderPicker();});label.append('启用',enabled);head.append(mark(c),strong,label);card.append(head);
      const dl=el('dl','registry-meta');for(const [k,v]of [['状态',`${labels[c.status]||c.status} · ${c.detail}`],['可执行路径',c.executable|| (c.kind==='cli'?'未找到':'网络服务，无需本地可执行文件')],['路径来源',c.path_source],['版本',c.version||'来源未报告'],['目录来源',c.catalogue_source||'尚无可用目录']])dl.append(el('dt',null,k),el('dd',null,v));card.append(dl);
      const pref=prefs?.channels[c.id]||{};
      if(c.kind==='cli') {const row=el('div','registry-path');const input=el('input');input.id='cli-path-'+c.id;input.placeholder='自动发现；或填写绝对 .exe 路径';input.value=pref.executable||'';input.setAttribute('aria-label',c.name+' 手动路径');const save=el('button','text-button','保存路径并探测');save.onclick=async()=>{await change(p=>{p.channels[c.id]={enabled:c.enabled,endpoint:'',key_env:'',...p.channels[c.id],executable:input.value.trim()};});await discover();};row.append(input,save);card.append(row);}
      else if(!c.id.startsWith('magpie')&&c.id!=='xingchi'){const row=el('div','registry-path');const url=el('input');url.value=pref.endpoint||'';url.placeholder=c.id==='ollama'?'http://127.0.0.1:11434':c.id==='lmstudio'?'http://127.0.0.1:1234/v1':'https://…/v1';url.setAttribute('aria-label',c.name+' API地址');const env=el('input');env.value=pref.key_env||'';env.placeholder='凭据环境变量名';env.setAttribute('aria-label',c.name+' 凭据环境变量名');const b=el('button','text-button','保存');b.onclick=async()=>{await change(p=>{p.channels[c.id]={enabled:c.enabled,executable:'',...p.channels[c.id],endpoint:url.value.trim(),key_env:env.value.trim()};});await discover();};row.append(url,env,b);card.append(row);}
      const details=el('details');details.append(el('summary',null,`模型与等级（${c.models.length}）`));for(const m of c.models){const x=el('div','registry-model-line');x.append(el('strong',null,m.id),el('span',null,m.efforts.length?m.efforts.map(e=>e.value).join(' / '):'来源未提供等级'),el('br'),el('small',null,m.effort_source));details.append(x);}card.append(details);
      const test=el('div','registry-test'),b=el('button','text-button','测试连接 · 真实一轮');b.id='test-'+c.id.split(':').join('-');b.disabled=!usable(c);b.title=usable(c)?'使用下方模型运行真实任务':c.guidance;const select=el('select');select.setAttribute('aria-label',c.name+' 测试模型');for(const m of c.models){for(const e of m.efforts.length?m.efforts:[{value:null}]){const o=new Option(`${m.id} · ${e.value||'未提供等级'}`,JSON.stringify({model:m.id,effort:e.value}));if(e.value==='persistent')o.selected=true;select.append(o);}}select.disabled=!usable(c);const result=el('p','registry-test-result');result.id='test-result-'+c.id.split(':').join('-');
      b.onclick=async()=>{b.disabled=true;try{const m=JSON.parse(select.value);const s=await invoke('test_model_connection',{channelId:c.id,model:m.model,reasoningEffort:m.effort});result.textContent=`任务 #${s.current_task_id} 已进入队列，等待真实回复…`;let elapsed=0;const timer=setInterval(async()=>{elapsed+=500;try{const state=await invoke('session_state'),t=state.tasks.find(t=>t.id===s.current_task_id);if(t&&['done','failed','interrupted'].includes(t.state)){clearInterval(timer);const view=await invoke('select_task',{taskId:t.id});result.textContent=`${t.state_label} · ${view.messages.filter(m=>['assistant','error'].includes(m.role)).slice(-1)[0]?.text||'无文本'}`;b.disabled=false;renderSession(view,true);}else if(elapsed>(prefs.timeout_seconds+8)*1000){clearInterval(timer);result.textContent='等待已超时，请到任务查看';b.disabled=false;}}catch(e){clearInterval(timer);result.textContent=String(e);b.disabled=false;}},500);}catch(e){result.textContent=String(e);b.disabled=false;}};
      test.append(select,b);card.append(test,result,el('p','picker-source',c.guidance));$('registry-'+(c.kind==='cli'?'cli':'channels')).append(card);
    }
  }
  async function discover(){if(busy)return;busy=true;sync();for(const id of ['registry-refresh-cli','registry-refresh-channels','picker-refresh'])$(id).disabled=true;try{registry=await invoke('discover_models');renderModelSelects();sync();renderPicker();renderRegistry();$('settings-save-status').textContent=`已探测 ${channels().length} 个智能体/通道 · ${channels().filter(usable).length} 个可用`;}catch(e){notice(String(e));$('settings-save-status').textContent=String(e);}finally{busy=false;sync();for(const id of ['registry-refresh-cli','registry-refresh-channels','picker-refresh'])$(id).disabled=false;}}
  window.ModelUI={async syncRegistry(){registry=await invoke('model_registry');prefs=await invoke('preferences');renderModelSelects();sync();renderPicker();renderRegistry();},options,parse,value,selected:currentChoice,sync,openSettings,closeSettings,discover,preferences:()=>prefs,registry:()=>registry,session(s){if(s.current_task_id){choice={channel:s.pending_channel_id||s.channel_id,model:s.pending_model||s.model,effort:s.pending_model?s.pending_effort:s.reasoning_effort};}sync();if(!$('picker-popup').classList.contains('hidden'))renderPicker();},sendOn(e){return !prefs||prefs.send_shortcut==='enter'?!e.ctrlKey:e.ctrlKey;}};
  $('settings-usage').onclick=()=>showSettings('usage');
  (async()=>{try{prefs=await invoke('preferences');choice={channel:prefs.default_channel,model:prefs.default_model,effort:prefs.default_effort};applyPrefs();registry=await invoke('model_registry');renderModelSelects();sync();renderRegistry();if(!registry.checked_at_ms)await discover();else{renderPicker();}}catch(e){notice(String(e));}})();
})();
