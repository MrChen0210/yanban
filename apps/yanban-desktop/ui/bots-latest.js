/* 侧栏「项目 → 窗口」树：替代原全局 Bots 卡，支持多项目展开、当前窗口高亮与窗口直达。 */
(function(){
'use strict';
function esc(s){return String(s==null?'':s).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function safeId(s){return String(s||'').replace(/[^a-zA-Z0-9_-]/g,'-')}
var FOLDER_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>';
var CHEV_SVG='<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m9 6 6 6-6 6"/></svg>';
var PLAIN_SVG='<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.4 8.4 0 0 1-9 8.4 8.9 8.9 0 0 1-3.8-.8L3 20l1-4.4A8.4 8.4 0 1 1 21 11.5Z"/></svg>';
var GROUP_SVG='<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"/></svg>';
var PIN_SVG='<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 4h6l-1 6 3 3v2H7v-2l3-3-1-6zM12 15v5"/></svg>';
var ADD_WIN_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 8v8M8 12h8"/></svg>';
var ARCH_BOX_SVG='<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="4.5" rx="1.3"/><path d="M5 8.5v10A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5v-10M10 12.5h4"/></svg>';
var PIN_MINI_SVG='<svg width="11" height="11" viewBox="0 0 24 24" fill="currentColor" stroke="currentColor" stroke-width="1.5" aria-hidden="true"><path d="M9 4h6l-1 6 3 3v2H7v-2l3-3-1-6zM12 15v5" fill="none"/></svg>';
var DOTS_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="currentColor" aria-hidden="true"><circle cx="5" cy="12" r="1.7"/><circle cx="12" cy="12" r="1.7"/><circle cx="19" cy="12" r="1.7"/></svg>';
var PIN_STORE_KEY='yanban-pinned-projects';
function pinnedIdsArr(){
 try{var a=JSON.parse(localStorage.getItem(PIN_STORE_KEY)||'[]');return Array.isArray(a)?a.map(String):[]}catch(e){return[]}
}

var RECENT_STORE_KEY='yanban-orch-recent-windows';
var RECENT_COLLAPSE_KEY='yanban-side-recent-collapsed';
var MAX_RECENT_STORE=24;
var MAX_RECENT_SHOW=6;
var CLOCK_SVG='<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>';

var expandedIds=new Set();
var lastSeenCurPid=null;
var initialized=false;
var remoteProjects=[];
var remoteLoading=false;
var lastRemoteFetch=0;
var lastLocalSeenCount=0;
var lastSigAll='';
var lastSigStruct='';
var lastRecSig='';
var lastActiveVisitKey='';
var recCollapsed=readRecCollapsed();
var cardEl=null;
/* 真实对话列表（/migration/chat action=list，最新在前）：和项目窗口一起进「最近窗口」。
   纯前端预览 / 非 wails 运行时不请求，预览逻辑保持原样。 */
var MAX_RECENT_CONVS=3;
var recentConvs=[];
var recentConvsAt=0;
var recentConvsLoading=false;
var recentConvsSig='';
var lastConvActKey='';
function realRuntimeForConvs(){
 try{return new URLSearchParams(location.search).get('runtime')==='wails'&&!window.__YANBAN_PREVIEW_DEMO__}catch(e){return false}
}
function fetchRecentConvs(force){
 if(!realRuntimeForConvs()||recentConvsLoading)return;
 var now=Date.now();
 if(!force&&now-recentConvsAt<5000)return;
 recentConvsLoading=true;recentConvsAt=now;
 fetch('/migration/chat',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'list'}),cache:'no-store'})
  .then(function(r){return r.ok?r.json():[]})
  .then(function(all){
   recentConvsLoading=false;
   var arr=(Array.isArray(all)?all:[]).filter(function(c){
    return c&&c.id&&c.title&&String(c.title).trim()&&c.title!=='New conversation';
   }).map(function(c){return{id:String(c.id),title:String(c.title)}});
   var sig=JSON.stringify(arr);
   if(sig===recentConvsSig)return;
   recentConvsSig=sig;recentConvs=arr;lastRecSig='';renderTree();
  }).catch(function(){recentConvsLoading=false});
}

