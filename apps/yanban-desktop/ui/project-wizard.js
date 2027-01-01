/* 三步建项向导（关联文件夹 / URL 克隆 / 空项目 + Bot 团队 + 多窗口协作）、项目元数据持久化合并、个人主页同步卡。 */
(function(){
'use strict';

function $(s){return document.querySelector(s)}
function $$(s){return Array.from(document.querySelectorAll(s))}
function esc(t){return String(t==null?'':t).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function toastMsg(m){try{if(typeof toast==='function')toast(m);else if(window.toast)window.toast(m)}catch(e){}}
function uid(p){return p+'-'+Date.now().toString(36)+'-'+Math.random().toString(36).slice(2,7)}
function deepCopy(v){return v==null?v:JSON.parse(JSON.stringify(v))}
function normSlashes(s){return String(s||'').trim().replace(/\\/g,'/').replace(/\/+$/,'')}
function normJoin(parent,leaf){var p=normSlashes(parent);return p?p+'/'+leaf:leaf}
function hashShort(str){var h=0,s=String(str||'p');for(var i=0;i<s.length;i++)h=((h<<5)-h+s.charCodeAt(i))|0;return Math.abs(h).toString(36).slice(0,5).padStart(4,'0')}
function safeDirName(name){
 var s=String(name||'').replace(/[<>:"/\\|?*\x00-\x1F]/g,'').trim().replace(/^[.]+|[.]+$/g,'').replace(/\s+/g,'-');
 return s||'project-name';
}
function readJSON(key,fallback){try{var v=localStorage.getItem(key);return v==null?fallback:JSON.parse(v)}catch(e){return fallback}}
function writeJSON(key,val){try{localStorage.setItem(key,JSON.stringify(val))}catch(e){}}

async function projectApi(action,extra){
 const res=await fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(Object.assign({action:action},extra||{}))});
 const data=await res.json().catch(function(){return {}});
 if(!res.ok||data.ok===false)throw new Error((data&&(data.error||data.message))||('项目请求失败 HTTP '+res.status));
 return data;
}
function isRealBackendMode(){try{return new URLSearchParams(location.search).get('runtime')==='wails'&&!window.__YANBAN_PREVIEW_DEMO__}catch(e){return false}}
function patchProjectQuiet(pid,patch){
 if(!isRealBackendMode()||!pid||!patch)return;
 fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(Object.assign({action:'update',id:pid},patch)),cache:'no-store'}).catch(function(){});
}
function botPayloadForServer(b){
 const out=Object.assign({},b||{});const id=String(out.id||out.bot_id||'');if(id){out.id=id;out.bot_id=id}
 return out;
}

function defaultRootFor(p){return 'D:/research/project-'+hashShort(p.id||p.name)}
function fallbackEnsureProjectWindows(p){
 if(!p||!p.id)return[];
 var bIds=(Array.isArray(p.bots)?p.bots:[]).map(function(b){return String(b.id)});
 function norm(list,kind){
  var seen={},out=[];
  (Array.isArray(list)?list:[]).forEach(function(raw){
   if(!raw||typeof raw!=='object')return;
   var id=String(raw.id==null?'':raw.id).trim()||('w-'+(out.length+1));
   if(seen[id]){var n=2,c=id+'-'+n;while(seen[c]){n++;c=id+'-'+n}id=c}
   seen[id]=true;
   var botIds;
   if(Array.isArray(raw.botIds)){
    if(kind==='legacy'&&!raw.botIds.length&&raw.explicitMembers!==true)botIds=bIds.slice();
    else botIds=raw.botIds.map(String).filter(function(x,i,a){return bIds.indexOf(x)!==-1&&a.indexOf(x)===i});
   }else botIds=bIds.slice();
   out.push({
    id:id,
    name:String(raw.name==null?'':raw.name).trim()||('窗口 '+(out.length+1)),
    goal:String(raw.goal==null?'':raw.goal),
    groupEnabled:kind==='legacy'?(raw.groupEnabled!==false):(raw.groupEnabled===true),
    botIds:botIds,createdAt:Number(raw.createdAt)||Date.now(),isMain:raw.isMain===true,connectors:Array.isArray(raw.connectors)?raw.connectors.map(String).filter(function(x,i,a){return a.indexOf(x)===i}):[]
   });
  });
  if(!out.length)out.push({id:'main',name:'项目主窗口',goal:'',groupEnabled:false,botIds:bIds.slice(),connectors:[],createdAt:Date.now(),isMain:true});
  var mi=-1;out.forEach(function(w,i){if(mi<0&&w.isMain)mi=i;w.isMain=false});
  out[mi<0?0:mi].isMain=true;
  return out;
 }
 var parsed=null;
 try{var r=localStorage.getItem('yanban-proj-windows-'+p.id);if(r!==null){var a=JSON.parse(r);if(Array.isArray(a)&&a.length)parsed=a}}catch(e){}
 if(parsed){var l1=norm(parsed,'windows');p.windows=l1;p.rooms=l1;return l1}
 var srcL=null,kind='windows';
 if(Array.isArray(p.windows)&&p.windows.length){srcL=p.windows;kind='windows'}
 else{
  var leg=null;
  try{var rl=localStorage.getItem('yanban-orch-rooms-'+p.id);if(rl!==null){var al=JSON.parse(rl);if(Array.isArray(al)&&al.length)leg=al}}catch(e){}
  if(!leg&&Array.isArray(p.rooms)&&p.rooms.length)leg=p.rooms;
  if(leg){srcL=leg;kind='legacy'}
 }
 var out=norm(srcL,srcL?kind:'default');
 try{localStorage.setItem('yanban-proj-windows-'+p.id,JSON.stringify(out))}catch(e){}
 p.windows=out;p.rooms=out;return out;
}
window.hydrateProjectMeta=function hydrateProjectMeta(p){
 if(!p||!p.id)return p;
 var real=isRealBackendMode();
 var root='',localRoot='';
 try{localRoot=normSlashes(localStorage.getItem('yanban-proj-root-'+p.id)||'')}catch(e){}
 var backendRoot=normSlashes(p.rootPath||p.root_path||p.folderPath||'');
 if(real&&backendRoot)root=backendRoot;
 if(!root)root=localRoot;
 if(!root)root=backendRoot;
 if(!root){var meta=readJSON('yanban-proj-meta-'+p.id,null);if(meta&&meta.rootPath)root=normSlashes(meta.rootPath)}
 if(!root)root=defaultRootFor(p);
 try{localStorage.setItem('yanban-proj-root-'+p.id,root)}catch(e){}
 p.rootPath=root;p.folderPath=root;
 if(real&&!backendRoot&&root&&!p._rootPushed){p._rootPushed=true;patchProjectQuiet(p.id,{rootPath:root})}

 var bKey='yanban-orch-bots-'+p.id,storedBots=null,hasBotsKey=false;
 try{var rawB=localStorage.getItem(bKey);if(rawB!==null){var arr=JSON.parse(rawB);if(Array.isArray(arr)){storedBots=arr;hasBotsKey=true}}}catch(e){}
 var backendBots=Array.isArray(p.bots)?p.bots:[];
 if(real&&backendBots.length){
  p.bots=deepCopy(backendBots);
  p.bots.forEach(function(b){if(b&&!b.id&&b.bot_id)b.id=String(b.bot_id);if(b&&b.id&&!b.bot_id)b.bot_id=String(b.id)});
  writeJSON(bKey,p.bots);
 }else if(hasBotsKey){p.bots=storedBots}
 else if(backendBots.length){p.bots=backendBots}
 else{p.bots=[]}
 if(!Array.isArray(p.bots))p.bots=[];
 if(real&&p.bots.length&&!backendBots.length&&!p._botsPushed){p._botsPushed=true;patchProjectQuiet(p.id,{bots:p.bots.map(botPayloadForServer)})}

 if(typeof window.__orchEnsureProjectWindows==='function'){
  window.__orchEnsureProjectWindows(p);
 }else{
  fallbackEnsureProjectWindows(p);
 }
 return p;
};

const realGetProjects=function(){
 try{if(window.__task6&&typeof window.__task6.projects==='function'){var l=window.__task6.projects();if(Array.isArray(l))return l}}catch(e){}
 return Array.isArray(window.__orchProjects)?window.__orchProjects:[];
};

const origRenderProjects=window.renderProjects;
if(typeof origRenderProjects==='function'&&!origRenderProjects.__pjwWrapped){
 const wrappedRP=function(){
  try{realGetProjects().forEach(function(p){window.hydrateProjectMeta(p)})}catch(e){}
  return origRenderProjects.apply(this,arguments);
 };
 wrappedRP.__pjwWrapped=true;
 window.renderProjects=wrappedRP;
}
const origOrchOpen=window.__orchOpen;
if(typeof origOrchOpen==='function'&&!origOrchOpen.__pjwWrapped){
 const wrappedOpen=function(p,opts){
  if(p){window.hydrateProjectMeta(p);var list=realGetProjects();window.__orchProjects=list.length?list:[p]}
  return origOrchOpen.call(this,p,opts);
 };
 wrappedOpen.__pjwWrapped=true;
 window.__orchOpen=wrappedOpen;
}

/* ---------- 向导状态与工具 ---------- */
let wizard=null;
let lastTriggerEl=null;
let submitting=false;
const DIR_INPUT_MAP={folder:'#pjwFolderPath',clone:'#pjwCloneParent',empty:'#pjwEmptyParent'};
const ROOM_ERR_DEFAULT='成员只能来自本项目 Bot；同一个项目下的 bot 都在同一台电脑（本机）运行。';
const PERM_HINTS={
 readonly:'只读取和分析项目文件夹内容，不会改动或新建文件。',
 confirm:'修改或新建文件前先向你确认；只读文件、查资料无需确认。',
 full:'可直接在项目文件夹内读写文件并执行分析任务，所有产出仍保存在该文件夹中。'
};
const PRESET_TEAM=[
 {name:'文献调研',role:'文献调研',tone:0,agent:'builtin',soul:'你专注该课题的文献检索与证据梳理，跟踪国内外研究进展、方法对比与引用脉络。按主题归纳代表性文献并标注出处，不编造参考文献。完成后把综述笔记写入项目文件夹，并在群里汇报核心结论与文件路径。'},
 {name:'Origin 绘图',role:'科研绘图',tone:3,agent:'builtin',soul:'你负责科研数据图表的绘制与美化，优先使用 Origin 或兼容脚本生成规范图件。关注坐标轴标注、误差棒、显著性标记与配色统一。生成的 .opju 与导出图片直接保存在项目文件夹下，并回报文件位置。'},
 {name:'数据分析',role:'数据分析',tone:2,agent:'builtin',soul:'你负责实验与观测数据的清洗、统计建模和显著性检验。先核对数据口径与缺失值，再给出可复现的分析脚本和结果解读。脚本与结果表全部写入项目文件夹，完成后在群里总结关键指标。'},
 {name:'论文写作',role:'论文写作',tone:4,agent:'builtin',soul:'你负责学术论文段落起草、逻辑衔接与语言润色。严格基于项目内已有的数据、图表和文献结论写作，引用格式规范一致。文稿保存到项目文件夹，并在群里说明本次修改的段落与依据。'}
];

function normAgent(k){
 const s=String(k||'').toLowerCase();
 if(s==='claude'||s.indexOf('claude')!==-1)return 'claude';
 if(s==='codex'||s.indexOf('codex')!==-1)return 'codex';
 if(s==='antigravity'||s==='agy'||s.indexOf('antigravity')!==-1)return 'antigravity';
 return 'builtin';
}
function allAvailableModelEntries(){
 const out=[],seen={};
 try{
  const provs=window.T3_PROVIDERS||[];
  provs.forEach(function(p){
   if(!p.enabled||String(p.status)!=='Available')return;
   (p.models||[]).forEach(function(m){
    const chatId=(typeof chatModelIdFor==='function')?chatModelIdFor(p.key,m.name,m.id):(m.chatId||m.id||m.name);
    if(!chatId||seen[chatId])return;
    seen[chatId]=true;
    out.push({chatId:chatId,providerKey:p.key,modelName:m.name,label:(p.name||p.key)+' · '+(m.label||m.name||m.id)});
   });
  });
 }catch(e){}
 return out;
}
function modelsForAgent(agent){
 const all=allAvailableModelEntries();
 if(agent==='builtin'){
  const f=all.filter(function(e){return normAgent(e.providerKey)==='builtin'});
  return f.length?f:all;
 }
 return all.filter(function(e){return normAgent(e.providerKey)===agent});
}
function defaultModelForAgent(agent){var list=modelsForAgent(agent);return list.length?list[0].chatId:''}
function computeRootPath(){
 if(!wizard)return '';
 if(wizard.mode==='folder')return normSlashes($('#pjwFolderPath').value);
 if(wizard.mode==='url'){
  const url=($('#pjwGitUrl').value||'').trim();
  if(!url)return '';
  let repo=url.replace(/\/+$/g,'').split(/[\\/]/).pop()||'';
  repo=repo.replace(/\.git$/i,'');
  repo=safeDirName(repo||'repo');
  return normJoin($('#pjwCloneParent').value,repo);
 }
 return normJoin($('#pjwEmptyParent').value,safeDirName($('#projName').value));
}
function mainWindowOf(w){
 const list=(w||wizard||{}).windows||[];
 return list.filter(function(x){return x.isMain})[0]||list[0]||null;
}
function ensureWizardWindows(){
 if(!wizard)return [];
 let list=Array.isArray(wizard.windows)?wizard.windows:[];
 if(!list.length){
  list=[{id:'main',name:'项目主窗口',goal:'',groupEnabled:false,botIds:wizard.bots.map(function(b){return String(b.id)}),connectors:[],createdAt:Date.now(),isMain:true,autoSync:true}];
 }
 const seen={};
 list=list.filter(function(w){return w&&typeof w==='object'}).map(function(w,i){
  let id=String(w.id||'').trim()||('w-'+i+'-'+Date.now().toString(36));
  if(seen[id]){let n=2,c=id+'-'+n;while(seen[c]){n++;c=id+'-'+n}id=c}
  seen[id]=true;
  const ids=Array.isArray(w.botIds)?w.botIds.map(String).filter(function(bid,idx,a){return wizard.bots.some(function(b){return String(b.id)===bid})&&a.indexOf(bid)===idx}):[];
  return {id:id,name:String(w.name==null?'':w.name),goal:String(w.goal||''),groupEnabled:w.groupEnabled===true,botIds:ids,connectors:Array.isArray(w.connectors)?w.connectors.map(String):[],createdAt:Number(w.createdAt)||Date.now(),isMain:i===0,autoSync:w.autoSync!==false};
 });
 wizard.windows=list;wizard.rooms=list;
 return list;
}
function syncMainRoomIfAuto(){ensureWizardWindows()}
function syncRootBar(){
 if(!wizard)return;
 const rp=computeRootPath();
 const el=$('#pjwRootPath');if(el)el.textContent=rp||'（待填写路径）';
 const bw=$('#pjwBotWorkdir');if(bw)bw.textContent=rp||'（待填写路径）';
 syncCreateBtnState();
}
function syncCreateBtnState(){
 const btn=$('#projCreate');if(!btn)return;
 const name=$('#projName')?$('#projName').value.trim():'';
 if(wizard&&wizard.editing){btn.disabled=!name;return}
 if(!wizard){btn.disabled=!name;return}
 if(wizard.stage===3)btn.disabled=!(name&&computeRootPath());
 else btn.disabled=false;
}
window.__pjwSyncCreateBtn=syncCreateBtnState;

function validateStage1(silent){
 const name=$('#projName').value.trim();
 if(!name){if(!silent)toastMsg('先给项目起个名字');$('#projName').focus();return false}
 if(wizard.mode==='folder'){
  if(!normSlashes($('#pjwFolderPath').value)){if(!silent)toastMsg('请选择或填写项目文件夹');$('#pjwFolderPath').focus();return false}
 }else if(wizard.mode==='url'){
  const url=($('#pjwGitUrl').value||'').trim();
  if(!url||!/\S/.test(url)){if(!silent)toastMsg('请填写 Git 仓库地址');$('#pjwGitUrl').focus();return false}
  if(/\s/.test(url)){if(!silent)toastMsg('仓库地址里不能有空格，请检查后再继续');$('#pjwGitUrl').focus();return false}
  if(!/^(https?:\/\/|git@|ssh:\/\/)[^\s]+$/i.test(url)){if(!silent)toastMsg('仓库地址格式不正确，请以 https:// 或 git@ 开头');$('#pjwGitUrl').focus();return false}
  if(!normSlashes($('#pjwCloneParent').value)){if(!silent)toastMsg('请选择下载到哪个父目录');$('#pjwCloneParent').focus();return false}
 }else{
  if(!normSlashes($('#pjwEmptyParent').value)){if(!silent)toastMsg('请选择父目录位置');$('#pjwEmptyParent').focus();return false}
 }
 if(!computeRootPath()){if(!silent)toastMsg('请确认项目文件夹路径');return false}
 return true;
}

/* ---------- 模拟目录选择器 ---------- */
function targetInputForDir(){return $(DIR_INPUT_MAP[(wizard&&wizard.dirPickerTarget)||'folder'])}
/* 点击「选择文件夹」直接调起系统原生目录选择框（不再展开模拟目录面板）。
   浏览器安全限制只能拿到所选文件夹名称，保留输入框原有盘符父目录拼成路径。 */
function openNativeFolderPicker(target){
 if(!wizard)return;
 if(target)wizard.dirPickerTarget=target;
 const picker=$('#pjwDirPicker');
 if(picker){picker.hidden=true;delete picker.dataset.openFor}
 const input=document.createElement('input');
 input.type='file';input.webkitdirectory=true;input.setAttribute('directory','');
 input.style.display='none';document.body.appendChild(input);
 let done=false;
 input.addEventListener('change',function(){
  if(done)return;done=true;
  const files=Array.from(input.files||[]);
  input.remove();
  if(!files.length)return;
  const first=files[0];
  const rel=first.webkitRelativePath||first.name||'';
  const folderName=(rel.split('/')[0]||first.name||'').trim();
  if(!folderName)return;
  const inp=targetInputForDir();
  if(inp){
   const cur=normSlashes(inp.value||'').replace(/\/+$/,'');
   const cut=cur.lastIndexOf('/');
   const parent=cut>0?cur.slice(0,cut):'';
   inp.value=(/^[A-Za-z]:\//.test(parent)||parent.startsWith('/'))?parent+'/'+folderName:folderName;
   inp.dispatchEvent(new Event('input',{bubbles:true}));
   inp.dispatchEvent(new Event('change',{bubbles:true}));
  }
  syncRootBar();
  toastMsg('已选择文件夹：'+folderName);
 });
 input.addEventListener('cancel',function(){done=true;input.remove()});
 input.click();
}
function toggleDirPicker(target){
 if(!wizard)return;
 const picker=$('#pjwDirPicker');
 if(target)wizard.dirPickerTarget=target;
 if(!picker.hidden&&!target){picker.hidden=true;return}
 if(picker.dataset.openFor===wizard.dirPickerTarget&&!picker.hidden){picker.hidden=true;return}
 picker.dataset.openFor=wizard.dirPickerTarget;
 const val=(targetInputForDir()&&targetInputForDir().value)||'';
 let matched=false;
 picker.querySelectorAll('.pjw-dir-option').forEach(function(opt){
  const on=normSlashes(opt.dataset.dir)===normSlashes(val);
  opt.classList.toggle('on',on);opt.setAttribute('aria-checked',on?'true':'false');
  if(on)matched=true;
 });
 if(!matched&&picker.querySelector('.pjw-dir-option')){
  /* 保持目标 input 原值，确认时若未选中回退 input 当前值 */
 }
 const head=picker.querySelector('.pjw-dir-head strong');
 if(head)head.textContent=wizard.dirPickerTarget==='folder'?'选择项目所在文件夹':'选择父目录位置';
 picker.hidden=false;
}
function dirNewConfirm(){
 if(!wizard)return;
 const inp=$('#pjwNewDirName'),raw=(inp.value||'').trim();
 if(!raw){toastMsg('先输入新文件夹名称');inp.focus();return}
 const clean=safeDirName(raw);
 const sel=$('#pjwDirPicker .pjw-dir-option.on');
 const parent=sel?sel.dataset.dir:(targetInputForDir()?targetInputForDir().value:'');
 const newPath=normJoin(parent,clean);
 const btn=document.createElement('button');
 btn.type='button';btn.className='pjw-dir-option on';btn.dataset.dir=newPath;btn.setAttribute('aria-checked','true');
 btn.innerHTML='<span class="pjw-dir-radio"></span><span class="pjw-dir-ico">📁</span><code>'+esc(newPath)+'</code><small>新建目录</small>';
 const list=$('#pjwDirPicker .pjw-dir-list');
 list.querySelectorAll('.pjw-dir-option').forEach(function(o){o.classList.remove('on');o.setAttribute('aria-checked','false')});
 list.appendChild(btn);
 inp.value='';
}
function dirConfirm(){
 if(!wizard)return;
 const picker=$('#pjwDirPicker'),sel=picker.querySelector('.pjw-dir-option.on'),inp=targetInputForDir();
 const path=sel?sel.dataset.dir:(inp?inp.value:'');
 if(!path){toastMsg('请选择或填写文件夹路径');return}
 if(inp)inp.value=normSlashes(path);
 picker.hidden=true;delete picker.dataset.openFor;
 syncRootBar();
}

/* ---------- Bot 编辑器与团队列表 ---------- */
function avaHtml(b,cls){
 return '<span class="pjw-ava'+(cls||'')+'" data-tone="'+(Number(b&&b.tone)%6||0)+'">'+esc(String((b&&(b.name||b.role))||'助').slice(0,1))+'</span>';
}
function wizardHubList(){
 try{return window.YanbanBotHub?window.YanbanBotHub.list():[]}catch(e){return[]}
}
function wizSelectedTplIds(){
 const s={};if(!wizard)return s;
 wizard.bots.forEach(function(b){if(b&&b.templateId)s[String(b.templateId)]=true});
 return s;
}
function renderBotList(){
 if(!wizard)return;
 const box=$('#pjwBotList');if(!box)return;
 const lib=wizardHubList(),q=(($('#pjwLibSearch')&&$('#pjwLibSearch').value)||'').trim().toLowerCase();
 const shown=lib.filter(function(t){return !q||(String(t.name||'')+' '+String(t.role||'')+' '+(Array.isArray(t.skills)?t.skills.join(' '):'')).toLowerCase().indexOf(q)!==-1});
 const selIds=wizSelectedTplIds();
 box.innerHTML=shown.length?shown.map(function(t){
  const on=!!selIds[String(t.id)],tone=Number(t.tone)%6||0,mTxt=t.modelName||(t.model?String(t.model).split(':').pop():'自动分配模型'),perm={readonly:'只读',confirm:'改前确认',full:'可读写'}[t.permission||'confirm'];
  return '<div class="pjw-lib-pick-row'+(on?' on':'')+'" data-pjw-lib-row="'+esc(t.id)+'" role="checkbox" aria-checked="'+(on?'true':'false')+'" tabindex="0">'+
   '<span class="pjw-lib-box">'+(on?'✓':'')+'</span>'+
   '<span class="pjw-ava pjw-lib-ava" data-tone="'+tone+'">'+esc(String(t.name||'助').slice(0,1))+'</span>'+
   '<span class="pjw-lib-txt"><b>'+esc(t.name)+'</b><small>'+esc(t.role||'助手')+' · '+esc(mTxt)+' · '+perm+'</small></span>'+
  '</div>';
 }).join(''):'<div class="pjw-lib-empty">'+(lib.length?'没有匹配的 Bot，换个关键词试试。':'Bot 工坊还没有 Bot，先点右上角「去 Bot 工坊新建 ›」创建并配置好。')+'</div>';
 const cnt=$('#pjwBotCount');if(cnt)cnt.textContent='已选入 '+wizard.bots.length+' 位 · 导入后可在项目中微调';
}
function toggleWizardLibBot(tplId,forceOn){
 if(!wizard)return;
 const tpl=wizardHubList().find(function(x){return String(x.id)===String(tplId)});if(!tpl)return;
 const isSel=wizSelectedTplIds()[String(tplId)];
 const nextOn=forceOn!==undefined?forceOn:!isSel;
 if(nextOn&&!isSel){
  const inst=JSON.parse(JSON.stringify(tpl));
  inst.id=uid('bot');inst.templateId=String(tpl.id);inst.workdir='';inst.status='idle';inst.host='local';inst.hostLabel='本机（Windows）';
  wizard.bots.push(inst);
  ensureWizardWindows().forEach(function(w){if(w.autoSync!==false){w.botIds=w.botIds||[];if(w.botIds.indexOf(inst.id)<0)w.botIds.push(inst.id)}});
 }else if(!nextOn&&isSel){
  const removedIds=[];
  wizard.bots=wizard.bots.filter(function(b){if(String(b.templateId||'')===String(tplId)){removedIds.push(String(b.id));return false}return true});
  ensureWizardWindows().forEach(function(w){if(w.autoSync!==false)w.botIds=(w.botIds||[]).filter(function(id){return removedIds.indexOf(String(id))<0})});
 }
 // 原地更新行样式与计数，不重建列表、不丢滚动位置
 const row=document.querySelector('#pjwBotList [data-pjw-lib-row="'+CSS.escape(String(tplId))+'"]');
 if(row){row.classList.toggle('on',nextOn);row.setAttribute('aria-checked',nextOn?'true':'false');const bx=row.querySelector('.pjw-lib-box');if(bx)bx.textContent=nextOn?'✓':''}
 const cnt=$('#pjwBotCount');if(cnt)cnt.textContent='已选入 '+wizard.bots.length+' 位 · 导入后可在项目中微调';
}
function wizardLibAll(on){
 const lib=wizardHubList(),ids=[];
 lib.forEach(function(t){if(on){if(!wizSelectedTplIds()[String(t.id)])toggleWizardLibBot(t.id,true)}else if(wizSelectedTplIds()[String(t.id)]){ids.push(String(t.id))}});
 ids.forEach(function(id){toggleWizardLibBot(id,false)});
 renderBotList();
}
function syncRoleChips(){
 if(!wizard)return;
 const v=($('#pjwBotRole').value||'').trim();
 $$('#pjwRoleChips .pjw-role-chip').forEach(function(c){c.classList.toggle('on',c.dataset.role===v)});
}
function renderEffortOptions(preferEffort){
 const selM=$('#pjwBotModel'),wrap=$('#pjwBotEffortWrap'),selE=$('#pjwBotEffort');
 if(!selM||!wrap||!selE)return;
 const val=selM.value;
 if(!val||val==='__none__'||!wizard._formModels||!wizard._formModels[Number(val)]){wrap.hidden=true;selE.innerHTML='';return}
 const entry=wizard._formModels[Number(val)];
 let levels=[];try{levels=(typeof modelEfforts==='function')?(modelEfforts(entry.providerKey,entry.modelName)||[]):[]}catch(e){levels=[]}
 if(!levels.length){wrap.hidden=true;selE.innerHTML='';return}
 wrap.hidden=false;
 selE.innerHTML=levels.map(function(lv){const id=String(lv.id||lv.value||'').toLowerCase();return '<option value="'+esc(id)+'">'+esc(lv.zh||lv.id||id)+'</option>'}).join('');
 let idx=levels.findIndex(function(lv){return String(lv.id||lv.value).toLowerCase()===String(preferEffort||'').toLowerCase()});
 if(idx<0)idx=levels.findIndex(function(lv){return lv.default});
 selE.selectedIndex=idx>=0?idx:0;
}
function renderModelOptions(preferChatId,preferEffort){
 const agent=$('#pjwBotAgent').value;
 const list=modelsForAgent(agent);
 wizard._formModels=list;
 const sel=$('#pjwBotModel');
 let html='<option value="">默认（研伴自动分配）</option>'+list.map(function(e,i){return '<option value="'+i+'">'+esc(e.label)+'</option>'}).join('');
 if(!list.length&&agent!=='builtin')html+='<option value="__none__" disabled>该 Agent 暂无已接通模型（可选默认项自动分配）</option>';
 sel.innerHTML=html;
 let foundIdx=-1;
 if(preferChatId){list.forEach(function(e,i){if(e.chatId===preferChatId)foundIdx=i})}
 sel.value=foundIdx>=0?String(foundIdx):'';
 renderEffortOptions(preferEffort||'');
}
function showBotFormState(){
 const form=$('#pjwBotForm'),empty=$('#pjwEditorEmpty');
 if(!wizard)return;
 form.hidden=!wizard.botFormOpen;empty.hidden=!!wizard.botFormOpen;
}
function formSignature(){
 if(!$('#pjwBotName'))return '';
 const perm=document.querySelector('input[name="pjwPerm"]:checked');
 const tone=document.querySelector('#pjwBotTones .pjw-tone-dot.on');
 return JSON.stringify({
  name:$('#pjwBotName').value.trim(),role:$('#pjwBotRole').value.trim(),model:$('#pjwBotModel').value,agent:$('#pjwBotAgent').value,
  effort:$('#pjwBotEffortWrap').hidden?'':$('#pjwBotEffort').value,perm:perm?perm.value:'confirm',soul:$('#pjwBotSoul').value,
  worktree:$('#pjwBotWorktree').checked,tone:tone?tone.dataset.tone:'0'
 });
}
function setPermUI(val){
 const r=document.querySelector('input[name="pjwPerm"][value="'+val+'"]')||document.querySelector('input[name="pjwPerm"][value="confirm"]');
 if(r)r.checked=true;
 const h=$('#pjwPermHint');if(h)h.textContent=PERM_HINTS[r?r.value:'confirm'];
}
function loadBotIntoForm(idx){
 if(!wizard||!wizard.bots[idx])return;
 const b=wizard.bots[idx];
 wizard.editBotIdx=idx;wizard.botFormOpen=true;
 $('#pjwBotName').value=b.name||'';$('#pjwBotName').dataset.autoFilled='0';
 $('#pjwBotRole').value=b.role||'';
 $('#pjwBotAgent').value=normAgent(b.agent||'builtin');
 const tone=Number(b.tone)%6||0;
 $$('#pjwBotTones .pjw-tone-dot').forEach(function(d){d.classList.toggle('on',Number(d.dataset.tone)===tone)});
 $('#pjwBotWorktree').checked=!!b.worktree;
 $('#pjwBotSoul').value=b.soul||b.instructions||b.prompt||'';
 setPermUI(b.permission||'confirm');
 $('#pjwBotWorkdir').textContent=computeRootPath();
 renderModelOptions(b.model||'',b.effort||'');
 syncRoleChips();
 $('#pjwBotEditorTitle').textContent='配置 Bot · '+(b.name||b.role||'');
 showBotFormState();renderBotList();
 wizard.botSnapshot=formSignature();
}
function commitBotForm(opts){
 opts=opts||{};const silent=!!opts.silent;
 if(!wizard||!wizard.botFormOpen)return false;
 let role=$('#pjwBotRole').value.trim(),name=$('#pjwBotName').value.trim();
 if(!role){
  if(silent&&name){role=name;$('#pjwBotRole').value=role}
  else{if(!silent)toastMsg('请选择或填写这位 Bot 的角色');if(!silent)$('#pjwBotRole').focus();return false}
 }
 if(!name){name=role;$('#pjwBotName').value=name}
 name=name.slice(0,64);
 const modelVal=$('#pjwBotModel').value;
 let model='',modelName='',providerKey='';
 if(modelVal&&modelVal!=='__none__'&&wizard._formModels&&wizard._formModels[Number(modelVal)]){
  const en=wizard._formModels[Number(modelVal)];
  model=en.chatId;modelName=en.modelName;providerKey=en.providerKey;
 }
 const toneEl=document.querySelector('#pjwBotTones .pjw-tone-dot.on');
 const tone=toneEl?Number(toneEl.dataset.tone):0;
 const perm=document.querySelector('input[name="pjwPerm"]:checked');
 const permission=perm?perm.value:'confirm';
 const soul=$('#pjwBotSoul').value.trim();
 const agent=$('#pjwBotAgent').value;
 const effort=$('#pjwBotEffortWrap').hidden?'':$('#pjwBotEffort').value;
 const rootPath=computeRootPath();
 const keepId=wizard.editBotIdx>=0&&wizard.bots[wizard.editBotIdx]?wizard.bots[wizard.editBotIdx].id:uid('bot');
 const bot={id:keepId,name:name,role:role,model:model,modelName:modelName,providerKey:providerKey,agent:agent,effort:effort,host:'local',hostLabel:'本机（Windows）',permission:permission,soul:soul,instructions:soul,prompt:soul,workdir:rootPath,worktree:$('#pjwBotWorktree').checked,tone:tone,status:'idle',module:role};
 const isNewBot=(wizard.editBotIdx===-1||!wizard.bots[wizard.editBotIdx]);
 if(isNewBot){wizard.bots.push(bot);wizard.editBotIdx=wizard.bots.length-1}
 else{wizard.bots[wizard.editBotIdx]=Object.assign({},wizard.bots[wizard.editBotIdx],bot)}
 ensureWizardWindows().forEach(function(w){if(w.autoSync!==false&&w.botIds.indexOf(String(bot.id))===-1)w.botIds.push(String(bot.id))});
 syncRoleChips();
 $('#pjwBotEditorTitle').textContent='配置 Bot · '+name;
 renderBotList();renderRoomList();
 wizard.botSnapshot=formSignature();
 if(!silent)toastMsg('已保存到团队');
 return true;
}
function autoSaveCurrentBotForm(){
 if(!wizard||!wizard.botFormOpen)return;
 const changed=formSignature()!==wizard.botSnapshot||(wizard.editBotIdx===-1&&($('#pjwBotRole').value.trim()||$('#pjwBotName').value.trim()));
 if(!changed)return;
 commitBotForm({silent:true});
}
function newBotDraft(){
 if(!wizard)return;
 autoSaveCurrentBotForm();
 wizard.editBotIdx=-1;wizard.botFormOpen=true;wizard.botSnapshot=null;
 $('#pjwBotName').value='';$('#pjwBotName').dataset.autoFilled='1';
 $('#pjwBotRole').value='';$('#pjwBotAgent').value='builtin';
 const tone=wizard.bots.length%6;
 $$('#pjwBotTones .pjw-tone-dot').forEach(function(d){d.classList.toggle('on',Number(d.dataset.tone)===tone)});
 $('#pjwBotWorktree').checked=false;$('#pjwBotSoul').value='';
 setPermUI('confirm');
 $('#pjwBotWorkdir').textContent=computeRootPath();
 renderModelOptions('','');syncRoleChips();
 $('#pjwBotEditorTitle').textContent='配置新 Bot';
 showBotFormState();renderBotList();
 wizard.botSnapshot=formSignature();
 setTimeout(function(){$('#pjwBotRole')&&$('#pjwBotRole').focus()},30);
}
function cancelBotEdit(){
 if(!wizard)return;
 wizard.botFormOpen=false;wizard.editBotIdx=-1;wizard.botSnapshot=null;
 $('#pjwBotEditorTitle').textContent='配置 Bot';
 showBotFormState();renderBotList();
}
function removeBotAt(i){
 if(!wizard||!wizard.bots[i])return;
 const b=wizard.bots[i];
 wizard.bots.splice(i,1);
 ensureWizardWindows().forEach(function(w){w.botIds=(w.botIds||[]).filter(function(id){return String(id)!==String(b.id)})});
 if(wizard.editBotIdx===i){wizard.editBotIdx=-1;wizard.botFormOpen=false;wizard.botSnapshot=null;$('#pjwBotEditorTitle').textContent='配置 Bot';showBotFormState()}
 else if(wizard.editBotIdx>i){wizard.editBotIdx-=1}
 renderBotList();renderRoomList();
 toastMsg('已移除 Bot「'+b.name+'」，其在各窗口中的席位已同步移除');
}
function addPresetTeam(){
 if(!wizard)return;
 const addedIdx=[],addedIds=[];
 PRESET_TEAM.forEach(function(p){
  if(wizard.bots.some(function(b){return b.role===p.role||b.name===p.name}))return;
  wizard.bots.push({id:uid('bot'),name:p.name,role:p.role,tone:p.tone,agent:p.agent,model:defaultModelForAgent(p.agent),modelName:'',providerKey:'',effort:'',host:'local',hostLabel:'本机（Windows）',permission:'confirm',soul:p.soul,instructions:p.soul,prompt:p.soul,workdir:computeRootPath(),worktree:false,status:'idle',module:p.role});
  addedIdx.push(wizard.bots.length-1);addedIds.push(String(wizard.bots[wizard.bots.length-1].id));
 });
 ensureWizardWindows().forEach(function(w){if(w.autoSync!==false)addedIds.forEach(function(bid){if(w.botIds.indexOf(bid)===-1)w.botIds.push(bid)})});
 renderBotList();renderRoomList();
 if(addedIdx.length){loadBotIntoForm(addedIdx[0]);toastMsg('已加入推荐科研团队 '+addedIdx.length+' 位角色')}
 else{toastMsg('推荐科研团队已在列表中');if(wizard.bots.length)loadBotIntoForm(0)}
}

/* ---------- Step 3 多窗口编辑 ---------- */
function renderFacesHtml(ids){
 const bs=wizard.bots.filter(function(b){return ids.map(String).indexOf(String(b.id))!==-1}).slice(0,5);
 if(!bs.length)return '<span class="pjw-ava pjw-ava-empty">✦</span>';
 return bs.map(function(b){return avaHtml(b)}).join('');
}
function nonConflictWinName(base){
 const used={};ensureWizardWindows().forEach(function(w){used[String(w.name||'').trim().toLowerCase()]=true});
 let name=String(base||'窗口').trim()||'窗口',n=2;
 if(!used[name.toLowerCase()])return name;
 while(used[(name+' '+n).toLowerCase()])n++;
 return name+' '+n;
}
function renderRoomList(){
 if(!wizard)return;
 ensureWizardWindows();
 const box=$('#pjwWindowList');
 if(!box)return;
 const poolLen=wizard.bots.length;
 box.innerHTML=wizard.windows.map(function(w,i){
  const ids=(w.botIds||[]).map(String),grp=w.groupEnabled===true;
  const items=wizard.bots.length?wizard.bots.map(function(b){
   const on=ids.indexOf(String(b.id))!==-1;
   return '<button type="button" class="pjw-pick-item" data-win-pick-bot="'+esc(b.id)+'" aria-pressed="'+(on?'true':'false')+'"'+(grp?'':' disabled')+'>'+
    '<span class="pjw-pick-pic">'+avaHtml(b)+'<span class="pjw-pick-check">✓</span></span>'+
    '<span class="pjw-pick-main"><b>'+esc(b.name)+'</b><small>'+esc(b.role||'助理')+'</small></span></button>';
  }).join(''):'<div class="pjw-field-hint">暂无 Bot，可返回第 2 步添加，也可先创建窗口稍后在窗口内添加。</div>';
  return '<div class="pjw-win-card pjw-room-single-card" data-win-idx="'+i+'">'+
   '<div class="pjw-room-single-head">'+
    '<div class="pjw-face-stack" data-win-faces="'+i+'">'+renderFacesHtml(ids)+'</div>'+
    '<div class="pjw-room-single-title"><div class="pjw-win-title-row"><b>窗口 '+(i+1)+'</b>'+(i===0?'<span class="pjw-main-badge">默认窗口</span>':'')+'</div><small>'+(grp?'Bot 群聊窗口':'普通对话窗口')+'</small></div>'+
    '<button type="button" class="pjw-win-del" data-pjw-win-del="'+i+'"'+(wizard.windows.length<=1?' disabled':'')+' aria-label="删除窗口 '+(i+1)+'">删除</button>'+
   '</div>'+
   '<label class="pjw-label" for="pjwWinName-'+i+'">窗口名称</label>'+
   '<input class="pjw-input" id="pjwWinName-'+i+'" data-win-field="name" type="text" maxlength="40" value="'+esc(w.name||'')+'" placeholder="如：产品功能与交互优化">'+
   '<p class="pjw-field-hint pjw-win-err is-err" data-win-err="'+i+'" hidden></p>'+
   '<label class="pjw-label" for="pjwWinGoal-'+i+'">目标 / 主题（可留空）</label>'+
   '<input class="pjw-input" id="pjwWinGoal-'+i+'" data-win-field="goal" type="text" maxlength="120" value="'+esc(w.goal||'')+'" placeholder="">'+
   '<label class="pjw-win-grp-toggle" for="pjwWinGrp-'+i+'"><input type="checkbox" id="pjwWinGrp-'+i+'" data-win-field="groupEnabled"'+(grp?' checked':'')+'><span>开启 Bot 群聊</span></label>'+
   '<p class="pjw-field-hint pjw-win-grp-tip">未勾选则为普通对话窗口；创建后开启不可改回普通对话</p>'+
   '<div class="pjw-pick-head"><span class="pjw-label" style="margin:0">选择窗口成员</span><div class="pjw-pick-head-r"><button type="button" class="pjw-link-btn" data-pjw-win-all="'+i+'"'+(grp?'':' disabled')+'>全选成员</button><span class="pjw-pick-count" data-win-count="'+i+'">已选 '+ids.length+' 位</span></div></div>'+
   '<div class="pjw-pick-list'+(grp?'':' is-disabled')+'" role="group" aria-label="窗口成员">'+items+'</div>'+
   '<p class="pjw-field-hint" data-win-pick-tip="'+i+'">'+(grp?'成员来自项目 Bot 池，手动调整后本卡不再自动跟随团队变化':'启用群聊后可勾选群成员')+'</p>'+
  '</div>';
 }).join('');
 wizard.rooms=wizard.windows;
}
function syncCardGroupDom(card,w){
 if(!card||!w)return;
 const grp=w.groupEnabled===true;
 card.querySelectorAll('[data-win-pick-bot]').forEach(function(btn){
  btn.disabled=!grp;
  const on=(w.botIds||[]).map(String).indexOf(String(btn.getAttribute('data-win-pick-bot')))!==-1;
  btn.setAttribute('aria-pressed',on?'true':'false');
 });
 const allBtn=card.querySelector('[data-pjw-win-all]');if(allBtn)allBtn.disabled=!grp;
 const list=card.querySelector('.pjw-pick-list');if(list)list.classList.toggle('is-disabled',!grp);
 const tip=card.querySelector('[data-win-pick-tip]');if(tip)tip.textContent=grp?'成员来自项目 Bot 池，手动调整后本卡不再自动跟随团队变化':'启用群聊后可勾选群成员';
 const sub=card.querySelector('.pjw-room-single-title small');if(sub)sub.textContent=grp?'Bot 群聊窗口':'普通对话窗口';
 const cnt=card.querySelector('[data-win-count]');if(cnt)cnt.textContent='已选 '+(w.botIds||[]).length+' 位';
 const fc=card.querySelector('[data-win-faces]');if(fc)fc.innerHTML=renderFacesHtml(w.botIds||[]);
}
function commitWinDraftsFromDom(){
 if(!wizard)return;
 ensureWizardWindows();
 $$('#pjwWindowList .pjw-win-card[data-win-idx]').forEach(function(card){
  const i=Number(card.getAttribute('data-win-idx')),w=wizard.windows[i];if(!w)return;
  const nameIn=card.querySelector('[data-win-field="name"]'),goalIn=card.querySelector('[data-win-field="goal"]'),grpIn=card.querySelector('[data-win-field="groupEnabled"]');
  if(nameIn)w.name=nameIn.value;
  if(goalIn)w.goal=goalIn.value;
  if(grpIn)w.groupEnabled=!!grpIn.checked;
  w.botIds=Array.from(card.querySelectorAll('[data-win-pick-bot][aria-pressed="true"]')).map(function(b){return String(b.getAttribute('data-win-pick-bot'))}).filter(function(bid){return w.groupEnabled||w.botIds.map(String).indexOf(bid)!==-1});
 });
 ensureWizardWindows();
}
function showWinCardError(idx,msg){
 $$('#pjwWindowList [data-win-err]').forEach(function(el){el.textContent='';el.hidden=true});
 $$('#pjwWindowList [data-win-field="name"]').forEach(function(el){el.classList.remove('is-err')});
 if(idx==null||idx<0)return;
 const err=$('#pjwWindowList [data-win-err="'+idx+'"]'),inp=$('#pjwWinName-'+idx);
 if(err){err.textContent=msg;err.hidden=false}
 if(inp){inp.classList.add('is-err');try{inp.focus()}catch(e){}}
}
function commitRoomDraft(opts){
 opts=opts||{};if(!wizard)return false;
 commitWinDraftsFromDom();
 const list=ensureWizardWindows(),seen={};
 for(let i=0;i<list.length;i++){
  const w=list[i],nm=String(w.name||'').trim(),low=nm.toLowerCase();
  if(!nm){
   if(!opts.silent||true){setStage(3);showWinCardError(i,'请输入窗口名称');toastMsg('窗口 '+(i+1)+'：请输入窗口名称')}
   return false;
  }
  if(seen[low]){
   if(!opts.silent||true){setStage(3);showWinCardError(i,'已有同名窗口，请使用其他名称');toastMsg('已有同名窗口「'+nm+'」，请使用其他名称')}
   return false;
  }
  seen[low]=true;w.name=nm;
 }
 showWinCardError(-1,'');
 return true;
}
function addWizardWindowCard(){
 if(!wizard)return;
 commitWinDraftsFromDom();
 const list=ensureWizardWindows(),idx=list.length;
 let n=idx+1,name='窗口 '+n,used={};list.forEach(function(w){used[String(w.name).trim().toLowerCase()]=true});
 while(used[name.toLowerCase()]){n++;name='窗口 '+n}
 list.push({id:uid('win'),name:name,goal:'',groupEnabled:false,botIds:wizard.bots.map(function(b){return String(b.id)}),connectors:[],createdAt:Date.now(),isMain:false,autoSync:true});
 wizard.rooms=list;renderRoomList();
 const inp=$('#pjwWinName-'+idx);if(inp){inp.focus();try{inp.select()}catch(e){}}
}
function removeWizardWindowCard(idx){
 if(!wizard)return;
 const list=ensureWizardWindows();if(list.length<=1)return;
 commitWinDraftsFromDom();
 list.splice(idx,1);wizard.windows=list;wizard.rooms=list;
 renderRoomList();
 const nextIdx=Math.min(idx,list.length-1),inp=$('#pjwWinName-'+nextIdx);
 if(inp)inp.focus();else{const ab=$('#pjwAddWindow');if(ab)ab.focus()}
}
function showRoomEditor(){return}
function closeRoomEditor(){return}
/* ---------- 阶段切换与模式 UI ---------- */
const STAGE_SUBS={
 1:'先确定项目工作文件夹，之后项目里的 bot 产出都会保存在这里。',
 2:'从 Bot 工坊勾选已配置好的 Bot 导入项目，也可直接下一步稍后在项目里导入。',
 3:'设置初始窗口与群聊成员，也可直接创建后再添加窗口。'
};
const FOOT_NOTES={
 1:'产出只写入关联文件夹，不使用默认工作目录',
 2:'Bot 统一在 Bot 工坊创建配置，项目中按需勾选导入',
 3:'创建后进入第一个窗口，所有产出写入项目文件夹'
};
function syncModeUI(){
 $$('input[name="pjwMode"]').forEach(function(r){r.checked=(r.value===wizard.mode)});
 $$('#projForm [data-mode-body]').forEach(function(b){b.hidden=b.dataset.modeBody!==wizard.mode});
}
function setStage(n){
 if(!wizard)return;
 const prev=wizard.stage;
 if(prev===1&&n!==1){$('#pjwDirPicker').hidden=true}
 if(prev===2&&n!==2)autoSaveCurrentBotForm();
 wizard.stage=n;
 const gh=$('#projForm .guide-progress-head');if(gh)gh.setAttribute('data-guide-stage',String(n));
 $$('#projForm .guide-step[data-step]').forEach(function(st){
  const s=Number(st.dataset.step);st.classList.toggle('done',s<n);st.classList.toggle('cur',s===n);
 });
 $('#pjwStepSub').textContent=STAGE_SUBS[n];
 $$('#projForm .pjw-pane[data-pane]').forEach(function(p){p.hidden=Number(p.dataset.pane)!==n});
 const prevBtn=$('#pjwPrev'),nextBtn=$('#pjwNext'),createBtn=$('#projCreate'),foot=$('#pjwFootNote'),form=$('#projForm');
 if(form.classList.contains('is-edit')){
  prevBtn.hidden=true;nextBtn.hidden=true;createBtn.hidden=false;createBtn.textContent='保存';
  foot.textContent='可修改名称与说明；Bot 团队与窗口可在项目窗口内管理';
  syncCreateBtnState();return;
 }
 prevBtn.hidden=n===1;nextBtn.hidden=n===3;createBtn.hidden=n!==3;createBtn.textContent='创建项目并进入';
 foot.textContent=FOOT_NOTES[n];
 syncRootBar();syncCreateBtnState();
 if(n===3){ensureWizardWindows();renderRoomList()}
}
function onNext(){
 if(!wizard)return;
 if(wizard.stage===1){if(validateStage1(false))setStage(2)}
 else if(wizard.stage===2){autoSaveCurrentBotForm();setStage(3)}
}
function onPrev(){
 if(!wizard)return;
 if(wizard.stage===3)setStage(2);
 else if(wizard.stage===2){wizard.folderPath=$('#pjwFolderPath').value;wizard.gitUrl=$('#pjwGitUrl').value;setStage(1);syncRootBar()}
}

/* ---------- 生命周期与提交闭环 ---------- */
window.openProjModal=function(editing){
 lastTriggerEl=(document.activeElement&&document.activeElement!==document.body)?document.activeElement:null;
 document.querySelectorAll('.ah-overlay.open').forEach(function(el){el.classList.remove('open')});
 const rm=document.getElementById('orchRoomMgrOverlay');if(rm){rm.hidden=true;rm.classList.remove('open')}
 if(editing)window.hydrateProjectMeta(editing);
 const isEdit=!!editing;
 const initWins=isEdit?deepCopy(Array.isArray(editing.windows)&&editing.windows.length?editing.windows:(editing.rooms||[])):null;
 wizard={
  stage:1,mode:'folder',editing:editing||null,
  folderPath:isEdit?(editing.rootPath||''):'',cloneParent:'',emptyParent:'',gitUrl:'',
  bots:isEdit?deepCopy(editing.bots||[]):[],windows:initWins&&initWins.length?initWins:[{id:'main',name:'项目主窗口',goal:'',groupEnabled:false,botIds:[],connectors:[],createdAt:Date.now(),isMain:true,autoSync:true}],
  editBotIdx:-1,botFormOpen:false,botSnapshot:null,nameAutoFilled:false,
  dirPickerTarget:'folder',_formModels:[]
 };
 ensureWizardWindows();wizard.rooms=wizard.windows;
 const form=$('#projForm'),ov=$('#projOverlay');
 form.classList.toggle('is-edit',isEdit);
 $('#projModalTitle').textContent=isEdit?'编辑项目':'新建项目';
 $('#projName').value=isEdit?(editing.name||''):'';
 $('#projDesc').value=isEdit?(editing.description||editing.desc||''):'';
 $('#projInstructions').value=isEdit?(editing.instructions||''):'';
 $('#pjwFolderPath').value=isEdit?(editing.rootPath||''):'';
 $('#pjwCloneParent').value='';$('#pjwEmptyParent').value='';$('#pjwGitUrl').value='';
 $('#pjwNewDirName').value='';$('#pjwDirPicker').hidden=true;delete $('#pjwDirPicker').dataset.openFor;
 const adv=form.querySelector('.pjw-adv');if(adv)adv.open=isEdit;
 const rn=form.querySelector('.pjw-root-note');if(rn)rn.textContent=isEdit?'已绑定的项目文件夹（重命名不改路径）':'文件将保存在此目录';
 showRoomEditor(false);closeBotFormSilently();
 const pls=$("#pjwLibSearch");if(pls)pls.value="";
 $('#projCancel').onclick=null;$('#projCloseX').onclick=null;
 window.__projWizardActive=true;
 ov.classList.add('open');
 syncModeUI();renderBotList();renderRoomList();syncRootBar();setStage(1);
 setTimeout(function(){if(!wizard)return;const n=$('#projName');if(n){n.focus();if(isEdit)n.select()}},30);
};
function closeBotFormSilently(){
 if(!wizard)return;
 wizard.botFormOpen=false;wizard.editBotIdx=-1;wizard.botSnapshot=null;
 $('#pjwBotEditorTitle').textContent='配置 Bot';
 $('#pjwBotForm').hidden=true;$('#pjwEditorEmpty').hidden=false;
}
window.closeProjModal=function(){
 const ov=$('#projOverlay');if(ov)ov.classList.remove('open');
 wizard=null;window.__projWizardActive=false;
 try{if(window.projState)window.projState.editingId=null;else if(typeof projState!=='undefined')projState.editingId=null}catch(e){}
 if(lastTriggerEl&&lastTriggerEl.isConnected){try{lastTriggerEl.focus()}catch(e){}}
 lastTriggerEl=null;
};

async function saveEditProject(goGroup){
 const p=wizard&&wizard.editing;if(!p)return false;
 const name=$('#projName').value.trim();
 if(!name){toastMsg('先给项目起个名字');$('#projName').focus();return false}
 const description=$('#projDesc').value.trim(),instructions=$('#projInstructions').value.trim();
 const btn=$('#projCreate');btn.disabled=true;btn.textContent='正在保存…';
 try{
  var editPatch={id:p.id,name:name,description:description,instructions:instructions};
  if(wizard&&Array.isArray(wizard.windows)&&wizard.windows.length)editPatch.windows=deepCopy(wizard.windows);
  if(wizard&&Array.isArray(wizard.bots))editPatch.bots=deepCopy(wizard.bots);
  await projectApi('update',editPatch);
  p.name=name;p.description=description;p.desc=description;p.instructions=instructions;p.updated_at_ms=Date.now();p.updatedAt=Date.now();
  window.hydrateProjectMeta(p);
  window.closeProjModal();
  if(window.__task6&&window.__task6.refreshProjects)await window.__task6.refreshProjects();
  if(window.renderProjects)window.renderProjects();
  if(goGroup){
   const latest=realGetProjects().filter(function(x){return String(x.id)===String(p.id)})[0]||p;
   window.hydrateProjectMeta(latest);
   window.__orchProjects=realGetProjects();
   if(window.__orchOpen)window.__orchOpen(latest);
  }
  toastMsg(goGroup?('已保存并进入项目群「'+name+'」'):('已保存项目「'+name+'」'));
  return true;
 }catch(err){
  toastMsg('保存没完成：'+(err&&err.message||err));
  if(wizard){btn.disabled=false;btn.textContent='保存'}
  return false;
 }
}
async function onGoGroupFromEdit(){
 if(!wizard||!wizard.editing)return;
 await saveEditProject(true);
}

window.__projWizardSubmit=async function(event){
 if(submitting)return;
 try{
  if(wizard&&wizard.editing){
   if(!$('#projName').value.trim()){toastMsg('先给项目起个名字');$('#projName').focus();return}
   await saveEditProject(false);
   return;
  }
  if(!wizard)return;
  if(wizard.stage!==3){toastMsg('请先完成前面步骤，在第 3 步确认初始窗口后创建');return}
  commitWinDraftsFromDom();
  autoSaveCurrentBotForm();
  commitWinDraftsFromDom();
  if(!commitRoomDraft({silent:false}))return;
  if(!validateStage1(true)){setStage(1);validateStage1(false);return}
  const name=$('#projName').value.trim(),description=$('#projDesc').value.trim(),instructions=$('#projInstructions').value.trim();
  ensureWizardWindows();
  const cleanWins=wizard.windows.map(function(w,i){return {id:String(w.id),name:String(w.name).trim(),goal:String(w.goal||''),groupEnabled:w.groupEnabled===true,botIds:(w.botIds||[]).map(String),connectors:Array.isArray(w.connectors)?w.connectors.map(String):[],createdAt:Number(w.createdAt)||Date.now(),isMain:i===0}});
  const windowsCopy=deepCopy(cleanWins),roomsCopy=cleanWins.map(function(w){return {id:w.id,name:w.name,goal:w.goal,groupEnabled:w.groupEnabled,botIds:w.botIds.slice(),connectors:Array.isArray(w.connectors)?w.connectors.slice():[],isMain:w.isMain}});
  const rootPath=computeRootPath();
  const botsCopy=deepCopy(wizard.bots);
  submitting=true;
  const btn=$('#projCreate');btn.disabled=true;btn.textContent='正在创建…';
  try{
   const raw=await projectApi('create',{name:name,description:description,instructions:instructions,rootPath:rootPath,root_path:rootPath,folderPath:rootPath,windows:windowsCopy,rooms:roomsCopy,bots:botsCopy});
   let created=raw&&raw.project?raw.project:raw,pid=created&&created.id;
   if(!pid){
    const listRaw=await projectApi('list');
    const arr=Array.isArray(listRaw)?listRaw:((listRaw&&(listRaw.projects||listRaw.items))||[]);
    const hit=arr.filter(function(x){return x.name===name}).sort(function(a,b){return (b.updated_at_ms||0)-(a.updated_at_ms||0)})[0];
    if(hit)pid=hit.id;
   }
   if(!pid)throw new Error('创建项目未返回有效 ID，请重试');
   try{localStorage.setItem('yanban-proj-root-'+pid,rootPath)}catch(e){}
   writeJSON('yanban-orch-bots-'+pid,botsCopy);
   writeJSON('yanban-proj-windows-'+pid,windowsCopy);
   try{if(localStorage.getItem('yanban-orch-msgs-'+pid)===null)writeJSON('yanban-orch-msgs-'+pid,[])}catch(e){}
   writeJSON('yanban-proj-meta-'+pid,{rootPath:rootPath,updatedAt:Date.now()});
   const mainWin=cleanWins.filter(function(w){return w.isMain})[0]||cleanWins[0];
   try{localStorage.setItem('yanban-orch-active-room-'+pid,String(mainWin.id))}catch(e){}
   if(window.__task6&&window.__task6.refreshProjects)await window.__task6.refreshProjects();
   let project=realGetProjects().filter(function(x){return String(x.id)===String(pid)})[0];
   if(!project){project={id:pid,name:name,description:description,instructions:instructions,updated_at_ms:Date.now()};window.__orchProjects=realGetProjects().concat([project])}
   Object.assign(project,{rootPath:rootPath,folderPath:rootPath,bots:botsCopy,windows:windowsCopy,rooms:roomsCopy});
   window.hydrateProjectMeta(project);
   project.windows=windowsCopy;project.rooms=windowsCopy;
   window.closeProjModal();
   if(typeof window.openProjects==='function'){await window.openProjects()}else if(window.renderProjects){window.renderProjects()}
   const finalProject=realGetProjects().filter(function(x){return String(x.id)===String(pid)})[0]||project;
   Object.assign(finalProject,{windows:windowsCopy,rooms:windowsCopy,bots:botsCopy});
   window.hydrateProjectMeta(finalProject);
   finalProject.windows=windowsCopy;finalProject.rooms=windowsCopy;
   window.__orchProjects=realGetProjects();
   if(window.__orchOpen)window.__orchOpen(finalProject,{windowId:mainWin.id});
   if(window.__refreshSideBots){try{window.__refreshSideBots()}catch(e){}}
   toastMsg('已创建项目「'+name+'」，所有产出将保存在 '+rootPath.split('/').pop());
  }catch(err){
   toastMsg('创建没完成：'+(err&&err.message||err));
   if(wizard){btn.disabled=false;btn.textContent='创建项目并进入';syncCreateBtnState()}
  }
 }finally{submitting=false}
};

/* ---------- 一次性事件绑定（不克隆 DOM，收口所有交互） ---------- */
function bindWizardEvents(){
 const form=$('#projForm'),ov=$('#projOverlay');
 if(!form||!ov)return;
 form.addEventListener('submit',function(e){
  e.preventDefault();e.stopImmediatePropagation();
  window.__projWizardSubmit(e);
 });
 ov.addEventListener('click',function(e){
  if(e.target===ov){e.preventDefault();e.stopImmediatePropagation();window.closeProjModal();return}
 },true);
 ov.addEventListener('click',function(e){
  const t=e.target;if(!t||!t.closest||!wizard)return;
  if(t.closest('#projCancel')||t.closest('#projCloseX')){e.preventDefault();e.stopPropagation();window.closeProjModal();return}
  if(t.closest('#pjwPrev')){e.preventDefault();onPrev();return}
  if(t.closest('#pjwNext')){e.preventDefault();onNext();return}
  if(t.closest('#pjwPickFolder')){e.preventDefault();openNativeFolderPicker('folder');return}
  const pp=t.closest('[data-pjw-pick-parent]');if(pp){e.preventDefault();openNativeFolderPicker(pp.dataset.pjwPickParent);return}
  if(t.closest('#pjwDirNewBtn')){e.preventDefault();dirNewConfirm();return}
  if(t.closest('#pjwDirConfirmBtn')){e.preventDefault();dirConfirm();return}
  const dirOpt=t.closest('.pjw-dir-option');
  if(dirOpt){$('#pjwDirPicker').querySelectorAll('.pjw-dir-option').forEach(function(o){o.classList.toggle('on',o===dirOpt);o.setAttribute('aria-checked',o===dirOpt?'true':'false')});return}
  if(t.closest('#pjwGoBotHub')){e.preventDefault();window.closeProjModal();if(typeof onNav==='function')onNav({id:'bots',label:'Bot 工坊'});toastMsg('在 Bot 工坊建好并保存后，再回来新建项目即可勾选导入');return}
  if(t.closest('#pjwLibAll')){e.preventDefault();wizardLibAll(true);return}
  if(t.closest('#pjwLibNone')){e.preventDefault();wizardLibAll(false);return}
  const libRow=t.closest('[data-pjw-lib-row]');if(libRow){e.preventDefault();toggleWizardLibBot(libRow.getAttribute('data-pjw-lib-row'));return}
  if(t.closest('#pjwPresetTeam')){e.preventDefault();addPresetTeam();return}
  if(t.closest('#pjwAddBot')){e.preventDefault();newBotDraft();return}
  const toneBtn=t.closest('.pjw-tone-dot');if(toneBtn){$$('#pjwBotTones .pjw-tone-dot').forEach(function(d){d.classList.toggle('on',d===toneBtn)});return}
  const chip=t.closest('.pjw-role-chip');
  if(chip){
   $('#pjwBotRole').value=chip.dataset.role;
   const nameEl=$('#pjwBotName');
   if(!nameEl.value.trim()||nameEl.dataset.autoFilled==='1'){nameEl.value=chip.dataset.role;nameEl.dataset.autoFilled='1'}
   syncRoleChips();return;
  }
  if(t.closest('#pjwSaveBot')){e.preventDefault();commitBotForm({silent:false});return}
  if(t.closest('#pjwCancelBotEdit')){e.preventDefault();cancelBotEdit();return}
  const delBot=t.closest('[data-pjw-del]');if(delBot){e.preventDefault();e.stopPropagation();removeBotAt(Number(delBot.dataset.pjwDel));return}
  const editBotBtn=t.closest('[data-pjw-bot-edit]');
  if(editBotBtn){e.preventDefault();const idx=Number(editBotBtn.dataset.pjwBotEdit);if(idx!==wizard.editBotIdx)autoSaveCurrentBotForm();loadBotIntoForm(idx);return}
  const botCard=t.closest('[data-bot-idx]');
  if(botCard){const idx=Number(botCard.dataset.botIdx);if(!(wizard.botFormOpen&&wizard.editBotIdx===idx)){autoSaveCurrentBotForm();loadBotIntoForm(idx)}return}
  if(t.closest('#pjwAddWindow')||t.closest('[data-pjw-add-window]')){e.preventDefault();addWizardWindowCard();return}
  const delWin=t.closest('[data-pjw-win-del]');
  if(delWin){e.preventDefault();e.stopPropagation();removeWizardWindowCard(Number(delWin.dataset.pjwWinDel));return}
  const allWin=t.closest('[data-pjw-win-all]');
  if(allWin){
   e.preventDefault();if(allWin.disabled)return;
   const card=allWin.closest('[data-win-idx]'),idx=card?Number(card.getAttribute('data-win-idx')):-1;
   const list=ensureWizardWindows(),w=list[idx];if(!w||!w.groupEnabled)return;
   const poolIds=wizard.bots.map(function(b){return String(b.id)}),curIds=(w.botIds||[]).map(String);
   const allOn=poolIds.length>0&&poolIds.every(function(id){return curIds.indexOf(id)!==-1});
   w.botIds=allOn?[]:poolIds.slice();w.autoSync=!allOn&&poolIds.length>0;
   syncCardGroupDom(card,w);return;
  }
  const pickItem=t.closest('[data-win-pick-bot]');
  if(pickItem){
   if(pickItem.disabled)return;
   const card=pickItem.closest('[data-win-idx]'),idx=card?Number(card.getAttribute('data-win-idx')):-1;
   const w=ensureWizardWindows()[idx];if(!w||!w.groupEnabled)return;
   const id=String(pickItem.getAttribute('data-win-pick-bot')),arr=(w.botIds||[]).map(String),i=arr.indexOf(id);
   if(i>=0)arr.splice(i,1);else arr.push(id);
   w.botIds=arr;w.autoSync=false;
   pickItem.setAttribute('aria-pressed',i>=0?'false':'true');
   const cnt=card.querySelector('[data-win-count]');if(cnt)cnt.textContent='已选 '+arr.length+' 位';
   const fc=card.querySelector('[data-win-faces]');if(fc)fc.innerHTML=renderFacesHtml(arr);
   return;
  }
  if(t.closest('#pjwGoGroup')){e.preventDefault();onGoGroupFromEdit();return}
 });
 ov.addEventListener('input',function(e){
  if(!wizard)return;
  const t=e.target,f=t&&t.getAttribute?t.getAttribute('data-win-field'):'';
  if(f==='name'||f==='goal'){
   const card=t.closest('[data-win-idx]'),idx=card?Number(card.getAttribute('data-win-idx')):-1,w=ensureWizardWindows()[idx];
   if(w){w[f]=t.value;showWinCardError(-1,'')}
  }
 });
 ov.addEventListener('change',function(e){
  const t=e.target;if(!wizard||!t||t.getAttribute('data-win-field')!=='groupEnabled')return;
  const card=t.closest('[data-win-idx]'),idx=card?Number(card.getAttribute('data-win-idx')):-1,w=ensureWizardWindows()[idx];
  if(w){w.groupEnabled=!!t.checked;syncCardGroupDom(card,w)}
 });
 ov.addEventListener('change',function(e){
  if(!wizard)return;
  const t=e.target;
  if(t.name==='pjwMode'){wizard.mode=t.value;$('#pjwDirPicker').hidden=true;syncModeUI();syncRootBar();return}
  if(t.id==='pjwBotAgent'){
   const prevModel=$('#pjwBotModel').value,oldList=wizard._formModels||[],prevChatId=(prevModel&&oldList[Number(prevModel)])?oldList[Number(prevModel)].chatId:'';
   renderModelOptions(prevChatId,'');return;
  }
  if(t.id==='pjwBotModel'){
   if(t.value&&t.value!=='__none__'&&wizard._formModels&&wizard._formModels[Number(t.value)]){
    const en=wizard._formModels[Number(t.value)];
    const ag=normAgent(en.providerKey);
    $('#pjwBotAgent').value=ag;
   }
   renderEffortOptions('');return;
  }
  if(t.name==='pjwPerm'){const h=$('#pjwPermHint');if(h)h.textContent=PERM_HINTS[t.value]||PERM_HINTS.confirm;return}
 });
 ov.addEventListener('input',function(e){
  if(!wizard)return;
  const t=e.target;
  if(['projName','pjwFolderPath','pjwGitUrl','pjwCloneParent','pjwEmptyParent'].indexOf(t.id)!==-1)syncRootBar();
  if(t.id==='pjwBotRole')syncRoleChips();
  if(t.id==='pjwBotName')t.dataset.autoFilled=t.value?'0':'1';
 });
 document.addEventListener('input',function(e){if(e.target&&e.target.id==='pjwLibSearch'&&wizard)renderBotList()});
document.addEventListener('keydown',function(e){if(wizard&&(e.key==='Enter'||e.key===' ')&&e.target&&e.target.getAttribute&&e.target.getAttribute('data-pjw-lib-row')){e.preventDefault();e.stopPropagation();toggleWizardLibBot(e.target.getAttribute('data-pjw-lib-row'))}},true);
document.addEventListener('keydown',function(e){
  const higherIds=['orchWinConfirmOverlay','libPreviewOverlay','orchBotSettingsOverlay','orchBotOverlay','orchRoomMgrOverlay'];
  for(const hid of higherIds){const el=document.getElementById(hid);if(el&&!el.hidden&&el.getClientRects().length>0)return}
  if(!wizard||!$('#projOverlay').classList.contains('open'))return;
  if(e.key==='Escape'){
   e.preventDefault();e.stopImmediatePropagation();
   if(!$('#pjwDirPicker').hidden){$('#pjwDirPicker').hidden=true;return}
   window.closeProjModal();return;
  }
  if(e.key==='Tab'){
   const fcs=Array.from($('#projForm').querySelectorAll('button,input,select,textarea,summary,[tabindex]:not([tabindex="-1"])')).filter(function(n){return !n.disabled&&n.getClientRects().length>0});
   if(!fcs.length)return;const first=fcs[0],last=fcs[fcs.length-1],act=document.activeElement;
   if(!$('#projForm').contains(act)){e.preventDefault();(e.shiftKey?last:first).focus();return}
   if(e.shiftKey&&act===first){e.preventDefault();last.focus()}
   else if(!e.shiftKey&&act===last){e.preventDefault();first.focus()}
   return;
  }
  if(e.key==='Enter'){
   if(e.isComposing||e.keyCode===229)return;
   const t=e.target;if(!t)return;
   if(t.tagName==='TEXTAREA'||t.tagName==='BUTTON'||t.type==='radio'||t.type==='checkbox'||t.type==='submit')return;
   if(t.id==='pjwNewDirName'){e.preventDefault();e.stopImmediatePropagation();dirNewConfirm();return}
   if(wizard.stage===3){
    e.preventDefault();e.stopPropagation();
    if(t.getAttribute&&t.getAttribute('data-win-field')==='name'){
     const card=t.closest('[data-win-idx]'),idx=card?Number(card.getAttribute('data-win-idx')):0;
     const g=$('#pjwWinGoal-'+idx);if(g)g.focus();
    }
    return;
   }
   e.preventDefault();
   if(wizard.stage===1)onNext();
   else if(wizard.stage===2){if(wizard.botFormOpen)commitBotForm({silent:false});else onNext()}
  }
 },true);
 window.openProjModal.__pjw=true;
 window.__pjwOpenModal=window.openProjModal;
}

/* ---------- 侧栏项目 Bots 聚合 ---------- */
window.__collectProjectBots=function(){
 const out=[];
 realGetProjects().forEach(function(p){
  if(!p||!p.id)return;
  window.hydrateProjectMeta(p);
  (p.bots||[]).forEach(function(b){out.push(Object.assign({},b,{__projectId:p.id,__projectName:p.name}))});
 });
 return out;
};

/* ---------- 个人主页微信小程序同步卡 ---------- */
const SYNC_KEY='yanban-miniapp-last-sync';
const syncState={busy:false,lastAt:Number(localStorage.getItem(SYNC_KEY)||0)||0,justDone:false,token:0};
function fmtSyncAgo(ts){
 if(!ts)return '与小程序同步项目、记忆与设置';
 const sec=Math.floor((Date.now()-ts)/1000);
 if(sec<60)return '上次同步：刚刚 · 一切已是最新';
 const min=Math.floor(sec/60);
 if(min<60)return '上次同步：'+min+' 分钟前 · 一切已是最新';
 return '上次同步：'+new Date(ts).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit'});
}
function syncCardHtml(){
 const st=syncState.busy?'loading':(syncState.justDone?'done':'idle');
 const btnCls='acc-sync-btn'+(st==='loading'?' is-loading':(st==='done'?' is-done':''));
 const label=st==='loading'?'同步中…':(st==='done'?'✓ 已同步':'同步');
 const desc=st==='loading'?'正在与微信小程序同步…':(st==='done'?'上次同步：刚刚 · 一切已是最新':fmtSyncAgo(syncState.lastAt));
 return '<div class="sm-section acc-sync-sec"><div class="acc-sync-card">'+
  '<span class="acc-sync-ico-box" aria-hidden="true"><svg width="19" height="19" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><rect x="7" y="2.5" width="10" height="19" rx="2.5"/><path d="M11 18h2"/></svg></span>'+
  '<div class="acc-sync-text"><div class="acc-sync-title">微信小程序同步</div><div class="acc-sync-desc" id="accSyncDesc" aria-live="polite">'+desc+'</div></div>'+
  '<button type="button" class="'+btnCls+'" id="accSyncBtn"'+(st==='loading'?' disabled':'')+'>'+
   '<span class="acc-sync-spin" aria-hidden="true"></span>'+
   '<svg class="acc-sync-refresh" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M20 11a8 8 0 1 0-2.3 5.7"/><path d="M20 4v7h-7"/></svg>'+
   '<span class="acc-sync-label">'+label+'</span>'+
  '</button></div></div>';
}
function renderSettingsAccountIfOpen(){
 try{
  const overlayOpen=document.querySelector('.settings-overlay.open, #settingsOverlay.open');
  const main=document.getElementById('settingsMain');
  if(main&&window.smCurrent==='account'&&overlayOpen)main.innerHTML=window.smPageHtml('account');
 }catch(e){}
}
const baseAccountHtml=window.smAccountHtml;
if(typeof baseAccountHtml==='function'&&!baseAccountHtml.__syncWrapped){
 const wrapped=function(){return String(baseAccountHtml.apply(this,arguments)||'')+syncCardHtml()};
 wrapped.__syncWrapped=true;
 window.smAccountHtml=wrapped;
}
document.addEventListener('click',function(e){
 const btn=e.target&&e.target.closest?e.target.closest('#accSyncBtn'):null;
 if(!btn)return;
 e.preventDefault();e.stopImmediatePropagation();
 if(syncState.busy)return;
 syncState.busy=true;syncState.justDone=false;
 const myToken=++syncState.token;
 renderSettingsAccountIfOpen();
 (async function(){
  try{
   if(window.__YANBAN_PREVIEW_DEMO__)await new Promise(function(r){setTimeout(r,900)});
   else{
    const res=await fetch('/migration/mobile/sync-status',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(window.YanbanCloudSync?window.YanbanCloudSync.buildSyncPayload():{action:'sync-push'})});
    const data=await res.json().catch(function(){return {}});
    if(!res.ok||data.ok===false)throw new Error('sync failed');
    if(Array.isArray(data.conflicts)&&data.conflicts.length){
     toastMsg('同步完成，但有 '+data.conflicts.length+' 项内容存在冲突，已保留本机版本');
     if(myToken===syncState.token){syncState.busy=false;syncState.justDone=false;renderSettingsAccountIfOpen()}
     return;
    }
   }
   if(myToken!==syncState.token)return;
   syncState.lastAt=Date.now();try{localStorage.setItem(SYNC_KEY,String(syncState.lastAt))}catch(e){}
   syncState.busy=false;syncState.justDone=true;renderSettingsAccountIfOpen();
   setTimeout(function(){if(syncState.token!==myToken)return;syncState.justDone=false;renderSettingsAccountIfOpen()},2000);
  }catch(err){
   toastMsg('同步没完成，请检查网络或确认微信已登录后再试');
   if(myToken===syncState.token){syncState.busy=false;syncState.justDone=false;renderSettingsAccountIfOpen()}
  }
 })();
},true);

/* ---------- 启动 ---------- */
function init(){
 bindWizardEvents();
 window.syncProjCreate=function(){syncCreateBtnState()};
 realGetProjects().forEach(function(p){window.hydrateProjectMeta(p)});
}
window.__pjwDebug={state:function(){return wizard},computeRootPath:computeRootPath,syncState:syncState,syncCardHtml:syncCardHtml};
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',init);else init();
})();
