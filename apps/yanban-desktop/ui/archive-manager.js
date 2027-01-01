/* 项目与窗口归档中心 + 侧栏窗口三点菜单 + 侧栏批量操作（纯前端本地持久化，不改 Go 后端）。
 * 设计原则：
 * 1) 归档只是「可见性标记」，从不删除项目、窗口或最近记录本身，取消归档后原位置/顺序/置顶/目录完全不变。
 * 2) 窗口归档与置顶标记独立存 localStorage 映射，并在 ensureProjectWindows 包装时重新挂载到窗口对象，
 *    即使后端 windows 结构体不回传扩展字段也不会丢失。
 */
(function(){
'use strict';
if(window.YanbanArchive)return;

var PROJ_ARCH_KEY='yanban-archive-projects-v1';
var WIN_FLAG_KEY='yanban-archive-winflags-v1';
var CONV_FLAG_KEY='yanban-archive-convflags-v1';

function readJSON(k,fb){try{var v=JSON.parse(localStorage.getItem(k)||'');return v&&typeof v==='object'?v:fb}catch(e){return fb}}
function writeJSON(k,v){try{localStorage.setItem(k,JSON.stringify(v))}catch(e){}}
function esc(s){return String(s==null?'':s).replace(/[&<>"']/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]})}
function toast(m){try{if(typeof window.toast==='function')window.toast(String(m))}catch(e){}}
function fmtDate(ts){
 if(!ts)return '';
 try{var d=new Date(Number(ts));return d.getFullYear()+'/'+String(d.getMonth()+1).padStart(2,'0')+'/'+String(d.getDate()).padStart(2,'0')+' '+String(d.getHours()).padStart(2,'0')+':'+String(d.getMinutes()).padStart(2,'0')}catch(e){return ''}
}
function confirmBox(opts){
 if(typeof window.showModal==='function'){
  var cf=document.getElementById('confirmOverlay');
  if(cf){
   cf.style.zIndex='1800';
   if(window.MutationObserver){
    var mo=new MutationObserver(function(){
     if(!cf.classList.contains('open')){cf.style.zIndex='';mo.disconnect()}
    });
    mo.observe(cf,{attributes:true,attributeFilter:['class']});
   }
  }
  return window.showModal(opts).then(function(v){return opts.input?(v===null||v===undefined?null:String(v)):(v===true)});
 }
 return Promise.resolve(window.confirm(String(opts.text||opts.title||'确认操作？')));
}

/* ---------- 图标 ---------- */
var SVG = {
 pin:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 4h6l-1 6 3 3v2H7v-2l3-3-1-6zM12 15v5"/></svg>',
 edit:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>',
 folder:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>',
 batch:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6h11M9 12h11M9 18h11M4 6h.01M4 12h.01M4 18h.01"/></svg>',
 arch:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="4.5" rx="1.3"/><path d="M5 8.5v10A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5v-10M10 12.5h4"/></svg>',
 chat:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.4 8.4 0 0 1-9 8.4 8.9 8.9 0 0 1-3.8-.8L3 20l1-4.4A8.4 8.4 0 1 1 21 11.5Z"/></svg>',
 group:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"/></svg>',
 restore:'<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 12a9 9 0 1 0 3-6.7L3 8"/><path d="M3 3v5h5"/></svg>',
 back:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m14 6-6 6 6 6"/></svg>',
 trash:'<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 6h18"/><path d="M8 6V4.5A1.5 1.5 0 0 1 9.5 3h5A1.5 1.5 0 0 1 16 4.5V6"/><path d="M19 6l-.8 13a2 2 0 0 1-2 1.9H7.8a2 2 0 0 1-2-1.9L5 6"/><path d="M10 10.5v6M14 10.5v6"/></svg>'
};

/* ---------- 项目归档状态 ---------- */
function projArchMap(){return readJSON(PROJ_ARCH_KEY,{})}
function isProjectArchived(pid){
 if(pid==null||pid==='')return false;
 var m=projArchMap();return !!(m[String(pid)]||m[String(pid)]===0&&m.hasOwnProperty(String(pid)));
}
function setProjectArchived(pid,on){
 var m=projArchMap(),k=String(pid);
 if(on)m[k]=Date.now();else delete m[k];
 writeJSON(PROJ_ARCH_KEY,m);
 try{
  var all=allProjects();
  all.forEach(function(p){if(p&&String(p.id)===k){p.archived=!!on;if(on)p.archivedAt=m[k]||Date.now();else delete p.archivedAt}});
 }catch(e){}
}

/* ---------- 项目窗口归档 / 置顶标记 ---------- */
function winFlagsMap(){return readJSON(WIN_FLAG_KEY,{})}
function winKey(pid,wid){return String(pid)+'|'+String(wid)}
function getWinFlag(pid,wid){var m=winFlagsMap(),f=m[winKey(pid,wid)];return f&&typeof f==='object'?f:{}}
function isWindowArchived(pid,wid){
 return !!getWinFlag(pid,wid).a;
}
function isWindowPinned(pid,wid){return !!getWinFlag(pid,wid).p}
/* 注意：Go projectWindow.UnmarshalJSON 开了 DisallowUnknownFields，禁止把 archived/pinned
 * 写入窗口对象，否则 syncProjectPatch 同步 windows 时会被后端 400 拒绝。
 * 因此这里保持纯映射判定、不修改任何窗口对象字段（保留空函数仅兼容 orchestration 调用点）。 */
function applyFlagsToWindows(p){return}
function setWindowArchivedFlag(pid,wid,on){
 var p=findProject(pid);if(!p||!findWinIn(p,wid))return false;
 var m=winFlagsMap(),k=winKey(pid,wid),f=m[k]||{};
 f.a=on?(f.a||Date.now()):0;
 if(!f.a&&!f.p)delete m[k];else m[k]=f;
 writeJSON(WIN_FLAG_KEY,m);
 return true;
}
function setWindowPinnedFlag(pid,wid,on){
 var p=findProject(pid);if(!p||!findWinIn(p,wid))return false;
 var m=winFlagsMap(),k=winKey(pid,wid),f=m[k]||{};
 f.p=on?(f.p||Date.now()):0;
 if(!f.a&&!f.p)delete m[k];else m[k]=f;
 writeJSON(WIN_FLAG_KEY,m);
 return true;
}

/* ---------- 独立对话窗口（不属于项目）标记 ---------- */
function convFlagsMap(){return readJSON(CONV_FLAG_KEY,{})}
function getConvFlag(cid){var f=convFlagsMap()[String(cid)];return f&&typeof f==='object'?f:{}}
function isConvArchived(cid){return !!getConvFlag(cid).a}
function setConvArchivedFlag(cid,on){
 var m=convFlagsMap(),k=String(cid),f=m[k]||{};
 if(on){f.a=f.a||Date.now();if(!f.o)f.o=(window.YanbanArchive._convTitles&&window.YanbanArchive._convTitles[k])||f.t||''}else f.a=0;
 m[k]=f;if(!f.a&&!f.p&&!f.t)delete m[k];
 writeJSON(CONV_FLAG_KEY,m);
}
function setConvPinnedFlag(cid,on){
 var m=convFlagsMap(),k=String(cid),f=m[k]||{};
 f.p=on?(f.p||Date.now()):0;
 m[k]=f;if(!f.a&&!f.p&&!f.t)delete m[k];
 writeJSON(CONV_FLAG_KEY,m);
}
function setConvTitle(cid,title){
 var m=convFlagsMap(),k=String(cid),f=m[k]||{};
 f.t=String(title||'').trim();m[k]=f;
 writeJSON(CONV_FLAG_KEY,m);
}

/* ---------- 查找项目与窗口 ---------- */
function allProjects(){
 var out=[],seen={};
 function add(arr){
  (Array.isArray(arr)?arr:[]).forEach(function(p){
   if(!p||p.id==null||String(p.id)==='default-project')return;
   var k=String(p.id);
   if(seen[k])return;seen[k]=1;out.push(p);
  });
 }
 try{if(window.__task6&&typeof window.__task6.projects==='function')add(window.__task6.projects())}catch(e){}
 try{add(window.__orchProjects)}catch(e){}
 try{if(Array.isArray(window.projects))add(window.projects)}catch(e){}
 try{add(JSON.parse(localStorage.getItem('yanban-projects-v1')||'[]'))}catch(e){}
 try{add(window.YanbanArchive._fetchedProjects)}catch(e){}
 return out;
}
function findProject(pid){
 var list=allProjects(),k=String(pid);
 for(var i=0;i<list.length;i++)if(String(list[i].id)===k)return list[i];
 return null;
}
function winsOf(p){
 if(!p)return[];
 try{if(typeof window.__orchEnsureProjectWindows==='function')return window.__orchEnsureProjectWindows(p)||[]}catch(e){}
 return Array.isArray(p.windows)?p.windows:(Array.isArray(p.rooms)?p.rooms:[]);
}
function findWinIn(p,wid){
 var ws=winsOf(p);
 for(var i=0;i<ws.length;i++)if(ws[i]&&String(ws[i].id)===String(wid))return ws[i];
 return null;
}
function archivedWinsOfProject(pid){
 var p=findProject(pid);if(!p)return[];
 return winsOf(p).filter(function(w){return w&&w.id!=null&&isWindowArchived(pid,w.id)});
}
function activeWinsOfProject(pid){
 var p=findProject(pid);if(!p)return[];
 return winsOf(p).filter(function(w){return w&&w.id!=null&&!isWindowArchived(pid,w.id)});
}
function flagNowOf(pid,wid){return getWinFlag(pid,wid).a||0}
function fetchAllProjectsAsync(){
 return fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'list'}),cache:'no-store'})
  .then(function(r){return r.ok?r.json():[]})
  .then(function(d){
   var arr=Array.isArray(d)?d:((d&&(d.projects||d.items))||[]);
   window.YanbanArchive._fetchedProjects=arr.filter(function(p){return p&&p.id&&String(p.id)!=='default-project'});
   // 同时把归档/窗口标记同步到 task6 缓存里的同名项目
   try{
    if(window.__task6&&typeof window.__task6.projects==='function'){
     var t=window.__task6.projects()||[];
     t.forEach(function(tp){window.YanbanArchive._fetchedProjects.forEach(function(fp){if(String(tp.id)===String(fp.id)&&(!tp.windows||!tp.windows.length)&&fp.windows)tp.windows=fp.windows})});
    }
   }catch(e){}
  }).catch(function(){});
}

/* ---------- 归档 / 取消归档（带确认） ---------- */
function archiveProjectById(pid,opts){
 var p=findProject(pid);
 if(!p||isProjectArchived(pid))return Promise.resolve(false);
 opts=opts||{};
 var run=function(){
  setProjectArchived(pid,true);
  // 若该项目当前在工作区打开，干净退出到项目列表
  try{
   if(window.__orchDebug&&window.__orchDebug.state&&String(window.__orchDebug.state.projId)===String(pid)){
    var pp=document.getElementById('projectsPage');
    if(window.__orchDebug.closeWorkspace)window.__orchDebug.closeWorkspace();
    else if(pp&&pp.classList.contains('orch-on')){var b=document.getElementById('orchBack');if(b)b.click()}
   }
  }catch(e){}
  refreshAll();
  if(!opts.silentToast)toast('已归档项目「'+(p.name||pid)+'」，可在「项目 → 已归档 → 项目归档」中恢复');
  return true;
 };
 if(opts.skipConfirm)return Promise.resolve(run());
 return confirmBox({
  title:'归档项目「'+(p.name||pid)+'」？',
  text:'归档后整个项目及其窗口会从项目列表和左侧栏收起，不会删除任何数据。可随时在「项目 → 已归档 → 项目归档」取消归档恢复原样。',
  okText:'归档项目'
 }).then(function(ok){return ok?run():false});
}

function unarchiveProjectById(pid,opts){
 var p=findProject(pid);
 opts=opts||{};
 if(!isProjectArchived(pid))return Promise.resolve(false);
 var name=p?(p.name||pid):String(pid);
 var run=function(){
  setProjectArchived(pid,false);
  refreshAll();
  if(!opts.silentToast)toast('已取消归档，项目「'+name+'」已恢复原位');
  return true;
 };
 if(opts.skipConfirm)return Promise.resolve(run());
 return confirmBox({
  title:'取消归档该项目？',
  text:'确认后项目「'+name+'」及其窗口会恢复到原项目列表与左侧栏，原有名称、目录和窗口顺序保持不变。',
  okText:'取消归档'
 }).then(function(ok){return ok?run():false});
}

function archiveWindowItems(items,opts){
 items=(items||[]).filter(Boolean);
 opts=opts||{};
 var valid=[];
 items.forEach(function(it){
  if(!it)return;
  if(it.cid){if(!isConvArchived(it.cid))valid.push({type:'conv',cid:String(it.cid),name:it.name||convTitleOf(it.cid)})}
  else if(it.pid&&it.wid){if(!isWindowArchived(it.pid,it.wid))valid.push({type:'win',pid:String(it.pid),wid:String(it.wid),name:it.name||windowNameOf(it.pid,it.wid)})}
 });
 if(!valid.length){if(!opts.silentToast)toast('所选窗口已经在归档中');return Promise.resolve(false)}
 var doRun=function(){
  var byPid={},count=0;
  valid.forEach(function(v){
   if(v.type==='conv'){setConvArchivedFlag(v.cid,true);count++}
   else{setWindowArchivedFlag(v.pid,v.wid,true);byPid[v.pid]=true;count++}
  });
  // 保存各受影响项目的窗口数组
  Object.keys(byPid).forEach(function(pid){
   var p=findProject(pid);if(p&&window.__orchSaveProjectWindows){try{window.__orchSaveProjectWindows(p)}catch(e){}}
  });
  afterWindowArchiveMutation(byPid);
  refreshAll();
  if(!opts.silentToast)toast(count>1?('已归档 '+count+' 个窗口，可在「已归档」中恢复'):('已归档「'+valid[0].name+'」，可在「已归档」中恢复'));
  return true;
 };
 if(opts.skipConfirm)return Promise.resolve(doRun());
 var txt=valid.length===1
  ?'归档后窗口「'+valid[0].name+'」会从列表收起，不会删除对话或文件。可随时取消归档恢复到原位置。'
  :'将归档所选的 '+valid.length+' 个窗口，不会删除任何数据。之后可在「项目 → 已归档」或所属项目的「已归档窗口」中恢复。';
 return confirmBox({title:valid.length===1?'归档此窗口？':'批量归档 '+valid.length+' 个窗口？',text:txt,okText:'归档'}).then(function(ok){return ok?doRun():false});
}

function unarchiveWindowItems(items,opts){
 items=(items||[]).filter(Boolean);
 opts=opts||{};
 var valid=[];
 items.forEach(function(it){
  if(!it)return;
  if(it.cid){if(isConvArchived(it.cid))valid.push({type:'conv',cid:String(it.cid),name:convTitleOf(it.cid)})}
  else if(it.pid&&it.wid){if(isWindowArchived(it.pid,it.wid))valid.push({type:'win',pid:String(it.pid),wid:String(it.wid),name:windowNameOf(it.pid,it.wid)})}
 });
 if(!valid.length)return Promise.resolve(false);
 var doRun=function(){
  var byPid={};
  valid.forEach(function(v){
   if(v.type==='conv')setConvArchivedFlag(v.cid,false);
   else{setWindowArchivedFlag(v.pid,v.wid,false);byPid[v.pid]=true}
  });
  Object.keys(byPid).forEach(function(pid){
   var p=findProject(pid);if(p&&window.__orchSaveProjectWindows){try{window.__orchSaveProjectWindows(p)}catch(e){}}
  });
  refreshAll();
  if(!opts.silentToast)toast(valid.length===1?('已取消归档，「'+valid[0].name+'」已恢复原位'):('已恢复 '+valid.length+' 个窗口'));
  return true;
 };
 if(opts.skipConfirm)return Promise.resolve(doRun());
 var txt=valid.length===1
  ?'确认后窗口「'+valid[0].name+'」会恢复到原来的位置，原有名称、成员与顺序不变。'
  :'确认将所选的 '+valid.length+' 个窗口全部恢复到原位置？';
 return confirmBox({title:'取消归档？',text:txt,okText:'取消归档'}).then(function(ok){return ok?doRun():false});
}

function afterWindowArchiveMutation(byPid){
 // 如果当前打开的工作区窗口刚好被归档，切到其余未归档窗口；若全归档则退出工作区
 try{
  var dbg=window.__orchDebug;
  if(!dbg||!dbg.state||!dbg.state._project)return;
  var pid=String(dbg.state.projId||'');
  if(!pid||!byPid[pid])return;
  var pp=document.getElementById('projectsPage');
  if(!pp||!pp.classList.contains('orch-on'))return;
  var aw=dbg.activeWindow();
  if(aw&&!isWindowArchived(pid,aw.id))return;
  var rest=activeWinsOfProject(pid);
  if(rest.length){dbg.switchWindow(rest[0].id);if(dbg.refreshView)dbg.refreshView()}
  else{
   if(dbg.closeWorkspace)dbg.closeWorkspace();
   else{var b=document.getElementById('orchBack');if(b)b.click()}
   toast('该项目当前窗口已全部归档，可在项目的「已归档窗口」中恢复');
  }
 }catch(e){}
}

function convTitleOf(cid){
 var f=getConvFlag(cid);if(f.t)return f.t;
 if(f&&f.o)return f.o;
 var ct=(window.YanbanArchive._convTitles&&window.YanbanArchive._convTitles[String(cid)]);
 if(ct)return ct;
 return String(cid||'窗口');
}
function windowNameOf(pid,wid){
 var p=findProject(pid),w=p&&findWinIn(p,wid);
 return w?(w.name||'窗口'):String(wid);
}

/* ---------- 重命名 ---------- */
function renameWindow(pid,wid){
 var p=findProject(pid),w=p&&findWinIn(p,wid);
 if(!p||!w){toast('未找到该窗口');return}
 closeWinMenu();
 confirmBox({title:'重命名窗口',input:true,value:String(w.name||''),placeholder:'输入窗口名称',okText:'保存'}).then(function(v){
  if(v===null||v===undefined)return;
  var name=String(v).trim();
  if(!name){toast('窗口名称不能为空');return}
  if(name.length>40){toast('窗口名称请控制在 40 个字以内');return}
  w.name=name;
  try{if(window.__orchSaveProjectWindows)window.__orchSaveProjectWindows(p)}catch(e){}
  refreshAll();
  toast('已重命名为「'+name+'」');
 });
}
function renameConv(cid,oldTitle){
 closeWinMenu();
 confirmBox({title:'重命名窗口',input:true,value:String(oldTitle||convTitleOf(cid)),placeholder:'输入窗口名称',okText:'保存'}).then(function(v){
  if(v===null||v===undefined)return;
  var name=String(v).trim();
  if(!name){toast('窗口名称不能为空');return}
  setConvTitle(cid,name);
  refreshAll();
  toast('已重命名为「'+name+'」');
 });
}
function toggleWinPin(pid,wid){
 var now=!isWindowPinned(pid,wid);
 setWindowPinnedFlag(pid,wid,now);
 refreshAll();
 toast(now?'已置顶窗口':'已取消窗口置顶');
 closeWinMenu();
}
function toggleConvPin(cid){
 var now=!getConvFlag(cid).p;
 setConvPinnedFlag(cid,now);
 refreshAll();
 toast(now?'已置顶窗口':'已取消窗口置顶');
 closeWinMenu();
}

/* ---------- 直接删除（窗口 / 独立对话，带确认与防重入） ---------- */
var deletingKeys={};
function visibleEl(el){return !!(el&&el.isConnected&&el.getClientRects&&el.getClientRects().length)}
function focusSafe(el){
 if(!visibleEl(el))return false;
 try{el.focus({preventScroll:true})}catch(e){try{el.focus()}catch(e2){return false}}
 return true;
}
function findWinRowEl(pid,wid){
 var rows=document.querySelectorAll('.sp-win[data-window-id],.sp-rec-row[data-window-id]');
 for(var i=0;i<rows.length;i++){
  if(String(rows[i].getAttribute('data-window-id'))===String(wid)&&(rows[i].getAttribute('data-proj-id')==null||String(rows[i].getAttribute('data-proj-id'))===String(pid)))return rows[i];
 }
 return null;
}
function findConvRowEl(cid){
 var rows=document.querySelectorAll('.sp-rec-conv[data-conv-id]');
 for(var i=0;i<rows.length;i++)if(String(rows[i].getAttribute('data-conv-id'))===String(cid))return rows[i];
 return null;
}
function syncProjectWindowsRefs(pid,next,mainP){
 try{[window.__orchProjects,window.projects].forEach(function(arr){
  (Array.isArray(arr)?arr:[]).forEach(function(x){if(x&&x!==mainP&&String(x.id)===String(pid)){x.windows=next;x.rooms=next}});
 })}catch(e){}
 try{
  var tp=(window.__task6&&typeof window.__task6.projects==='function')?window.__task6.projects():null;
  (Array.isArray(tp)?tp:[]).forEach(function(x){if(x&&x!==mainP&&String(x.id)===String(pid)){x.windows=next;x.rooms=next}});
 }catch(e){}
}
function removeWinFlagsAndMRU(pid,wid,w){
 try{var m=winFlagsMap();delete m[winKey(pid,wid)];writeJSON(WIN_FLAG_KEY,m)}catch(e){}
 try{if(w&&w.archived!==undefined)delete w.archived;if(w&&w.pinned!==undefined)delete w.pinned}catch(e){}
 try{
  var mru=JSON.parse(localStorage.getItem('yanban-orch-recent-windows')||'[]');
  if(Array.isArray(mru))localStorage.setItem('yanban-orch-recent-windows',JSON.stringify(mru.filter(function(it){return !(it&&String(it.pid)===String(pid)&&String(it.wid)===String(wid))})));
 }catch(e){}
}
function removeWinDraftAndRec(pid,wid,dbg){
 try{
  if(dbg&&dbg.state){
   if(dbg.state._drafts)delete dbg.state._drafts[String(pid)+':'+String(wid)];
   var rk='yanban-orch-rec-'+pid;
   if(dbg.state._recByRoom&&String(dbg.state._recProjId)===String(pid)){
    delete dbg.state._recByRoom[wid];
    try{localStorage.setItem(rk,JSON.stringify(dbg.state._recByRoom))}catch(e){}
   }else{
    var rm=readJSON(rk,{});if(rm&&typeof rm==='object'){delete rm[wid];writeJSON(rk,rm)}
   }
  }else{
   var rk2='yanban-orch-rec-'+pid,rm2=readJSON(rk2,{});
   if(rm2&&typeof rm2==='object'){delete rm2[wid];writeJSON(rk2,rm2)}
  }
 }catch(e){}
}
async function doDeleteWin(ctx,rowEl){
 var pid=String(ctx.pid||''),wid=String(ctx.wid||'');
 var p=findProject(pid);
 if(!p){toast('未找到该窗口所属项目');return}
 var allWins=winsOf(p)||[];
 if(allWins.length<=1){toast('项目至少保留 1 个窗口，无法删除');return}
 var oldIdx=-1;
 for(var i=0;i<allWins.length;i++)if(allWins[i]&&String(allWins[i].id)===String(wid)){oldIdx=i;break}
 if(oldIdx<0){toast('未找到该窗口');refreshAll();return}
 var w=allWins[oldIdx],name=w.name||ctx.name||'窗口';
 var ok=false;
 try{
  ok=await confirmBox({title:'删除窗口？',text:'将删除窗口「'+name+'」并移除该窗口的聊天记录，删除后无法恢复。项目 Bot 团队与文件夹不会删除，已产出文件仍保留在资料库。',okText:'删除',danger:true});
 }catch(e){ok=false}
 if(ok!==true){if(visibleEl(rowEl))focusSafe(rowEl);return}
 // 确认期间可能被其他操作改动，复核窗口仍存在且不是最后一个
 allWins=winsOf(p)||[];
 oldIdx=-1;
 for(var j=0;j<allWins.length;j++)if(allWins[j]&&String(allWins[j].id)===String(wid)){oldIdx=j;break}
 if(oldIdx<0){refreshAll();if(visibleEl(rowEl))focusSafe(rowEl);return}
 if(allWins.length<=1){toast('项目至少保留 1 个窗口，无法删除');return}
 w=allWins[oldIdx];
 var dbg=window.__orchDebug,state=dbg&&dbg.state?dbg.state:null;
 var pp=document.getElementById('projectsPage');
 var isWorkspaceOpen=!!(pp&&pp.classList.contains('orch-on')&&state&&String(state.projId)===String(pid));
 var prevActiveId=state?(state.activeWindowId||state.activeRoomId):null;
 if(isWorkspaceOpen&&dbg.activeWindow){try{var aw=dbg.activeWindow();if(aw&&(prevActiveId==null||prevActiveId===''))prevActiveId=aw.id}catch(e){}}
 var wasActive=isWorkspaceOpen&&prevActiveId!=null&&String(prevActiveId)===String(wid);
 var parentHint=rowEl?rowEl.parentElement:null;

 // 1. tombstone 必须先于 __orchSaveProjectWindows 落盘
 try{
  var tk='yanban-proj-window-tombstones-'+pid,tombs=readJSON(tk,[]);
  if(!Array.isArray(tombs))tombs=[];
  tombs=tombs.filter(function(t){return t&&String(t.id)!==String(wid)});
  tombs.push({id:w.id,name:w.name||name,deletedAt:Date.now()});
  localStorage.setItem(tk,JSON.stringify(tombs.slice(-50)));
 }catch(e){}
 // 2. 从窗口数组移除并同步各内存引用
 var next=allWins.slice();next.splice(oldIdx,1);
 p.windows=next;p.rooms=next;
 syncProjectWindowsRefs(pid,next,p);
 if(state&&state._project&&state._project!==p&&String(state._project.id)===String(pid)){state._project.windows=next;state._project.rooms=next}
 try{if(typeof window.__orchSaveProjectWindows==='function')window.__orchSaveProjectWindows(p)}catch(e){}
 // 3. 清理标记、MRU、草稿、接收人映射
 removeWinFlagsAndMRU(pid,wid,w);
 removeWinDraftAndRec(pid,wid,dbg);

 var lsActKey='yanban-orch-active-room-'+pid,target=null;
 if(wasActive){
  var pool=next.filter(function(x){return x&&!isWindowArchived(pid,x.id)});
  if(!pool.length)pool=next;
  var ni=Math.min(oldIdx,pool.length-1);if(ni<0)ni=0;
  target=pool[ni]||null;
  if(target){
   if(state){state.activeRoomId=state.activeWindowId=target.id}
   try{localStorage.setItem(lsActKey,String(target.id))}catch(e){}
  }
 }else{
  try{
   if(localStorage.getItem(lsActKey)===wid){
    var f0=next.filter(function(x){return x&&!isWindowArchived(pid,x.id)})[0]||next[0];
    if(f0)localStorage.setItem(lsActKey,String(f0.id));
   }
  }catch(e){}
 }
 refreshAll();
 try{if(window.__sideRecentsDebug&&typeof window.__sideRecentsDebug.refresh==='function')window.__sideRecentsDebug.refresh()}catch(e){}
 if(wasActive&&target&&dbg){
  try{if(typeof dbg.switchWindow==='function')dbg.switchWindow(target.id)}catch(e){}
  try{if(typeof dbg.refreshView==='function')dbg.refreshView()}catch(e){}
 }
 toast('已删除窗口「'+name+'」，产出文件仍保留在资料库');
 setTimeout(function(){
  try{
   if(target){
    var tid=String(target.id);
    var tab=document.querySelector('#orchView [data-win-id="'+tid+'"],#orchView [data-window-id="'+tid+'"]');
    if(focusSafe(tab))return;
    var wrow=findWinRowEl(pid,target.id);
    if(focusSafe(wrow))return;
   }
   var scope=(parentHint&&parentHint.isConnected)?parentHint:document;
   var rem=Array.from(scope.querySelectorAll('.sp-win,.sp-rec-row')).filter(visibleEl);
   if(rem.length){
    var near=rem[Math.min(oldIdx,rem.length-1)];
    if(focusSafe(near)||focusSafe(near.querySelector('.sp-row-more')))return;
   }
   if(focusSafe(document.querySelector('.sp-row-more')))return;
  }catch(e){}
 },40);
}
async function doDeleteConv(ctx,rowEl){
 var cid=String(ctx.cid||'');if(!cid)return;
 var name=convTitleOf(cid)||ctx.name||'未命名对话';
 if(name===cid&&ctx.name)name=ctx.name;
 var pp=document.getElementById('projectsPage');
 var viewing=String(window.__yanbanConvId||'')===cid&&!(pp&&pp.classList.contains('orch-on')&&pp.classList.contains('on'));
 var ok=false;
 try{
  ok=await confirmBox({title:'删除对话？',text:'将删除对话「'+name+'」及其聊天记录，此操作无法撤销。',okText:'删除',danger:true});
 }catch(e){ok=false}
 if(ok!==true){if(visibleEl(rowEl))focusSafe(rowEl);return}
 try{
  var r=await fetch('/migration/chat',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'delete',id:cid}),cache:'no-store'});
  if(!r.ok){
   var msg='';
   try{var j=await r.json();msg=(j&&(j.error||j.message))||''}catch(e2){}
   throw new Error(msg||('HTTP '+r.status));
  }
 }catch(err){
  toast('删除失败：'+((err&&err.message)||'请稍后重试'));
  if(visibleEl(rowEl))focusSafe(rowEl);
  return;
 }
 try{var cm=convFlagsMap();delete cm[String(cid)];writeJSON(CONV_FLAG_KEY,cm)}catch(e){}
 try{if(window.YanbanArchive&&window.YanbanArchive._convTitles)delete window.YanbanArchive._convTitles[cid]}catch(e){}
 try{if(typeof window.__sideRemoveRecentConv==='function')window.__sideRemoveRecentConv(cid)}catch(e){}
 refreshAll();
 try{if(typeof window.removeRecent==='function')window.removeRecent(name)}catch(e){}
 try{if(typeof window.loadRecentConversations==='function')window.loadRecentConversations()}catch(e){}
 if(viewing){
  try{if(typeof window.onNav==='function')window.onNav({id:'new'})}catch(e){}
  var allOv=document.querySelector('.yb-all.open'),closeBtn=document.getElementById('ybAllClose');
  if(allOv&&closeBtn&&closeBtn.getClientRects().length){try{closeBtn.click()}catch(e){}}
 }else{
  var parent=rowEl?rowEl.parentElement:null;
  setTimeout(function(){
   try{
    var scope=(parent&&parent.isConnected)?parent:document;
    var rows=Array.from(scope.querySelectorAll('.sp-rec-conv,.sp-rec-row')).filter(visibleEl);
    if(rows.length)focusSafe(rows[0]);
   }catch(e){}
  },40);
 }
 toast('已删除「'+name+'」');
}
function requestDeleteTarget(rawCtx){
 if(!rawCtx)return;
 var ctx={kind:rawCtx.kind,pid:rawCtx.pid,wid:rawCtx.wid,cid:rawCtx.cid,name:rawCtx.name,el:rawCtx.el||null};
 var key=ctx.kind==='conv'?('conv:'+String(ctx.cid||'')):('win:'+String(ctx.pid||'')+'|'+String(ctx.wid||''));
 if(deletingKeys[key])return;
 var rowEl=visibleEl(ctx.el)?ctx.el:(ctx.kind==='conv'?findConvRowEl(ctx.cid):findWinRowEl(ctx.pid,ctx.wid));
 if(!rowEl&&rawCtx.anchor&&visibleEl(rawCtx.anchor))rowEl=rawCtx.anchor.closest? (rawCtx.anchor.closest('.sp-win,.sp-rec-row')||rawCtx.anchor):rawCtx.anchor;
 deletingKeys[key]=true;
 Promise.resolve().then(function(){
  return ctx.kind==='conv'?doDeleteConv(ctx,rowEl):doDeleteWin(ctx,rowEl);
 }).catch(function(err){
  try{toast('删除失败：'+((err&&err.message)||'请稍后重试'))}catch(e){}
 }).then(function(){delete deletingKeys[key]});
}