function readRecCollapsed(){
 try{return localStorage.getItem(RECENT_COLLAPSE_KEY)==='1'}catch(e){return false}
}
function readMru(){
 try{
  var raw=localStorage.getItem(RECENT_STORE_KEY);
  var arr=raw?JSON.parse(raw):null;
  return Array.isArray(arr)?arr:[];
 }catch(e){return[]}
}
function writeMru(arr){
 try{localStorage.setItem(RECENT_STORE_KEY,JSON.stringify(arr.slice(0,MAX_RECENT_STORE)))}catch(e){}
}
function noteWindowVisit(pid,wid){
 if(pid==null||wid==null)return;
 var p=String(pid),w=String(wid);
 if(!p||!w||p==='default-project')return;
 var list=readMru().filter(function(it){return it&&String(it.pid)!==p||it&&String(it.wid)!==w});
 list.unshift({pid:p,wid:w,ts:Date.now()});
 writeMru(list);
}
function seedMruIfEmpty(projects){
 if(readMru().length)return;
 var seed=[],seen={};
 function push(pid,wid){
  var k=String(pid)+'|'+String(wid);
  if(seen[k]||!wid)return;seen[k]=1;
  seed.push({pid:String(pid),wid:String(wid),ts:Date.now()});
 }
 var st=currentState();
 if(st.isOrchOn&&st.curPid&&st.curWid)push(st.curPid,st.curWid);
 (projects||getProjects()).forEach(function(p){
  if(seed.length>=4)return;
  var ws=getWins(p).filter(function(w){return w&&w.id!=null});
  var mw=ws.filter(function(w){return w.isMain})[0]||ws[0];
  if(mw)push(p.id,mw.id);
 });
 if(seed.length)writeMru(seed);
}
function isProjArch(pid){try{return !!(window.YanbanArchive&&window.YanbanArchive.isProjectArchived(pid))}catch(e){return false}}
function isWinArch(pid,wid,w){try{if(window.YanbanArchive&&window.YanbanArchive.isWindowArchived)return !!window.YanbanArchive.isWindowArchived(pid,wid)}catch(e){}return !!(w&&w.archived)}
function isWinPin(pid,wid,w){try{if(window.YanbanArchive&&window.YanbanArchive.isWindowPinned)return !!window.YanbanArchive.isWindowPinned(pid,wid)}catch(e){}return !!(w&&w.pinned)}
function isConvArch(cid){try{return !!(window.YanbanArchive&&window.YanbanArchive.isConvArchived(cid))}catch(e){return false}}
function convTitle(cid,fallback){try{if(window.YanbanArchive)return window.YanbanArchive.convTitleOf(cid,fallback)}catch(e){}return fallback}
function buildRecentModels(projects,st){
 var pById={},seen={};
 (projects||[]).forEach(function(p){pById[String(p.id)]=p});
 var out=[];
 function exists(pid,wid){
  var p=pById[String(pid)];if(!p)return false;
  var ws=getWins(p);
  for(var i=0;i<ws.length;i++){if(ws[i]&&String(ws[i].id)===String(wid))return true}
  return false;
 }
 function pushItem(pid,wid,prepend){
  var p=pById[String(pid)];if(!p)return false;
  var ws=getWins(p),w=null;
  for(var i=0;i<ws.length;i++){if(ws[i]&&String(ws[i].id)===String(wid)){w=ws[i];break}}
  if(!w)return false;
  var k=String(pid)+'|'+String(wid);
  if(seen[k])return true;seen[k]=1;
  var item={p:p,w:w,pid:String(pid),wid:String(wid),name:String(w.name||'窗口'),projName:String(p.name||'项目'),grp:w.groupEnabled===true,cnt:Array.isArray(w.botIds)?w.botIds.length:0,act:!!(st&&st.isOrchOn&&st.curPid===String(pid)&&st.curWid===String(wid)),pin:isWinPin(pid,wid,w),arch:isWinArch(pid,wid,w)||isProjArch(pid)};
  if(prepend)out.unshift(item);else out.push(item);
  return true;
 }
 var mru=readMru();
 mru.forEach(function(it){if(it)pushItem(it.pid,it.wid)});
 // 仅把「已被真正删除的窗口」从 MRU 存储清理，归档的窗口保留原位置与原 ts，取消归档后顺序完全不变
 var cleaned=mru.filter(function(it){return it&&exists(it.pid,it.wid)});
 if(cleaned.length!==mru.length)writeMru(cleaned);
 // 置顶窗口排在最前（即使不在最近 MRU 前几位也常驻）
 var pins=[];
 (projects||[]).forEach(function(p){
  if(isProjArch(p.id))return;
  getWins(p).forEach(function(w){
   if(w&&w.id!=null&&!isWinArch(p.id,w.id,w)&&isWinPin(p.id,w.id,w)){
    var k=String(p.id)+'|'+String(w.id);
    if(!seen[k]){seen[k]=1;out.push({p:p,w:w,pid:String(p.id),wid:String(w.id),name:String(w.name||'窗口'),projName:String(p.name||'项目'),grp:w.groupEnabled===true,cnt:Array.isArray(w.botIds)?w.botIds.length:0,act:false,pin:true,arch:false})}
   }
  });
 });
 var pinnedItems=[],restItems=[];
 out.forEach(function(x){if(x.pin&&!x.arch)pinnedItems.push(x);else if(!x.arch)restItems.push(x)});
 var pool=pinnedItems.concat(restItems);
 // 补齐到至少 4 条（与原兜底逻辑一致，只挑未归档窗口）
 if(pool.length<3){
  var extra=[];
  (projects||[]).forEach(function(p){
   if(isProjArch(p.id))return;
   var ws=getWins(p).filter(function(w){return w&&w.id!=null&&!isWinArch(p.id,w.id,w)});
   var mw=ws.filter(function(w){return w.isMain})[0]||ws[0];
   if(mw)extra.push({p:p,w:mw,pid:String(p.id),wid:String(mw.id),name:String(mw.name||'窗口'),projName:String(p.name||'项目'),grp:mw.groupEnabled===true,cnt:Array.isArray(mw.botIds)?mw.botIds.length:0,act:false,pin:false,arch:false});
  });
  extra.forEach(function(e){if(pool.length<4&&!pool.some(function(x){return x.pid===e.pid&&x.wid===e.wid}))pool.push(e)});
 }
 return pool.slice(0,MAX_RECENT_SHOW);
}
function applyRecCollapsed(){
 if(!cardEl)return;
 var btn=cardEl.querySelector('.sp-rec-head'),list=cardEl.querySelector('.sp-rec-list'),view=cardEl.querySelector('.sp-view-chats');
 var sec=cardEl.querySelector('.sp-rec-sec');
 if(sec)sec.classList.toggle('is-collapsed',recCollapsed);
 if(btn)btn.setAttribute('aria-expanded',recCollapsed?'false':'true');
 if(list)list.hidden=recCollapsed;
 if(view)view.hidden=recCollapsed||isSearchActive();
}
function isSearchActive(){
 var inp=document.getElementById('sideSearchInput');
 return !!(inp&&inp.value&&inp.value.trim());
}
function renderRecentWins(projects,st){
 if(!cardEl)return;
 var listEl=cardEl.querySelector('.sp-rec-list');if(!listEl)return;
 seedMruIfEmpty(projects);
 var wins=buildRecentModels(projects,st).map(function(x){
  return{kind:'win',p:x.p,w:x.w,pid:x.pid,wid:x.wid,name:x.name,projName:x.projName,grp:x.grp,cnt:x.cnt,act:x.act,pin:!!x.pin};
 });
 var curConv=String(window.__yanbanConvId||'');
 lastConvActKey=curConv;
 try{
  window.YanbanArchive=window.YanbanArchive||{};
  if(window.YanbanArchive)window.YanbanArchive._convTitles=Object.assign({},window.YanbanArchive._convTitles||{},recentConvs.reduce(function(acc,c){acc[String(c.id)]=c.title;return acc},{}));
 }catch(e){}
 var convs=recentConvs.filter(function(c){return c&&!isConvArch(c.id)}).map(function(c){
  var t=convTitle(c.id,c.title),pin=false;try{pin=!!(window.YanbanArchive&&window.YanbanArchive.getConvFlag(c.id).p)}catch(e){}
  return{kind:'conv',cid:c.id,name:t,act:!!curConv&&curConv===String(c.id),pin:pin};
 }).sort(function(a,b){return (b.pin?1:0)-(a.pin?1:0)}).slice(0,MAX_RECENT_CONVS+2);
 /* 有真实对话时：当前活跃的项目窗口最前，其次最近对话，再其余项目窗口；
    没有对话时（含预览）与原逻辑完全一致（窗口 MRU 顺序）。 */
 var items=convs.length
  ? wins.filter(function(x){return x.act}).concat(convs,wins.filter(function(x){return !x.act})).slice(0,MAX_RECENT_SHOW)
  : wins.slice(0,MAX_RECENT_SHOW);
 var sig=JSON.stringify(items.map(function(x){
  return x.kind==='conv'?['c',x.cid,x.name,x.act,x.pin]:['w',x.pid,x.wid,x.name,x.projName,x.grp,x.cnt,x.act,x.pin];
 }));
 applyRecCollapsed();
 if(sig===lastRecSig){applySideFilter();return}
 var prevTop=cardEl.querySelector('.sp-body')?cardEl.querySelector('.sp-body').scrollTop:0;
 lastRecSig=sig;
 listEl.innerHTML=items.map(function(x){
  if(x.kind==='conv'){
   return '<button type="button" class="sp-rec-row sp-rec-conv'+(x.act?' is-active':'')+'" data-conv-id="'+esc(x.cid)+'"'+(x.act?' aria-current="true"':'')+' title="'+esc(x.name)+'">'+
    '<span class="sp-cb" aria-hidden="true"></span>'+PLAIN_SVG+'<span class="sp-rec-name">'+esc(x.name)+'</span>'+(x.pin?'<span class="sp-pin-mini" title="已置顶">'+PIN_MINI_SVG+'</span>':'')+'<span class="sp-rec-proj">对话</span><span class="sp-row-more" role="button" tabindex="-1" title="更多操作" aria-label="窗口更多操作" aria-haspopup="menu" aria-expanded="false">'+DOTS_SVG+'</span></button>';
  }
  return '<button type="button" class="sp-rec-row'+(x.act?' is-active':'')+'" data-proj-id="'+esc(x.pid)+'" data-window-id="'+esc(x.wid)+'"'+(x.act?' aria-current="true"':'')+' title="'+esc(x.projName+' / '+x.name)+'">'+
   '<span class="sp-cb" aria-hidden="true"></span>'+(x.grp?GROUP_SVG:PLAIN_SVG)+'<span class="sp-rec-name">'+esc(x.name)+'</span>'+(x.pin?'<span class="sp-pin-mini" title="已置顶">'+PIN_MINI_SVG+'</span>':'')+'<span class="sp-rec-proj">'+esc(x.projName)+'</span><span class="sp-row-more" role="button" tabindex="-1" title="更多操作" aria-label="窗口更多操作" aria-haspopup="menu" aria-expanded="false">'+DOTS_SVG+'</span></button>';
 }).join('')||'<div class="sp-empty-sub sp-rec-empty">暂无最近打开的窗口</div>';
 applySideFilter();
 var bodyEl=cardEl.querySelector('.sp-body');if(bodyEl)bodyEl.scrollTop=prevTop;
}
function checkActiveVisit(){
 var st=currentState();
 if(!st.isOrchOn||!st.curPid||!st.curWid)return;
 var k=st.curPid+'|'+st.curWid;
 if(k===lastActiveVisitKey)return;
 lastActiveVisitKey=k;
 noteWindowVisit(st.curPid,st.curWid);
 renderTree();
}
function applySideFilter(){
 if(!cardEl)return;
 var inp=document.getElementById('sideSearchInput');
 var q=inp&&inp.value?inp.value.trim().toLowerCase():'';
 var tree=cardEl.querySelector('.sp-tree');if(!tree)return;
 tree.querySelectorAll('.sp-proj').forEach(function(pe){
  var projNameEl=pe.querySelector('.sp-proj-name');
  var projHit=!q||!!(projNameEl&&projNameEl.textContent.toLowerCase().indexOf(q)!==-1);
  var anyWin=false;
  pe.querySelectorAll('.sp-win').forEach(function(wr){
   var wn=wr.querySelector('.sp-win-name');
   var hit=projHit||!!(wn&&wn.textContent.toLowerCase().indexOf(q)!==-1);
   wr.style.display=hit?'':'none';
   if(hit)anyWin=true;
  });
  pe.style.display=(projHit||anyWin)?'':'none';
  var winsBox=pe.querySelector('.sp-wins');
  if(winsBox&&q){winsBox.hidden=!anyWin}
  else if(winsBox){winsBox.hidden=!expandedIds.has(pe.getAttribute('data-proj-id'))}
 });
 if(window.YanbanArchive&&window.YanbanArchive.syncBatchUI){try{window.YanbanArchive.syncBatchUI(cardEl)}catch(e){}}
 var recSec=cardEl.querySelector('.sp-rec-sec');
 var recAny=false;
 cardEl.querySelectorAll('.sp-rec-row').forEach(function(rr){
  var txt=rr.textContent||'';
  var hit=!q||txt.toLowerCase().indexOf(q)!==-1;
  rr.style.display=hit?'':'none';
  if(hit)recAny=true;
 });
 var listBox=cardEl.querySelector('.sp-rec-list');
 var noMatch=listBox?listBox.querySelector('.sp-rec-no-match'):null;
 if(q&&!recAny&&listBox){
  if(!noMatch){noMatch=document.createElement('div');noMatch.className='sp-empty-sub sp-rec-no-match';noMatch.textContent='没有匹配的窗口';listBox.appendChild(noMatch)}
 }else if(noMatch&&noMatch.parentNode){noMatch.parentNode.removeChild(noMatch)}
 var view=cardEl.querySelector('.sp-view-chats');
 if(view)view.hidden=recCollapsed||!!q;
}

