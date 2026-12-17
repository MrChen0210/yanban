// UI rendering only. Source catalogues, validation and preferences belong to Rust.
(() => {
  const $=id=>document.getElementById(id),invoke=(c,p)=>window.__TAURI__.core.invoke(c,p);
  const el=(tag,cls,text)=>{const x=document.createElement(tag);if(cls)x.className=cls;if(text!==undefined)x.textContent=text;return x;};
  let registry={channels:[]},prefs=null,choice=null,focusedChannel='xingchi',focusedModel='',busy=false,saving=Promise.resolve();
  let registrySel={channels:'',cli:''},registryAdd=null;
  const labels={unconfigured:'未配置',available:'可用',unavailable:'不可达',not_installed:'未安装',not_logged_in:'未登录',error:'异常',unsupported:'缺少接缝',platform_blocked:'平台限制',blocked:'阻塞'};
  const paths={star:'M12 2l2.8 6.2L22 11l-7.2 2.8L12 21l-2.8-7.2L2 11l7.2-2.8Z',gateway:'M4 5h16v5H4zM4 14h16v5H4zM8 8h.1M8 17h.1',codex:'M8 6L2 12l6 6M16 6l6 6-6 6M14 3l-4 18',orbit:'M20 4C9-1-1 14 5 20S26 10 20 4ZM5 4c-4 5 8 18 14 16M9 9l6 6',spark:'M12 2v20M2 12h20M5 5l14 14M5 19L19 5',grid:'M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z',cloud:'M7 18h11a4 4 0 0 0 1-8 7 7 0 0 0-13-1 4.5 4.5 0 0 0 1 9Z',local:'M3 4h18v13H3zM8 21h8M12 17v4'};
  function mark(c){const x=el('span','channel-mark');x.setAttribute('aria-hidden','true');x.append(brandIcon(c?.brand,c?.brand_mono,'channel-brand'));return x;}
  // 品牌映射与图标数据均由 Rust 核心给出（branding.rs + branding_data.rs）。
  // 前端只负责把这些已解析好的字段渲染成 DOM，不再维护第二套映射。
  let BRAND_ICONS={};
  const effortText=v=>typeof v==='string'?v:(v?.label||v?.value||'');
  function brandIcon(brand,mono,cls){const s=brand||'default';const map=BRAND_ICONS||{};const img=el('img','brand-icon'+(cls?' '+cls:''));img.alt='';img.src=map[s]||map.default||'';if(mono)img.classList.add('mono');img.onerror=()=>{img.onerror=null;const fallback=map.default||'';if(img.src!==fallback)img.src=fallback;img.classList.add('fallback');};return img;}
  function loadBrandIcons(){invoke('brand_icons').then(map=>{BRAND_ICONS=map||{};try{renderModelSelects();renderRegistry();sync();if(!$('picker-popup').classList.contains('hidden'))renderPicker();}catch(_){}}).catch(()=>{});}
  const usable=c=>c.enabled&&c.status==='available';
  function favs(){return (prefs&&prefs.favorite_models)||[];}
  function isFav(c,m){return favs().some(f=>f.channel_id===c.id&&f.model===m.id);}
  function toggleFav(c,m){change(p=>{p.favorite_models=p.favorite_models||[];const i=p.favorite_models.findIndex(f=>f.channel_id===c.id&&f.model===m.id);if(i>=0)p.favorite_models.splice(i,1);else p.favorite_models.push({channel_id:c.id,model:m.id});}).then(()=>renderPicker()).catch(()=>{});}
  function channels(){return registry.channels||[];}
  function pickerChannels(){const all=channels();const hasMagpieGroups=all.some(c=>c.id.startsWith('magpie:')&&c.models.length);return all.filter(c=>c.models.length&&!(c.id==='magpie'&&hasMagpieGroups));}
  function options(){return channels().flatMap(c=>c.models.length?c.models.flatMap(m=>(m.efforts.length?m.efforts:[{value:null}]).map(e=>({channel:c.id,model:m.id,effort:e.value,label:`${m.name} · ${e.value||'未提供等级'} · ${c.name}`,disabled:!usable(c)}))):[{channel:c.id,model:'',label:`${c.name} · ${labels[c.status]||c.status}`,disabled:true}]);}
  function value(x){return `${x.channel}|${x.model}|${x.effort||''}`;}
  function parse(v){const [channel,model,effort]=v.split('|');return {channel,model,effort:effort||null};}
  function fallback(){const o=options();return o.find(x=>!x.disabled&&x.channel==='xingchi'&&x.effort==='persistent')||o.find(x=>!x.disabled)||null;}
  function currentChoice(){return choice||fallback();}
  function sync(){
    const x=currentChoice();const label=$('picker-label-model'),eff=$('picker-label-effort'),icon=$('picker-current-icon');
    if(!x){if(label)label.textContent=busy?'探测模型中…':'选择模型';if(eff)eff.textContent='';if(icon)icon.replaceChildren();return;}
    const c=channels().find(c=>c.id===x.channel);const m=c?.models.find(m=>m.id===x.model);
    if(label)label.textContent=m?.name||m?.id||x.model;
    if(eff)eff.textContent=effortText(m?.efforts.find(e=>e.value===x.effort)||x.effort||'');
    if(icon){icon.replaceChildren(brandIcon(m?.brand||c?.brand,m?.brand_mono,'trigger-icon'));}
    $('model').value=value(x);modelChoice=value(x);
    $('picker-trigger').title=`${c?.name||x.channel} · ${m?.name||x.model}${x.effort?' · '+x.effort:''}`;
  }
  function applyPrefs(){if(!prefs)return;let theme=prefs.appearance;if(theme==='system')theme=matchMedia('(prefers-color-scheme: dark)').matches?'dark':'light';document.documentElement.dataset.theme=theme;document.documentElement.style.setProperty('--reading-size',prefs.text_size==='large'?'18px':'15px');$('appearance').value=prefs.appearance;for(const b of themes.children)b.setAttribute('aria-pressed',String(b.value===prefs.appearance));$('preference-size').value=prefs.text_size;$('preference-shortcut').value=prefs.send_shortcut;$('preference-timeout').value=prefs.timeout_seconds;const sm=$('preference-simple');if(sm)sm.checked=!!prefs.simple_mode;const cb=$('preference-close');if(cb)cb.value=prefs.close_behavior||'ask';document.body.classList.toggle('simple-mode',!!prefs.simple_mode);}
  function change(mutator){saving=saving.catch(()=>{}).then(async()=>{const next=JSON.parse(JSON.stringify(prefs));mutator(next);try{prefs=await invoke('save_preferences',{value:next});applyPrefs();$('settings-save-status').textContent='已保存到本机 · 重启后生效保持';}catch(e){$('settings-save-status').textContent=String(e);throw e;}});return saving;}
  async function choose(c,m,e){if(!usable(c))return;const prev=choice;const next={channel:c.id,model:m.id,effort:e};try{
    if(current?.current_task_id&&['running','queued','paused'].includes(current.state)){
      const s=await invoke('switch_task_model',{taskId:current.current_task_id,channelId:c.id,model:m.id,reasoningEffort:e});renderSession(s,true);notice(s.pending_model?'已保存模型和等级，当前请求完成后下一轮生效':'已切换，任务下一轮使用新模型和等级');
    }
    choice=next;sync();renderPicker();await change(p=>{p.default_channel=c.id;p.default_model=m.id;p.default_effort=e;});togglePicker(false);
  }catch(err){choice=prev;sync();notice(String(err));}}
  const picker=el('div','model-picker');picker.id='model-picker';picker.innerHTML=`<button id="picker-trigger" class="picker-trigger" aria-haspopup="dialog" aria-expanded="false"><span id="picker-current-icon" class="picker-current-icon" aria-hidden="true"></span><span id="picker-label" class="picker-label"><span id="picker-label-model">探测模型中…</span><span id="picker-label-effort" class="picker-label-effort"></span></span><svg class="picker-chevron" viewBox="0 0 16 16" aria-hidden="true"><path d="m4 6 4 4 4-4"/></svg></button><section id="picker-popup" class="picker-popup hidden" role="dialog" aria-label="模型与思考等级"><div class="picker-head"><div class="picker-heading"><strong>选择模型</strong><small>模型和思考等级来自实际目录</small></div><button id="picker-settings">管理通道</button></div><div class="picker-body"><aside id="provider-rail" class="provider-rail" role="tablist" aria-label="提供商"></aside><section class="picker-main"><div class="picker-provider-head"><span id="picker-provider-icon" class="picker-provider-icon" aria-hidden="true"></span><div class="picker-provider-meta"><strong id="picker-provider-name"></strong><small id="picker-provider-status"></small></div></div><label class="picker-search"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M17 10a7 7 0 1 1-14 0 7 7 0 1 1 14 0Zm-2 5 6 6"/></svg><input id="picker-search" type="search" placeholder="搜索模型" aria-label="搜索模型" autocomplete="off"></label><div id="picker-model-list" class="picker-model-list" role="listbox" aria-label="模型列表"></div><div id="picker-effort-panel" class="picker-effort-panel hidden"><div class="picker-effort-head"><span>思考等级</span><small id="picker-effort-source"></small></div><div id="picker-levels" class="effort-list" role="group" aria-label="思考等级"></div><p id="picker-no-effort" class="picker-source hidden">来源未提供思考等级；选择此模型时不附加思考参数。</p></div><p id="picker-source" class="picker-source"></p></section></div><div class="picker-footer"><span id="picker-switch-note">选择本次任务的模型与等级</span><button id="picker-refresh">刷新目录</button></div></section>`;
  $('composer-model-picker').append(picker);
  let pickerQuery='';
  function renderPicker(){
    const all=pickerChannels();const rail=$('provider-rail');rail.replaceChildren();
    const current=currentChoice();
    let active=all.find(c=>c.id===focusedChannel)||all.find(c=>c.id===current?.channel)||all[0];
    if(!active){const list=$('picker-model-list');if(list)list.replaceChildren(el('p','empty-levels',busy?'正在读取真实目录…':'没有可用模型目录'));return;}
    focusedChannel=active.id;
    for(const c of all){
      const b=el('button','provider-rail-item'+(c.id===active.id?' selected':'')+(!usable(c)?' unavailable':''));b.type='button';b.id='provider-'+c.id.split(':').join('-');b.setAttribute('role','tab');b.setAttribute('aria-selected',String(c.id===active.id));b.title=`${c.name} · ${labels[c.status]||c.status} · ${c.models.length} 个模型`;
      b.append(brandIcon(c.brand,c.brand_mono,'provider-icon-img'));
      const info=el('span','provider-rail-info');info.append(el('span','provider-rail-name',c.name),el('small','provider-rail-count',`${c.models.length} 个模型`));b.append(info);
      b.onclick=()=>{focusedChannel=c.id;focusedModel='';pickerQuery='';const s=$('picker-search');if(s)s.value='';renderPicker();};
      rail.append(b);
    }
    const picon=$('picker-provider-icon');if(picon)picon.replaceChildren(brandIcon(active.brand,active.brand_mono,'provider-head-icon'));
    if($('picker-provider-name'))$('picker-provider-name').textContent=active.name;
    if($('picker-provider-status'))$('picker-provider-status').textContent=`${active.enabled?'':'已停用 · '}${labels[active.status]||active.status} · ${active.models.length} 个模型`;
    let models=active.models.slice();
    if(pickerQuery){const q=pickerQuery.toLowerCase();models=models.filter(m=>`${m.name||''} ${m.id}`.toLowerCase().includes(q));}
    const list=$('picker-model-list');list.replaceChildren();
    if(!models.length)list.append(el('p','empty-levels',pickerQuery?'没有匹配的模型':'此提供商没有模型目录'));
    for(const m of models){
      const isCurrent=current&&current.channel===active.id&&current.model===m.id;
      const row=el('button','picker-model-row'+(isCurrent?' selected':'')+(m.id===focusedModel?' focused':''));row.type='button';row.setAttribute('role','option');row.setAttribute('aria-selected',String(!!isCurrent));row.dataset.model=m.id;row.disabled=!usable(active);
      row.append(brandIcon(m.brand,m.brand_mono,'model-icon'));
      const info=el('span','picker-model-info');info.append(el('strong','picker-model-name',m.name||m.id));if((m.name||m.id)!==m.id)info.append(el('small','picker-model-id',m.id));row.append(info,el('span','picker-model-check',isCurrent?'✓':''));
      row.onclick=()=>{focusedModel=m.id;if(m.efforts.length)renderPicker();else choose(active,m,null);};
      list.append(row);
    }
    let selected=active.models.find(m=>m.id===focusedModel);
    if(!selected&&current&&current.channel===active.id)selected=active.models.find(m=>m.id===current.model);
    const panel=$('picker-effort-panel'),levels=$('picker-levels'),noEff=$('picker-no-effort');
    if(selected&&panel&&levels&&noEff){
      panel.classList.remove('hidden');if($('picker-effort-source'))$('picker-effort-source').textContent=selected.effort_source||'';levels.replaceChildren();
      if(selected.efforts.length){
        for(const e of selected.efforts){const b=el('button','effort-option'+(current&&current.channel===active.id&&current.model===selected.id&&current.effort===e.value?' selected':''),effortText(e));b.type='button';b.disabled=!usable(active);b.title=e.description?`${e.value} · ${e.description}`:e.value;b.onclick=()=>choose(active,selected,e.value);levels.append(b);}
        noEff.classList.add('hidden');
      }else noEff.classList.remove('hidden');
    }else if(panel){panel.classList.add('hidden');levels&&levels.replaceChildren();noEff&&noEff.classList.add('hidden');}
    if($('picker-source'))$('picker-source').textContent=[active.catalogue_source||active.guidance,active.detail].filter(Boolean).join(' · ');
    if(!usable(active)&&$('picker-source')){const b=el('button','text-button','前往配置 / 安装指引');b.onclick=()=>{togglePicker(false);openSettings(active.kind==='cli'?'cli':'channels');};$('picker-source').append(' ',b);}
    $('picker-switch-note').textContent=current?.pending_model?`下一轮：${current.pending_model} · ${current.pending_effort||'无等级'}`:['running','queued','paused'].includes(current?.state)?'切换应用于当前任务下一轮；已发出的请求继续完成':'选择本次任务的模型与等级';
  }
  function togglePicker(open){
    $('picker-popup').classList.toggle('hidden',!open);$('picker-trigger').setAttribute('aria-expanded',String(open));
    if(open){const cur=currentChoice();let channel=cur?.channel||pickerChannels()[0]?.id||'xingchi';if(channel==='magpie'&&cur?.model){const prefix=cur.model.split('/')[0];const group=pickerChannels().find(c=>c.id==='magpie:'+prefix);if(group)channel=group.id;}focusedChannel=channel;focusedModel=cur?.model&&cur.channel!=='magpie'?cur.model:(pickerChannels().find(c=>c.id===channel)?.models.some(m=>m.id===cur?.model)?cur.model:'');pickerQuery='';const s=$('picker-search');if(s)s.value='';renderPicker();$('provider-rail').querySelector('.selected')?.scrollIntoView({block:'nearest'});$('picker-model-list').querySelector('.selected')?.scrollIntoView({block:'nearest'});if(!busy)discover();}
  }
  $('picker-trigger').onclick=()=>togglePicker($('picker-popup').classList.contains('hidden'));$('picker-settings').onclick=()=>{togglePicker(false);openSettings('channels');};
  $('picker-refresh').onclick=()=>discover();$('picker-search').oninput=e=>{pickerQuery=e.target.value.trim();renderPicker();};document.addEventListener('click',e=>{if(!e.composedPath().includes(picker))togglePicker(false);});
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
  const keywords={general:'快捷键 发送 超时 关闭 托盘 退出',appearance:'文字 大小 主题 深色 浅色',channels:'星驰 Magpie 网关 API',cli:'Codex Antigravity agy Claude Code WorkBuddy 路径',ecosystem:'技能 专家 连接器',schedule:'任务',library:'文本',usage:'额度',updates:'版本',pairing:'Muse 令牌 小豆 MCP 助理 扫码 中继 解绑'};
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
  pages.general.insertAdjacentHTML('beforeend','<div class="setting-row"><span>发送快捷键<small>输入框即时生效；Shift+Enter 始终换行</small></span><select id="preference-shortcut"><option value="enter">Enter 发送</option><option value="ctrl_enter">Ctrl+Enter 发送</option></select></div><div class="setting-row"><span>模型任务超时<small>10–300 秒；到期中止请求或 CLI 进程</small></span><label><input id="preference-timeout" type="number" min="10" max="300" step="1" aria-label="模型任务超时秒数"> 秒</label></div><div class="setting-row"><span>关闭按钮行为<small>点窗口关闭按钮、Alt+F4 或任务栏关闭时执行；改完立即生效</small></span><select id="preference-close"><option value="ask">每次询问</option><option value="tray">最小化到托盘</option><option value="close">直接关闭</option></select></div><div class="setting-row"><span>简单模式<small>隐藏思考等级选择与快捷操作，直接使用各模型默认等级</small></span><label><input id="preference-simple" type="checkbox"> 开启</label></div>');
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
    // The refresh control lives inside renderRegistry's toolbar; here we only add the CLI cross-link.
    const root=el('div');root.id='registry-'+id;
    if(id==='cli'){
      const tools=el('div','settings-actions');
      const link=el('button','settings-link','星驰与 Magpie 通道');
      link.insertAdjacentHTML('beforeend',icon('next'));link.onclick=()=>showSettings('channels');tools.append(link);
      pages[id].append(tools);
    }
    pages[id].append(root);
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
  describe('sync','微信云同步：账号隔离命名空间与加密信封已在 Rust 核心落地并通过测试；真实微信登录 / 云托管部署 / 真机验证仍待接入，页面绝不显示虚假的“已登录”。');
  const syncWechat=el('div','settings-card');syncWechat.append(el('strong',null,'微信账号登录'),el('p','exception-note','状态：待接入。需配置微信小程序 AppID 并在云开发控制台部署；AppSecret 由你在本机安全填写，不经聊天传递。'));const wxLogin=el('button','text-button','扫码登录（待接入）');wxLogin.disabled=true;wxLogin.title='需先配置 AppID 与云开发，暂不可用';syncWechat.append(wxLogin);pages.sync.append(syncWechat);
  const syncIso=el('div','settings-card');syncIso.append(el('strong',null,'本地账号隔离'),el('p','exception-note','同步按微信 openid/unionid 派生的哈希隔离命名空间；不同账号绝不合并，跨账号解密与合并都会被拒绝。密钥只在内存派生，绝不明文落盘或写日志。'));pages.sync.append(syncIso);
  const syncRecent=el('div','settings-card');syncRecent.append(el('strong',null,'最近同步'),el('p','exception-note','云同步未启用：本机持久化正常，云端通道待接入（见跳过清单）。'));pages.sync.append(syncRecent);
  const syncDevice=el('div','settings-card');syncDevice.append(el('strong',null,'设备同步状态'));const syncBody=el('div');syncBody.id='sync-device-body';syncBody.append(el('p','exception-note','读取中…'));syncDevice.append(syncBody);pages.sync.append(syncDevice);
  async function refreshSyncDevice(){const body=$('sync-device-body');if(!body)return;body.replaceChildren();const row=(l,v)=>body.append(el('p','exception-note',l+'：'+v));try{const muse=await invoke('muse_status').catch(()=>null);const pairing=await invoke('pairing_status').catch(()=>null);if(muse){row('本机 Muse（电脑总控）',muse.enabled?(muse.listening?('在线 · 端口 '+muse.port):'已启用未监听'):'未启用');if(muse.last_auth_at_ms)row('最近鉴权',new Date(muse.last_auth_at_ms).toLocaleString());}else row('本机 Muse','不可用（IPC 未返回）');if(pairing){const b=pairing.bound;row('配对设备',b?('已绑定 '+b.assistant+(b.ready?' · 在线':' · 离线')):'未绑定');if(pairing.last_seen_ms)row('最近心跳',new Date(pairing.last_seen_ms).toLocaleString());row('本地配对端口',pairing.local_ready?('可用 · '+pairing.local_port):'不可用');row('配对中继',pairing.default_relay||'本机直连（无中继）');}else row('配对状态','不可用（IPC 未返回）');row('可执行指令','send / pause / cancel / switch_model（手机下发，电脑执行，只读状态）');}catch(e){body.append(el('p','exception-note','读取设备状态失败：'+String(e)));}}
  window.__YanbanSync={refresh:refreshSyncDevice};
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
    if(id==='channels'||id==='cli')renderRegistry();if(id==='pairing'){window.PairingPage.open();await refreshApp();renderMuse();}if(id==='sync'&&window.__YanbanSync)window.__YanbanSync.refresh();applyPrefs();
  }
  async function openSettings(id=activeSettings){togglePicker(false);if(overlay.classList.contains('hidden')){previousFocus=document.activeElement;previousScrolls=[...$('app').querySelectorAll('#sidebar,#task-list,#stream,#page-panel,#expert-viewport,#expert-categories,#context-panel,.dir-categories,.reasoning-body,.rich-text pre,.rich-text table')].filter(x=>x.scrollTop||x.scrollLeft).map(node=>({node,top:node.scrollTop,left:node.scrollLeft}));$('app').inert=true;overlay.classList.remove('hidden');document.body.classList.add('settings-dialog-open');}await showSettings(id);$('settings-close').focus();}
  function closeSettings(){releasePortal();search.value='';filterSections();overlay.classList.add('hidden');document.body.classList.remove('settings-dialog-open');$('app').inert=false;previousFocus?.focus({preventScroll:true});for(const {node,top,left}of previousScrolls){node.scrollTop=top;node.scrollLeft=left;}}
  $('settings-close').onclick=closeSettings;overlay.onclick=e=>{if(e.target===overlay)closeSettings();};
  document.addEventListener('keydown',e=>{if(e.ctrlKey&&e.shiftKey&&(e.code==='Comma'||e.key===',')){e.preventDefault();openSettings();}else if(e.key==='Escape'){if(!overlay.classList.contains('hidden')){e.preventDefault();closeSettings();}else togglePicker(false);}else if(e.key==='Tab'&&!overlay.classList.contains('hidden')){const a=[...overlay.querySelectorAll('button,input,select,textarea,a[href]')].filter(x=>!x.disabled&&x.getClientRects().length);if(e.shiftKey&&document.activeElement===a[0]){e.preventDefault();a[a.length-1]?.focus();}else if(!e.shiftKey&&document.activeElement===a[a.length-1]){e.preventDefault();a[0]?.focus();}}});
  $('appearance').onchange=()=>change(p=>{p.appearance=$('appearance').value;});$('preference-size').onchange=()=>change(p=>{p.text_size=$('preference-size').value;});$('preference-shortcut').onchange=()=>change(p=>{p.send_shortcut=$('preference-shortcut').value;});$('preference-timeout').onchange=()=>change(p=>{p.timeout_seconds=Number($('preference-timeout').value);});$('preference-close').onchange=()=>change(p=>{p.close_behavior=$('preference-close').value;});{const simple=$('preference-simple');if(simple)simple.onchange=()=>change(p=>{p.simple_mode=simple.checked;});}
  function pageOf(c){return c.kind==='cli'?'cli':'channels';}
  function channelById(id){return channels().find(c=>c.id===id)||null;}
  function isCustomChannel(id){return (prefs?.custom_channels||[]).some(x=>x.id===id);}
  function customOf(id){return (prefs?.custom_channels||[]).find(x=>x.id===id)||null;}
  function statusBadge(c){const b=el('span','provider-status');b.dataset.status=c.status||'unknown';const dot=el('span','status-dot');dot.setAttribute('aria-hidden','true');b.append(dot,el('span',null,labels[c.status]||c.status));return b;}
  function checkedAgo(ms){if(!ms)return '尚未探测';const s=Math.max(0,Math.round((Date.now()-ms)/1000));return s<60?`已检查 ${s} 秒前`:s<3600?`已检查 ${Math.round(s/60)} 分钟前`:`已检查 ${Math.round(s/3600)} 小时前`;}
  function providerList(page){
    const wrap=el('div','provider-list');wrap.setAttribute('role','list');
    const list=channels().filter(c=>pageOf(c)===page);
    if(!list.some(c=>c.id===registrySel[page]))registrySel[page]=list[0]?.id||'';
    for(const c of list){
      const row=el('div','provider-row'+(c.id===registrySel[page]?' selected':'')+(!c.enabled?' disabled':''));row.setAttribute('role','listitem');row.dataset.channel=c.id;
      const btn=el('button','provider-row-main');btn.type='button';btn.setAttribute('aria-pressed',String(c.id===registrySel[page]));
      btn.append(mark(c));
      const info=el('span','provider-row-info');
      const top=el('span','provider-row-name');top.append(el('span','provider-row-label',c.name));if(c.version)top.append(el('code','provider-version',c.version));
      const sub=el('span','provider-row-sub');sub.append(statusBadge(c),el('span','provider-count',`· ${c.models.length} 模型`));
      info.append(top,sub);btn.append(info);
      btn.onclick=()=>{registrySel[page]=c.id;registryAdd=null;renderRegistry();};
      const sw=el('input','provider-toggle');sw.type='checkbox';sw.setAttribute('role','switch');sw.checked=c.enabled;sw.setAttribute('aria-label','启用 '+c.name);
      sw.onchange=()=>change(p=>{p.channels[c.id]=Object.assign({enabled:sw.checked,executable:'',endpoint:'',key_env:''},p.channels[c.id]||{},{enabled:sw.checked});}).then(()=>{c.enabled=sw.checked;renderModelSelects();sync();renderPicker();});
      row.append(btn,sw);wrap.append(row);
    }
    if(page==='channels'){const add=el('button','provider-add');add.type='button';add.append(el('span','plus','＋'),el('span',null,'添加提供方'));add.onclick=()=>{registrySel.channels='';registryAdd={id:'',name:'',endpoint:'',key_env:'',icon:'cloud',kind:'chat'};renderRegistry();};wrap.append(add);}
    return wrap;
  }
  function providerStatusSection(c){
    const sec=el('section','provider-section');sec.append(el('h4',null,'状态'));
    const box=el('div','provider-status-line');box.append(statusBadge(c));if(c.version)box.append(el('code','provider-version',c.version));sec.append(box);
    if(c.detail)sec.append(el('p','provider-status-detail',c.detail));
    const meta=[];if(c.catalogue_source)meta.push('目录：'+c.catalogue_source);if(c.path_source&&c.kind==='cli')meta.push('路径来源：'+c.path_source);
    if(meta.length)sec.append(el('p','provider-source',meta.join(' · ')));
    return sec;
  }
  function providerConnectionSection(c){
    const sec=el('section','provider-section');sec.append(el('h4',null,'连接配置'));
    if(c.kind==='cli'){
      const pref=prefs?.channels[c.id]||{};
      const input=el('input');input.value=pref.executable||'';input.placeholder='自动发现；或填写绝对 .exe 路径';input.setAttribute('aria-label',c.name+' 手动路径');
      const save=el('button','text-button','保存路径并探测');save.onclick=async()=>{await change(p=>{p.channels[c.id]=Object.assign({enabled:c.enabled,endpoint:'',key_env:''},p.channels[c.id]||{},{executable:input.value.trim()});});await discover();};
      const row=el('div','provider-form-row');row.append(input,save);sec.append(row);
    } else if(!c.id.startsWith('magpie')&&c.id!=='xingchi'){
      const custom=isCustomChannel(c.id);const cp=custom?customOf(c.id):null;const pref=prefs?.channels[c.id]||{};
      const url=el('input');url.value=(custom?cp.endpoint:pref.endpoint)||'';url.placeholder=c.id==='ollama'?'http://127.0.0.1:11434':c.id==='lmstudio'?'http://127.0.0.1:1234/v1':'https://…/v1';url.setAttribute('aria-label',c.name+' API地址');
      const env=el('input');env.value=(custom?cp.key_env:pref.key_env)||'';env.placeholder='凭据环境变量名';env.setAttribute('aria-label',c.name+' 凭据环境变量名');
      const row=el('div','provider-form-row');let nameInp=null;
      if(custom){nameInp=el('input');nameInp.value=cp.name||'';nameInp.placeholder='显示名';nameInp.setAttribute('aria-label','显示名');row.append(nameInp);}
      const save=el('button','text-button','保存并探测');
      save.onclick=async()=>{
        if(custom){const name=(nameInp&&nameInp.value.trim())||cp.name;await change(p=>{const i=(p.custom_channels||[]).findIndex(x=>x.id===c.id);if(i>=0)p.custom_channels[i]=Object.assign({},p.custom_channels[i],{name,endpoint:url.value.trim(),key_env:env.value.trim()});});}
        else{await change(p=>{p.channels[c.id]=Object.assign({enabled:c.enabled,executable:''},p.channels[c.id]||{},{endpoint:url.value.trim(),key_env:env.value.trim()});});}
        await discover();
      };
      row.append(url,env,save);sec.append(row);
      sec.append(el('p','provider-source','只保存凭据环境变量名，密钥不进配置文件。'));
    } else {
      sec.append(el('p','provider-source',c.id==='xingchi'?'星驰直连由本机星驰配置提供，无需在此填写地址。':'Magpie 通道通过设置页顶部的导入配置接入；模型与等级随网关目录。'));
    }
    return sec;
  }
  function providerModelsSection(c){
    const sec=el('section','provider-section');sec.append(el('h4',null,`模型与等级（${c.models.length}）`));
    if(!c.models.length){sec.append(el('p','empty-levels','尚无模型目录；安装/登录后点“刷新目录”重新探测。'));return sec;}
    for(const m of c.models){
      const line=el('div','provider-model');
      const nm=el('div','provider-model-name');nm.append(el('strong',null,m.name||m.id));if((m.name||m.id)!==m.id)nm.append(el('code','provider-model-id',m.id));
      const lv=el('div','provider-levels');
      if(m.efforts.length){for(const e of m.efforts){const chip=el('span','level-chip',e.value);if(e.description)chip.title=e.description;lv.append(chip);}}
      else lv.append(el('span','level-none','来源未提供等级'));
      line.append(nm,lv);if(m.effort_source)line.append(el('small','provider-source',m.effort_source));
      sec.append(line);
    }
    return sec;
  }
  function providerTestSection(c){
    const sec=el('section','provider-section');sec.append(el('h4',null,'测试连接'));
    const row=el('div','registry-test');
    const select=el('select');select.setAttribute('aria-label',c.name+' 测试模型');
    for(const m of c.models){for(const e of (m.efforts.length?m.efforts:[{value:null}])){const o=new Option(`${m.id} · ${e.value||'未提供等级'}`,JSON.stringify({model:m.id,effort:e.value}));if(e.value==='persistent')o.selected=true;select.append(o);}}
    if(!c.models.length)select.disabled=true;
    const b=el('button','text-button','测试连接 · 真实一轮');b.disabled=!usable(c);b.title=usable(c)?'使用所选模型运行真实任务并回显结果':c.guidance;
    const result=el('p','registry-test-result');
    b.onclick=async()=>{if(!select.value)return;b.disabled=true;try{const m=JSON.parse(select.value);const s=await invoke('test_model_connection',{channelId:c.id,model:m.model,reasoningEffort:m.effort});result.textContent=`任务 #${s.current_task_id} 已进入队列，等待真实回复…`;let elapsed=0;const timer=setInterval(async()=>{elapsed+=500;try{const state=await invoke('session_state'),t=state.tasks.find(t=>t.id===s.current_task_id);if(t&&['done','failed','interrupted'].includes(t.state)){clearInterval(timer);const view=await invoke('select_task',{taskId:t.id});result.textContent=`${t.state_label} · ${view.messages.filter(x=>['assistant','error'].includes(x.role)).slice(-1)[0]?.text||'无文本'}`;b.disabled=false;renderSession(view,true);}else if(elapsed>(prefs.timeout_seconds+8)*1000){clearInterval(timer);result.textContent='等待已超时，请到任务查看';b.disabled=false;}}catch(e){clearInterval(timer);result.textContent=String(e);b.disabled=false;}},500);}catch(e){result.textContent=String(e);b.disabled=false;}};
    row.append(select,b);sec.append(row,result);return sec;
  }
  function providerCustomForm(draft){
    const isEdit=(prefs?.custom_channels||[]).some(x=>x.id===draft.id);
    const detail=el('div','provider-detail');
    const head=el('header','provider-detail-head');head.append(el('h3',null,isEdit?'编辑自定义提供方':'添加自定义提供方'));detail.append(head);
    const form=el('div','provider-form');
    const field=(label,node)=>{const l=el('label','provider-field');l.append(el('span','provider-field-label',label),node);return l;};
    const name=el('input');name.value=draft.name||'';name.placeholder='例如：我的 OpenAI 兼容端点';
    const id=el('input');id.value=draft.id||'';id.placeholder='标识（字母数字-_，不以数字开头），如 my-endpoint';id.disabled=isEdit;
    const endpoint=el('input');endpoint.value=draft.endpoint||'';endpoint.placeholder='https://api.example.com/v1';
    const keyenv=el('input');keyenv.value=draft.key_env||'';keyenv.placeholder='凭据环境变量名（不填明文密钥）';
    const iconSel=el('select');for(const k of ['cloud','star','gateway','spark','grid','local','orbit','codex']){iconSel.append(new Option(k,k));}iconSel.value=draft.icon||'cloud';
    form.append(field('名称',name),field('标识',id),field('API 地址',endpoint),field('凭据环境变量名',keyenv),field('图标',iconSel));
    const note=el('p','picker-source','自定义提供方按 OpenAI 兼容接口（GET /models + /chat/completions）真实探测与对话；只保存凭据环境变量名，密钥不进配置文件。');
    const bar=el('div','provider-form-actions');
    const save=el('button','text-button primary','保存并探测');
    save.onclick=async()=>{
      const v={id:id.value.trim(),name:name.value.trim(),kind:'chat',endpoint:endpoint.value.trim(),key_env:keyenv.value.trim(),icon:iconSel.value||'cloud'};
      if(!v.name||!v.id||!v.endpoint){note.textContent='名称、标识、API 地址均需填写';return;}
      await change(p=>{p.custom_channels=p.custom_channels||[];const i=p.custom_channels.findIndex(x=>x.id===v.id);if(i>=0)p.custom_channels[i]=v;else p.custom_channels.push(v);p.channels[v.id]=Object.assign({enabled:true,executable:'',endpoint:'',key_env:''},p.channels[v.id]||{},{enabled:true});});
      registryAdd=null;registrySel.channels=v.id;await discover();
    };
    const cancel=el('button','text-button','取消');cancel.onclick=()=>{registryAdd=null;renderRegistry();};
    bar.append(save,cancel);form.append(note,bar);detail.append(form);return detail;
  }
  async function removeCustomProvider(id){
    const cp=customOf(id);if(!cp)return;
    let ok=true;
    if(window.showModal){ok=await window.showModal({title:'删除自定义提供方',text:`删除「${cp.name}」？其地址与配置将被移除。`,okText:'删除',danger:true});}
    else if(window.confirm){ok=window.confirm(`删除自定义提供方「${cp.name}」？其地址与配置将被移除。`);}
    if(!ok)return;
    await change(p=>{p.custom_channels=(p.custom_channels||[]).filter(x=>x.id!==id);delete p.channels[id];});
    if(registrySel.channels===id)registrySel.channels='';
    registry=await invoke('model_registry');renderModelSelects();sync();renderPicker();renderRegistry();
  }
  function providerDetail(page){
    if(page==='channels'&&registryAdd)return providerCustomForm(registryAdd);
    const c=channelById(registrySel[page])||channels().filter(x=>pageOf(x)===page)[0];
    const detail=el('div','provider-detail');
    if(!c){detail.append(el('p','empty-levels','选择左侧提供方查看详情'));return detail;}
    registrySel[page]=c.id;
    const head=el('header','provider-detail-head');
    const title=el('div','provider-detail-title');title.append(mark(c),el('h3',null,c.name));head.append(title);
    const actions=el('div','provider-detail-actions');
    if(isCustomChannel(c.id)){const del=el('button','text-button danger','删除');del.onclick=()=>removeCustomProvider(c.id);actions.append(del);}
    head.append(actions);detail.append(head);
    detail.append(providerStatusSection(c),providerConnectionSection(c),providerModelsSection(c),providerTestSection(c));
    if(c.guidance)detail.append(el('p','picker-source',c.guidance));
    return detail;
  }
  async function renderRegistry(){
    for(const id of ['channels','cli']){
      const root=$('registry-'+id);if(!root)continue;root.replaceChildren();
      const bar=el('div','provider-toolbar');
      const refresh=el('button','text-button');refresh.id='registry-refresh-'+id;refresh.textContent='刷新目录';refresh.onclick=()=>discover();
      const checked=el('span','provider-checked',checkedAgo(registry.checked_at_ms));checked.id='registry-checked-'+id;
      bar.append(refresh,checked);root.append(bar);
      const layout=el('div','provider-layout');
      layout.append(providerList(id),providerDetail(id));
      root.append(layout);
    }
  }
  async function discover(){if(busy)return;busy=true;sync();const btns=['registry-refresh-cli','registry-refresh-channels','picker-refresh'].map(id=>$(id)).filter(Boolean);btns.forEach(b=>b.disabled=true);try{registry=await invoke('discover_models');renderModelSelects();sync();renderPicker();renderRegistry();$('settings-save-status').textContent=`已探测 ${channels().length} 个智能体/通道 · ${channels().filter(usable).length} 个可用`;}catch(e){notice(String(e));$('settings-save-status').textContent=String(e);}finally{busy=false;sync();btns.forEach(b=>b.disabled=false);}}
  window.ModelUI={async syncRegistry(){registry=await invoke('model_registry');prefs=await invoke('preferences');renderModelSelects();sync();renderPicker();renderRegistry();document.dispatchEvent(new CustomEvent('yanban-registry-updated'));},
    async setEnabled(id,on){await change(p=>{p.channels=p.channels||{};p.channels[id]=Object.assign({enabled:!!on,executable:'',endpoint:'',key_env:''},p.channels[id]||{},{enabled:!!on});});const c=channels().find(c=>c.id===id);if(c)c.enabled=!!on;renderModelSelects();sync();renderPicker();renderRegistry();document.dispatchEvent(new CustomEvent('yanban-registry-updated'));},
    async setDefault(channelId,modelId,effort){await change(p=>{p.default_channel=channelId;p.default_model=modelId;p.default_effort=effort||null;});const c=channels().find(c=>c.id===channelId);const m=c&&c.models.find(m=>m.id===modelId);if(m){choice={channel:channelId,model:modelId,effort:effort||null};}renderModelSelects();sync();renderPicker();renderRegistry();document.dispatchEvent(new CustomEvent('yanban-registry-updated'));},
    on(fn){const h=()=>{try{fn();}catch(_){}};document.addEventListener('yanban-registry-updated',h);return ()=>document.removeEventListener('yanban-registry-updated',h);},
    options,parse,value,selected:currentChoice,sync,openSettings,closeSettings,discover,preferences:()=>prefs,registry:()=>registry,channel:channelById,mark(id){const c=typeof id==='string'?(channelById(id)||{icon:'cloud'}):id;return mark(c);},brandIcon,brandIcons:()=>BRAND_ICONS,effortText,focusProvider(id){focusedChannel=id;focusedModel='';renderPicker();},session(s){if(s.current_task_id){choice={channel:s.pending_channel_id||s.channel_id,model:s.pending_model||s.model,effort:s.pending_model?s.pending_effort:s.reasoning_effort};}sync();if(!$('picker-popup').classList.contains('hidden'))renderPicker();},sendOn(e){return !prefs||prefs.send_shortcut==='enter'?!e.ctrlKey:e.ctrlKey;}};
  $('settings-usage').onclick=()=>showSettings('usage');
  loadBrandIcons();
  (async()=>{try{prefs=await invoke('preferences');choice={channel:prefs.default_channel,model:prefs.default_model,effort:prefs.default_effort};applyPrefs();registry=await invoke('model_registry');renderModelSelects();sync();renderRegistry();if(!registry.checked_at_ms)await discover();else{renderPicker();}}catch(e){notice(String(e));}})();
})();
