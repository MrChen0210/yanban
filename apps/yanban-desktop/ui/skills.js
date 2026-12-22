/* Shared view and IPC glue. Installation, validation, policy and injection are Rust. */
(() => {
  const ipc=(cmd,args={})=>window.__TAURI__.core.invoke(cmd,args);
  const n=(tag,text,cls)=>{const el=document.createElement(tag);if(text!==undefined)el.textContent=text;if(cls)el.className=cls;return el;};
  const b=(text,id,fn,cls)=>{const el=n('button',text,'sk-button'+(cls?' '+cls:''));el.id=id;el.type='button';el.onclick=async()=>{el.disabled=true;try{await fn();}catch(e){notice(String(e));}finally{el.disabled=false;}};return el;};
  let view,scope='',query='',category='',chosen;
  const root=n('section',undefined,'panel-content hidden');root.id='panel-skills';
  const head=n('div',undefined,'sk-head');head.append(n('h1','技能库','sk-title'));
  const tools=n('div',undefined,'sk-tools');tools.append(b('安装技能','skill-install',()=>install()),b('全部更新','skill-update-all',update));head.append(tools);
  const info=n('p','','sk-muted');info.id='skill-count';
  const orderBox=n('div',undefined,'sk-order');
  orderBox.append(n('strong','技能注入顺序'),n('span','默认提示 → 专家提示 → 技能块（<yanban-skills>） → 资料库片段 → 连接器状态 → AGENTS 规则'));
  orderBox.append(n('span','触发条件随技能块交给模型按需应用；停用的技能不注入、不触发。'));
  orderBox.append(n('span','正在注入（当前选择）：'),n('pre','','sk-order-preview'));
  const controls=n('div',undefined,'sk-controls');
  const search=n('input'),agents=n('select');
  search.id='skill-search';search.type='search';search.placeholder='搜索名称、描述和触发说明';search.setAttribute('aria-label','搜索技能');
  agents.id='skill-scope';agents.setAttribute('aria-label','选择技能作用范围');
  search.oninput=()=>{query=search.value.toLowerCase();renderCards();};
  agents.onchange=()=>{scope=agents.value;render();};
  controls.append(search,agents);
  const catRow=n('div',undefined,'sk-cats');catRow.id='skill-categories';catRow.setAttribute('role','tablist');catRow.setAttribute('aria-label','技能分类');
  const status=n('p','','sk-status');status.id='skill-notice';status.setAttribute('role','status');
  const cards=n('div',undefined,'sk-grid');cards.id='skill-list';const results=n('div');results.id='skill-update-results';
  root.append(head,n('p','技能指令会在发送时注入请求：默认提示层打底，专家提示叠加，再注入所选技能与连接器状态，互不覆盖。','sk-muted'),info,orderBox,controls,catRow,status,results,cards);
  const dialog=n('dialog',undefined,'sk-dialog');dialog.id='skill-dialog';dialog.setAttribute('aria-label','技能管理');document.body.append(dialog);
  function notice(text){status.textContent=text;const s=document.getElementById('skill-dialog-status');if(s)s.textContent=text;}
  function modal(title){dialog.replaceChildren();const x=b('×','skill-close',()=>dialog.close());x.setAttribute('aria-label','取消');x.title='取消';x.style.cssText='position:absolute;top:10px;right:12px;width:30px;height:30px;border-radius:8px;font-size:18px;line-height:1';dialog.style.position='relative';dialog.append(x,n('h2',title));const body=n('div',undefined,'sk-dialog-body');dialog.append(body);const s=n('p','','sk-status');s.id='skill-dialog-status';s.setAttribute('role','status');dialog.append(s);if(!dialog.open)dialog.showModal();return body;}
  function field(host,label,id,value=''){const l=n('label',label),el=n('input');el.id=id;el.value=value;l.append(el);host.append(l);return el;}
  async function refresh(){view=await ipc('skill_library');const app=await ipc('app_state');window.dispatchEvent(new CustomEvent('skill-data',{detail:app}));render();}
  function render(){
    if(!view)return;
    const value=agents.value;agents.replaceChildren();const opt=(parent,value,label)=>{const o=n('option',label);o.value=value;parent.append(o);};
    opt(agents,'','当前任务 · 多选');for(const a of view.agents)opt(agents,a.scope,a.name);agents.value=value;scope=agents.value||'';
    const preview=document.querySelector('.sk-order-preview');if(preview)preview.textContent=(view.injection||'').trim()||'（当前未选择任何技能）';
    info.textContent='显示 '+(view.skills.filter(matchCat).length)+' / 共 '+view.skills.length+' 项 · 内置 '+view.skills.filter(s=>s.builtin).length+' · 已安装 '+view.installed.length;
    renderCats();renderCards();
  }
  function matchCat(s){return !category||s.category===category;}
  function renderCats(){
    catRow.replaceChildren();
    const count=id=>view.skills.filter(s=>id===''||s.category===id).length;
    const pill=(id,label)=>{const el=n('button',label+(id===''?'':' '+count(id)),'sk-cat'+(category===id?' on':''));el.type='button';el.setAttribute('role','tab');el.setAttribute('aria-selected',String(category===id));el.onclick=()=>{category=id;renderCats();renderCards();};return el;};
    catRow.append(pill('','全部'));
    for(const c of [...new Set(view.skills.map(s=>s.category))])catRow.append(pill(c,c));
  }
  function enabled(s){return !view.policy.disabled_global.includes(s.id)&&!(scope&&(view.policy.disabled_agents[scope]||[]).includes(s.id));}
  function selected(s){return scope?(view.agents.find(a=>a.scope===scope)?.skill_ids||[]).includes(s.id):view.selection.skill_ids.includes(s.id);}
  function renderCards(){
    if(!view)return;cards.replaceChildren();const frag=document.createDocumentFragment();
    for(const s of view.skills.filter(s=>matchCat(s)&&(!query||(s.name+s.description+s.trigger+s.id).toLowerCase().includes(query)))){
      const on=enabled(s);
      const card=n('article',undefined,'sk-card'+(on?'':' is-off'));card.dataset.id=s.id;
      const top=n('div',undefined,'sk-card-top');top.append(n('span',s.category+' · '+(s.builtin?'内置':'已安装'),'sk-tag'),n('span',on?'已启用':'已停用','sk-state'+(on?'':' off')));
      card.append(top,b(s.name,'skill-detail-'+s.id,()=>detail(s),'sk-name'),n('p',s.description),n('small','触发：'+s.trigger,'sk-trigger'));
      const users=view.agents.filter(a=>a.skill_ids.includes(s.id));
      card.append(n('small','v'+s.version+' · '+s.scripts.length+' 个脚本 · 在用 '+users.length+' 处','sk-meta'));
      const actions=n('div',undefined,'sk-actions');
      const choose=b(selected(s)?'✓ 已选':'＋ 选择','skill-select-'+s.id,async()=>{if(scope){await ipc('select_agent_skill',{skillId:s.id,agent:scope,selected:!selected(s)});}else{const ids=new Set(view.selection.skill_ids);ids.has(s.id)?ids.delete(s.id):ids.add(s.id);await ipc('set_ecosystem_selection',{expertId:view.selection.expert_id,skillIds:[...ids],connectorIds:view.selection.connector_ids});}await refresh();});
      choose.setAttribute('aria-pressed',String(selected(s)));
      if(!on){choose.disabled=true;choose.title='技能已停用，请先启用';}
      const toggle=b((on?'启用中':'已停用')+(scope?' · 此Agent':' · 全局'),'skill-toggle-'+s.id,async()=>{await ipc('set_skill_enabled',{skillId:s.id,agent:scope||null,enabled:!on});await refresh();notice(scope?'已修改此 Agent；其他 Agent 与全局开关独立':'已修改全局状态；任务多选与专家默认技能保持');});
      toggle.setAttribute('role','switch');toggle.setAttribute('aria-checked',String(on));actions.append(choose,toggle);card.append(actions);
      card.append(n('small','在用：'+(users.length?users.map(a=>a.name).join('、'):'尚无 Agent / 专家团配置'),'sk-users'));frag.append(card);
    }
    cards.append(frag);if(!cards.children.length)cards.append(n('p','没有匹配的技能。可在上方清空搜索或切换分类。','sk-muted'));
  }
  function detail(s){
    chosen=s;const body=modal(s.name+' · v'+s.version);const item=view.installed.find(i=>i.skill.id===s.id);
    const globallyOn=!view.policy.disabled_global.includes(s.id);
    const global=b(globallyOn?'全局已启用':'全局已停用','skill-global-switch',async()=>{await ipc('set_skill_enabled',{skillId:s.id,agent:null,enabled:!globallyOn});await refresh();detail(view.skills.find(x=>x.id===s.id));notice('已修改全局开关；任务选择与专家默认技能保持');});
    global.setAttribute('role','switch');global.setAttribute('aria-checked',String(globallyOn));body.append(global);
    body.append(n('p',s.description),n('p','触发：'+s.trigger),n('p','分类：'+s.category));
    body.append(n('h3','发送时注入预览'),n('p','下方为当前选择真正发送给模型的技能块（已剔除停用技能）；触发条件交给模型按需应用。','sk-muted'),n('pre',(view.injection||'').trim()||'（当前未选择任何技能）','sk-injection'));
    body.append(n('h3','注入叠加顺序'),n('pre','默认提示（专家基底）\n→ 专家提示 system_prompt\n→ <yanban-skills> 技能块（本技能在此）\n→ 资料库片段\n→ 连接器实时状态\n→ AGENTS 规则层','sk-order-mini'));
    body.append(n('h3','完整正文指令'),n('pre',s.instructions));
    if(item){body.append(n('h3','安装来源'),n('p',item.source.kind+' · '+(item.source.location||'—')),n('p','提交 / 指纹：'+item.source.revision,'sk-break'),n('p','技能库：'+view.library_path,'sk-break'),n('p','文件 '+item.files.length+' 个 · '+item.files.reduce((a,f)=>a+f.bytes,0)+' B'));
      for(const f of item.files)body.append(n('small',f.path+' · '+f.bytes+' B'+(f.script?' · 未授权脚本':'')));
      body.append(b('卸载并删除技能包','skill-uninstall',()=>{const c=modal('卸载 '+s.name);c.append(n('p','从技能库和选择中移除此技能，已有任务记录保留。'),b('确认卸载','skill-uninstall-confirm',async()=>{try{await ipc('uninstall_skill',{skillId:s.id});dialog.close();await refresh();notice('已卸载 '+s.name);}catch(e){if(String(e).includes('本地副本已被修改')){c.append(n('p',String(e)),b('强制卸载（含本地修改）','skill-uninstall-force',async()=>{await ipc('uninstall_skill',{skillId:s.id,force:true});dialog.close();await refresh();notice('已强制卸载 '+s.name);}));}else notice(String(e));}}));}));
    }
    body.append(n('h3','使用此技能的 Agent / 专家团'));const users=view.agents.filter(a=>a.skill_ids.includes(s.id));if(!users.length)body.append(n('p','暂无'));
    for(const a of users){const row=n('div',undefined,'sk-actions');const disabled=(view.policy.disabled_agents[a.scope]||[]).includes(s.id);row.append(n('span',a.name),b(disabled?'此Agent已停用':'停用此Agent','skill-agent-'+a.scope.replaceAll(':','-'),async()=>{await ipc('set_skill_enabled',{skillId:s.id,agent:a.scope,enabled:disabled});await refresh();detail(view.skills.find(x=>x.id===s.id));notice('只影响 '+a.name);}));body.append(row);}
    body.append(n('h3','脚本与资源清单'),n('p','脚本 '+(s.scripts.join('、')||'无')+'；资源 '+(s.resources.join('、')||'无')));
    for(const script of s.scripts)body.append(b('查看权限 · '+script,'skill-script-'+script.replaceAll('/','-'),async()=>{const a=scope||'expert:'+view.selection.expert_id;const r=await ipc('request_skill_script',{skillId:s.id,script,agent:a});const c=modal('脚本权限确认');c.append(n('p','Agent：'+r.agent),n('p',r.sandbox),n('p','SHA256：'+r.sha256,'sk-break'),n('pre',r.preview),b('拒绝执行','skill-script-deny',async()=>{try{await ipc('confirm_skill_script',{skillId:s.id,token:r.token,agent:a,confirmed:false});}catch(e){notice(String(e));}}),b('确认本次受限执行','skill-script-confirm',async()=>{const result=await ipc('confirm_skill_script',{skillId:s.id,token:r.token,agent:a,confirmed:true});notice('沙箱结果：'+result);}));}));
  }
  function install(){const body=modal('安装技能');body.append(n('p','支持技能文件夹、SKILL.md 目录包、单个 .md、ZIP 与 HTTPS Git。文件夹导入保留子目录结构。每包≤16MiB，≤256文件，单文件≤2MiB；二进制被拦截，脚本不自动执行。','sk-muted'));
    body.append(n('h3','选择技能文件夹（保留结构）'));const folder=n('input');folder.type='file';folder.multiple=true;folder.webkitdirectory=true;folder.id='skill-folder';folder.setAttribute('aria-label','选择技能文件夹');
    body.append(folder,b('安装所选文件夹','skill-folder-install',async()=>{const fs=[...folder.files];if(!fs.length)throw '请选择技能文件夹';if(!fs.some(f=>/(^|\/)SKILL\.md$/i.test(f.webkitRelativePath||f.name)))throw '文件夹内需包含根 SKILL.md';const files=[];let total=0;for(const f of fs){if(f.size>2*1024*1024)throw '单文件超过2MiB：'+f.name;total+=f.size;if(total>16*1024*1024)throw '文件夹超过16MiB';files.push({path:(f.webkitRelativePath||f.name).replace(/\\/g,'/'),bytes:Array.from(new Uint8Array(await f.arrayBuffer()))});}showReport(await ipc('install_skill_folder',{files}));}));
    body.append(n('h3','本地完整路径（目录或文件）'));const path=field(body,'本地完整路径','skill-local-path');body.append(b('从本地安装','skill-local-install',async()=>showReport(await ipc('install_skill_path',{path:path.value}))));
    body.append(n('h3','ZIP / SKILL.md 文件'));const file=n('input');file.type='file';file.accept='.zip,.md';file.id='skill-file';file.setAttribute('aria-label','选择 ZIP 或 SKILL.md');const importButton=b('安装所选文件','skill-file-install',async()=>{const f=file.files[0];if(!f)throw '请选择文件';if(f.size>16*1024*1024)throw '文件超过16MiB';showReport(await ipc('install_skill_file',{filename:f.name,bytes:Array.from(new Uint8Array(await f.arrayBuffer()))}));});body.append(file,importButton);
    body.append(n('h3','Git 仓库'));const url=field(body,'无凭据 HTTPS 仓库 URL','skill-git-url'),sub=field(body,'技能子目录（根目录留空）','skill-git-subdir');body.append(b('克隆并安装','skill-git-install',async()=>{notice('正在克隆并校验，最长45秒…');await showReport(await ipc('install_skill_git',{url:url.value,subdirectory:sub.value}));}));
  }
  async function showReport(r){await refresh();notice('安装 '+r.installed+' · 拒绝 '+r.rejected+' · '+r.message+(r.installed?' · 文件 '+r.files+' · 隔离脚本 '+r.scripts_quarantined:''));}
  async function update(){notice('正在逐个检查 Git 来源…');const r=await ipc('update_all_skills');await refresh();results.replaceChildren();for(const row of r){const card=n('article',undefined,'sk-update-row');card.append(n('strong',row.skill_id+' · '+row.status),n('p',row.message),n('small',(row.from_revision||'本地来源')+(row.to_revision?' → '+row.to_revision:''),'sk-break'));results.append(card);}notice('检查完成 '+r.length+' 项 · 更新 '+r.filter(x=>x.status==='updated').length+' · 无更新 '+r.filter(x=>x.status==='current').length+' · 失败 '+r.filter(x=>x.status==='failed').length+' · 跳过 '+r.filter(x=>x.status==='skipped').length);}
  window.SkillHub={mount(host){host.append(root);try{if(window.CloudCatalog)root.append(window.CloudCatalog.section('skills'));}catch(_){}},show(){return refresh().catch(e=>notice(String(e)));},data(){},refresh};
})();
