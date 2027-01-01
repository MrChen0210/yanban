/* 侧栏项目行扩展操作：新建窗口（⊕）、更多菜单（置顶 / 打开文件夹 / 编辑项目）与编辑项目弹窗（名称 + 关联文件夹）。 */
(function(){
'use strict';
function $(s,r){return (r||document).querySelector(s)}
function esc(s){return String(s==null?'':s).replace(/[&<>"']/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]})}
function toast(m){try{if(typeof window.toast==='function')window.toast(String(m))}catch(e){}}
function normPath(s){return String(s||'').trim().replace(/\\/g,'/').replace(/\/+$/,'')}
function baseName(p){var s=normPath(p);var i=s.lastIndexOf('/');return i>=0?s.slice(i+1)||s:s}
function isRealBackendNow(){
 try{
  if(new URLSearchParams(location.search).get('runtime')!=='wails')return false;
  return typeof window.__yanbanIsPreview==='function'?!window.__yanbanIsPreview():true;
 }catch(e){return false}
}

var PIN_KEY='yanban-pinned-projects';
var PIN_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 4h6l-1 6 3 3v2H7v-2l3-3-1-6zM12 15v5"/></svg>';
var FOLDER_SVG='<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>';
var EDIT_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 20h9"/><path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"/></svg>';
var PLUS_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>';
var INFO_SVG='<svg width="13" height="13" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 8h.01"/></svg>';

function pinnedIds(){
 try{var a=JSON.parse(localStorage.getItem(PIN_KEY)||'[]');return Array.isArray(a)?a.map(String):[]}catch(e){return[]}
}
function isPinned(pid){
 return pinnedIds().indexOf(String(pid))>=0;
}
function togglePin(p){
 if(!p||p.id==null)return false;
 var pid=String(p.id),arr=pinnedIds(),next,nowOn;
 var idx=arr.indexOf(pid);
 if(idx>=0){arr.splice(idx,1);nowOn=false}
 else{arr.unshift(pid);nowOn=true}
 try{localStorage.setItem(PIN_KEY,JSON.stringify(arr))}catch(e){}
 if(window.__refreshSideTree){try{window.__refreshSideTree()}catch(e){}}
 toast(nowOn?('已置顶项目「'+(p.name||'')+'」'):('已取消置顶「'+(p.name||'')+'」'));
 return nowOn;
}

function foldersStoreKey(pid){return 'yanban-proj-folders-'+pid}
function readFolders(p){
 var primary='';
 try{if(window.hydrateProjectMeta)window.hydrateProjectMeta(p)}catch(e){}
 primary=normPath(p.rootPath||p.folderPath||'');
 try{var lr=normPath(localStorage.getItem('yanban-proj-root-'+p.id)||'');if(lr)primary=lr}catch(e){}
 var extra=[];
 try{var a=JSON.parse(localStorage.getItem(foldersStoreKey(p.id))||'[]');if(Array.isArray(a))extra=a.map(normPath).filter(Boolean)}catch(e){}
 var out=[],seen={};
 if(primary){out.push(primary);seen[primary.toLowerCase()]=true}
 extra.forEach(function(fp){var k=fp.toLowerCase();if(!seen[k]){seen[k]=true;out.push(fp)}});
 if(!out.length&&primary)out.push(primary);
 return out;
}
function writeFolders(pid,folders){
 try{localStorage.setItem(foldersStoreKey(pid),JSON.stringify(folders))}catch(e){}
}

/* ---------- 侧栏项目右键/更多菜单 ---------- */
var menuEl=null,menuState=null;
function ensureMenu(){
 if(menuEl&&menuEl.isConnected)return menuEl;
 menuEl=document.createElement('div');
 menuEl.className='sp-proj-menu';
 menuEl.setAttribute('role','menu');
 menuEl.setAttribute('aria-label','项目操作');
 menuEl.hidden=true;
 var ARCH_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="3" y="4" width="18" height="4.5" rx="1.3"/><path d="M5 8.5v10A1.5 1.5 0 0 0 6.5 20h11a1.5 1.5 0 0 0 1.5-1.5v-10M10 12.5h4"/></svg>';
 menuEl.innerHTML=
  '<button type="button" class="sp-pm-item" data-pm-act="pin" role="menuitem"><span class="sp-pm-ico">'+PIN_SVG+'</span><span class="sp-pm-label"></span></button>'+
  '<button type="button" class="sp-pm-item" data-pm-act="folder" role="menuitem"><span class="sp-pm-ico">'+FOLDER_SVG+'</span><span class="sp-pm-label">打开文件夹</span></button>'+
  '<button type="button" class="sp-pm-item" data-pm-act="edit" role="menuitem"><span class="sp-pm-ico">'+EDIT_SVG+'</span><span class="sp-pm-label">编辑项目</span></button>'+
  '<button type="button" class="sp-pm-item" data-pm-act="archwins" role="menuitem"><span class="sp-pm-ico">'+ARCH_SVG+'</span><span class="sp-pm-label">已归档窗口</span><span class="sp-pm-badge" id="pmArchWinBadge">0</span></button>'+
  '<div class="sp-pm-sep" role="separator"></div>'+
  '<button type="button" class="sp-pm-item" data-pm-act="archive" role="menuitem"><span class="sp-pm-ico">'+ARCH_SVG+'</span><span class="sp-pm-label">归档</span></button>';
 document.body.appendChild(menuEl);
 menuEl.addEventListener('click',function(e){
  var b=e.target&&e.target.closest?e.target.closest('[data-pm-act]'):null;
  if(!b||!menuState)return;
  e.preventDefault();e.stopPropagation();
  var act=b.getAttribute('data-pm-act'),st=menuState;
  closeMenu(false);
  if(act==='pin')togglePin(st.p);
  else if(act==='folder')openFolder(st.p);
  else if(act==='edit')openEdit(st.p,st.anchor);
  else if(act==='archwins'){if(window.YanbanArchive)window.YanbanArchive.openProjectWindows(st.p.id)}
  else if(act==='archive'){if(window.YanbanArchive)window.YanbanArchive.archiveProjectById(st.p.id)}
 });
 return menuEl;
}
function clearMenuAnchor(){
 if(menuState&&menuState.anchor){
  try{menuState.anchor.setAttribute('aria-expanded','false')}catch(e){}
  var pe=menuState.anchor.closest('.sp-proj');if(pe)pe.classList.remove('is-menu-open');
 }
}
function closeMenu(restoreFocus){
 if(!menuEl||menuEl.hidden){clearMenuAnchor();menuState=null;return}
 var anchor=menuState?menuState.anchor:null;
 menuEl.hidden=true;
 clearMenuAnchor();
 menuState=null;
 document.removeEventListener('pointerdown',onDocPointer,true);
 document.removeEventListener('keydown',onMenuKey,true);
 document.removeEventListener('scroll',onAnyScroll,true);
 window.removeEventListener('resize',onWinResize);
 if(restoreFocus&&anchor&&anchor.isConnected){try{anchor.focus()}catch(e){}}
}
function onDocPointer(e){
 if(!menuState)return;
 var t=e.target;
 if(menuEl&&menuEl.contains(t))return;
 if(menuState.anchor&&menuState.anchor.contains(t))return;
 closeMenu(false);
}
function onMenuKey(e){
 if(e.key==='Escape'){e.preventDefault();e.stopImmediatePropagation();closeMenu(true);return}
 if(e.key==='ArrowDown'||e.key==='ArrowUp'){
  e.preventDefault();
  var items=Array.from(menuEl.querySelectorAll('.sp-pm-item'));
  var i=items.indexOf(document.activeElement);
  var next=i<0?0:(i+(e.key==='ArrowDown'?1:-1)+items.length)%items.length;
  if(items[next])items[next].focus();
 }
}
function onAnyScroll(e){
 if(menuEl&&!menuEl.hidden&&e.target&&!menuEl.contains(e.target))closeMenu(false);
}
function onWinResize(){closeMenu(false)}

function openMenu(p,anchorBtn){
 ensureMenu();
 if(menuState&&menuState.pid===String(p.id)){closeMenu(false);return}
 closeMenu(false);
 menuState={pid:String(p.id),p:p,anchor:anchorBtn};
 $('.sp-pm-label',menuEl.querySelector('[data-pm-act="pin"]')).textContent=isPinned(p.id)?'取消置顶':'置顶';
 var ab=document.getElementById('pmArchWinBadge');
 if(ab){var cnt=0;try{if(window.YanbanArchive)cnt=window.YanbanArchive.archivedWinsOfProject(p.id).length}catch(e){}ab.textContent=String(cnt);ab.classList.toggle('has-n',cnt>0)}
 if(anchorBtn){
  anchorBtn.setAttribute('aria-expanded','true');
  var pe=anchorBtn.closest('.sp-proj');if(pe)pe.classList.add('is-menu-open');
 }
 menuEl.hidden=true;menuEl.style.visibility='hidden';menuEl.style.display='block';
 var mw=menuEl.offsetWidth||172,mh=menuEl.offsetHeight||126;
 var r=anchorBtn?anchorBtn.getBoundingClientRect():{left:120,right:140,top:100,bottom:130};
 var left=Math.max(8,Math.min(r.right-mw,window.innerWidth-mw-8));
 var top=r.bottom+6;
 if(top+mh>window.innerHeight-8)top=Math.max(8,r.top-mh-6);
 menuEl.style.left=Math.round(left)+'px';
 menuEl.style.top=Math.round(top)+'px';
 menuEl.style.display='';menuEl.style.visibility='';
 menuEl.hidden=false;
 document.addEventListener('pointerdown',onDocPointer,true);
 document.addEventListener('keydown',onMenuKey,true);
 document.addEventListener('scroll',onAnyScroll,true);
 window.addEventListener('resize',onWinResize);
 setTimeout(function(){var first=menuEl.querySelector('.sp-pm-item');if(first&&menuState)try{first.focus()}catch(e){}},10);
}

/* ---------- 新建窗口（指定项目） ---------- */
function openProjInOrch(p,wid){
 var pid=String(p.id);
 var list=[];
 try{if(window.__task6&&typeof window.__task6.projects==='function')list=window.__task6.projects()||[]}catch(e){}
 if(!list.length){try{list=window.__orchProjects||[]}catch(e){}}
 var byId={},order=[];
 (Array.isArray(list)?list:[]).forEach(function(x){if(x&&x.id!=null){var k=String(x.id);if(!byId[k])order.push(k);byId[k]=x}});
 byId[pid]=p;if(order.indexOf(pid)<0)order.unshift(pid);
 window.__orchProjects=order.map(function(k){return byId[k]});
 try{if(window.hydrateProjectMeta)window.hydrateProjectMeta(p)}catch(e){}
 try{if(typeof window.setActiveNav==='function')window.setActiveNav('projects')}catch(e){}
 window.__orchOpen(p,{windowId:wid?String(wid):undefined});
}
function pickProjectWindowId(p){
 var ws=(typeof window.__orchEnsureProjectWindows==='function')?window.__orchEnsureProjectWindows(p):((p&&p.windows)||[]);
 ws=(ws||[]).filter(function(w){return w&&w.id!=null});
 var saved='';try{saved=localStorage.getItem('yanban-orch-active-room-'+p.id)||''}catch(e){}
 var hit=saved&&ws.filter(function(w){return String(w.id)===saved})[0];
 var mainW=ws.filter(function(w){return w.isMain})[0]||ws[0];
 return hit?hit.id:(mainW?mainW.id:null);
}
function createWindowInProject(p){
 if(!p||!window.__orchOpen||!window.__orchDebug||typeof window.__orchDebug.createWindow!=='function')return null;
 var wid=pickProjectWindowId(p);
 openProjInOrch(p,wid);
 var w=window.__orchDebug.createWindow();
 if(window.__refreshSideTree){try{window.__refreshSideTree()}catch(e){}}
 return w||null;
}

/* ---------- 打开文件夹 ---------- */
function copyText(s){
 try{if(navigator.clipboard&&navigator.clipboard.writeText)return navigator.clipboard.writeText(s).catch(function(){})}catch(e){}
}
function openProjectFilesPanel(p){
 var wid=pickProjectWindowId(p);
 var alreadyOn=!!document.querySelector('#projectsPage.orch-on')&&String(window.__orchDebug&&window.__orchDebug.state&&window.__orchDebug.state.projId)===String(p.id);
 if(!alreadyOn)openProjInOrch(p,wid);
 setTimeout(function(){
  var btn=document.getElementById('orchPathOpen')||document.getElementById('orchPathPill')||document.getElementById('orchToolFiles');
  if(btn)btn.click();
 },60);
}
async function openFolder(p){
 if(!p)return;
 var folders=readFolders(p),path=folders[0]||'';
 if(!path){toast('该项目还没有关联文件夹，可在「编辑项目」中添加');return}
 var last={pid:String(p.id),path:path,mode:'files'};
 if(isRealBackendNow()){
  try{
   var res=await fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'open_folder',id:p.id,path:path}),cache:'no-store'});
   var data=await res.json().catch(function(){return{}});
   if(res.ok&&data&&data.ok!==false&&!data.preview){
    last.mode='os';
    window.__projActions.lastOpenedFolder=last;
    toast('已打开文件夹：'+path);
    return;
   }
  }catch(e){}
 }
 window.__projActions.lastOpenedFolder=last;
 copyText(path);
 openProjectFilesPanel(p);
 toast(isRealBackendNow()?('已在文件面板打开目录，路径已复制'):('已在文件面板打开目录（演示环境不拉起系统窗口）'));
}

/* ---------- 编辑项目弹窗 ---------- */
var modalEl=null,editState=null;
function ensureModal(){
 if(modalEl&&modalEl.isConnected)return modalEl;
 modalEl=document.createElement('div');
 modalEl.className='pe-overlay';
 modalEl.id='projEditOverlay';
 modalEl.hidden=true;
 modalEl.innerHTML=
  '<div class="pe-card" role="dialog" aria-modal="true" aria-labelledby="peTitle">'+
   '<div class="pe-head"><h3 id="peTitle">编辑项目</h3><button type="button" class="pe-x" id="peClose" aria-label="关闭编辑项目弹窗"><svg width="17" height="17" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M6 6l12 12M18 6 6 18"/></svg></button></div>'+
   '<div class="pe-body">'+
    '<input type="text" class="pe-name" id="peName" maxlength="60" autocomplete="off" placeholder="输入项目名称" aria-label="项目名称">'+
    '<div class="pe-err" id="peErr" role="alert" hidden></div>'+
    '<div class="pe-f-label"><span>关联文件夹</span><span class="pe-info" title="项目产出、终端与文件默认保存在主目录（列表第一个文件夹）。可关联多个文件夹。" aria-label="关联文件夹说明">'+INFO_SVG+'</span></div>'+
    '<div class="pe-fbox">'+
     '<div class="pe-flist" id="peFlist"></div>'+
     '<div class="pe-fadd-wrap">'+
      '<button type="button" class="pe-fadd" id="peFaddBtn">'+PLUS_SVG+'<span>添加文件夹</span></button>'+
      '<div class="pe-fadd-row" id="peFaddRow" hidden>'+
       '<input type="text" class="pe-finput" id="peFolderInput" placeholder="输入或粘贴路径，如 D:/yanban" aria-label="新关联文件夹路径" spellcheck="false">'+
       '<button type="button" class="pe-mini-btn pe-browse" id="peBrowseBtn" title="打开系统目录选择框">选择目录</button>'+
       '<button type="button" class="pe-mini-btn pe-add-ok" id="peAddOkBtn">添加</button>'+
      '</div>'+
     '</div>'+
    '</div>'+
   '</div>'+
   '<div class="pe-foot"><button type="button" class="pe-act pe-cancel" id="peCancelBtn">取消</button><button type="button" class="pe-act pe-save" id="peSaveBtn">保存</button></div>'+
  '</div>';
 document.body.appendChild(modalEl);
 $('#peClose',modalEl).onclick=function(){closeEdit(true)};
 $('#peCancelBtn',modalEl).onclick=function(){closeEdit(true)};
 modalEl.addEventListener('click',function(e){if(e.target===modalEl)closeEdit(true)});
 $('#peFaddBtn',modalEl).onclick=function(){
  var row=$('#peFaddRow',modalEl),inp=$('#peFolderInput',modalEl);
  row.hidden=!row.hidden;
  if(!row.hidden)setTimeout(function(){inp.focus()},10);
 };
 $('#peFaddBtn',modalEl).addEventListener('keydown',function(e){if(e.key==='ArrowDown'){e.preventDefault();var r=$('#peFaddRow',modalEl);r.hidden=false;$('#peFolderInput',modalEl).focus()}});
 $('#peAddOkBtn',modalEl).onclick=function(){addFolderFromInput()};
 $('#peFolderInput',modalEl).addEventListener('keydown',function(e){if(e.key==='Enter'){e.preventDefault();e.stopPropagation();addFolderFromInput()}});
 $('#peBrowseBtn',modalEl).onclick=function(e){e.preventDefault();pickNativeFolder()};
 $('#peFlist',modalEl).addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest||!editState)return;
  var del=t.closest('.pe-f-del');
  if(del){
   var i=Number(del.getAttribute('data-i'));
   if(i>=0&&i<editState.folders.length){editState.folders.splice(i,1);renderFlist()}
   return;
  }
  var mk=t.closest('.pe-set-main');
  if(mk){
   var j=Number(mk.getAttribute('data-i'));
   if(j>0&&j<editState.folders.length){var it=editState.folders.splice(j,1)[0];editState.folders.unshift(it);renderFlist()}
  }
 });
 $('#peSaveBtn',modalEl).onclick=function(){saveEdit()};
 $('#peName',modalEl).addEventListener('keydown',function(e){if(e.key==='Enter'){e.preventDefault();saveEdit()}});
 return modalEl;
}
function showErr(msg){
 var el=$('#peErr',modalEl);
 if(!el)return;
 el.textContent=msg||'';
 el.hidden=!msg;
}
function renderFlist(){
 var list=$('#peFlist',modalEl);if(!list||!editState)return;
 list.innerHTML=editState.folders.map(function(fp,i){
  return '<div class="pe-fitem" data-i="'+i+'" title="'+esc(fp)+'">'+
   '<span class="pe-fico">'+FOLDER_SVG+'</span>'+
   '<span class="pe-ftext"><b>'+esc(baseName(fp))+'</b><code>'+esc(fp)+'</code></span>'+
   (i===0?'<span class="pe-main-tag">主目录</span>':'<button type="button" class="pe-set-main" data-i="'+i+'" title="设为主目录（项目默认读写路径）">设为主目录</button>')+
   '<button type="button" class="pe-f-del" data-i="'+i+'" aria-label="移除关联文件夹 '+esc(baseName(fp))+'" title="移除">×</button></div>';
 }).join('');
}
function addFolderFromInput(){
 if(!editState)return;
 var inp=$('#peFolderInput',modalEl),v=normPath(inp.value);
 if(!v){inp.focus();showErr('请输入文件夹路径');return}
 if(!/^[A-Za-z]:\//.test(v)&&v.indexOf('/')!==0&&!/^[A-Za-z]:$/.test(v)){
  // 允许纯目录名或相对路径，但给出温和提示而不是拦截
 }
 var lower=v.toLowerCase();
 for(var i=0;i<editState.folders.length;i++){if(editState.folders[i].toLowerCase()===lower){toast('该文件夹已在关联列表中');return}}
 editState.folders.push(v);
 inp.value='';
 showErr('');
 renderFlist();
 inp.focus();
 toast('已添加关联文件夹');
}
function pickNativeFolder(){
 if(!editState)return;
 var inp=document.createElement('input');
 inp.type='file';inp.webkitdirectory=true;inp.setAttribute('directory','');inp.style.display='none';
 document.body.appendChild(inp);
 var done=false;
 inp.addEventListener('change',function(){
  if(done)return;done=true;
  var files=Array.from(inp.files||[]);inp.remove();
  if(!files.length)return;
  var first=files[0],rel=first.webkitRelativePath||first.name||'';
  var folderName=(rel.split('/')[0]||first.name||'').trim();
  if(!folderName)return;
  var base=editState.folders[0]||'',cut=base.lastIndexOf('/'),parent=cut>0?base.slice(0,cut):'';
  var full=(/^[A-Za-z]:\//.test(parent)||parent.indexOf('/')===0)?parent+'/'+folderName:folderName;
  var row=$('#peFaddRow',modalEl);row.hidden=false;
  var fi=$('#peFolderInput',modalEl);fi.value=full;fi.focus();
  try{fi.select()}catch(e){}
  toast('已读所选文件夹名，请核对完整路径后点「添加」');
 });
 inp.addEventListener('cancel',function(){done=true;inp.remove()});
 inp.click();
}
function openEdit(p,trigger){
 if(!p)return;
 ensureModal();
 closeMenu(false);
 var folders=readFolders(p);
 if(!folders.length)folders=['D:/research/project-'+String(p.id||'main').slice(-6)];
 editState={pid:String(p.id),p:p,folders:folders.slice(),trigger:trigger||document.activeElement};
 $('#peName',modalEl).value=p.name||'';
 $('#peFaddRow',modalEl).hidden=true;
 $('#peFolderInput',modalEl).value='';
 $('#peSaveBtn',modalEl).disabled=false;$('#peSaveBtn',modalEl).textContent='保存';
 showErr('');
 renderFlist();
 modalEl.hidden=false;
 document.addEventListener('keydown',onModalKey,true);
 setTimeout(function(){
  var n=$('#peName',modalEl);
  if(n){try{n.focus({preventScroll:true})}catch(e){n.focus()}try{n.setSelectionRange(n.value.length,n.value.length)}catch(e){}}
 },20);
}
function closeEdit(restoreFocus){
 if(!modalEl||modalEl.hidden)return;
 modalEl.hidden=true;
 document.removeEventListener('keydown',onModalKey,true);
 var trg=editState?editState.trigger:null;
 editState=null;
 if(restoreFocus&&trg&&trg.isConnected){try{trg.focus()}catch(e){}}
}
function onModalKey(e){
 if(!editState||!modalEl||modalEl.hidden)return;
 if(e.key==='Escape'){e.preventDefault();e.stopImmediatePropagation();closeEdit(true);return}
 if(e.key!=='Tab')return;
 var items=Array.from(modalEl.querySelectorAll('button,input')).filter(function(el){return !el.disabled&&el.offsetParent!==null});
 if(!items.length)return;
 var i=items.indexOf(document.activeElement);
 if(e.shiftKey&&(i<=0)){e.preventDefault();items[items.length-1].focus()}
 else if(!e.shiftKey&&(i===items.length-1||i<0)){e.preventDefault();items[0].focus()}
}
function projectNameTaken(name,excludePid){
 var target=String(name).trim().toLowerCase();
 var rows=Array.from(document.querySelectorAll('.sp-proj'));
 for(var i=0;i<rows.length;i++){
  var pid=rows[i].getAttribute('data-proj-id');
  if(String(pid)===String(excludePid))continue;
  var nmEl=rows[i].querySelector('.sp-proj-name');
  if(nmEl&&nmEl.textContent.trim().toLowerCase()===target)return true;
 }
 return false;
}
function applyLocalProjectUpdate(p,name,root,desc,instr){
 var ts=Date.now();
 function patchObj(o){if(o&&String(o.id)===String(p.id)){o.name=name;o.rootPath=root;o.folderPath=root;o.root_path=root;o.updated_at_ms=ts;o.updatedAt=ts}}
 patchObj(p);
 try{if(Array.isArray(window.__orchProjects))window.__orchProjects.forEach(patchObj)}catch(e){}
 try{if(window.__task6&&typeof window.__task6.projects==='function'){var l=window.__task6.projects();if(Array.isArray(l))l.forEach(patchObj)}}catch(e){}
 try{if(Array.isArray(window.projects)){window.projects.forEach(patchObj);if(typeof window.saveProjects==='function')window.saveProjects()}}catch(e){}
 try{localStorage.setItem('yanban-proj-root-'+p.id,root)}catch(e){}
 try{
  var mk='yanban-proj-meta-'+p.id,prev={};
  try{prev=JSON.parse(localStorage.getItem(mk)||'{}')||{}}catch(e){}
  prev.rootPath=root;prev.updatedAt=ts;
  localStorage.setItem(mk,JSON.stringify(prev));
 }catch(e){}
 writeFolders(p.id,editState.folders.slice());
}
async function saveEdit(){
 if(!editState)return;
 var p=editState.p;
 var name=String($('#peName',modalEl).value||'').trim();
 if(!name){showErr('请输入项目名称');$('#peName',modalEl).focus();return}
 if(Array.from(name).length>60||/[\x00-\x1f]/.test(name)){showErr('项目名称需在 60 个字以内且不含控制字符');$('#peName',modalEl).focus();return}
 if(projectNameTaken(name,editState.pid)){showErr('已存在同名项目，请换一个名称');$('#peName',modalEl).focus();return}
 var folders=editState.folders.map(normPath).filter(Boolean);
 if(!folders.length){showErr('请至少保留一个关联文件夹');return}
 var root=folders[0];
 var btn=$('#peSaveBtn',modalEl);
 btn.disabled=true;btn.textContent='保存中…';
 showErr('');
 var body={action:'update',id:p.id,name:name,description:p.description||p.desc||'',instructions:p.instructions||'',rootPath:root,root_path:root,folderPath:root};
 try{
  var res=await fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body),cache:'no-store'});
  var data=await res.json().catch(function(){return{}});
  if(!res.ok||data.ok===false)throw new Error((data&&(data.error||data.message))||('保存失败 HTTP '+res.status));
  applyLocalProjectUpdate(p,name,root,body.description,body.instructions);
  var wid=null,needReopen=false;
  try{
   if(window.__orchDebug&&window.__orchDebug.state&&String(window.__orchDebug.state.projId)===String(p.id)&&document.querySelector('#projectsPage.orch-on')){
    var aw=window.__orchDebug.activeWindow();wid=aw?aw.id:null;needReopen=true;
   }
  }catch(e){}
  closeEdit(true);
  try{if(window.renderProjects)window.renderProjects()}catch(e){}
  if(needReopen&&window.__orchOpen){try{window.__orchOpen(p,{windowId:wid})}catch(e){}}
  try{if(window.__task6&&typeof window.__task6.refreshProjects==='function')Promise.resolve(window.__task6.refreshProjects()).catch(function(){})}catch(e){}
  if(window.__refreshSideTree){try{window.__refreshSideTree()}catch(e){}}
  try{window.dispatchEvent(new CustomEvent('yanban:proj-files-changed',{detail:{pid:p.id}}))}catch(e){}
  toast('已保存项目「'+name+'」');
 }catch(err){
  var msg=String(err&&err.message||err||'保存失败');
  if(/409|already exists|同名/i.test(msg))msg='已存在同名项目，请换一个名称';
  showErr(msg);
  btn.disabled=false;btn.textContent='保存';
 }
}

window.__projActions={
 openMenu:openMenu,closeMenu:closeMenu,togglePin:togglePin,isPinned:isPinned,pinnedIds:pinnedIds,
 createWindow:createWindowInProject,openFolder:openFolder,openEdit:openEdit,closeEdit:closeEdit,
 readFolders:readFolders,lastOpenedFolder:null
};
})();