function cleanLegacy(){
 try{
  document.querySelectorAll('.orca-side').forEach(function(n){if(n.parentNode)n.parentNode.removeChild(n)});
  document.querySelectorAll('#obSideList,#obNewBot').forEach(function(n){if(n.parentNode)n.parentNode.removeChild(n)});
 }catch(e){}
}
function validList(arr){
 if(!Array.isArray(arr))return[];
 return arr.filter(function(p){return p&&p.id!=null&&String(p.id)!=='default-project'});
}
function mergeProjItem(oldIt,newIt){
 var out=Object.assign({},oldIt||{},newIt||{});
 ['windows','rooms','bots'].forEach(function(k){
  if(oldIt&&Array.isArray(oldIt[k])&&oldIt[k].length&&(!newIt||!Array.isArray(newIt[k])))out[k]=oldIt[k];
 });
 return out;
}
function fetchRemoteProjects(force){
 var now=Date.now();
 if(remoteLoading)return;
 if(!force&&now-lastRemoteFetch<8000)return;
 remoteLoading=true;lastRemoteFetch=now;
 fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'list'})})
  .then(function(r){return r.json()})
  .then(function(d){
   var arr=Array.isArray(d)?d:((d&&(d.projects||d.items))||[]);
   arr=validList(arr);
   if(arr.length){
    var byId={},order=[];
    remoteProjects.forEach(function(p){byId[String(p.id)]=p;order.push(String(p.id))});
    arr.forEach(function(p){var id=String(p.id);if(!byId[id])order.push(id);byId[id]=mergeProjItem(byId[id],p)});
    remoteProjects=order.map(function(id){return byId[id]});
   }
   remoteLoading=false;
   renderTree();
  })
  .catch(function(){remoteLoading=false});
}
function getProjects(){
 var a=null,b=null;
 try{if(window.__task6&&typeof window.__task6.projects==='function')a=window.__task6.projects()}catch(e){}
 try{b=window.__orchProjects}catch(e){}
 var taskL=validList(a),orchL=validList(b),remL=validList(remoteProjects);
 var localL=taskL.length?taskL:orchL;
 if(!localL.length&&!remL.length)fetchRemoteProjects(false);
 else if(localL.length&&localL.length<lastLocalSeenCount)fetchRemoteProjects(false);
 lastLocalSeenCount=localL.length;

 /* 按 id 合并去重：remoteProjects 全集作基线，task6/orchProjects 覆盖较新字段（保留完整数组字段） */
 var byId={},order=[];
 function addList(list){
  (list||[]).forEach(function(p){
   if(!p||p.id==null||String(p.id)==='default-project')return;
   var id=String(p.id);
   if(!Object.prototype.hasOwnProperty.call(byId,id)){byId[id]=p;order.push(id)}
   else byId[id]=mergeProjItem(byId[id],p);
  });
 }
 addList(remL);addList(taskL);addList(orchL);
 return order.map(function(id){return byId[id]});
}
function getWins(p){
 try{if(window.hydrateProjectMeta)window.hydrateProjectMeta(p)}catch(e){}
 try{if(typeof window.__orchEnsureProjectWindows==='function')return window.__orchEnsureProjectWindows(p)||[]}catch(e){}
 return Array.isArray(p.windows)?p.windows:(Array.isArray(p.rooms)?p.rooms:[]);
}
function currentState(){
 var isOrchOn=false,curPid='',curWid='';
 try{isOrchOn=!!document.querySelector('#projectsPage.orch-on')}catch(e){}
 if(isOrchOn){
  try{curPid=String(window.__orchDebug&&window.__orchDebug.state&&window.__orchDebug.state.projId||'')}catch(e){}
  try{var aw=window.__orchDebug&&window.__orchDebug.activeWindow&&window.__orchDebug.activeWindow();curWid=aw&&aw.id!=null?String(aw.id):''}catch(e){}
 }
 return{isOrchOn:isOrchOn,curPid:curPid,curWid:curWid};
}
function openTreeWindow(p,wid){
 if(!p||!window.__orchOpen)return;
 var list=getProjects();
 window.__orchProjects=list.length?list:[p];
 try{if(window.hydrateProjectMeta)window.hydrateProjectMeta(p)}catch(e){}
 try{if(typeof window.setActiveNav==='function')window.setActiveNav('projects')}catch(e){}
 noteWindowVisit(p.id,wid);
 window.__orchOpen(p,{windowId:String(wid)});
 if(window.innerWidth<=760){var sb=document.getElementById('sidebar');if(sb)sb.classList.add('hidden')}
 renderTree();
}
function setExpandedLocal(projEl,open){
 var pid=projEl.getAttribute('data-proj-id');
 if(open)expandedIds.add(pid);else expandedIds.delete(pid);
 projEl.classList.toggle('is-open',open);
 var chev=projEl.querySelector('.sp-chev');if(chev)chev.setAttribute('aria-expanded',open?'true':'false');
 var wins=projEl.querySelector('.sp-wins');if(wins)wins.hidden=!open;
 lastSigStruct='';lastSigAll='';
}
function renderTree(){
 cleanLegacy();
 var card=cardEl&&cardEl.isConnected?cardEl:document.querySelector('.side-projects');
 if(!card){ensureCard();card=cardEl}
 if(!card)return;
 var tree=card.querySelector('.sp-tree');if(!tree)return;
 var st=currentState();
 if(!initialized){if(st.curPid)expandedIds.add(st.curPid);lastSeenCurPid=st.curPid;initialized=true}
 else{if(st.curPid&&st.curPid!==lastSeenCurPid)expandedIds.add(st.curPid);lastSeenCurPid=st.curPid}
 if(st.isOrchOn&&st.curPid&&st.curWid){
  var ak=st.curPid+'|'+st.curWid;
  if(ak!==lastActiveVisitKey){lastActiveVisitKey=ak;noteWindowVisit(st.curPid,st.curWid)}
 }

 var pinIds=pinnedIdsArr();
 var projects=getProjects().slice().sort(function(a,b){
  var ia=pinIds.indexOf(String(a.id)),ib=pinIds.indexOf(String(b.id));
  if(ia>=0&&ib>=0)return ia-ib;
  if(ia>=0)return -1;if(ib>=0)return 1;
  return 0;
 });
 renderRecentWins(projects,st);
 var model=[];
 projects.forEach(function(p){
  if(isProjArch(p.id))return; // 已整体归档的项目不出现在侧栏活动树
  var pid=String(p.id),ws=getWins(p),open=expandedIds.has(pid),archCnt=0;
  var wModel=[];
  ws.forEach(function(w){
   if(!w||w.id==null)return;
   if(isWinArch(pid,w.id,w)){archCnt++;return}
   var wid=String(w.id),grp=w.groupEnabled===true,cnt=Array.isArray(w.botIds)?w.botIds.length:0;
   var act=st.isOrchOn&&st.curPid===pid&&st.curWid===wid;
   wModel.push({w:w,wid:wid,name:String(w.name||'窗口'),grp:grp,cnt:cnt,act:act,pin:isWinPin(pid,wid,w)});
  });
  // 置顶窗口排在本项目窗口列表最前（同置顶状态保持原顺序）
  wModel=wModel.map(function(x,i){return{it:x,i:i}}).sort(function(a,b){return((b.it.pin?1:0)-(a.it.pin?1:0))||(a.i-b.i)}).map(function(x){return x.it});
  model.push({p:p,pid:pid,name:String(p.name||'项目'),pin:pinIds.indexOf(pid)>=0,open:open,ws:wModel,archCnt:archCnt});
 });
 var sigStruct=JSON.stringify([pinIds,model.map(function(m){return[m.pid,m.name,m.pin,m.open,m.archCnt,m.ws.map(function(x){return[x.wid,x.name,x.grp,x.cnt,x.pin]})]})]);
 var sigAll=JSON.stringify([pinIds,model.map(function(m){return[m.pid,m.name,m.pin,m.open,m.archCnt,m.ws.map(function(x){return[x.wid,x.name,x.grp,x.cnt,x.pin,x.act]})]})]);
 if(sigAll===lastSigAll){applySideFilter();return}
 if(sigStruct===lastSigStruct){
  model.forEach(function(m){
   m.ws.forEach(function(x){
    var row=tree.querySelector('.sp-win[data-proj-id="'+safeAttr(m.pid)+'"][data-window-id="'+safeAttr(x.wid)+'"]');
    if(row){row.classList.toggle('is-active',x.act);if(x.act)row.setAttribute('aria-current','true');else row.removeAttribute('aria-current')}
   });
  });
  lastSigAll=sigAll;applySideFilter();return;
 }
 var bodyScrollEl=card.querySelector('.sp-body'),prevTop=bodyScrollEl?bodyScrollEl.scrollTop:tree.scrollTop,focusInfo=null,ae=document.activeElement;
 if(ae&&card.contains(ae)){
  var sp=ae.closest('.sp-proj'),sw=ae.closest('.sp-win');
  focusInfo={pid:sp?sp.getAttribute('data-proj-id'):'',wid:sw?sw.getAttribute('data-window-id'):'',role:ae.classList.contains('sp-chev')?'chev':(ae.classList.contains('sp-proj-main')?'main':(sw?'win':''))};
 }
 tree.innerHTML=model.map(function(m){
  var ariaLab=(m.open?'收起':'展开')+'「'+m.name+'」的窗口';
  var winsHtml=m.ws.length?m.ws.map(function(x){
   return '<button type="button" class="sp-win'+(x.act?' is-active':'')+'" data-proj-id="'+esc(m.pid)+'" data-window-id="'+esc(x.wid)+'"'+(x.act?' aria-current="true"':'')+' title="'+esc(x.name)+'">'+
    '<span class="sp-cb" aria-hidden="true"></span>'+(x.grp?GROUP_SVG:PLAIN_SVG)+'<span class="sp-win-name">'+esc(x.name)+'</span>'+(x.pin?'<span class="sp-pin-mini" title="已置顶">'+PIN_MINI_SVG+'</span>':'')+(x.grp?'<span class="sp-win-n">'+x.cnt+'</span>':'')+
    '<span class="sp-row-more" role="button" tabindex="-1" title="更多操作" aria-label="「'+esc(x.name)+'」更多操作" aria-haspopup="menu" aria-expanded="false">'+DOTS_SVG+'</span></button>';
  }).join(''):'<div class="sp-empty-sub">暂无窗口</div>';
  var archEntry=m.archCnt>0?'<button type="button" class="sp-arch-row" data-arch-proj="'+esc(m.pid)+'" title="查看本项目已归档的窗口">'+ARCH_BOX_SVG+'<span>已归档窗口</span><em>'+m.archCnt+'</em></button>':'';
  return '<div class="sp-proj'+(m.open?' is-open':'')+'" data-proj-id="'+esc(m.pid)+'">'+
   '<div class="sp-proj-row"><button type="button" class="sp-proj-main" title="'+esc(m.name)+'"><span class="sp-cb sp-proj-cb" aria-hidden="true"></span>'+FOLDER_SVG+'<span class="sp-proj-name">'+esc(m.name)+'</span>'+(m.pin?'<span class="sp-pin-badge" title="已置顶" aria-label="已置顶">'+PIN_SVG+'</span>':'')+'</button>'+
   '<span class="sp-proj-acts"><button type="button" class="sp-act-btn sp-proj-newwin" data-proj-id="'+esc(m.pid)+'" title="新建窗口" aria-label="在「'+esc(m.name)+'」中新建窗口">'+ADD_WIN_SVG+'</button>'+
   '<button type="button" class="sp-act-btn sp-proj-more" data-proj-id="'+esc(m.pid)+'" title="更多操作" aria-label="「'+esc(m.name)+'」更多操作" aria-haspopup="menu" aria-expanded="false">'+DOTS_SVG+'</button></span>'+
   '<button type="button" class="sp-chev" aria-expanded="'+(m.open?'true':'false')+'" aria-controls="spw-'+safeId(m.pid)+'" aria-label="'+esc(ariaLab)+'">'+CHEV_SVG+'</button></div>'+
   '<div class="sp-wins" id="spw-'+safeId(m.pid)+'" role="group"'+(m.open?'':' hidden')+'>'+winsHtml+archEntry+'</div></div>';
 }).join('')||'<div class="sp-empty-sub" style="padding:8px 10px">暂无项目</div>';
 lastSigStruct=sigStruct;lastSigAll=sigAll;
 if(bodyScrollEl)bodyScrollEl.scrollTop=prevTop;else tree.scrollTop=prevTop;
 applySideFilter();
 if(focusInfo&&focusInfo.role){
  var sel='.sp-proj[data-proj-id="'+safeAttr(focusInfo.pid)+'"] ';
  if(focusInfo.role==='chev')sel+='.sp-chev';else if(focusInfo.role==='main')sel+='.sp-proj-main';
  else sel+='.sp-win[data-window-id="'+safeAttr(focusInfo.wid)+'"]';
  var target=tree.querySelector(sel);if(target){try{target.focus({preventScroll:true})}catch(e){}}
 }
}
function safeAttr(s){return String(s==null?'':s).replace(/\\/g,'\\\\').replace(/"/g,'\\"')}
function ensureCard(){
 cleanLegacy();
 document.querySelectorAll('.side-projects').forEach(function(n){if(n.parentNode)n.parentNode.removeChild(n)});
 var nav=document.getElementById('nav');if(!nav||!nav.parentNode)return null;
 cardEl=document.createElement('section');
 cardEl.className='side-projects sp-card';
 cardEl.setAttribute('aria-label','项目与最近窗口');
 cardEl.innerHTML='<div class="sp-head"><span class="sp-title">项目</span><button type="button" class="sp-all">全部 ›</button></div>'+
  '<div class="sp-body"><div class="sp-tree"></div>'+
  '<div class="sp-rec-sec"><button type="button" class="sp-rec-head" aria-expanded="true" aria-controls="spRecList"><span class="sp-cb sp-rec-cb" aria-hidden="true"></span><span class="sp-rec-title">最近窗口</span><span class="sp-rec-chev">'+CLOCK_SVG+'</span></button>'+
  '<div class="sp-rec-list" id="spRecList" role="list"></div>'+
  '<button type="button" class="sp-view-chats" title="打开全部对话列表">全部对话 ›</button></div></div>';
 nav.parentNode.insertBefore(cardEl,nav.nextSibling);
 cardEl.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(window.YanbanArchive&&window.YanbanArchive.handleSidebarClick&&window.YanbanArchive.handleSidebarClick(e,cardEl))return;
  if(t.closest('.sp-rec-head')){
   e.preventDefault();e.stopPropagation();
   recCollapsed=!recCollapsed;
   try{localStorage.setItem(RECENT_COLLAPSE_KEY,recCollapsed?'1':'0')}catch(err){}
   applyRecCollapsed();return;
  }
  if(t.closest('.sp-view-chats')){
   e.preventDefault();e.stopPropagation();
   if(typeof window.__yanbanOpenAllChats==='function')window.__yanbanOpenAllChats();
   else{var va=document.getElementById('viewAll');if(va)va.click();}
   return;
  }
  var newWinBtn=t.closest('.sp-proj-newwin');
  if(newWinBtn){
   e.preventDefault();e.stopPropagation();
   var nPid=newWinBtn.getAttribute('data-proj-id');
   var nProj=getProjects().filter(function(x){return String(x.id)===String(nPid)})[0];
   expandedIds.add(String(nPid));
   if(nProj){
    if(window.__projActions&&typeof window.__projActions.createWindow==='function')window.__projActions.createWindow(nProj);
    else{openTreeWindow(nProj,null);setTimeout(function(){try{window.__orchDebug.createWindow()}catch(err){}},120)}
   }
   return;
  }
  var moreBtn=t.closest('.sp-proj-more');
  if(moreBtn){
   e.preventDefault();e.stopPropagation();
   var mPid=moreBtn.getAttribute('data-proj-id');
   var mProj=getProjects().filter(function(x){return String(x.id)===String(mPid)})[0];
   if(mProj&&window.__projActions&&typeof window.__projActions.openMenu==='function')window.__projActions.openMenu(mProj,moreBtn);
   return;
  }
  var convRow=t.closest('.sp-rec-conv');
  if(convRow){
   e.preventDefault();e.stopPropagation();
   var ccid=convRow.getAttribute('data-conv-id');
   var cconv=recentConvs.filter(function(x){return x.id===ccid})[0];
   if(cconv){
    window.__yanbanOpenConvId=ccid;
    if(typeof window.openRecent==='function')window.openRecent(cconv.title);
   }
   return;
  }
  var recRow=t.closest('.sp-rec-row');
  if(recRow){
   e.stopPropagation();
   var rpid=recRow.getAttribute('data-proj-id'),rwid=recRow.getAttribute('data-window-id');
   var rp=getProjects().filter(function(x){return String(x.id)===String(rpid)})[0];
   if(rp){expandedIds.add(String(rpid));lastSigAll='';openTreeWindow(rp,rwid)}
   return;
  }
  if(t.closest('.sp-all')){
   e.preventDefault();
   var isOrchOn=!!document.querySelector('#projectsPage.orch-on'),ov=document.getElementById('orchView');
   var ovVis=!!(ov&&ov.style.display!=='none'&&ov.getClientRects().length>0);
   if(isOrchOn||ovVis){var back=document.getElementById('orchBack');if(back)back.click()}
   if(typeof window.openProjects==='function')window.openProjects();
   setTimeout(renderTree,60);
   renderTree();return;
  }
  var chev=t.closest('.sp-chev');
  if(chev){
   e.preventDefault();e.stopPropagation();
   var pe=chev.closest('.sp-proj');if(pe)setExpandedLocal(pe,!expandedIds.has(pe.getAttribute('data-proj-id')));
   return;
  }
  var projMain=t.closest('.sp-proj-main');
  if(projMain){
   e.stopPropagation();
   var pe2=projMain.closest('.sp-proj'),pid=pe2&&pe2.getAttribute('data-proj-id');
   var p=getProjects().filter(function(x){return String(x.id)===String(pid)})[0];
   if(!p)return;
   var ws=getWins(p),wid=null,saved='';
   try{saved=localStorage.getItem('yanban-orch-active-room-'+pid)||''}catch(err){}
   var hit=saved&&ws.filter(function(w){return w&&String(w.id)===String(saved)})[0];
   var targetW=hit||ws.filter(function(w){return w&&w.isMain})[0]||ws[0];
   if(targetW)openTreeWindow(p,targetW.id);
   return;
  }
  var winBtn=t.closest('.sp-win');
  if(winBtn){
   e.stopPropagation();
   var pe3=winBtn.closest('.sp-proj'),pid3=winBtn.getAttribute('data-window-id');
   var widPid=pe3&&pe3.getAttribute('data-proj-id');
   var p3=getProjects().filter(function(x){return String(x.id)===String(widPid)})[0];
   if(p3)openTreeWindow(p3,winBtn.getAttribute('data-window-id'));
  }
 });
 cardEl.addEventListener('keydown',function(e){
  var chev=e.target&&e.target.closest?e.target.closest('.sp-chev'):null;
  if(!chev)return;
  var pe=chev.closest('.sp-proj'),pid=pe&&pe.getAttribute('data-proj-id');
  if(e.key==='ArrowRight'&&!expandedIds.has(pid)){e.preventDefault();e.stopPropagation();setExpandedLocal(pe,true)}
  else if(e.key==='ArrowLeft'&&expandedIds.has(pid)){e.preventDefault();e.stopPropagation();setExpandedLocal(pe,false)}
 });
 cardEl.addEventListener('contextmenu',function(e){
  if(window.YanbanArchive&&window.YanbanArchive.handleSidebarContextMenu)window.YanbanArchive.handleSidebarContextMenu(e,cardEl);
 });
 return cardEl;
}
function init(){
 ensureCard();
 applyRecCollapsed();
 renderTree();
 fetchRemoteProjects(true);
 fetchRecentConvs(true);
 window.__refreshSideBots=renderTree;
 window.__refreshSideTree=renderTree;
 window.__sideRecentsDebug={mru:readMru,refresh:function(){lastRecSig='';renderTree()}};
 window.__sideTreeReload=function(){lastSigAll='';lastSigStruct='';lastRecSig='';renderTree()};
 window.__sideRemoveRecentConv=function(cid){
  var k=String(cid||'');if(!k)return;
  recentConvs=recentConvs.filter(function(c){return c&&String(c.id)!==k});
  recentConvsSig=JSON.stringify(recentConvs.map(function(c){return{id:String(c.id),title:String(c.title)}}));
  recentConvsAt=Date.now();lastRecSig='';lastSigAll='';
  if(window.YanbanArchive&&window.YanbanArchive._convTitles){try{delete window.YanbanArchive._convTitles[k]}catch(e){}}
  renderTree();
 };
 var inp=document.getElementById('sideSearchInput');
 if(inp){
  inp.addEventListener('input',function(){applySideFilter()});
  inp.addEventListener('keydown',function(e){
   if(e.key!=='Enter')return;
   var firstRec=Array.from(cardEl.querySelectorAll('.sp-rec-row')).filter(function(r){return r.style.display!=='none'&&!r.hidden&&r.getClientRects().length>0})[0];
   var firstWin=Array.from(cardEl.querySelectorAll('.sp-win')).filter(function(r){return r.style.display!=='none'&&r.getClientRects().length>0})[0];
   var target=isSearchActive()?(firstRec||firstWin):null;
   if(target){e.preventDefault();e.stopImmediatePropagation();target.click()}
  },true);
 }
 document.addEventListener('click',function(e){
  var t=e.target;
  if(t&&t.closest&&t.closest('#orchView')){
   setTimeout(function(){checkActiveVisit();renderTree()},150);
  }
 });
 setInterval(function(){
  checkActiveVisit();
  if(String(window.__yanbanConvId||'')!==lastConvActKey){lastRecSig='';renderTree()}
  fetchRecentConvs(false);
 },2000);
 window.addEventListener('yanban:task-done',function(){lastRecSig='';renderTree();fetchRecentConvs(true)});
 window.addEventListener('yanban:chat-opened',function(){lastRecSig='';renderTree();fetchRecentConvs(true)});
 var rafPending=false;
 window.addEventListener('yanban:proj-files-changed',function(){
  if(rafPending)return;rafPending=true;
  requestAnimationFrame(function(){rafPending=false;renderTree()});
 });
 setInterval(function(){renderTree();fetchRecentConvs(false)},15000);
}
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',init);else init();
})();