/* ---------- 窗口三点菜单 ---------- */
var winMenuEl=null,winMenuCtx=null;
function ensureWinMenu(){
 if(winMenuEl&&winMenuEl.isConnected)return winMenuEl;
 winMenuEl=document.createElement('div');
 winMenuEl.className='sp-proj-menu ya-win-menu';
 winMenuEl.id='yaWinMenu';
 winMenuEl.setAttribute('role','menu');
 winMenuEl.hidden=true;
 winMenuEl.addEventListener('click',function(e){
  var b=e.target&&e.target.closest?e.target.closest('[data-yw-act]'):null;
  if(!b||!winMenuCtx)return;
  e.preventDefault();e.stopPropagation();
  var act=b.getAttribute('data-yw-act'),ctx=winMenuCtx;
  var targetEl=ctx.anchor;
  closeWinMenu(false);
  if(act==='pin'){ctx.kind==='conv'?toggleConvPin(ctx.cid):toggleWinPin(ctx.pid,ctx.wid)}
  else if(act==='rename'){ctx.kind==='conv'?renameConv(ctx.cid,ctx.name):renameWindow(ctx.pid,ctx.wid)}
  else if(act==='folder'){
   var p=findProject(ctx.pid);
   if(p&&window.__projActions&&window.__projActions.openFolder)window.__projActions.openFolder(p);
  }
  else if(act==='batch'){
   enterBatchMode([ctx.kind==='conv'?('c:'+ctx.cid):('w:'+ctx.pid+':'+ctx.wid)]);
  }
  else if(act==='archive'){
   if(ctx.kind==='conv')archiveWindowItems([{cid:ctx.cid,name:ctx.name}]);
   else archiveWindowItems([{pid:ctx.pid,wid:ctx.wid,name:ctx.name}]);
  }
  else if(act==='delete'){requestDeleteTarget(ctx)}
 });
 document.body.appendChild(winMenuEl);
 return winMenuEl;
}
function itemHtml(act,ico,label,extraCls){
 return '<button type="button" class="sp-pm-item'+(extraCls?' '+extraCls:'')+'" data-yw-act="'+act+'" role="menuitem"><span class="sp-pm-ico">'+ico+'</span><span class="sp-pm-label">'+esc(label)+'</span></button>';
}
function openWinMenu(ctx,anchorEl,pos){
 ensureWinMenu();
 closeWinMenu(false);
 winMenuCtx=Object.assign({},ctx,{anchor:anchorEl});
 var pinned=ctx.kind==='conv'?!!getConvFlag(ctx.cid).p:isWindowPinned(ctx.pid,ctx.wid);
 var html=itemHtml('pin',SVG.pin,pinned?'取消置顶':'置顶')+
  itemHtml('rename',SVG.edit,'重命名');
 if(ctx.kind!=='conv')html+=itemHtml('folder',SVG.folder,'打开文件夹');
 html+=itemHtml('batch',SVG.batch,'批量操作')+
  '<div class="ya-pm-sep" role="separator"></div>'+
  itemHtml('archive',SVG.arch,'归档')+
  '<div class="ya-pm-sep" role="separator"></div>'+
  itemHtml('delete',SVG.trash,'删除','ya-win-del');
 winMenuEl.innerHTML=html;
 if(anchorEl&&anchorEl.classList.contains('sp-row-more'))anchorEl.setAttribute('aria-expanded','true');
 winMenuEl.style.visibility='hidden';winMenuEl.style.display='block';winMenuEl.hidden=false;
 var mw=winMenuEl.offsetWidth||190,mh=winMenuEl.offsetHeight||240;
 var r=anchorEl?anchorEl.getBoundingClientRect():null;
 var left=r?(r.right-mw):(pos?pos.x:120),top=r?(r.bottom+6):(pos?pos.y:120);
 if(pos&&!r){left=pos.x;top=pos.y}
 left=Math.max(8,Math.min(left,window.innerWidth-mw-8));
 if(top+mh>window.innerHeight-8)top=Math.max(8,(r?r.top:top)-mh-6);
 winMenuEl.style.left=Math.round(left)+'px';
 winMenuEl.style.top=Math.round(top)+'px';
 winMenuEl.style.display='';winMenuEl.style.visibility='';
 document.addEventListener('pointerdown',onWinMenuPointer,true);
 document.addEventListener('keydown',onWinMenuKey,true);
 window.addEventListener('resize',onWinMenuClose);
 setTimeout(function(){var f=winMenuEl.querySelector('.sp-pm-item');if(f&&winMenuCtx){try{f.focus({preventScroll:true})}catch(e){}}},10);
}
function closeWinMenu(){
 if(!winMenuEl||winMenuEl.hidden){winMenuCtx=null;return}
 winMenuEl.hidden=true;
 document.removeEventListener('pointerdown',onWinMenuPointer,true);
 document.removeEventListener('keydown',onWinMenuKey,true);
 window.removeEventListener('resize',onWinMenuClose);
 winMenuCtx=null;
}
function onWinMenuPointer(e){
 if(winMenuEl&&winMenuEl.contains(e.target))return;
 if(e.target&&e.target.closest&&e.target.closest('.sp-row-more'))return;
 closeWinMenu(false);
}
function onWinMenuKey(e){
 if(!winMenuEl||winMenuEl.hidden)return;
 if(e.key==='Escape'){e.preventDefault();e.stopImmediatePropagation();closeWinMenu(false);return}
 if(e.key==='ArrowDown'||e.key==='ArrowUp'){
  e.preventDefault();
  var items=Array.from(winMenuEl.querySelectorAll('.sp-pm-item'));
  var i=items.indexOf(document.activeElement);
  var n=i<0?0:(i+(e.key==='ArrowDown'?1:-1)+items.length)%items.length;
  if(items[n])items[n].focus();
 }
}
function onWinMenuClose(){closeWinMenu(false)}

function resolveRowContext(row){
 if(!row)return null;
 if(row.classList.contains('sp-rec-conv')){
  var cid=row.getAttribute('data-conv-id');
  return{kind:'conv',cid:String(cid||''),name:row.querySelector('.sp-rec-name')?row.querySelector('.sp-rec-name').textContent:''};
 }
 var pid=row.getAttribute('data-proj-id'),wid=row.getAttribute('data-window-id');
 if(!pid||!wid)return null;
 return{kind:'win',pid:String(pid),wid:String(wid),name:row.querySelector('.sp-win-name,.sp-rec-name')?row.querySelector('.sp-win-name,.sp-rec-name').textContent:windowNameOf(pid,wid)};
}
function openMenuForRow(row,anchor,pos){
 var ctx=resolveRowContext(row);
 if(ctx)openWinMenu(ctx,anchor,pos);
}

/* ---------- 侧栏批量操作模式 ---------- */
var batchMode=false,batchSelected=new Set(),batchAnchorExtra='';
function isBatchMode(){return batchMode}
function rowKeyOfRow(row){
 if(!row)return '';
 if(row.classList.contains('sp-rec-conv'))return 'c:'+String(row.getAttribute('data-conv-id')||'');
 var pid=row.getAttribute('data-proj-id'),wid=row.getAttribute('data-window-id');
 return pid&&wid?('w:'+pid+':'+wid):'';
}
function ensureBatchBar(cardEl){
 var bar=document.getElementById('spBatchBar');
 if(bar&&bar.parentNode===cardEl)return bar;
 if(bar&&bar.parentNode)bar.parentNode.removeChild(bar);
 bar=document.createElement('div');
 bar.className='sp-batch-bar';bar.id='spBatchBar';bar.hidden=true;
 bar.innerHTML=
  '<div class="sp-batch-top"><div class="sp-batch-links"><button type="button" data-yb-act="all">全选</button><span class="sp-batch-dot">·</span><button type="button" data-yb-act="none">清空</button></div><span class="sp-batch-count" id="spBatchCount">已选 0 项</span></div>'+
  '<div class="sp-batch-btns"><button type="button" class="sp-batch-arch-btn" data-yb-act="archive" disabled>归档所选</button><button type="button" class="sp-batch-done-btn" data-yb-act="done">完成</button></div>';
 cardEl.appendChild(bar);
 bar.addEventListener('click',function(e){
  var b=e.target&&e.target.closest?e.target.closest('[data-yb-act]'):null;
  if(!b)return;
  e.preventDefault();e.stopPropagation();
  var act=b.getAttribute('data-yb-act');
  if(act==='done'){exitBatchMode();return}
  if(act==='all'){selectAllBatchVisible(cardEl);return}
  if(act==='none'){batchSelected.clear();syncBatchUI(cardEl);return}
  if(act==='archive'){
   if(!batchSelected.size)return;
   var items=[];
   batchSelected.forEach(function(k){
    if(k.indexOf('c:')===0)items.push({cid:k.slice(2)});
    else{var parts=k.split(':');items.push({pid:parts[1],wid:parts[2]})}
   });
   var card=cardEl;
   archiveWindowItems(items).then(function(done){if(done){batchSelected.clear();exitBatchMode()}});
  }
 });
 return bar;
}
function enterBatchMode(preKeys){
 batchMode=true;batchSelected=new Set(Array.isArray(preKeys)?preKeys:[]);
 closeWinMenu();
 var card=document.querySelector('.side-projects');
 if(card){ensureBatchBar(card);syncBatchUI(card)}
 var inp=document.getElementById('sideSearchInput');
 // 搜索中进入批量模式时清空搜索词，避免隐藏项看不见勾选
 if(inp&&inp.value){inp.value='';inp.dispatchEvent(new Event('input',{bubbles:true}))}
 syncBatchUI(card);
}
function exitBatchMode(){
 batchMode=false;batchSelected.clear();
 var card=document.querySelector('.side-projects');
 if(card){card.classList.remove('sp-batch-on');var bar=document.getElementById('spBatchBar');if(bar)bar.hidden=true}
 syncBatchUI(card);
}
function selectAllBatchVisible(cardEl){
 if(!cardEl)return;
 var keys=[];
 cardEl.querySelectorAll('.sp-win[data-window-id],.sp-rec-row[data-window-id]').forEach(function(r){if(r.style.display!=='none'){var k=rowKeyOfRow(r);if(k)keys.push(k)}});
 cardEl.querySelectorAll('.sp-rec-conv[data-conv-id]').forEach(function(r){if(r.style.display!=='none'){var k=rowKeyOfRow(r);if(k)keys.push(k)}});
 var uniq=Array.from(new Set(keys));
 var allOn=uniq.length>0&&uniq.every(function(k){return batchSelected.has(k)});
 uniq.forEach(function(k){if(allOn)batchSelected.delete(k);else batchSelected.add(k)});
 syncBatchUI(cardEl);
}
function syncBatchUI(cardEl){
 cardEl=cardEl||document.querySelector('.side-projects');
 if(!cardEl)return;
 cardEl.classList.toggle('sp-batch-on',batchMode);
 var bar=ensureBatchBar(cardEl);
 bar.hidden=!batchMode;
 if(!batchMode){
  cardEl.querySelectorAll('.sp-cb').forEach(function(c){c.classList.remove('on','half')});
  cardEl.querySelectorAll('.sp-batch-sel').forEach(function(r){r.classList.remove('sp-batch-sel')});
  return;
 }
 // 行勾选状态
 cardEl.querySelectorAll('.sp-win[data-window-id],.sp-rec-row[data-window-id],.sp-rec-conv[data-conv-id]').forEach(function(row){
  var k=rowKeyOfRow(row),on=!!k&&batchSelected.has(k);
  row.classList.toggle('sp-batch-sel',on);
  var cb=row.querySelector('.sp-cb');if(cb)cb.classList.toggle('on',on);
 });
 // 项目组全选框（覆盖该项目下全部未归档窗口）
 cardEl.querySelectorAll('.sp-proj[data-proj-id]').forEach(function(pe){
  var keys=[];
  pe.querySelectorAll('.sp-win[data-window-id]').forEach(function(r){var k=rowKeyOfRow(r);if(k)keys.push(k)});
  var onCnt=keys.filter(function(k){return batchSelected.has(k)}).length;
  var cb=pe.querySelector('.sp-proj-cb');
  if(cb){cb.classList.toggle('on',keys.length>0&&onCnt===keys.length);cb.classList.toggle('half',onCnt>0&&onCnt<keys.length)}
 });
 // 最近窗口组全选框
 var recKeys=[];
 cardEl.querySelectorAll('.sp-rec-list .sp-rec-row[data-window-id],.sp-rec-list .sp-rec-conv').forEach(function(r){var k=rowKeyOfRow(r);if(k)recKeys.push(k)});
 var recOn=recKeys.filter(function(k){return batchSelected.has(k)}).length;
 var rcb=cardEl.querySelector('.sp-rec-cb');
 if(rcb){rcb.classList.toggle('on',recKeys.length>0&&recOn===recKeys.length);rcb.classList.toggle('half',recOn>0&&recOn<recKeys.length)}
 var cnt=document.getElementById('spBatchCount');if(cnt)cnt.textContent='已选 '+batchSelected.size+' 项';
 var ab=bar.querySelector('[data-yb-act="archive"]');if(ab)ab.disabled=batchSelected.size===0;
}
function toggleProjectBatchGroup(pid,cardEl){
 cardEl=cardEl||document.querySelector('.side-projects');
 var pe=cardEl&&cardEl.querySelector('.sp-proj[data-proj-id="'+String(pid).replace(/"/g,'\\"')+'"]'),keys=[];
 if(pe)pe.querySelectorAll('.sp-win[data-window-id]').forEach(function(r){var k=rowKeyOfRow(r);if(k)keys.push(k)});
 else{var p=findProject(pid);keys=p?winsOf(p).filter(function(w){return w&&w.id!=null&&!isWindowArchived(pid,w.id)}).map(function(w){return 'w:'+pid+':'+w.id}):[]}
 var allOn=keys.length>0&&keys.every(function(k){return batchSelected.has(k)});
 keys.forEach(function(k){if(allOn)batchSelected.delete(k);else batchSelected.add(k)});
 var card=document.querySelector('.side-projects');
 syncBatchUI(card);
}
function toggleRecentBatchGroup(cardEl){
 var keys=[];
 cardEl.querySelectorAll('.sp-rec-list .sp-rec-row[data-window-id],.sp-rec-list .sp-rec-conv').forEach(function(r){var k=rowKeyOfRow(r);if(k)keys.push(k)});
 var allOn=keys.length>0&&keys.every(function(k){return batchSelected.has(k)});
 keys.forEach(function(k){if(allOn)batchSelected.delete(k);else batchSelected.add(k)});
 syncBatchUI(cardEl);
}
function handleSidebarClick(e,cardEl){
 var t=e.target;if(!t||!t.closest)return false;
 if(batchMode){
  if(t.closest('#spBatchBar'))return true; // 底栏由自身监听处理，拦截冒泡到卡片
  if(t.closest('.sp-chev'))return false; // 批量模式下允许展开/收起项目分组
  e.preventDefault();e.stopPropagation();e.stopImmediatePropagation();
  if(t.closest('.sp-rec-head')){toggleRecentBatchGroup(cardEl);return true}
  var pe=t.closest('.sp-proj');
  if(pe&&!t.closest('.sp-wins')){toggleProjectBatchGroup(pe.getAttribute('data-proj-id'),cardEl);return true}
  var row=t.closest('.sp-win,.sp-rec-row,.sp-rec-conv');
  if(row){
   if(pe&&row.closest('.sp-wins')&&!row.offsetParent){} // 收起中的不可见行点不到
   var k=rowKeyOfRow(row);
   if(k){if(batchSelected.has(k))batchSelected.delete(k);else batchSelected.add(k);syncBatchUI(cardEl)}
   return true;
  }
  return true;
 }
 // 非批量模式：点击三点按钮
 var more=t.closest('.sp-row-more');
 if(more){
  e.preventDefault();e.stopPropagation();e.stopImmediatePropagation();
  var rowM=more.closest('.sp-win,.sp-rec-row');
  openMenuForRow(rowM,more,null);
  return true;
 }
 // 项目组内「已归档窗口」入口
 var archRow=t.closest('.sp-arch-row');
 if(archRow){
  e.preventDefault();e.stopPropagation();e.stopImmediatePropagation();
  var apid=archRow.getAttribute('data-arch-proj')||(archRow.closest('.sp-proj')&&archRow.closest('.sp-proj').getAttribute('data-proj-id'));
  if(apid)openProjectWindows(apid);
  return true;
 }
 return false;
}
function handleSidebarContextMenu(e,cardEl){
 if(batchMode)return;
 var row=e.target&&e.target.closest?e.target.closest('.sp-win,.sp-rec-row'):null;
 if(!row)return;
 e.preventDefault();e.stopPropagation();
 openMenuForRow(row,null,{x:e.clientX,y:e.clientY});
}

/* ---------- 项目内已归档窗口弹窗 ---------- */
var projModalEl=null,projModalPid=null;
function ensureProjModal(){
 if(projModalEl&&projModalEl.isConnected)return projModalEl;
 projModalEl=document.createElement('div');
 projModalEl.className='ya-modal-mask';projModalEl.id='yaProjArchModal';projModalEl.hidden=true;
 projModalEl.addEventListener('click',function(e){
  if(e.target===projModalEl||e.target.closest('[data-ya-close]')){closeProjectWindows();return}
  var un=e.target.closest('[data-ya-unwin]');
  if(un){
   var pid=un.getAttribute('data-pid'),wid=un.getAttribute('data-wid');
   unarchiveWindowItems([{pid:pid,wid:wid}]).then(function(done){if(done){renderProjModal();syncModalCloseFocus()}});
  }
 });
 document.body.appendChild(projModalEl);
 return projModalEl;
}
function syncModalCloseFocus(){var b=projModalEl&&projModalEl.querySelector('.ya-m-close');if(b)try{b.focus({preventScroll:true})}catch(e){}}
function renderProjModal(){
 var p=findProject(projModalPid);
 var pname=p?(p.name||projModalPid):String(projModalPid||'');
 var list=archivedWinsOfProject(projModalPid).slice().sort(function(a,b){return (getWinFlag(projModalPid,b.id).a||0)-(getWinFlag(projModalPid,a.id).a||0)});
 var rows=list.length?list.map(function(w){
  var wid=String(w.id),at=getWinFlag(projModalPid,wid).a;
  return '<div class="ya-m-row">'+
   '<span class="ya-m-ico">'+(w.groupEnabled?SVG.group:SVG.chat)+'</span>'+
   '<div class="ya-m-txt"><b>'+esc(w.name||'窗口')+'</b><small>归档于 '+esc(fmtDate(at))+' · 数据与记录已保留</small></div>'+
   '<button type="button" class="ya-restore-btn" data-ya-unwin="'+esc(wid)+'" data-pid="'+esc(projModalPid)+'" data-wid="'+esc(wid)+'">'+SVG.restore+'<span>取消归档</span></button>'+
  '</div>';
 }).join(''):'<div class="ya-m-empty">该项目暂无已归档窗口</div>';
 projModalEl.innerHTML=
  '<div class="ya-modal" role="dialog" aria-modal="true" aria-labelledby="yaProjModalTitle">'+
   '<div class="ya-modal-head"><div><h3 id="yaProjModalTitle">「'+esc(pname)+'」的已归档窗口</h3><p>取消归档后窗口会回到项目原来的位置，配置与对话保持不变</p></div><button type="button" class="ya-m-x" data-ya-close aria-label="关闭">×</button></div>'+
   '<div class="ya-modal-body">'+rows+'</div>'+
   '<div class="ya-modal-foot"><span>共 '+list.length+' 个已归档窗口</span><button type="button" class="ya-btn-primary" data-ya-close>完成</button></div>'+
  '</div>';
}
function openProjectWindows(pid){
 pid=String(pid||'');
 if(!pid)return;
 ensureProjModal();
 projModalPid=pid;
 renderProjModal();
 projModalEl.hidden=false;
 document.addEventListener('keydown',onProjModalKey,true);
}
function closeProjectWindows(){
 if(!projModalEl||projModalEl.hidden)return;
 projModalEl.hidden=true;projModalPid=null;
 document.removeEventListener('keydown',onProjModalKey,true);
}
function onProjModalKey(e){
 if(e.key==='Escape'){e.preventDefault();e.stopImmediatePropagation();closeProjectWindows()}
}
function isProjectModalOpen(){return !!(projModalEl&&!projModalEl.hidden)}

/* ---------- 项目页「归档中心」 ---------- */
var centerTab='projects',centerQuery='',centerEl=null,_fetchedProjects=[];
function ensureCenterEl(){
 if(centerEl&&centerEl.isConnected)return centerEl;
 var inner=document.querySelector('#projectsPage .proj-inner');
 if(!inner)return null;
 centerEl=document.createElement('div');
 centerEl.id='archCenterView';centerEl.className='ya-center';centerEl.hidden=true;
 inner.appendChild(centerEl);
 centerEl.addEventListener('click',onCenterClick);
 centerEl.addEventListener('input',onCenterInput);
 return centerEl;
}
function isCenterOpen(){return !!(centerEl&&!centerEl.hidden&&centerEl.getClientRects().length)}
function hidePage(){
 if(centerEl&&!centerEl.hidden){
  centerEl.hidden=true;
  var inner=document.querySelector('#projectsPage .proj-inner');
  if(inner){
   var head=inner.querySelector('.proj-head'),pb=document.getElementById('projBody');
   if(head)head.hidden=false;if(pb)pb.hidden=false;
  }
 }
}
function closeCenterToProjects(){
 hidePage();
 try{if(typeof window.showView==='function')window.showView('projects')}catch(e){}
 try{if(window.renderProjects)window.renderProjects()}catch(e){}
}
function openCenter(tab){
 centerTab=(tab==='windows')?'windows':'projects';
 centerQuery='';
 // 确保退出项目工作区回到项目页
 try{
  if(window.__orchDebug&&window.__orchDebug.state&&window.__orchDebug.closeWorkspace){
   var pp0=document.getElementById('projectsPage');
   if(pp0&&pp0.classList.contains('orch-on'))window.__orchDebug.closeWorkspace();
  }
 }catch(e){}
 try{if(typeof window.setActiveNav==='function')window.setActiveNav('projects')}catch(e){}
 try{if(typeof window.showView==='function')window.showView('projects')}catch(e){}
 var inner=document.querySelector('#projectsPage .proj-inner');if(!inner)return;
 ensureCenterEl();
 var head=inner.querySelector('.proj-head'),pb=document.getElementById('projBody'),ov=document.getElementById('orchView');
 var pp=document.getElementById('projectsPage');
 if(pp)pp.classList.remove('orch-on');
 if(ov)ov.style.display='none';
 if(head)head.hidden=true;if(pb)pb.hidden=true;
 centerEl.hidden=false;
 renderCenter();
 fetchAllProjectsAsync().then(function(){if(isCenterOpen())renderCenter()});
}
function renderCenter(){
 if(!centerEl)return;
 // 项目归档列表
 var all=allProjects().slice();
 var archProjs=all.filter(function(p){return isProjectArchived(p.id)});
 archProjs.sort(function(a,b){var ma=projArchMap(),ia=Number(ma[String(a.id)]||0),ib=Number(ma[String(b.id)]||0);return ib-ia});
 // 单独归档窗口（非项目整体归档）
 var indWins=[];
 all.forEach(function(p){
  var pid=String(p.id);
  if(isProjectArchived(pid))return; // 已整体归档的项目不重复散列在这里
  winsOf(p).forEach(function(w){
   if(w&&w.id!=null&&isWindowArchived(pid,w.id))indWins.push({type:'win',pid:pid,wid:String(w.id),name:String(w.name||'窗口'),projName:String(p.name||'项目'),ts:getWinFlag(pid,w.id).a||0,grp:w.groupEnabled});
  });
 });
 var convMap=getConvFlagsList();
 convMap.forEach(function(c){indWins.push({type:'conv',cid:c.cid,name:c.title,ts:c.ts})});
 indWins.sort(function(a,b){return b.ts-a.ts});

 var q=centerQuery.trim().toLowerCase();
 var projHtml=archProjs.filter(function(p){return !q||String(p.name||'').toLowerCase().indexOf(q)>=0||String(p.description||'').toLowerCase().indexOf(q)>=0}).map(function(p){
  var pid=String(p.id),wcount=winsOf(p).length,ts=Number(projArchMap()[pid]||0);
  return '<div class="ya-c-card">'+
   '<span class="ya-c-ico proj">'+SVG.folder+'</span>'+
   '<div class="ya-c-main"><div class="ya-c-title"><b>'+esc(p.name||pid)+'</b><span class="ya-c-tag">整个项目</span></div>'+
    '<p class="ya-c-sub">'+esc(p.description||'暂无描述')+'</p>'+
    '<div class="ya-c-meta">共 '+wcount+' 个窗口 · 归档于 '+esc(fmtDate(ts))+'</div></div>'+
   '<div class="ya-c-acts"><button type="button" class="ya-restore-btn" data-unarch-proj="'+esc(pid)+'">'+SVG.restore+'<span>取消归档</span></button></div>'+
  '</div>';
 }).join('');

 // 窗口归档分组：独立窗口在前，项目内单独归档窗口按项目分组展示
 var indOnly=indWins.filter(function(x){return x.type==='conv'&&(!q||x.name.toLowerCase().indexOf(q)>=0)});
 var projWinItems=indWins.filter(function(x){return x.type==='win'&&(!q||x.name.toLowerCase().indexOf(q)>=0||x.projName.toLowerCase().indexOf(q)>=0)});
 var winHtml='';
 if(indOnly.length){
  winHtml+='<div class="ya-c-sec-t">独立窗口（不属于项目）</div>'+indOnly.map(function(x){
   return '<div class="ya-c-card"><span class="ya-c-ico">'+SVG.chat+'</span><div class="ya-c-main"><div class="ya-c-title"><b>'+esc(x.name)+'</b><span class="ya-c-tag plain">独立窗口</span></div><div class="ya-c-meta">归档于 '+esc(fmtDate(x.ts))+'</div></div><div class="ya-c-acts"><button type="button" class="ya-restore-btn" data-unarch-cid="'+esc(x.cid)+'">'+SVG.restore+'<span>取消归档</span></button></div></div>';
  }).join('');
 }
 // 按项目分组项目内窗口
 var groups={},order=[];
 projWinItems.forEach(function(x){if(!groups[x.pid]){groups[x.pid]={name:x.projName,items:[]};order.push(x.pid)}groups[x.pid].items.push(x)});
 order.forEach(function(pid){
  var g=groups[pid];
  winHtml+='<div class="ya-c-sec-t">来自项目：'+esc(g.name)+'</div>'+g.items.map(function(x){
   return '<div class="ya-c-card"><span class="ya-c-ico win">'+(x.grp?SVG.group:SVG.chat)+'</span><div class="ya-c-main"><div class="ya-c-title"><b>'+esc(x.name)+'</b><span class="ya-c-tag">单独归档</span></div><div class="ya-c-meta">所属项目「'+esc(x.projName)+'」仍在进行中 · 归档于 '+esc(fmtDate(x.ts))+'</div></div><div class="ya-c-acts"><button type="button" class="ya-restore-btn" data-unarch-pid="'+esc(x.pid)+'" data-unarch-wid="'+esc(x.wid)+'">'+SVG.restore+'<span>取消归档</span></button></div></div>';
  }).join('');
 });

 var totalP=archProjs.length,totalW=indWins.length;
 var empty = centerTab==='projects'
  ? (!totalP?'<div class="ya-c-empty">'+SVG.arch+'<b>暂无项目归档</b><p>在项目卡片的「⋯」菜单或左侧项目菜单中选择「归档」，整个项目就会收进这里。</p></div>':'<div class="ya-c-empty"><b>没有匹配「'+esc(centerQuery)+'」的项目</b></div>')
  : (!totalW?'<div class="ya-c-empty">'+SVG.arch+'<b>暂无窗口归档</b><p>鼠标悬停侧栏窗口右侧点「⋯ → 归档」，或批量勾选归档，单独归档的窗口会出现在这里。</p></div>':'<div class="ya-c-empty"><b>没有匹配「'+esc(centerQuery)+'」的窗口</b></div>');

 centerEl.innerHTML=
  '<div class="ya-c-head">'+
   '<button type="button" class="ya-c-back" data-arch-back>'+SVG.back+'<span>返回项目</span></button>'+
   '<label class="ya-c-search"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/></svg><input id="yaCenterSearch" type="text" placeholder="搜索已归档的名称…" value="'+esc(centerQuery)+'" autocomplete="off" aria-label="搜索已归档项目或窗口"></label>'+
  '</div>'+
  '<div class="ya-c-titlebar"><div><h1>归档中心</h1><p>已归档的项目与窗口会集中保存在这里，取消归档后即可恢复原样。</p></div></div>'+
  '<div class="ya-c-tabs" role="tablist" aria-label="归档分类">'+
   '<button type="button" role="tab" class="ya-c-tab'+(centerTab==='projects'?' on':'')+'" data-arch-tab="projects" aria-selected="'+(centerTab==='projects')+'"><span>项目归档</span><em>'+totalP+'</em></button>'+
   '<button type="button" role="tab" class="ya-c-tab'+(centerTab==='windows'?' on':'')+'" data-arch-tab="windows" aria-selected="'+(centerTab==='windows')+'"><span>窗口归档</span><em>'+totalW+'</em></button>'+
  '</div>'+
  '<p class="ya-c-tab-desc">'+(centerTab==='projects'
   ?'通过项目菜单「归档」的整体项目会显示在这里，取消归档后连同其窗口一起恢复。'
   :'单独归档的窗口（非项目整体归档）显示在这里；项目进行中单独归档的窗口也可在该项目的「已归档窗口」按钮中查看和恢复。')+'</p>'+
  '<div class="ya-c-list">'+(centerTab==='projects'?(projHtml||empty):(winHtml||empty))+'</div>';
}
function getConvFlagsList(){
 var m=convFlagsMap(),out=[];
 Object.keys(m).forEach(function(k){
  if(m[k]&&m[k].a){
   // 从 botslatest 的 recentConvs 里尝试找原始标题；否则用缓存标题
   var t=getConvFlag(k).t||(window.YanbanArchive._convTitles&&window.YanbanArchive._convTitles[k])||m[k].o||('归档对话 '+k.slice(0,6));
   out.push({cid:k,title:t,ts:m[k].a});
  }
 });
 return out;
}
function onCenterClick(e){
 var t=e.target;if(!t||!t.closest)return;
 if(t.closest('[data-arch-back]')){closeCenterToProjects();return}
 var tab=t.closest('[data-arch-tab]');
 if(tab){centerTab=tab.getAttribute('data-arch-tab');centerQuery='';renderCenter();return}
 var up=t.closest('[data-unarch-proj]');
 if(up){var pid=up.getAttribute('data-unarch-proj');unarchiveProjectById(pid).then(function(){if(isCenterOpen())renderCenter()});return}
 var uw=t.closest('[data-unarch-wid]');
 if(uw){unarchiveWindowItems([{pid:uw.getAttribute('data-unarch-pid'),wid:uw.getAttribute('data-unarch-wid')}]).then(function(){if(isCenterOpen())renderCenter()});return}
 var uc=t.closest('[data-unarch-cid]');
 if(uc){unarchiveWindowItems([{cid:uc.getAttribute('data-unarch-cid')}]).then(function(){if(isCenterOpen())renderCenter()})}
}
function onCenterInput(e){
 if(e.target&&e.target.id==='yaCenterSearch'){
  centerQuery=e.target.value;
  var pos=e.target.selectionStart;
  renderCenter();
  var inp=document.getElementById('yaCenterSearch');
  if(inp){inp.focus();try{inp.setSelectionRange(pos,pos)}catch(err){}}
 }
}

/* ---------- 全局刷新与角标 ---------- */
function updateProjectArchiveBadge(){
 var map=projArchMap(),pCount=Object.keys(map).filter(function(k){return map[k]}).length;
 var wCount=0;
 allProjects().forEach(function(p){if(!isProjectArchived(p.id))wCount+=archivedWinsOfProject(p.id).length});
 Object.keys(convFlagsMap()).forEach(function(k){if(convFlagsMap()[k]&&convFlagsMap()[k].a)wCount++});
 var badge=document.getElementById('projArchivedCount');
 if(badge){badge.hidden=(pCount+wCount)===0;badge.textContent=String(pCount+wCount)}
}
function refreshAll(){
 // 重置侧栏缓存签名并刷新
 try{if(window.__sideTreeReload)window.__sideTreeReload()}catch(e){}
 try{if(typeof window.__refreshSideTree==='function')window.__refreshSideTree()}catch(e){}
 // 刷新项目卡片列表（未在打开工作区时）
 try{
  var pp=document.getElementById('projectsPage');
  if(window.renderProjects&&(!pp||!pp.classList.contains('orch-on')))window.renderProjects();
 }catch(e){}
 updateProjectArchiveBadge();
 if(isCenterOpen())renderCenter();
 if(isProjectModalOpen())renderProjModal();
 // 项目工作区若在打开，重绘以隐藏已归档标签并更新按钮计数
 try{
  var pp2=document.getElementById('projectsPage');
  if(pp2&&pp2.classList.contains('orch-on')&&window.__orchDebug&&window.__orchDebug.refreshView)window.__orchDebug.refreshView();
 }catch(e){}
}

/* ---------- 全局事件入口（捕获阶段，避免与卡片打开等冲突） ---------- */
document.addEventListener('click',function(e){
 var t=e.target;if(!t||!t.closest)return;
 if(t.closest('#projArchivedBtn')){e.preventDefault();e.stopPropagation();openCenter('projects');return}
 if(t.closest('[data-open-archive-center]')){e.preventDefault();e.stopPropagation();openCenter(t.closest('[data-open-archive-center]').getAttribute('data-open-archive-center')||'projects');return}
 var pa=t.closest('[data-proj-archive]');
 if(pa){
  e.preventDefault();e.stopPropagation();e.stopImmediatePropagation();
  var pid=pa.getAttribute('data-proj-archive');
  try{if(typeof window.__projCloseMenu==='function')window.__projCloseMenu()}catch(err){}
  try{document.querySelectorAll('.proj-menu.open').forEach(function(m){m.classList.remove('open')})}catch(err){}
  archiveProjectById(pid);
  return;
 }
},true);

document.addEventListener('keydown',function(e){
 if(e.key!=='Escape')return;
 if(winMenuEl&&!winMenuEl.hidden){e.preventDefault();e.stopImmediatePropagation();closeWinMenu(false);return}
 if(isProjectModalOpen())return; // 弹窗自身处理
 if(batchMode){
  // 有项目页设置/确认弹窗打开时让弹窗先关
  var cf=document.getElementById('confirmOverlay');
  if(cf&&cf.classList.contains('open'))return;
  e.preventDefault();e.stopImmediatePropagation();exitBatchMode();
 }
},true);

window.addEventListener('storage',function(e){
 if(e.key===PROJ_ARCH_KEY||e.key===WIN_FLAG_KEY||e.key===CONV_FLAG_KEY)refreshAll();
});

window.YanbanArchive={
 _fetchedProjects:[],
 isProjectArchived:isProjectArchived,
 isWindowArchived:isWindowArchived,
 isWindowPinned:isWindowPinned,
 isConvArchived:isConvArchived,
 getWinFlag:getWinFlag,
 getConvFlag:getConvFlag,
 applyFlagsToWindows:applyFlagsToWindows,
 archivedWinsOfProject:archivedWinsOfProject,
 activeWinsOfProject:activeWinsOfProject,
 convTitleOf:convTitleOf,
 setConvTitle:setConvTitle,
 archiveProjectById:archiveProjectById,
 unarchiveProjectById:unarchiveProjectById,
 archiveWindowItems:archiveWindowItems,
 unarchiveWindowItems:unarchiveWindowItems,
 openProjectWindows:openProjectWindows,
 closeProjectWindows:closeProjectWindows,
 openCenter:openCenter,
 closeCenter:closeCenterToProjects,
 hidePage:hidePage,
 isCenterOpen:isCenterOpen,
 enterBatchMode:enterBatchMode,
 exitBatchMode:exitBatchMode,
 isBatchMode:isBatchMode,
 syncBatchUI:syncBatchUI,
 handleSidebarClick:handleSidebarClick,
 handleSidebarContextMenu:handleSidebarContextMenu,
 closeWinMenu:closeWinMenu,
 refreshAll:refreshAll,
 updateProjectArchiveBadge:updateProjectArchiveBadge
};

function init(){
 updateProjectArchiveBadge();
 setTimeout(updateProjectArchiveBadge,800);
 // 轻量轮询同步项目角标（例如从外部改项目名或清理数据后）
 setInterval(updateProjectArchiveBadge,6000);
}
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',init);else init();
})();
