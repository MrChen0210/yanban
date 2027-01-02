/* 项目窗口与群聊：多窗口切换、群聊/普通对话隔离、草稿与产物归属、窗口设置与删除、Bot 团队管理。 */
(function(){
var orch={
 projId:null,members:true,split:false,splitPanel:null,lastSplitPanel:'diff',
 pendingList:[],diffHtml:null,diffLoaded:false,_draft:'',_drafts:{},_collapsedDirs:{},_roomMgr:null,_atIndex:0,modelEntries:[],
 _project:null,_atOpen:false,_atStart:0,_atEnd:0,_atQuery:'',_lastFocus:null,activeRoomId:'main',_renderedRoomId:null,_recOpen:false,_recByRoom:{},_cfgBotId:null
};
var ROLE_PROMPTS={
 '文献调研':'检索梳理文献，提炼研究进展与引用脉络',
 '科研绘图':'用 Origin 等工具绘制规范科研图表并配图注',
 '数据分析':'清洗与统计建模数据，做显著性检验并解读结果',
 '水文地球化学':'分析水化学指标、同位素组成与溶质运移机制',
 '实验设计':'设计对照实验、变量控制与采样分析流程',
 '代码开发':'编写调试代码，实现数据处理与自动化脚本',
 '论文写作':'起草与润色学术论文段落，规范表达与结构'
};
var SPLIT_TITLES={diff:'文件改动 Diff',term:'项目终端',files:'项目文件'};

function esc(t){return String(t==null?'':t).replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function uid(p){return p+'-'+Date.now().toString(36)+'-'+Math.random().toString(36).slice(2,7)}
function normSlashes(s){return String(s||'').trim().replace(/\\/g,'/').replace(/\/+$/,'')}
function hashShort(str){var h=0,s=String(str||'p');for(var i=0;i<s.length;i++)h=((h<<5)-h+s.charCodeAt(i))|0;return Math.abs(h).toString(36).slice(0,5).padStart(4,'0')}
function deepCopy(o){return JSON.parse(JSON.stringify(o||null))}
function proj(){return orch._project||((window.__orchProjects||[]).filter(function(p){return String(p.id)===String(orch.projId)})[0])}
function bots(p){if(!p.bots||!Array.isArray(p.bots))p.bots=[];return p.bots}
function isPreview(){return !!window.__YANBAN_PREVIEW_DEMO__}
function isRealBackend(){try{return new URLSearchParams(location.search).get('runtime')==='wails'&&!isPreview()}catch(e){return false}}
function backendPost(path,body){
 return fetch(path,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body||{}),cache:'no-store'}).then(function(r){
  return r.text().then(function(t){var d=null;try{d=t?JSON.parse(t):null}catch(e){}
   if(!r.ok)throw new Error((d&&(d.error||d.message))||('请求失败 '+r.status));return d;
  });
 });
}
function syncProjectPatch(pid,patch){
 if(!isRealBackend()||!pid||!patch)return Promise.resolve(null);
 var queues=orch._projSync||(orch._projSync={});
 var prev=queues[pid]||Promise.resolve();
 var body=Object.assign({action:'update',id:pid},patch);
 var next=prev.catch(function(){}).then(function(){return backendPost('/migration/projects',body)});
 queues[pid]=next.catch(function(e){try{console.warn('[yanban] 项目同步失败',e&&e.message||e)}catch(_){}});
 return queues[pid];
}
function normBotAgent(k){
 var s=String(k||'').toLowerCase();
 if(s===''||s==='auto')return '';
 if(s.indexOf('claude')!==-1)return 'claude';
 if(s.indexOf('codex')!==-1)return 'codex';
 if(s==='antigravity'||s==='agy'||s.indexOf('antigravity')!==-1)return 'antigravity';
 return 'builtin';
}
function botAgentOptionsHtml(cur){
 cur=cur||'';
 return [['','不限执行器（自动匹配模型）'],['builtin','研伴内置 Agent'],['claude','Claude Code'],['codex','Codex CLI'],['antigravity','Antigravity CLI']].map(function(o){return '<option value="'+o[0]+'"'+(o[0]===cur?' selected':'')+'>'+o[1]+'</option>'}).join('');
}
function modelsForBotAgent(agent){
 var all=realModelEntries(),a=agent||'';
 if(!a)return all;
 if(a==='builtin'){var bf=all.filter(function(e){return normBotAgent(e.providerKey)==='builtin'});return bf.length?bf:all}
 return all.filter(function(e){return normBotAgent(e.providerKey)===a});
}
function botModelOptionsFor(selChatId,agent){
 var entries=modelsForBotAgent(agent),found=false;
 var html='<option value="">默认自动分配模型</option>'+entries.map(function(en){
  var sel=en.chatId===selChatId?' selected':'';if(sel)found=true;
  return '<option value="'+esc(en.chatId)+'"'+sel+'>'+esc(en.label)+'</option>';
 }).join('');
 if(selChatId&&!found){html+='<option value="'+esc(selChatId)+'" selected>'+esc(shortModel(selChatId))+'（当前）</option>'}
 return html;
}
function botToneDotsHtml(cur,attr){
 cur=Number(cur)||0;
 var out='<span class="obs-tone-dots">';
 for(var i=0;i<6;i++)out+='<button type="button" class="obs-tone-dot'+(i===cur?' on':'')+'" data-tone="'+i+'" data-tone-attr="'+attr+'" aria-label="头像颜色 '+(i+1)+'" aria-pressed="'+(i===cur?'true':'false')+'"></button>';
 return out+'</span>';
}
function normalizeBotRecord(b){
 if(!b||typeof b!=='object')return b;
 if(['readonly','confirm','full'].indexOf(b.permission)<0)b.permission='confirm';
 b.workdir=typeof b.workdir==='string'?b.workdir:'';
 b.agent=b.agent?normBotAgent(b.agent):'';
 if(!b.id&&b.bot_id)b.id=String(b.bot_id);
 if(!b.modelName&&b.model)b.modelName=shortModel(b.model);
 if(!b.prompt&&b.soul)b.prompt=b.soul;
 if(!b.soul&&b.prompt)b.soul=b.prompt;
 b.skills=Array.isArray(b.skills)?b.skills.filter(function(x){return typeof x==='string'}).map(function(x){return x.trim()}).filter(Boolean).filter(function(x,i,a){return a.indexOf(x)===i}):[];
 b.expertId=typeof b.expertId==='string'?b.expertId:'';
 b.expertName=typeof b.expertName==='string'?b.expertName:'';
 b.expertPersona=typeof b.expertPersona==='string'?b.expertPersona:'';
 b.expertType=(b.expertType==='expert'||b.expertType==='team')&&b.expertId?b.expertType:'';
 if(b.expertType===''){b.expertId='';b.expertName='';b.expertPersona=''}
 if(b.expertType==='team')b.expertPersona='';
 return b;
}
function normalizeBotList(list){
 var out=[],seen={};
 (Array.isArray(list)?list:[]).forEach(function(b){
  if(!b||typeof b!=='object')return;
  normalizeBotRecord(b);
  if(!b.id)b.id=uid('bot');
  var id=String(b.id);
  if(seen[id]){var n=2,cand=id+'-'+n;while(seen[cand]){n++;cand=id+'-'+n}id=cand;b.id=id}
  seen[id]=true;out.push(b);
 });
 return out;
}
function botPayload(b){
 var out=Object.assign({},b);
 var id=String(b.id||b.bot_id||'');if(!id)id=uid('bot');
 out.id=id;out.bot_id=id;
 if(!out.modelName&&out.model)out.modelName=shortModel(out.model);
 if(!out.prompt&&out.soul)out.prompt=out.soul;
 if(!out.soul&&out.prompt)out.soul=out.prompt;
 return out;
}
function botsPayload(p){return bots(p).map(botPayload)}
function scheduleBotsSync(p){
 if(!isRealBackend()||!p||!p.id)return;
 var reg=orch._botsSync||(orch._botsSync={});
 var pid=p.id,ent=reg[pid]||(reg[pid]={timer:null,last:''});
 if(ent.timer)clearTimeout(ent.timer);
 ent.timer=setTimeout(function(){
  ent.timer=null;
  var payload=botsPayload(p),sig=JSON.stringify(payload);
  if(sig===ent.last)return;
  ent.last=sig;
  syncProjectPatch(pid,{bots:payload}).catch(function(){ent.last=''});
 },150);
}
function msgSyncState(pid){
 var reg=orch._msgSync||(orch._msgSync={});
 return reg[pid]||(reg[pid]={seen:{},chain:Promise.resolve()});
}
function pushUnsentMessages(p){
 if(!isRealBackend()||!p||!p.id)return;
 var st=msgSyncState(p.id);
 var arr=(p.groupMessages||[]).filter(function(m){return m&&!m._pending&&m.id&&!st.seen[String(m.id)]});
 if(!arr.length)return;
 var payload=arr.map(function(m){return Object.assign({},m)});
 st.chain=st.chain.catch(function(){}).then(function(){
  return backendPost('/migration/projects',{action:'messages_append',id:p.id,messages:payload}).then(function(){
   var cur=msgSyncState(p.id);
   payload.forEach(function(m){cur.seen[String(m.id)]=true});
  });
 }).catch(function(e){try{console.warn('[yanban] 消息同步失败',e&&e.message||e)}catch(_){}});
}
function syncMessagesFromBackend(p){
 if(!isRealBackend()||!p||!p.id)return Promise.resolve();
 var pid=p.id;
 return backendPost('/migration/projects',{action:'messages_list',id:pid}).then(function(res){
  var arr=Array.isArray(res)?res:(res&&Array.isArray(res.messages)?res.messages:[]);
  var st=msgSyncState(pid);
  arr.forEach(function(m){if(m&&m.id)st.seen[String(m.id)]=true});
  var cur=(Array.isArray(p.groupMessages)&&p.groupMessages.length?p.groupMessages:loadGroupMsgs(p)).slice();
  var byId={};
  cur.forEach(function(m){if(m&&m.id)byId[String(m.id)]=m});
  arr.forEach(function(m){if(m&&m.id)byId[String(m.id)]=Object.assign({},m)});
  var merged=Object.keys(byId).map(function(k){return byId[k]}).filter(function(m){return m&&!m._pending}).sort(function(a,b){return (a.ts||0)-(b.ts||0)});
  var ws=ensureProjectWindows(p),mainW=ws.filter(function(w){return w.isMain})[0]||ws[0],mainId=mainW?mainW.id:'main';
  var counts={},keep=new Array(merged.length);
  for(var i=merged.length-1;i>=0;i--){var m=merged[i],wid=String(m.windowId||m.roomId||mainId);m.windowId=wid;m.roomId=wid;counts[wid]=(counts[wid]||0)+1;if(counts[wid]<=200)keep[i]=true;}
  merged=merged.filter(function(_,idx){return keep[idx]});
  p.groupMessages=merged;
  var curP=proj();if(curP&&String(curP.id)===String(pid)&&curP!==p)curP.groupMessages=merged;
  try{localStorage.setItem('yanban-orch-msgs-'+pid,JSON.stringify(merged))}catch(e){}
  pushUnsentMessages(p);
  if(orch.projId===pid&&document.getElementById('projectsPage')&&document.getElementById('projectsPage').classList.contains('orch-on'))render({scrollBottom:false});
 }).catch(function(e){try{console.warn('[yanban] 消息读取失败',e&&e.message||e)}catch(_){}});
}
function save(){
 var p=proj();if(!p)return;
 try{localStorage.setItem('yanban-orch-bots-'+p.id,JSON.stringify(bots(p)))}catch(e){}
 saveWindows(p);
}
window.__orchSaveProjects=function(){try{save()}catch(e){}};
function loadBots(p){
 if(isRealBackend()&&Array.isArray(p.bots)&&p.bots.length){
  p.bots=normalizeBotList(p.bots);
  try{localStorage.setItem('yanban-orch-bots-'+p.id,JSON.stringify(p.bots))}catch(e){}
  return p.bots;
 }
 try{var raw=localStorage.getItem('yanban-orch-bots-'+p.id);if(raw!==null){var arr=JSON.parse(raw);p.bots=normalizeBotList(Array.isArray(arr)?arr:[]);if(isRealBackend()&&p.bots.length)scheduleBotsSync(p);return p.bots}}catch(e){}
 p.bots=normalizeBotList(Array.isArray(p.bots)?p.bots:[]);return p.bots;
}
function saveBots(p){
 if(!p)return;
 try{localStorage.setItem('yanban-orch-bots-'+p.id,JSON.stringify(bots(p)))}catch(e){}
 if(window.__refreshSideBots){try{window.__refreshSideBots()}catch(e){}}
 if(isRealBackend())scheduleBotsSync(p);
}
function saveWindows(p){
 if(!p)return;
 var list=(Array.isArray(p.windows)&&p.windows.length)?p.windows:ensureProjectWindows(p);
 p.windows=list;p.rooms=list;
 try{localStorage.setItem('yanban-proj-windows-'+p.id,JSON.stringify(list))}catch(e){}
 try{window.dispatchEvent(new CustomEvent('yanban:proj-files-changed',{detail:{pid:p.id}}))}catch(e){}
 if(isRealBackend()){
  var patch={windows:deepCopy(list),tombstones:deepCopy(loadTombstones(p.id))};
  if(Array.isArray(p.bots)&&p.bots.length)patch.bots=botsPayload(p);
  syncProjectPatch(p.id,patch);
 }
}
function saveRooms(p){saveWindows(p)}
function winStorageKey(pid){return 'yanban-proj-windows-'+pid}
function legacyRoomsKey(pid){return 'yanban-orch-rooms-'+pid}
function tombStorageKey(pid){return 'yanban-proj-window-tombstones-'+pid}
function activeWinStorageKey(pid){return 'yanban-orch-active-room-'+pid}
function draftKeyOf(pid,wid){return String(pid)+':'+String(wid)}
function loadTombstones(pid){
 try{var a=JSON.parse(localStorage.getItem(tombStorageKey(pid))||'[]');return Array.isArray(a)?a:[]}catch(e){return[]}
}
function saveTombstones(pid,list){
 var out=(Array.isArray(list)?list:[]).slice(-50);
 try{localStorage.setItem(tombStorageKey(pid),JSON.stringify(out))}catch(e){}
}
function adoptBackendTombstones(p){
 if(!p||!Array.isArray(p.tombstones)||!p.tombstones.length)return;
 var list=loadTombstones(p.id),seen={},changed=false;
 list.forEach(function(t){if(t&&t.id!=null)seen[String(t.id)]=true});
 p.tombstones.forEach(function(t){
  if(!t||t.id==null||seen[String(t.id)])return;
  seen[String(t.id)]=true;changed=true;
  list.push({id:String(t.id),name:String(t.name||''),deletedAt:Number(t.deletedAt)||Date.now()});
 });
 if(changed){list.sort(function(a,b){return (a.deletedAt||0)-(b.deletedAt||0)});saveTombstones(p.id,list)}
}
var WIN_CONNS=[
 {key:'github',name:'GitHub',desc:'仓库、议题与拉取请求',short:'GitHub'},
 {key:'txdoc',name:'腾讯文档',desc:'在线文档、表格与幻灯片',short:'腾讯文档'},
 {key:'qqmail',name:'QQ邮箱',desc:'邮件收发与搜索整理',short:'QQ邮箱'},
 {key:'cloudbase',name:'腾讯云 CloudBase',desc:'云函数、数据库与云存储',short:'CloudBase'},
 {key:'rea',name:'REA 逆向分析（MCP）',desc:'二进制逆向与静态分析',short:'REA'}
];
function normConnectors(v,id){
 var arr=Array.isArray(v)?v.map(String).filter(function(k){return WIN_CONNS.some(function(c){return c.key===k})}):null;
 if(!arr)return id==='w-yb-product'?['github']:[];
 return arr.filter(function(k,i,a){return a.indexOf(k)===i});
}
function winConnList(w){return w?normConnectors(w.connectors,w.id):[]}
function connMeta(key){for(var i=0;i<WIN_CONNS.length;i++)if(WIN_CONNS[i].key===key)return WIN_CONNS[i];return null}
function connIconSvg(key){
 var ic=null;try{if(typeof CONN_ICONS!=='undefined'&&CONN_ICONS)ic=CONN_ICONS[key]}catch(e){}
 if(!ic&&window.CONN_ICONS)ic=window.CONN_ICONS[key];
 return ic||'<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 2v6m6-6v6M7 8h10v4a5 5 0 0 1-10 0V8Zm5 9v5"/></svg>';
}
function connMinisInnerHtml(conns){
 var cs=(Array.isArray(conns)?conns:[]).filter(function(k){return !!connMeta(k)});
 var html=cs.slice(0,2).map(function(k){var m=connMeta(k);return '<button type="button" class="win-conn-mini" data-conn-key="'+esc(k)+'" title="'+esc(m.name)+'">'+connIconSvg(k)+'<span>'+esc(m.short)+'</span></button>'}).join('');
 if(cs.length>2)html+='<button type="button" class="win-conn-mini wcn-more" title="'+esc(cs.join('、'))+'">+'+(cs.length-2)+'</button>';
 return html;
}
function connStripHtmlFor(conns){
 var cs=(Array.isArray(conns)?conns:[]).filter(function(k){return connMeta(k)});
 if(!cs.length)return '';
 var names=cs.map(function(k){return connMeta(k).name});
 var label=names.length>2?(names[0]+'、'+names[1]+' 等 '+names.length+' 个'):(names.length===2?(names[0]+'、'+names[1]):names[0]);
 return '<button type="button" class="win-conn-strip" title="'+esc(names.join('、'))+'"><span class="wcs-ico">'+connIconSvg(cs[0])+'</span><span class="wcs-txt">共享连接器 '+esc(label)+'</span></button>';
}
function normalizeWindows(list,bIds,sourceKind){
 var seen={},out=[];
 (Array.isArray(list)?list:[]).forEach(function(raw){
  if(!raw||typeof raw!=='object')return;
  var id=String(raw.id==null?'':raw.id).trim();
  if(!id)id=uid('win');
  if(seen[id]){var n=2,cand=id+'-'+n;while(seen[cand]){n++;cand=id+'-'+n}id=cand}
  seen[id]=true;
  var name=String(raw.name==null?'':raw.name).trim()||('窗口 '+(out.length+1));
  var goal=String(raw.goal==null?'':raw.goal);
  var groupEnabled=sourceKind==='legacy'?(raw.groupEnabled!==false):(raw.groupEnabled===true);
  var botIds;
  if(Array.isArray(raw.botIds)){
   if(sourceKind==='legacy'&&!raw.botIds.length&&raw.explicitMembers!==true)botIds=bIds.slice();
   else botIds=raw.botIds.map(String).filter(function(x,idx,a){return bIds.indexOf(x)!==-1&&a.indexOf(x)===idx});
  }else botIds=bIds.slice();
  out.push({id:id,name:name,goal:goal,groupEnabled:groupEnabled,botIds:botIds,connectors:normConnectors(raw.connectors,id),createdAt:Number(raw.createdAt)||Date.now(),isMain:raw.isMain===true,explicitMembers:true});
 });
 if(!out.length){
  out.push({id:'main',name:'项目主窗口',goal:'',groupEnabled:false,botIds:bIds.slice(),connectors:[],createdAt:Date.now(),isMain:true,explicitMembers:true});
 }
 var mainIdx=-1;
 out.forEach(function(w,i){if(mainIdx<0&&w.isMain)mainIdx=i;w.isMain=false});
 if(mainIdx<0)mainIdx=0;
 out[mainIdx].isMain=true;
 return out;
}
function ensureProjectWindows(p){
 if(!p)return[{id:'main',name:'项目主窗口',goal:'',groupEnabled:false,botIds:[],connectors:[],createdAt:Date.now(),isMain:true}];
 var bIds=bots(p).map(function(b){return String(b.id)});
 if(isRealBackend()){
  adoptBackendTombstones(p);
  if(!p._winFromLocal&&Array.isArray(p.windows)&&p.windows.length){
   var blist=normalizeWindows(p.windows,bIds,'windows');
   p.windows=blist;p.rooms=blist;
   try{localStorage.setItem(winStorageKey(p.id),JSON.stringify(blist))}catch(e){}
   return blist;
  }
  var bLocal=null;
  try{var bRaw=localStorage.getItem(winStorageKey(p.id));if(bRaw!==null){var bA=JSON.parse(bRaw);if(Array.isArray(bA)&&bA.length)bLocal=bA}}catch(e){}
  if(bLocal){
   var bList=normalizeWindows(bLocal,bIds,'windows');
   p.windows=bList;p.rooms=bList;p._winFromLocal=true;
   try{localStorage.setItem(winStorageKey(p.id),JSON.stringify(bList))}catch(e){}
   if(!p._winMigrated){
    p._winMigrated=true;
    var mpatch={windows:deepCopy(bList),tombstones:deepCopy(loadTombstones(p.id))};
    if(Array.isArray(p.bots)&&p.bots.length)mpatch.bots=botsPayload(p);
    syncProjectPatch(p.id,mpatch);
   }
   return bList;
  }
 }
 var parsed=null;
 try{var raw=localStorage.getItem(winStorageKey(p.id));if(raw!==null){var a=JSON.parse(raw);if(Array.isArray(a)&&a.length)parsed=a}}catch(e){}
 if(parsed){
  var list=normalizeWindows(parsed,bIds,'windows');
  p.windows=list;p.rooms=list;
  return list;
 }
 var srcList=null,kind='windows';
 if(Array.isArray(p.windows)&&p.windows.length){srcList=p.windows;kind='windows'}
 else{
  var leg=null;
  try{var rawL=localStorage.getItem(legacyRoomsKey(p.id));if(rawL!==null){var al=JSON.parse(rawL);if(Array.isArray(al)&&al.length)leg=al}}catch(e){}
  if(!leg&&Array.isArray(p.rooms)&&p.rooms.length)leg=p.rooms;
  if(leg){srcList=leg;kind='legacy'}
 }
 var out=normalizeWindows(srcList,bIds,srcList?kind:'default');
 try{localStorage.setItem(winStorageKey(p.id),JSON.stringify(out))}catch(e){}
 p.windows=out;p.rooms=out;
 if(isRealBackend()){
  p._winFromLocal=true;
  if(!p._winMigrated){
   p._winMigrated=true;
   var m2={windows:deepCopy(out),tombstones:deepCopy(loadTombstones(p.id))};
   if(Array.isArray(p.bots)&&p.bots.length)m2.bots=botsPayload(p);
   syncProjectPatch(p.id,m2);
  }
 }
 return out;
}
function findWindow(p,wid){
 var ws=ensureProjectWindows(p);
 for(var i=0;i<ws.length;i++)if(String(ws[i].id)===String(wid))return ws[i];
 return null;
}
function applyWinArchiveFlags(p,ws){
 if(!p||!Array.isArray(ws))return ws;
 try{if(window.YanbanArchive&&window.YanbanArchive.applyFlagsToWindows)window.YanbanArchive.applyFlagsToWindows(p)}catch(e){}
 return ws;
}
function winHiddenByArchive(pid,w){
 if(!w)return true;
 try{if(window.YanbanArchive&&typeof window.YanbanArchive.isWindowArchived==='function')return !!window.YanbanArchive.isWindowArchived(pid,w.id)}catch(e){}
 return !!w.archived;
}
function activeWindow(p){
 var ws=ensureProjectWindows(p);if(!p||!ws.length)return null;
 var open=ws.filter(function(w){return w&&!winHiddenByArchive(p.id,w)});if(!open.length)open=ws;
 var cur=null;
 for(var i=0;i<open.length;i++)if(String(open[i].id)===String(orch.activeWindowId||orch.activeRoomId)){cur=open[i];break}
 if(!cur){for(var j=0;j<open.length;j++)if(open[j].isMain){cur=open[j];break}}
 if(!cur)cur=open[0];
 return cur;
}
function activeRoom(p){return activeWindow(p)}
function roomBots(p){
 if(!p)return[];
 var bs=bots(p),r=activeRoom(p),set={};
 (r.botIds||[]).forEach(function(id){set[String(id)]=true});
 return bs.filter(function(b){return set[String(b.id)]});
}
function projectRoot(p){
 if(!p)return'D:/research/project-0000';
 var rp=normSlashes(p.rootPath||'');
 if(!rp){try{rp=normSlashes(localStorage.getItem('yanban-proj-root-'+p.id)||'')}catch(e){}}
 if(!rp)rp=normSlashes(p.folderPath||p.root_path||'');
 if(!rp)rp='D:/research/project-'+hashShort(p.id||p.name);
 p.rootPath=rp;
 return rp;
}
function suggestGroupName(){
 var bs=bots(proj());
 if(!bs.length)return'新房间';
 var names=bs.slice(0,2).map(function(b){return b.name||b.role||'成员'});
 return names.join(' · ');
}
function normalizeMsgsForWindows(p){
 if(!p)return;
 var ws=ensureProjectWindows(p),mainW=(ws.filter(function(w){return w&&w.isMain})[0]||ws[0])||{id:'main'},mainId=mainW.id,valid={},tmap={};
 ws.forEach(function(w){valid[String(w.id)]=true});
 loadTombstones(p.id).forEach(function(t){if(t&&t.id!=null)tmap[String(t.id)]=true});
 var list=[];try{var a=JSON.parse(localStorage.getItem('yanban-orch-msgs-'+p.id)||'[]');if(Array.isArray(a))list=a.filter(function(m){return m&&!m._pending})}catch(e){}
 var changed=false;
 list.forEach(function(m){
  var wid=String(m.windowId||m.roomId||'');
  if(!wid||(!valid[wid]&&!tmap[wid])){m.windowId=mainId;m.roomId=mainId;changed=true}
  else{m.windowId=wid;m.roomId=wid}
 });
 p.groupMessages=list;
 if(changed){try{localStorage.setItem('yanban-orch-msgs-'+p.id,JSON.stringify(list))}catch(e){}}
}
function loadGroupMsgs(p){
 var list=[];try{var arr=JSON.parse(localStorage.getItem('yanban-orch-msgs-'+p.id)||'[]');if(Array.isArray(arr))list=arr.filter(function(m){return m&&!m._pending})}catch(e){}
 p.groupMessages=list;return list;
}
function saveGroupMsgs(p){
 if(!p)return;
 var ws=ensureProjectWindows(p),mainW=(ws.filter(function(w){return w&&w.isMain})[0]||ws[0]),mainId=mainW?mainW.id:'main';
 var arr=(p.groupMessages||[]).filter(function(m){return m&&!m._pending});
 var counts={},keep=new Array(arr.length);
 for(var i=arr.length-1;i>=0;i--){
  var m=arr[i],wid=String(m.windowId||m.roomId||mainId);
  m.windowId=wid;m.roomId=wid;
  counts[wid]=(counts[wid]||0)+1;
  if(counts[wid]<=200)keep[i]=true;
 }
 var clean=arr.filter(function(_,idx){return keep[idx]});
 p.groupMessages=clean;
 try{localStorage.setItem('yanban-orch-msgs-'+p.id,JSON.stringify(clean))}catch(e){}
 if(isRealBackend())pushUnsentMessages(p);
}
function realModels(){
 var list=[];if(typeof T3_PROVIDERS!=='undefined'){T3_PROVIDERS.forEach(function(p){if(!p.enabled||p.status!=='Available')return;(p.models||[]).forEach(function(m){var id=(typeof chatModelIdFor==='function')?chatModelIdFor(p.key,m.name,m.id):(m.chatId||m.id||m.name);if(id&&list.indexOf(id)===-1)list.push(id)})})}return list;
}
function realModelEntries(){
 var out=[],seen={};
 if(typeof T3_PROVIDERS!=='undefined')T3_PROVIDERS.forEach(function(p){
  if(!p.enabled||p.status!=='Available')return;
  (p.models||[]).forEach(function(m){
   var chatId=(typeof chatModelIdFor==='function')?chatModelIdFor(p.key,m.name,m.id):(m.chatId||m.id||m.name);
   if(!chatId||seen[chatId])return;seen[chatId]=true;
   out.push({chatId:chatId,providerKey:p.key,modelName:m.name,label:(p.name||p.key)+' · '+m.name});
  });
 });
 return out;
}
function shortModel(m){var s=String(m||'').split(':');return s[s.length-1]||s[0]||''}
function statusDot(s){return 'orch-dot '+esc(s||'idle')}
function timeText(ts){var d=new Date(ts||Date.now());return String(d.getHours()).padStart(2,'0')+':'+String(d.getMinutes()).padStart(2,'0')}
function avatarHtml(name,tone,extra){return '<span class="orch-avatar'+(extra||'')+'" data-tone="'+(Number(tone)%6||0)+'">'+esc(String(name||'助').slice(0,1))+'</span>'}
function matchMentionBots(text,bs){
 var sorted=(bs||[]).filter(function(b){return b&&b.name}).slice().sort(function(a,b){return String(b.name).length-String(a.name).length});
 var masked=String(text||''),out=[];
 sorted.forEach(function(b){var token='@'+b.name;if(masked.indexOf(token)!==-1){out.push(b);masked=masked.split(token).join(new Array(token.length+1).join(' '))}});
 return out;
}
function highlightUserText(escapedText,bs){
 var sorted=(bs||[]).filter(function(b){return b&&b.name}).slice().sort(function(a,b){return String(b.name).length-String(a.name).length});
 var html=escapedText;sorted.forEach(function(b){var tok=esc('@'+b.name);if(html.indexOf(tok)!==-1)html=html.split(tok).join('<span class="orch-g-at">'+tok+'</span>')});
 return html;
}

window.__orchOpen=function(p,opts){
 if(!p)return;
 if(window.hydrateProjectMeta){try{window.hydrateProjectMeta(p)}catch(e){}}
 var prevId=orch.projId;
 orch._project=p;orch.projId=p.id;orch.activeWindowId=null;
 loadBots(p);ensureProjectWindows(p);normalizeMsgsForWindows(p);
 if(isRealBackend()){try{syncMessagesFromBackend(p)}catch(e){}}
 if(prevId!==p.id){/* keep per-project draft keys isolated */}
 orch.members=true;orch.split=false;orch.splitPanel=null;orch.lastSplitPanel='diff';orch.pendingList=[];orch._draft='';orch._renderedRoomId=null;orch.diffLoaded=false;orch.diffHtml=null;
 var ws=ensureProjectWindows(p),pick=null;
 if(opts&&opts.windowId)pick=findWindow(p,opts.windowId);
 if(!pick){try{var saved=localStorage.getItem(activeWinStorageKey(p.id));if(saved)pick=findWindow(p,saved)}catch(e){}}
 if(!pick){for(var i=0;i<ws.length;i++)if(ws[i].isMain){pick=ws[i];break}}
 if(!pick)pick=ws[0];
 orch.activeRoomId=orch.activeWindowId=pick.id;
 try{localStorage.setItem(activeWinStorageKey(p.id),String(pick.id))}catch(e){}
 window.__orchProjects=(window.__orchProjects&&window.__orchProjects.length)?window.__orchProjects:[p];
 window.__orchSaveProjects=function(){try{save()}catch(e){}};
 closeAtPop();closeRecPop();closeBotModal(true);closeBotSettings(true);closeRoomMgr(true);closeWinConfirm(true);closeWinConn(true);closeBotTeam(true);
 if(window.YanbanBotHub)window.YanbanBotHub.hide();
 var pb=document.getElementById('projBody'),ov=document.getElementById('orchView'),page=document.getElementById('projectsPage');
 try{if(typeof showView==='function')showView('projects')}catch(e){page&&page.classList.add('on')}
 try{if(typeof setActiveNav==='function')setActiveNav('projects')}catch(e){}
 if(page){page.classList.add('on','orch-on')}
 if(pb)pb.style.display='none';if(ov)ov.style.display='block';
 render({scrollBottom:true});
 if(window.__refreshSideBots){try{window.__refreshSideBots()}catch(e){}}
};
function close(){
 closeAtPop();closeRecPop();orch.pendingList=[];closeBotModal(true);closeBotSettings(true);closeRoomMgr(true);closeWinConfirm(true);closeWinConn(true);closeBotTeam(true);
 var ov=document.getElementById('orchView'),pb=document.getElementById('projBody'),page=document.getElementById('projectsPage');
 if(ov)ov.style.display='none';if(pb)pb.style.display='';if(page)page.classList.remove('orch-on');
 if(window.__orchRenderProjects){try{window.__orchRenderProjects()}catch(e){}}
 else if(typeof window.openProjects==='function'){window.openProjects().catch(function(){})}
 if(window.__refreshSideBots){try{window.__refreshSideBots()}catch(e){}}
}

function matchInputAt(input){
 var pos=input.selectionStart==null?input.value.length:input.selectionStart,before=input.value.slice(0,pos),at=before.lastIndexOf('@');
 if(at<0)return null;var token=before.slice(at+1);
 if(/\s/.test(token)||token.length>20)return null;
 if(at>0&&/[\w@]/.test(before.charAt(at-1)))return null;
 return{start:at,end:pos,query:token};
}
function atCandidates(){
 var q=(orch._atQuery||'').toLowerCase(),bs=roomBots(proj());
 return bs.filter(function(b){return !q||String(b.name).toLowerCase().indexOf(q)!==-1||String(b.role||'').toLowerCase().indexOf(q)!==-1});
}
var AT_CHECK_SVG='<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 6 9 17l-5-5"/></svg>';
function renderAtPop(){
 var el=document.getElementById('orchView');if(!el)return;var pop=el.querySelector('.orch-at-pop');if(!pop)return;
 if(!orch._atOpen){pop.hidden=true;return}
 var p=proj(),list=atCandidates(),ids=p?effectiveRecIds(p):[],oldList=pop.querySelector('.orch-at-list'),prevTop=oldList?oldList.scrollTop:0;
 if(orch._atIndex>=list.length)orch._atIndex=Math.max(0,list.length-1);
 pop.hidden=false;
 var rows=list.length?list.map(function(b,i){
  var on=ids.indexOf(String(b.id))!==-1;
  return '<div class="orch-at-item orch-at-check'+(i===orch._atIndex?' active':'')+(on?' is-checked':'')+'" role="checkbox" aria-checked="'+(on?'true':'false')+'" data-at-idx="'+i+'" data-at-bot="'+esc(b.id)+'">'+
   '<span class="orch-at-box">'+(on?AT_CHECK_SVG:'')+'</span>'+avatarHtml(b.name,i)+
   '<span class="orch-at-meta"><b class="orch-at-name">'+esc(b.name)+'</b><small class="orch-at-role">'+esc(b.role||'')+'</small></span></div>';
 }).join(''):'<div class="orch-dim" style="padding:10px">没有匹配的 Bot</div>';
 pop.innerHTML='<div class="orch-at-head"><b>选择接收 Bot</b><span>可多选，选完点「完成」</span></div><div class="orch-at-list">'+rows+'</div>'+
  '<div class="orch-at-foot"><span data-at-count>已选 '+(p?ids.length:0)+' 位</span><button type="button" class="orch-btn-primary orch-at-done" id="orchAtDone">完成</button></div>';
 var nl=pop.querySelector('.orch-at-list');if(nl)nl.scrollTop=prevTop;
}
function openAtPop(start,end,query){
 var p=proj(),aw=p&&activeWindow(p);if(aw&&!aw.groupEnabled)return;
 orch._atOpen=true;orch._atStart=start;orch._atEnd=end;orch._atQuery=query||'';orch._atIndex=0;renderAtPop();
}
function closeAtPop(){orch._atOpen=false;renderAtPop()}
function syncAtPopSelection(){
 var el=document.getElementById('orchView');if(!el)return;var pop=el.querySelector('.orch-at-pop');if(!pop||!orch._atOpen)return;
 var p=proj(),ids=p?effectiveRecIds(p):[];
 pop.querySelectorAll('.orch-at-item[data-at-bot]').forEach(function(row){
  var on=ids.indexOf(String(row.getAttribute('data-at-bot')))!==-1;
  row.classList.toggle('is-checked',on);row.setAttribute('aria-checked',on?'true':'false');
  var box=row.querySelector('.orch-at-box');if(box)box.innerHTML=on?AT_CHECK_SVG:'';
 });
 var cnt=pop.querySelector('[data-at-count]');if(cnt)cnt.textContent='已选 '+ids.length+' 位';
}
function toggleAtCandidate(idx){
 var p=proj();if(!p)return;
 var list=atCandidates(),b=list[idx==null?orch._atIndex:idx];if(!b)return;
 var ids=effectiveRecIds(p).slice(),bid=String(b.id),pos=ids.indexOf(bid);
 if(pos>=0)ids.splice(pos,1);else ids.push(bid);
 setEffectiveRecIds(p,ids);syncAtPopSelection();updateHint();
}
function finishAtPop(){
 var input=document.getElementById('orchInput');
 if(input){
  var from=orch._atStart,to=orch._atEnd,len=1+String(orch._atQuery||'').length;
  if(from>=0&&to-from===len&&input.value.slice(from,to).charAt(0)==='@'&&!/\s/.test(input.value.slice(from+1,to))){
   input.setRangeText('',from,to,'end');
  }
  orch._draft=input.value;orch._drafts[draftKeyOf(orch.projId,orch.activeRoomId)]=input.value;
 }
 closeAtPop();
 if(input){try{input.focus({preventScroll:true})}catch(e){input.focus()}}
 updateHint();
}
function insertMention(name){
 var b=roomBots(proj()).filter(function(x){return x.name===name})[0];if(b)addRecipientBot(b.id,true);
}

/* ---------- 「发给谁」接收对象与模型/档位同步 ---------- */
function recMapFor(p){
 if(orch._recProjId===p.id)return orch._recByRoom;
 var m={};
 try{var raw=localStorage.getItem('yanban-orch-rec-'+p.id);if(raw)m=JSON.parse(raw)||{}}catch(e){}
 orch._recByRoom=m;orch._recProjId=p.id;return m;
}
function saveRecMap(p){try{localStorage.setItem('yanban-orch-rec-'+p.id,JSON.stringify(orch._recByRoom))}catch(e){}}
function effectiveRecIds(p){
 var rbs=roomBots(p),allIds=rbs.map(function(b){return String(b.id)}),map=recMapFor(p),key=String(activeRoom(p).id),cur=map[key];
 if(cur==null||cur==='ALL')return allIds;
 return (Array.isArray(cur)?cur:[]).map(String).filter(function(id){return allIds.indexOf(id)!==-1});
}
function setEffectiveRecIds(p,ids){
 var rbs=roomBots(p),map=recMapFor(p),key=String(activeRoom(p).id);
 map[key]=(rbs.length>0&&ids.length===rbs.length)?'ALL':ids.slice();saveRecMap(p);
}
function addRecipientBot(botId,singleOnly){
 var p=proj();if(!p)return;
 var rbs=roomBots(p),cur=effectiveRecIds(p),id=String(botId);
 if(singleOnly)cur=[id];else if(cur.indexOf(id)===-1)cur.push(id);
 setEffectiveRecIds(p,cur);if(orch._recOpen)syncRecPopSelection();updateHint();
}
// Remember the actual bound member, never a display name or roster position.
var leadKey='yanban-default-lead', leadBusy=new Set(), leadRoster=[], leadRead=null;
function leadPref(key){try{return JSON.parse(localStorage.getItem(key))||null}catch(e){return null}}
function saveLead(key,value){
 try{if(value)localStorage.setItem(key,JSON.stringify(value));else localStorage.removeItem(key);return true}
 catch(e){toast('无法保存协调助理设置');return false}
}
function memberPref(m){return {id:m.id,name:m.name}}
function projectLeadKey(p){return 'yanban-project-lead-'+p.id}
function selectedLead(p){return leadPref(projectLeadKey(p))||leadPref(leadKey)}
function usableLead(m){return m&&!m.paused&&!m.stopped&&m.online!==false&&m.connected!==false}
async function fetchLeads(){
 var state=await window.invokeAsst('collaboration_state');
 if(!state||!Array.isArray(state.memberProfiles))throw Error('无法核实协作成员');
 var list=state.memberProfiles.filter(function(m){return m&&m.state==='bound'&&m.name&&typeof m.id==='string'&&m.id.trim()&&!/^@|^(all|所有人|全体|owner|主人|desktop-owner)$/i.test(m.id.trim())}).map(function(m){return Object.assign({},m,{stopped:state.stopped||m.stopped})});
 if(!leadPref(leadKey)){
  var muse=list.filter(function(m){return m.icon_key==='muse'||m.id==='muse'});
  if(!muse.length)muse=list.filter(function(m){return /^muse$/i.test(m.name.trim())});
  if(muse.length===1)saveLead(leadKey,memberPref(muse[0]));
 }
 leadRoster=list;return list;
}
function readLeads(){
 if(!leadRead)leadRead=fetchLeads().finally(function(){leadRead=null});
 return leadRead;
}
function fillLead(sel,p,list){
 var own=leadPref(p?projectLeadKey(p):leadKey),def=leadPref(leadKey);
 function name(m){
  if(!m)return '未设置';
  var live=list.find(function(x){return x.id===m.id});
  return (live||m).name+(usableLead(live)?'':'（不可用）');
 }
 sel.replaceChildren();
 if(p){sel.add(new Option('跟随默认 · '+name(def),''));sel.add(new Option('直接派发给 Bot','direct'))}
 else if(!own){sel.add(new Option(list.length?'请选择协调助理':'暂无已连接助理',''));sel.options[0].disabled=true}
 if(own&&own.id&&!list.some(function(m){return m.id===own.id}))sel.add(new Option(name(own),'id:'+own.id));
 list.forEach(function(m){var opt=new Option(name(m),'id:'+m.id);opt.disabled=!usableLead(m);sel.add(opt)});
 sel.value=own?(own.direct?'direct':'id:'+own.id):'';
 sel.disabled=!p&&!list.length;
}
function bindProjectLead(p){
 var sel=document.getElementById('orchLead');
 fillLead(sel,p,leadRoster);
 sel.onchange=function(){
  var m=leadRoster.find(function(x){return 'id:'+x.id===sel.value});
  saveLead(projectLeadKey(p),m?memberPref(m):(sel.value==='direct'?{direct:true}:null));
  fillLead(sel,p,leadRoster);updateHint();
 };
 readLeads().catch(function(){return []}).then(function(list){if(sel.isConnected){fillLead(sel,p,list);updateHint()}});
}
window.initDefaultLead=function(root,copyText){
 var sel=root.querySelector('#asstDefaultLead'),copy=root.querySelector('#asstCopyRules');if(!sel)return;
 function sync(list){
  if(!sel.isConnected)return;
  fillLead(sel,null,list);
  var m=list.find(function(x){return 'id:'+x.id===sel.value});
  copy.disabled=!usableLead(m);
  copy.onclick=function(){
   if(!m||leadPref(leadKey)?.id!==m.id)return;
   var rules=['研伴默认协调助理为 '+JSON.stringify(memberPref(m))+'。',
    '仅当主人明确要求研伴处理工作任务时，先用 collab_status 核对可用成员。普通私聊不转发。',
    '由接单助理用 collab_message_send 将必要任务摘要和唯一任务标识同步到助理协作，用 mentions 指定其他所有可用助理。先用 collab_message_list 查历史，重试沿用同一 operation_id，已同步的任务不再转发或重复执行。',
    '只有一位可用助理时由其独立处理并汇报。多人时共同讨论，其他助理只提建议，由默认协调助理统一分配和汇报，遵守主人指定的 Bot 范围。',
    '先用 list_actions 核实可用操作与权限。多人时协调助理不可用、缺权限或需审批时暂停并说明，未经确认不得声称已执行。'].join('\n');
   copyText(rules,'协作规则已复制，请发给各接入助理','复制失败，请重试');
  };
  sel.onchange=function(){
   var next=list.find(function(x){return 'id:'+x.id===sel.value});
   if(usableLead(next)&&saveLead(leadKey,memberPref(next)))toast('已更新本机默认，请重新同步协作规则');
   sync(list);
   var ps=document.getElementById('orchLead');if(ps&&proj()){fillLead(ps,proj(),list);updateHint()}
  };
 }
 readLeads().then(sync,function(){sel.options[0].text='读取失败，请重新打开设置'});
};
function recipientSummary(){
 var p=proj(),rbs=roomBots(p),ids=effectiveRecIds(p);
 var chosen=rbs.filter(function(b){return ids.indexOf(String(b.id))!==-1});
 if(!rbs.length)return{label:'协调者总控',hint:'本窗口暂无 Bot：消息将由协调者总控响应，或点上方「窗口设置」添加成员',ids:[]};
 if(ids.length===rbs.length)return{label:'本窗口全部 '+rbs.length+' 位 Bot',hint:'默认发给本窗口全部 '+rbs.length+' 位 Bot；点「发给」可只发给指定成员',ids:ids};
 if(!chosen.length)return{label:'未选择成员',hint:'还没选接收对象：点上方「发给」勾选至少 1 位 Bot',ids:[]};
 var names=chosen.map(function(b){return b.name}),short=names.slice(0,3).join('、')+(names.length>3?' 等 '+names.length+' 位':'');
 return{label:names.slice(0,2).join('、')+(names.length>2?' 等 '+names.length+' 位':''),hint:'本次只发给 '+chosen.length+' 位：'+short,ids:ids};
}
function updateHint(){
 var el=document.getElementById('orchView');if(!el)return;
 var p=proj(),aw=p&&activeWindow(p);
 var hint=el.querySelector('.orch-g-hint'),lab=document.getElementById('orchRecLabel');
 if(aw&&!aw.groupEnabled){if(hint)hint.textContent='普通对话 · Enter 发送';return}
 var sum=recipientSummary(),lead=selectedLead(p),direct=lead&&lead.direct,busy=leadBusy.has(draftKeyOf(p.id,aw.id));
 var send=document.getElementById('orchSend'),sel=document.getElementById('orchLead'),input=document.getElementById('orchInput');
 if(send){send.disabled=busy;send.setAttribute('aria-label',direct?'直接派发':'确认分配请求')}
 if(sel)sel.disabled=busy;
 if(lab)lab.previousElementSibling.textContent=direct?'发给：':'可分配：';
 if(!direct){
  if(!sum.ids.length)sum.label='未选择 Bot';
  sum.hint=!lead?'请选择主助理或直接派发':(!sum.ids.length?'请先选择可分配的 Bot':'仅向主助理发送请求 · 在共享助理协作窗口查看进展');
 }
 if(input)input.placeholder=direct?'输入任务，选择接收的 Bot':'输入任务，确认后发送至共享助理协作窗口';
 if(hint)hint.textContent=busy?'正在核对分配请求…':sum.hint;
 if(lab){lab.textContent=sum.label;lab.parentNode.classList.toggle('is-custom',sum.ids.length!==roomBots(proj()).length)}
}
function renderRecPop(){
 var el=document.getElementById('orchView'),pop=document.getElementById('orchRecPop'),btn=document.getElementById('orchRecBtn');
 if(!el||!pop)return;
 if(btn)btn.setAttribute('aria-expanded',orch._recOpen?'true':'false');
 if(!orch._recOpen){pop.hidden=true;return}
 var p=proj(),rbs=roomBots(p),ids=effectiveRecIds(p),allOn=rbs.length>0&&ids.length===rbs.length;
 var rows=rbs.map(function(b,i){
  var on=ids.indexOf(String(b.id))!==-1;
  return '<div class="orch-rec-row'+(on?' on':'')+'" data-rec-row="'+esc(b.id)+'" role="checkbox" aria-checked="'+(on?'true':'false')+'" tabindex="0">'+
   '<span class="orch-rec-box">'+(on?'<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 6 9 17l-5-5"/></svg>':'')+'</span>'+
   avatarHtml(b.name,i)+
   '<span class="orch-rec-meta"><b>'+esc(b.name)+'</b><small>'+esc(b.role||'助理')+'</small></span>'+
   '<div class="orch-rec-ctrls" data-rec-ctrls="1">'+
    '<select class="orch-mini-sel orch-mini-model" data-bot-model-sel="'+esc(b.id)+'" title="绑定模型（与成员卡、Bot 设置同步）">'+botModelOptions(b.model||'')+'</select>'+
    '<span class="orch-eff-slot" data-bot-effort-slot="'+esc(b.id)+'">'+botEffortSelectHtml(b)+'</span>'+
   '</div></div>';
 }).join('');
 var oldList=pop.querySelector('.orch-rec-list'),keepTop=oldList?oldList.scrollTop:(orch._recScrollTop||0),ae=document.activeElement,keepRow=ae&&pop.contains(ae)?ae.getAttribute('data-rec-row'):null;
 pop.innerHTML='<div class="orch-rec-pop-head"><div><b>选择 Bot</b><span>勾选本次任务范围，可调整模型和档位</span></div><div class="orch-rec-pop-acts"><button type="button" data-rec-all="1">全选</button><button type="button" data-rec-none="1">清空</button></div></div>'+
  '<div class="orch-rec-list">'+rows+'</div>'+
  '<div class="orch-rec-pop-foot"><label class="orch-rec-master" data-rec-master="1"><input type="checkbox"'+(allOn?' checked':'')+' data-rec-all-input="1"> 选择本窗口全部 '+rbs.length+' 位成员</label><button type="button" class="orch-btn-primary orch-rec-done" id="orchRecDone">完成</button></div>';
 pop.hidden=false;
 var nl=pop.querySelector('.orch-rec-list');if(nl){nl.scrollTop=keepTop;orch._recScrollTop=nl.scrollTop;nl.addEventListener('scroll',function(){orch._recScrollTop=nl.scrollTop},{passive:true})}
 if(keepRow){var kr=pop.querySelector('[data-rec-row="'+CSS.escape(keepRow)+'"]');if(kr){try{kr.focus({preventScroll:true})}catch(e){}}}
}
function syncRecPopSelection(){
 var pop=document.getElementById('orchRecPop');if(!pop||!orch._recOpen)return;
 var p=proj();if(!p)return;
 var rbs=roomBots(p),ids=effectiveRecIds(p),allOn=rbs.length>0&&ids.length===rbs.length;
 var checkSvg='<svg width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round"><path d="M20 6 9 17l-5-5"/></svg>';
 pop.querySelectorAll('.orch-rec-row[data-rec-row]').forEach(function(row){
  var on=ids.indexOf(String(row.getAttribute('data-rec-row')))!==-1;
  row.classList.toggle('on',on);row.setAttribute('aria-checked',on?'true':'false');
  var box=row.querySelector('.orch-rec-box');if(box)box.innerHTML=on?checkSvg:'';
 });
 var master=pop.querySelector('input[data-rec-all-input]');if(master)master.checked=allOn;
 var btn=document.getElementById('orchRecBtn');if(btn)btn.setAttribute('aria-expanded','true');
}
function closeRecPop(){if(!orch._recOpen)return;orch._recOpen=false;renderRecPop()}
function toggleRecPop(){if(!orch._recOpen)orch._recScrollTop=0;orch._recOpen=!orch._recOpen;renderRecPop();updateHint()}

/* ---------- 模型 / 思考档位 统一读写（三处同步） ---------- */
function botModelOptions(selChatId){
 var entries=realModelEntries(),found=false;
 var html='<option value="">默认自动分配模型</option>'+entries.map(function(en){
  var sel=en.chatId===selChatId?' selected':'';if(sel)found=true;
  return '<option value="'+esc(en.chatId)+'"'+sel+'>'+esc(en.label)+'</option>';
 }).join('');
 if(selChatId&&!found){html+='<option value="'+esc(selChatId)+'" selected>'+esc(shortModel(selChatId))+'（自定义）</option>'}
 return html;
}
function entryForChatId(chatId){
 if(!chatId)return null;
 return realModelEntries().filter(function(en){return en.chatId===chatId})[0]||null;
}
function botLevels(b){
 var en=entryForChatId(b.model),pk=b.providerKey||(en&&en.providerKey)||'',mn=b.modelName||(en&&en.modelName)||shortModel(b.model||'');
 try{if(pk&&mn&&typeof modelEfforts==='function')return modelEfforts(pk,mn)||[]}catch(e){}
 return[];
}
function effortOptionsInnerHtml(b){
 var levels=botLevels(b);if(!levels.length)return '';
 var cur=String(b.effort||'').toLowerCase();
 var defLv=levels.filter(function(lv){return lv.default})[0]||levels[0];
 var selId=cur||String(defLv.id||defLv.value||'').toLowerCase();
 return levels.map(function(lv){var id=String(lv.id||lv.value||'').toLowerCase();var sel=(id===selId)?' selected':'';return '<option value="'+esc(id)+'"'+sel+'>'+esc(lv.zh||lv.id||id)+'</option>'}).join('');
}
function botEffortSelectHtml(b,attrName){
 var inner=effortOptionsInnerHtml(b);if(!inner)return '';
 return '<select class="orch-mini-sel orch-mini-eff" '+(attrName||('data-bot-effort-sel="'+esc(b.id)+'"'))+' title="思考档位（立即同步）">'+inner+'</select>';
}
function refreshObsEffortWrap(b){
 var slot=document.getElementById('obsEffortWrap');if(!slot)return;
 var inner=effortOptionsInnerHtml(b);
 slot.innerHTML='<label class="orch-f-label" for="obsEffort">思考档位</label>'+
  (inner?'<select id="obsEffort" class="orch-f-input orch-f-select">'+inner+'</select>':'<div class="orch-dim" style="font-size:12.5px;padding:8px 0">当前模型不支持调整思考档位</div>');
}
function applyBotModel(botId,chatId){
 var p=proj();if(!p)return;var b=bots(p).filter(function(x){return String(x.id)===String(botId)})[0];if(!b)return;
 var en=entryForChatId(chatId);
 b.model=chatId||'';b.providerKey=en?en.providerKey:'';b.modelName=en?en.modelName:(chatId?shortModel(chatId):'');
 var levels=botLevels(b);
 if(!levels.length)b.effort='';
 else{var has=levels.some(function(lv){return String(lv.id||lv.value).toLowerCase()===String(b.effort||'').toLowerCase()});if(!has){var def=levels.filter(function(lv){return lv.default})[0]||levels[levels.length-1];b.effort=String(def.id||def.value||'').toLowerCase()}}
 saveBots(p);refreshBotCfgUI(b.id);
 toast('已切换「'+b.name+'」模型：'+(b.modelName||'自动分配')+'（立即生效并同步到 Bot 设置）');
}
function applyBotEffort(botId,val){
 var p=proj();if(!p)return;var b=bots(p).filter(function(x){return String(x.id)===String(botId)})[0];if(!b)return;
 b.effort=String(val||'').toLowerCase();saveBots(p);refreshBotCfgUI(b.id);
 toast('已更新「'+b.name+'」思考档位：'+b.effort);
}
function refreshBotCfgUI(botId){
 var p=proj();if(!p)return;var b=bots(p).filter(function(x){return String(x.id)===String(botId)})[0];if(!b)return;
 var sub=(b.role||'助理');
 document.querySelectorAll('[data-sub-for="'+CSS.escape(String(botId))+'"]').forEach(function(n){n.textContent=sub});
 document.querySelectorAll('select[data-bot-model-sel]').forEach(function(s){
  if(String(s.getAttribute('data-bot-model-sel'))===String(botId)){if(document.activeElement!==s)s.value=b.model||''}
 });
 document.querySelectorAll('[data-bot-effort-slot]').forEach(function(slot){
  if(String(slot.getAttribute('data-bot-effort-slot'))===String(botId))slot.innerHTML=botEffortSelectHtml(b);
 });
 if(orch._cfgBotId===String(botId)){
  var obsM=document.getElementById('obsModel');if(obsM)obsM.value=b.model||'';
  var obsE=document.getElementById('obsEffort');
  if(obsE)obsE.innerHTML=effortOptionsInnerHtml(b);
  else refreshObsEffortWrap(b);
  var t=document.querySelector('#orchBsTitle');if(t&&document.activeElement&&document.activeElement.id!=='obsName')t.textContent='Bot 设置 · '+b.name;
 }
}
function refreshRecPopSelects(){updateHint()}


function setSplitPanel(key){
 if(key==='term'&&!isPreview()){toast('终端会话仅在桌面环境可用');return}
 if(orch.splitPanel===key)orch.splitPanel=null;
 else{orch.splitPanel=key;orch.lastSplitPanel=key}
 orch.split=!!orch.splitPanel;
 var needDiff=key==='diff'&&!orch.diffLoaded;
 render();
 if(needDiff)loadDiff();
}

function orchApi(body){
 return fetch('/migration/orchestration',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)})
  .then(function(r){return r.json().catch(function(){return null}).then(function(d){if(!r.ok)throw new Error((d&&d.error)||('请求失败 '+r.status));return d})});
}
function updateDiffDom(){var box=document.getElementById('orchDiffBody');if(box&&orch.splitPanel==='diff')box.innerHTML=orch.diffHtml||''}
async function loadDiff(){
 orch.diffLoaded=true;
 orch.diffHtml='<p class="orch-dim">正在汇总项目任务的文件改动…</p>';updateDiffDom();
 try{
  var res=await orchApi({action:'orchestration_run_list'});
  var runs=Array.isArray(res)?res:((res&&(res.runs||res.items))||[]);
  if(!runs.length){orch.diffHtml='<p class="orch-dim">对话中自动派生的任务产出文件改动后，会在这里汇总展示。</p>'}
  else{
   var latest=runs.slice().sort(function(a,b){return (b.created_at_ms||0)-(a.created_at_ms||0)})[0];
   var run=await orchApi({action:'orchestration_run_get',run_id:latest.id||latest.run_id});
   var tasks=(run&&run.tasks)||[];
   var changed=tasks.filter(function(t){return (t.changed_files&&t.changed_files.length)||t.diff_summary});
   var head='<p><b>'+esc((run&&(run.goal||run.title))||latest.goal||'最近任务')+'</b></p>';
   orch.diffHtml=head+(changed.length?changed.map(function(t){
    return '<p><b>'+esc(t.title||t.id)+'</b></p>'+
     ((t.changed_files&&t.changed_files.length)?'<p class="orch-dim">改动文件：'+t.changed_files.map(esc).join('、')+'</p>':'')+
     (t.diff_summary?'<pre class="orch-diff-pre">'+esc(t.diff_summary)+'</pre>':'');
   }).join(''):'<p class="orch-dim">本次记录没有文件改动。</p>');
  }
 }catch(e){
  orch.diffHtml='<p class="orch-dim">'+(isPreview()?'对话中自动派生的任务产出文件改动后，会在这里汇总展示。':'文件改动读取暂未完成：'+esc(e&&e.message||e))+'</p>';
 }
 updateDiffDom();
}

/* ---------- 项目关联文件夹与模拟产出 ---------- */
function loadProjFiles(p){
 var store=null;
 try{var raw=localStorage.getItem('yanban-proj-files-'+p.id);if(raw){var parsed=JSON.parse(raw);if(parsed&&Array.isArray(parsed.files)){store=parsed;if(!Array.isArray(store.dirs))store.dirs=[]}}}catch(e){}
 if(store){return store}
 store={dirs:['data','origin','scripts','docs'],files:[
  {path:'README.md',isNew:false,size:'2 KB',content:'# 项目说明\n绑定目录：'+projectRoot(p)+'\n本项目的 Bot 产出均写入该目录。'},
  {path:'data/fluoride_samples.csv',isNew:false,size:'24 KB',content:'sample_id,fluoride_mg_L,ph\nS001,1.86,7.21\nS002,0.74,7.05\nS003,2.35,6.98'},
  {path:'data/site_metadata.csv',isNew:false,size:'8 KB'},
  {path:'origin/氟离子标准曲线.opju',isNew:false,size:'312 KB'},
  {path:'scripts/clean_data.py',isNew:false,size:'4 KB',content:'import pandas as pd\n\ndf = pd.read_csv("data/fluoride_samples.csv")\nprint(df.describe())'},
  {path:'docs/研究方案.md',isNew:false,size:'6 KB'}
 ]};
 saveProjFiles(p,store);
 return store;
}
function saveProjFiles(p,store){
 try{localStorage.setItem('yanban-proj-files-'+p.id,JSON.stringify(store))}catch(e){}
}
function uniqueFilePath(existingSet,rel){
 if(!existingSet.has(rel))return rel;
 var dot=rel.lastIndexOf('.'),stem=dot>0?rel.slice(0,dot):rel,ext=dot>0?rel.slice(dot):'';
 for(var i=2;i<1000;i++){var cand=stem+'_'+i+ext;if(!existingSet.has(cand))return cand}
 return rel+'_'+Date.now();
}
var OUTPUT_TEMPLATES={
 '文献调研':{paths:['docs/文献综述提纲.md','docs/literature_notes_001.md'],content:function(root){return '# 文献综述提纲\n关联目录：'+root+'\n## 1. 地下水氟迁移研究进展\n- 代表性文献与机制梳理（演示产出）\n- 下一步补充高砷伴生数据' }},
 '绘图':{paths:['figures/fluoride_boxplot.png','origin/氟离子趋势图_001.opju'],content:function(){return '二进制图件（模拟预览）：Origin 标准曲线与箱线图已导出到关联文件夹。'}},
 '数据分析':{paths:['scripts/analyze_fluoride.py','output/fluoride_stats_summary.csv'],content:function(root){return '# -*- coding: utf-8 -*-\n# 数据清洗与显著性检验脚本\nROOT = r"'+root+'"\n# df.groupby("site")["fluoride_mg_L"].describe()\nprint("analysis ready")'}},
 '论文写作':{paths:['docs/manuscript_draft_001.md'],content:function(root){return '# 地下水氟迁移规律研究（初稿片段）\n工作目录：'+root+'\n本节基于数据分析结果讨论氟离子空间分布特征。\n（演示生成的正文草稿）'}},
 '水文地球化学':{paths:['output/hydrochem_indicators.csv'],content:function(){return 'indicator,value,unit\nF,1.86,mg/L\npH,7.21,-\nHCO3,284,mg/L'}}
};
function templateForBot(b){
 var key=String(b.role||'')+' '+String(b.name||'');
 if(key.indexOf('文献')!==-1)return OUTPUT_TEMPLATES['文献调研'];
 if(key.indexOf('绘图')!==-1||key.indexOf('Origin')!==-1||key.indexOf('图表')!==-1)return OUTPUT_TEMPLATES['绘图'];
 if(key.indexOf('数据')!==-1||key.indexOf('统计')!==-1)return OUTPUT_TEMPLATES['数据分析'];
 if(key.indexOf('写作')!==-1||key.indexOf('论文')!==-1)return OUTPUT_TEMPLATES['论文写作'];
 if(key.indexOf('水文')!==-1)return OUTPUT_TEMPLATES['水文地球化学'];
 return null;
}
function appendSimOutputs(p,targets,roomId){
 if(!p)return[];
 var root=projectRoot(p),store=loadProjFiles(p);
 var exist=new Set(store.files.map(function(f){return f.path})),cands=[],candTpl={};
 targets.forEach(function(b){
  var t=templateForBot(b);
  if(t)t.paths.forEach(function(pp){if(cands.indexOf(pp)===-1){cands.push(pp);candTpl[pp]=t}});
 });
 if(!cands.length){cands=['output/任务成果汇总.md'];}
 cands=cands.slice(0,3);
 var newPaths=[];
 cands.forEach(function(rel){
  var tpl=candTpl[rel];
  var finalRel=uniqueFilePath(exist,rel);exist.add(finalRel);
  var content=tpl?String(tpl.content(root)):('# 任务成果汇总\n目录：'+root+'\n已完成本轮协作任务。\n产出文件：'+finalRel);
  var topDir=finalRel.indexOf('/')>0?finalRel.split('/')[0]:'';
  if(topDir&&store.dirs.indexOf(topDir)===-1)store.dirs.push(topDir);
  store.files.push({path:finalRel,isNew:true,size:content.length>400?'18 KB':'12 KB',content:content,addedAt:Date.now(),windowId:String(roomId||activeWindow(p).id)});
  newPaths.push(finalRel);
 });
 saveProjFiles(p,store);
 try{window.dispatchEvent(new CustomEvent('yanban:proj-files-changed',{detail:{pid:p.id}}))}catch(e){}
 if(roomId){p.groupMessages=p.groupMessages||loadGroupMsgs(p);
  p.groupMessages.push({id:uid('m'),from:'system',system:true,roomId:String(roomId),windowId:String(roomId),text:'已写入项目文件夹（'+root+'）：'+newPaths.join('、'),ts:Date.now()});
  saveGroupMsgs(p);
 }
 return newPaths;
}
function fileRowHtml(f,root,lv){
 var name=f.path.split('/').pop();
 return '<button type="button" class="orch-file-row file" style="--lv:'+lv+'" data-file="'+esc(f.path)+'" title="'+esc(root+'/'+f.path)+'" role="treeitem">'+
  '<span class="orch-file-sp"></span><span class="orch-file-ico">'+fileIconSvg()+'</span><span class="orch-file-name">'+esc(name)+'</span>'+
  (f.isNew?'<span class="orch-new-badge">新</span>':'')+'</button>';
}
function fileIconSvg(){return '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"/><path d="M14 2v6h6"/></svg>'}
function folderIconSvg(){return '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg>'}
function filesPanelHtml(p){
 var root=projectRoot(p),store=loadProjFiles(p),dirsSet={};
 (store.dirs||[]).forEach(function(d){if(d)dirsSet[d]=true});
 store.files.forEach(function(f){var idx=f.path.indexOf('/');if(idx>0)dirsSet[f.path.slice(0,idx)]=true});
 var dirs=Object.keys(dirsSet);
 var html='<div class="orch-files-root" data-root="'+esc(root)+'">'+
  '<div class="orch-files-head"><span class="orch-files-title">项目关联文件夹</span><code class="orch-files-rootcode">'+esc(root)+'</code><button type="button" class="orch-files-refresh" id="orchFilesRefresh" title="刷新文件列表">↻</button></div>'+
  '<div class="orch-file-tree" role="tree" aria-label="项目文件夹目录树">';
 store.files.filter(function(f){return f.path.indexOf('/')===-1}).forEach(function(f){html+=fileRowHtml(f,root,0)});
 dirs.forEach(function(d){
  var collapsed=!!orch._collapsedDirs[d];
  var children=store.files.filter(function(f){return f.path.indexOf(d+'/')===0});
  html+='<div class="orch-file-group'+(collapsed?' collapsed':'')+'">'+
   '<button type="button" class="orch-file-row dir" style="--lv:0" data-dir-toggle="'+esc(d)+'" title="'+esc(root+'/'+d)+'" aria-expanded="'+(collapsed?'false':'true')+'" role="treeitem"><span class="orch-file-chev">▾</span><span class="orch-file-ico folder">'+folderIconSvg()+'</span><span class="orch-file-name">'+esc(d)+'</span></button>'+
   '<div class="orch-file-children">'+children.map(function(f){return fileRowHtml(f,root,1)}).join('')+'</div></div>';
 });
 html+='</div><p class="orch-files-foot">点文件插入群消息引用，「新」为本次成果</p></div>';
 return html;
}
function simDiffHtml(p){
 var files=loadProjFiles(p).files.filter(function(f){return f.isNew});
 if(!files.length)return'';
 return '<div class="orch-sim-diffs">'+files.map(function(f){
  var lines=String(f.content||('新增文件：'+f.path)).split('\n');
  return '<div class="orch-diff-file"><div class="orch-diff-file-head"><span title="'+esc(projectRoot(p)+'/'+f.path)+'">'+esc(f.path)+'</span><span class="orch-diff-stat">+'+lines.length+'</span></div>'+
   '<pre class="orch-diff-pre">'+lines.map(function(l){return '<span class="add">+ '+esc(l)+'</span>'}).join('')+'</pre></div>';
 }).join('')+'</div>';
}

/* ---------- 渲染 ---------- */
var SVG_WIN_PLAIN='<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M21 11.5a8.4 8.4 0 0 1-9 8.4 8.9 8.9 0 0 1-3.8-.8L3 20l1-4.4A8.4 8.4 0 1 1 21 11.5Z"/></svg>';
var SVG_WIN_GROUP='<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"/></svg>';

function render(opts){
 var p=proj(),el=document.getElementById('orchView');if(!p||!el)return;
 var ar=activeWindow(p);if(!ar)return;
 var isGroup=ar.groupEnabled===true;
 var rbs=isGroup?roomBots(p):[],rooms=ensureProjectWindows(p);
 var dKey=draftKeyOf(p.id,ar.id);
 var oldInput=document.getElementById('orchInput');
 var val=(oldInput&&orch._renderedRoomKey===dKey)?oldInput.value:(orch._drafts[dKey]!=null?orch._drafts[dKey]:'');
 var focused=!!(oldInput&&document.activeElement===oldInput),ss=oldInput?oldInput.selectionStart:0,se=oldInput?oldInput.selectionEnd:0;
 var msgsBox=el.querySelector('.orch-g-msgs'),nearBottom=true;
 if(msgsBox)nearBottom=(msgsBox.scrollHeight-msgsBox.scrollTop-msgsBox.clientHeight)<80;
 orch._drafts[dKey]=val;orch._draft=val;orch._renderedRoomKey=dKey;orch._renderedRoomId=ar.id;
 el.classList.toggle('is-group-win',isGroup);el.classList.toggle('is-plain-win',!isGroup);
 var bs=isGroup?rbs:bots(p),stored=p.groupMessages||[];
 var all=stored.concat(orch.pendingList).filter(function(m){var wid=String(m.windowId||m.roomId||'');return wid===String(ar.id)}).slice().sort(function(a,b){return (a.ts||0)-(b.ts||0)});
 var messagesHtml;
 if(!all.length){
  var emptyText=isGroup?('「'+esc(ar.name)+'」还没有对话，在下方布置任务，默认发给本窗口 Bot。'):('「'+esc(ar.name)+'」是普通对话窗口，消息与产物仅属于当前窗口。启用 Bot 群聊后将固定为群聊，不能改回普通对话。');
  messagesHtml='<div class="orch-g-empty"><div class="orch-g-empty-ico"><svg width="22" height="22" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M21 12a8 8 0 0 1-11.6 7.1L3 21l1.8-6.2A8 8 0 1 1 21 12Z"/></svg></div><p class="orch-g-empty-text">'+emptyText+'</p></div>';
 }else{
  messagesHtml=all.map(function(m,i){
   if(m.system||m.from==='system')return '<div class="orch-g-sys">'+esc(m.text)+'</div>';
   if(m.from==='user'){var toTag=(m.toNames&&m.toNames.length)?'<div class="orch-g-to">发给：'+m.toNames.map(function(n){return esc(n)}).join('、')+'</div>':'';return '<div class="orch-g-msg user"><div class="orch-g-bubble-user">'+highlightUserText(esc(m.text),bs)+'</div>'+toTag+'<div class="orch-g-time">'+timeText(m.ts)+'</div></div>'}
   var bot=bs.filter(function(b){return String(b.id)===String(m.from)})[0],tone=bot?bs.indexOf(bot):i;
   var body=m._pending?'<span class="orch-typing"><i></i><i></i><i></i></span>':esc(m.text);
   var meta=m.botName||m.name||'助理';
   var usedTag=(m.modelUsed)?'<span class="orch-g-used">'+esc(m.modelUsed)+(m.effortUsed?' · '+esc(m.effortUsed):'')+'</span>':'';
   return '<div class="orch-g-msg bot" data-msg-from="'+esc(m.from||m.botId||'')+'">'+avatarHtml(meta,tone)+'<div class="orch-g-body"><div class="orch-g-meta">'+esc(meta)+(m.role?' · '+esc(m.role):'')+usedTag+'</div><div class="orch-g-bubble-bot">'+body+'</div><div class="orch-g-time">'+timeText(m.ts)+'</div></div></div>'
  }).join('');
 }
 var toolDefs=[
  ['orchToolTerminal','term','终端'],['orchToolBrowser','browser','浏览器'],['orchToolFiles','files','文件'],['orchToolDiff','diff','diff'],['orchToolSplit','split','分屏'],['orchToolMembers','members','群成员'],['orchToolUsage','usage','用量']
 ];
 var tools=toolDefs.filter(function(t){return t[1]!=='members'||isGroup}).map(function(t){
  var pressed=t[1]==='members'?orch.members:t[1]==='split'?!!orch.splitPanel:t[1]===orch.splitPanel;
  return '<button type="button" class="orch-tool-pill'+(pressed?' on':'')+'" id="'+t[0]+'" aria-pressed="'+(pressed?'true':'false')+'">'+t[2]+'</button>';
 }).join('');
 var wconns=winConnList(ar),wcOverlay=document.getElementById('orchWinConnOverlay'),wcOpen=!!(wcOverlay&&!wcOverlay.hidden);
 tools+='<button type="button" class="orch-tool-pill win-conn-pill'+(wconns.length?' has-on':'')+'" id="orchToolConnectors" aria-haspopup="dialog" aria-expanded="'+(wcOpen?'true':'false')+'">'+
  '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 2v6m6-6v6M7 8h10v4a5 5 0 0 1-10 0V8Zm5 9v5"/></svg>'+
  '<span>连接器</span>'+(wconns.length?'<span class="wcp-badge">'+wconns.length+'</span>':'')+'</button>';
 var archWinCnt=rooms.filter(function(r){return winHiddenByArchive(p.id,r)}).length;
 var roomTabs=rooms.filter(function(r){return r&&!winHiddenByArchive(p.id,r)}).map(function(r){
  var on=String(r.id)===String(ar.id),cnt=(r.botIds||[]).length;
  return '<button type="button" class="room-tab'+(on?' active':'')+'" role="tab" id="orch-tab-'+esc(r.id)+'" data-window-id="'+esc(r.id)+'" aria-controls="orchWindowPanel" aria-selected="'+(on?'true':'false')+'" tabindex="'+(on?'0':'-1')+'">'+
   (r.groupEnabled?SVG_WIN_GROUP:SVG_WIN_PLAIN)+'<span class="room-tab-name">'+esc(r.name)+'</span>'+
   (r.groupEnabled?'<span class="room-tab-n">'+cnt+'<span class="sr-only"> 位成员</span></span>':'')+
   '</button>';
 }).join('');
 var rootPath=projectRoot(p);
 var membersHtml=bs.length?bs.map(function(b,i){
  var sub=(b.role||'助理'),bSk=Array.isArray(b.skills)?b.skills:[],bExp=(b.expertType==='expert'||b.expertType==='team')&&b.expertName;
  var capText='',capTitle='';
  if(bSk.length||bExp){
   capText=bSk.length?(bSk.length+' 项技能'+(bExp?' · '+b.expertName:'')):String(b.expertName);
   capTitle=(bSk.length?('技能：'+bSk.join('、')):'')+(bExp?((bSk.length?'\n':'')+(b.expertType==='team'?'专家团：':'专家：')+b.expertName):'');
  }
  var capHtml=capText?'<span class="orch-member-cap-sep">·</span><span class="orch-member-cap" title="'+esc(capTitle)+'">'+esc(capText)+'</span>':'';
  return '<div class="orch-member" data-member-card="'+esc(b.id)+'">'+
   '<div class="orch-member-top" role="button" tabindex="0" data-bot-cfg="'+esc(b.id)+'" title="打开 Bot 设置（模型、思考档位、权限、技能、专家等在此修改）">'+avatarHtml(b.name,i)+
    '<div class="orch-member-main"><span class="orch-member-name">'+esc(b.name)+'</span><div class="orch-member-subline"><span class="orch-member-sub js-bot-sub" data-sub-for="'+esc(b.id)+'">'+esc(sub)+'</span>'+capHtml+'</div></div>'+
    '<span class="'+statusDot(b.status)+'"></span><span class="orch-member-gear" title="Bot 设置">'+gearIconSvg()+'</span></div>'+
   '</div>';
 }).join(''):'<div class="orch-dim" style="padding:12px 10px;line-height:1.6">本窗口暂无群成员。可去「窗口设置」勾选已有成员，或点右上角「＋ 导入 Bot」从 Bot 工坊导入。</div>';
 var splitHtml='';
 if(orch.splitPanel){
  var inner='';
  if(orch.splitPanel==='diff')inner='<div class="orch-diff-scope"><span>改动范围</span><code>'+esc(rootPath)+'</code></div><div id="orchDiffSimBody">'+simDiffHtml(p)+'</div><div id="orchDiffBody">'+(orch.diffHtml||'<p class="orch-dim">对话中自动派生的任务产出文件改动后，会在这里汇总展示。</p>')+'</div>';
  else if(orch.splitPanel==='term')inner='<pre class="orch-term-preview">$ python -c "import pandas as pd"\n# 数据清洗脚本就绪（项目终端预览）\n$ git status\nOn branch main · clean working tree</pre><p class="orch-dim">本地项目终端预览</p>';
  else inner=filesPanelHtml(p);
  splitHtml='<section class="orch-split-card"><div class="orch-split-head"><span>'+SPLIT_TITLES[orch.splitPanel]+'</span><button type="button" class="orch-bm-x" id="orchSplitClose" aria-label="收起分屏">×</button></div><div class="orch-split-body" id="orchSplitBody">'+inner+'</div></section>';
 }
 var recTopHtml=isGroup?
  '<div class="orch-rec-top"><label class="yb-lead-tools">主助理<select id="orchLead" disabled><option>读取中…</option></select></label><button type="button" class="orch-rec-btn" id="orchRecBtn" aria-expanded="false" title="选择发给谁，并查看或更换每位 Bot 的模型与思考档位">'+
   '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M16 21v-2a4 4 0 0 0-4-4H6a4 4 0 0 0-4 4v2"/><circle cx="9" cy="7" r="4"/><path d="M22 21v-2a4 4 0 0 0-3-3.87M16 3.13a4 4 0 0 1 0 7.75"/></svg>'+
   '<span class="orch-rec-lead">发给：</span><b class="orch-rec-val" id="orchRecLabel"></b><svg class="orch-rec-chev" width="12" height="12" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg></button>'+
   '<span class="win-grp-badge">已开启群聊</span></div>':
  (function(){
   var pbs=bots(p),stack=pbs.length?'<span class="wbe-stack">'+pbs.slice(0,3).map(function(b,i){return avatarHtml(b.name,i)}).join('')+'</span>':'';
   return '<div class="orch-rec-top is-plain-bar"><div class="wpb-bar-l"><span class="win-plain-hint">普通对话 · 消息与产物仅属于当前窗口</span><button type="button" class="win-bots-entry">'+stack+'项目 Bot · '+pbs.length+'</button></div><div class="wpb-bar-r"><span class="wpb-conn-minis">'+connMinisInnerHtml(wconns)+'</span><button type="button" class="win-enable-link" data-enable-group="1">启用 Bot 群聊</button></div></div>';
  })();
 el.innerHTML=
  '<div class="orch-g-head"><div class="orch-g-head-l"><button type="button" class="orch-back-pill" id="orchBack">‹ 项目</button><h2 class="orch-g-title">'+esc(p.name||'项目群')+'</h2></div>'+
  '<div class="orch-g-head-r"><button type="button" class="orch-btn-primary" id="orchAdd" title="从 Bot 工坊导入已配置好的 Bot">＋ 导入 Bot</button></div></div>'+
  '<div class="orch-room-bar"><div class="orch-room-tabs" role="tablist" aria-label="项目窗口">'+roomTabs+'</div>'+
   '<div class="orch-window-actions"><button type="button" id="orchNewWindowBtn" class="orch-win-act-btn">＋ 新窗口</button><button type="button" id="orchProjArchBtn" class="orch-win-act-btn secondary'+(archWinCnt?' has-arch':'')+'" title="查看本项目已单独归档的窗口">已归档'+(archWinCnt?' <span class="orch-arch-n">'+archWinCnt+'</span>':'')+'</button><button type="button" id="orchRoomSettings" class="orch-win-act-btn secondary">窗口设置</button></div></div>'+
  '<div class="orch-path-line"><button type="button" class="orch-path-pill" id="orchPathPill" title="打开文件面板查看该目录"><svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/></svg><code class="orch-path-text">'+esc(rootPath)+'</code></button>'+
   '<div class="orch-path-acts"><button type="button" class="orch-path-btn" id="orchPathCopy">复制路径</button><button type="button" class="orch-path-btn" id="orchPathOpen">打开目录</button></div></div>'+
  '<div class="orch-g-tools" role="toolbar" aria-label="窗口工具栏">'+tools+'</div>'+
  '<div class="orch-g-grid'+(isGroup&&orch.members?' on-members':'')+(orch.splitPanel?' is-split':'')+'">'+
   (isGroup&&orch.members?'<aside class="orch-members-card"><div class="orch-members-head"><span>本窗口成员 '+rbs.length+'/'+bots(p).length+'</span><button type="button" class="orch-members-manage">管理</button></div>'+connStripHtmlFor(wconns)+'<div class="orch-members-list">'+membersHtml+'</div></aside>':'')+
   '<main class="orch-group-chat" id="orchWindowPanel" role="tabpanel" aria-labelledby="orch-tab-'+esc(ar.id)+'"><div class="orch-g-msgs">'+messagesHtml+'</div>'+
    '<div class="orch-g-composer"><div class="orch-at-pop" hidden></div><div class="orch-rec-pop" id="orchRecPop" tabindex="-1" hidden></div>'+
     recTopHtml+
     '<textarea class="orch-g-input" id="orchInput" rows="2" placeholder="'+(isGroup?'布置任务内容即可；发给谁通过上方「发给」选择，正文无需再输入 @':'输入消息，直接开始对话…')+'"></textarea>'+
     '<div class="orch-g-bar"><div class="orch-g-bar-l">'+(isGroup?'<button type="button" class="orch-at-btn" id="orchAtBtn" aria-label="选择发给谁" title="选择发给谁（展开成员选择面板）">@</button>':'')+'<span class="orch-g-hint"></span></div>'+
     '<button type="button" class="orch-g-send" id="orchSend" aria-label="发送"><svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.2" stroke-linecap="round" stroke-linejoin="round"><path d="M12 19V5m-6 6 6-6 6 6"/></svg></button></div></div>'+
   '</main>'+splitHtml+
  '</div>';
 var input=document.getElementById('orchInput');
 if(input){input.value=val;input.addEventListener('focus',function(){updateHint()})}
 if(isGroup)bindProjectLead(p);
 updateHint();renderAtPop();if(isGroup)renderRecPop();
 if(focused&&input){input.focus();try{input.setSelectionRange(Math.min(ss,val.length),Math.min(se,val.length))}catch(e){}}
 if(opts&&opts.scrollBottom||nearBottom){var mb=el.querySelector('.orch-g-msgs');if(mb)mb.scrollTop=mb.scrollHeight}
 syncObsRemoveBtn();
 if(window.__refreshSideBots){try{window.__refreshSideBots()}catch(e){}}
}
function focusActiveWinTab(){
 var el=document.getElementById('orchView');if(!el)return;
 var tabs=el.querySelectorAll('.orch-room-tabs [role="tab"]');
 for(var i=0;i<tabs.length;i++)if(tabs[i].getAttribute('aria-selected')==='true'){try{tabs[i].focus()}catch(e){}return}
 if(tabs.length){try{tabs[0].focus()}catch(e){}}
}
function focusTabByWindowId(wid){
 var el=document.getElementById('orchView');if(!el)return;
 var tabs=el.querySelectorAll('.orch-room-tabs [role="tab"]');
 for(var i=0;i<tabs.length;i++)if(String(tabs[i].getAttribute('data-window-id'))===String(wid)){try{tabs[i].focus()}catch(e){}return}
 focusActiveWinTab();
}
function switchWindow(windowId,opts){
 closeWinConn(true);
 var p=proj();if(!p)return;
 ensureProjectWindows(p);
 var target=findWindow(p,windowId);if(!target||winHiddenByArchive(p.id,target)){if(target&&winHiddenByArchive(p.id,target)){toast('该窗口已归档，可在项目「已归档」中取消归档后打开')}return;}
 var already=String(orch.activeRoomId)===String(target.id);
 var input=document.getElementById('orchInput');
 if(input)orch._drafts[draftKeyOf(p.id,orch.activeRoomId)]=input.value;
 orch.activeRoomId=orch.activeWindowId=target.id;
 try{localStorage.setItem(activeWinStorageKey(p.id),String(target.id))}catch(e){}
 closeAtPop();closeRecPop();
 if(!already||opts&&opts.force)render(opts);
 if(opts&&opts.focusTab)focusTabByWindowId(target.id);
}
function switchRoom(roomId,opts){switchWindow(roomId,opts)}

function sendCurrentTask(){
 var p=proj();if(!p)return;
 var aw=activeWindow(p);if(!aw)return;
 if(aw.groupEnabled)return sendGroupTask();
 return sendPlainTask();
}

async function sendPlainTask(){
 var p=proj(),input=document.getElementById('orchInput');if(!p||!input)return;
 var aw=activeWindow(p);if(!aw)return;
 if(aw.groupEnabled)return sendGroupTask();
 var goal=String(input.value||'').trim();if(!goal){toast('先输入消息内容再发送');input.focus();return}
 var taskWindowId=String(aw.id);
 if(!p.groupMessages)loadGroupMsgs(p);
 p.groupMessages.push({id:uid('m'),from:'user',text:goal,windowId:taskWindowId,roomId:taskWindowId,ts:Date.now()});
 saveGroupMsgs(p);
 input.value='';orch._draft='';orch._drafts[draftKeyOf(p.id,taskWindowId)]='';closeAtPop();
 render({scrollBottom:true});
 var taskId=uid('plain');
 if(isPreview()||typeof window.__yanbanDelegateReal!=='function'){
  var demoMode=isPreview();
  await new Promise(function(r){setTimeout(r,180)});
  var nowP=proj();if(!nowP||String(nowP.id)!==String(p.id))return;
  if(!p.groupMessages)p.groupMessages=[];
  var plainTxt=demoMode?('（演示回复）已收到你在窗口「'+aw.name+'」的消息：「'+goal.slice(0,80)+'」。普通对话的消息与产物仅属于当前窗口，不会触发群成员协作；如需多 Bot 协作可点击上方「启用 Bot 群聊」。'):('消息已收到并保存在当前窗口「'+aw.name+'」。当前环境暂未接通模型对话通道，请稍后在模型设置中检查连接；本窗口不会触发群成员协作。');
  p.groupMessages.push({id:uid('m'),from:'__plain__',botName:'研伴助手',role:'普通对话',windowId:taskWindowId,roomId:taskWindowId,text:plainTxt,ts:Date.now()});
  saveGroupMsgs(p);
  if(orch.projId===p.id&&document.getElementById('projectsPage')&&document.getElementById('projectsPage').classList.contains('orch-on'))render({scrollBottom:true});
  return;
 }
 try{
  var run=await window.__yanbanDelegateReal(goal,[],realModels()[0]||'',{projectId:p.id,windowId:taskWindowId,connectors:Array.isArray(aw.connectors)?aw.connectors.slice():[]});
  var rObj=(run&&run.run)?run.run:(run||{});
  var nodes=(rObj.nodes||[]).filter(function(n){return n&&(n.output||n.error)});
  var txt=rObj.final_output||(nodes.length?nodes[nodes.length-1].output||nodes[nodes.length-1].error:'')||'已完成本次对话。';
  p.groupMessages.push({id:uid('m'),from:'__plain__',botName:'研伴助手',role:'普通对话',windowId:taskWindowId,roomId:taskWindowId,text:String(txt),ts:Date.now()});
 }catch(e){
  p.groupMessages.push({id:uid('m'),from:'__plain__',botName:'研伴助手',role:'普通对话',windowId:taskWindowId,roomId:taskWindowId,text:'本次对话未完成：'+String(e&&e.message||e),ts:Date.now()});
 }
 saveGroupMsgs(p);
 if(orch.projId===p.id&&document.getElementById('projectsPage')&&document.getElementById('projectsPage').classList.contains('orch-on'))render({scrollBottom:true});
}

function confirmAllocation(name,text){
 var dlg=document.createElement('dialog');dlg.id='orchAllocation';dlg.setAttribute('aria-labelledby','orchAllocationTitle');
 dlg.innerHTML='<h3 id="orchAllocationTitle"></h3><p>将发送到共享助理协作窗口。仅请求分配，实际执行与审批请在协作页查看。</p><pre tabindex="0"></pre><form method="dialog"><button autofocus value="cancel">取消</button><button class="orch-btn-primary" value="send">确认发送</button></form>';
 dlg.querySelector('h3').textContent=(isPreview()?'模拟 · ':'')+'仅发给主助理 '+name;
 dlg.querySelector('pre').textContent=text;
 document.body.appendChild(dlg);
 return new Promise(function(resolve){
  dlg.onclose=function(){dlg.remove();resolve(dlg.returnValue==='send')};
  dlg.showModal();
 });
}
async function requestAllocation(p,ar,input,lead,targets){
 if(!targets.length){toast('请至少勾选一位可分配的 Bot');orch._recOpen=true;renderRecPop();return}
 var key=draftKeyOf(p.id,ar.id),draft=input.value,attempted=false;
 var roster=targets.map(function(b){return {id:b.id,name:b.name,role:b.role||''}});
 var text=['项目 '+p.id+' · 窗口 '+ar.id,'请自行拆分任务，仅向下列已导入本项目的 Bot 分配并汇总结果（Bot 统一在 Bot 工坊配置后导入项目）。请先核实权限，无法分配时说明原因，不得虚构、新建未列出的 Bot 或扩大范围。',
  '可分配 Bot',roster.map(function(b){return '· '+b.name+'（'+b.id+'）'+(b.role?' · '+b.role:'')}).join('\n'),'用户任务',draft.trim()].join('\n');
 leadBusy.add(key);updateHint();
 try{
  var member=leadRoster.find(function(m){return m.id===lead.id});
  if(!await confirmAllocation((member||lead).name,text))return;
  var list=await fetchLeads(),live=list.find(function(m){return m.id===lead.id});
  if(!usableLead(live)||live.name!==(member||lead).name){toast('主助理不可用或身份已变化，未发送，请核对连接');return}
  if(proj()!==p||activeWindow(p).id!==ar.id||!activeWindow(p).groupEnabled||selectedLead(p)?.id!==lead.id||document.getElementById('orchInput')?.value!==draft||
     JSON.stringify(effectiveRecIds(p).slice().sort())!==JSON.stringify(roster.map(function(b){return String(b.id)}).sort())){toast('任务或选择已变化，请重新确认');return}
  attempted=true;
  var reply=await window.invokeAsst('collab_room_send',{text:text,mentions:[lead.id],mention_all:false,reply_to:0});
  var ids=reply?.message?.mention_ids;
  if(reply?.ok!==true||!Array.isArray(ids)||ids.length!==1||ids[0]!==lead.id)throw Error('回执未确认');
  if(orch._drafts[key]===draft)orch._drafts[key]='';
  var current=document.getElementById('orchInput');
  if(orch._renderedRoomKey===key&&current&&current.value===draft){current.value='';orch._draft='';closeAtPop()}
  toast((isPreview()?'模拟 · ':'')+'分配请求已发给 '+live.name+'，请到助理协作查看回报');
 }catch(e){toast(attempted?'发送结果未确认，草稿已保留，请先到助理协作核对':'无法核对主助理，未发送，草稿已保留')}
 finally{
  leadBusy.delete(key);
  var sel=document.getElementById('orchLead');if(sel&&proj()){fillLead(sel,proj(),leadRoster);updateHint()}
 }
}
async function sendGroupTask(){
 var p=proj(),input=document.getElementById('orchInput');if(!p||!input)return;
 var goal=String(input.value||'').trim();if(!goal){toast('先输入任务内容再发送');input.focus();return}
 var ar=activeWindow(p);if(!ar.groupEnabled)return sendPlainTask();
 var taskRoomId=ar.id,taskWindowId=ar.id,rbs=roomBots(p);
 var recIds=effectiveRecIds(p),targets=rbs.filter(function(b){return recIds.indexOf(String(b.id))!==-1});
 if(leadBusy.has(draftKeyOf(p.id,ar.id)))return;
 var lead=selectedLead(p);
 if(!lead){toast('请先选择主助理，或选择直接派发给 Bot');document.getElementById('orchLead').focus();return}
 if(!lead.direct)return requestAllocation(p,ar,input,lead,targets);
 var matched=matchMentionBots(goal,rbs);
 matched.forEach(function(b){if(!targets.some(function(t){return String(t.id)===String(b.id)}))targets.push(b)});
 if(rbs.length&&!targets.length){
  toast('还没选择接收的 Bot，请在「发给」里勾选成员');
  orch._recOpen=true;renderRecPop();
  var pop=document.getElementById('orchRecPop');if(pop){pop.tabIndex=-1;try{pop.focus()}catch(e){}}
  return;
 }
 if(!rbs.length)targets=[{id:'__coord__',name:'协调者总控',role:'协调者总控'}];
 var realTargets=targets.filter(function(b){return b.id!=='__coord__'});
 if(!p.groupMessages)loadGroupMsgs(p);
 p.groupMessages.push({id:uid('m'),from:'user',text:goal,windowId:taskWindowId,roomId:taskRoomId,toNames:realTargets.map(function(b){return b.name}),ts:Date.now()});saveGroupMsgs(p);
 input.value='';orch._draft='';orch._drafts[draftKeyOf(p.id,taskWindowId)]='';closeAtPop();
 var taskId=uid('task'),baseTs=Date.now();
 targets.forEach(function(b,i){orch.pendingList.push({pid:taskId+':'+b.id,taskId:taskId,botId:String(b.id),from:String(b.id),name:b.name,botName:b.name,role:b.role,windowId:taskWindowId,roomId:taskRoomId,_pending:true,ts:baseTs+i*0.1});if(b.id!=='__coord__')b.status='running'});
 saveBots(p);render({scrollBottom:true});
 var firstModel=(realTargets[0]&&realTargets[0].model)||realModels()[0]||'';
 var removePending=function(){orch.pendingList=orch.pendingList.filter(function(x){return x.taskId!==taskId})};
 var isLive=function(){return orch.projId===p.id&&document.getElementById('projectsPage')&&document.getElementById('projectsPage').classList.contains('orch-on')};
 if(!firstModel||typeof window.__yanbanDelegateReal!=='function'){
  removePending();
  p.groupMessages.push({id:uid('m'),from:'__coord__',botName:'协调者总控',role:'协调者总控',windowId:taskWindowId,roomId:taskRoomId,text:'请先在「设置 · 模型」里接通模型后再派发任务',ts:Date.now()});
  if(isPreview())appendSimOutputs(p,targets,taskWindowId);
  targets.forEach(function(b){if(b.id!=='__coord__')b.status='idle'});
  saveGroupMsgs(p);if(isLive())render({scrollBottom:true});return;
 }
 try{
  var run=await window.__yanbanDelegateReal(goal,realTargets,firstModel,{projectId:p.id,windowId:taskWindowId,connectors:Array.isArray(ar.connectors)?ar.connectors.slice():[]});
  removePending();
  var rObj=(run&&run.run)?run.run:(run||{});
  var nodes=(rObj.nodes||[]).filter(function(n){return Number(n.depth||0)>0&&(n.output||n.error)});
  if(!nodes.length&&rObj.final_output)nodes=[{output:rObj.final_output}];
  var pool=nodes.slice(),assigned=0;
  targets.forEach(function(b,j){
   var idx=-1;
   for(var k=0;k<pool.length;k++){var nd=pool[k];if((nd.bot_id&&String(nd.bot_id)===String(b.id))||(nd.bot_name&&nd.bot_name===b.name)||(!nd.bot_name&&!nd.bot_id&&b.role&&nd.role===b.role)){idx=k;break}}
   var node=idx>=0?pool.splice(idx,1)[0]:(pool.length?pool.shift():null);
   if(node){
    p.groupMessages.push({id:uid('m'),from:String(b.id),botName:b.id==='__coord__'?'协调者总控':b.name,role:b.role||'',modelUsed:b.modelName||shortModel(b.model||''),effortUsed:b.effort||'',windowId:taskWindowId,roomId:taskRoomId,text:String(node.output||node.error),ts:Date.now()+j});
    if(b.id!=='__coord__')b.status=(node.error&&!node.output)?'blocked':'done';
    assigned++;
   }
  });
  if(assigned===0&&rObj.final_output){
   p.groupMessages.push({id:uid('m'),from:'__coord__',botName:'协调者总控',role:'协调者总控',windowId:taskWindowId,roomId:taskRoomId,text:String(rObj.final_output),ts:Date.now()});
   assigned++;
  }
  saveGroupMsgs(p);
  if(isPreview()&&(assigned>0||rObj.final_output))appendSimOutputs(p,targets,taskWindowId);
 }catch(e){
  removePending();
  p.groupMessages.push({id:uid('m'),from:'system',system:true,botName:'系统',windowId:taskWindowId,roomId:taskRoomId,text:'本次派发未完成：'+String(e&&e.message||e),error:true,ts:Date.now()});
  targets.forEach(function(b){if(b.id!=='__coord__')b.status='blocked'});
 }
 saveGroupMsgs(p);
 if(isLive())render({scrollBottom:true});
}
/* ---------- 新建 bot 弹窗 ---------- */
function ensureBotOverlay(){
 var ov=document.getElementById('orchBotOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-modal-mask';ov.id='orchBotOverlay';ov.setAttribute('role','dialog');ov.setAttribute('aria-modal','true');ov.setAttribute('aria-labelledby','orchBotTitle');ov.hidden=true;
 ov.innerHTML=
  '<div class="orch-bot-modal orch-nb-modal" role="dialog" aria-modal="true" aria-labelledby="orchBotTitle">'+
  '<div class="orch-bm-head"><div><h3 id="orchBotTitle">导入 Bot 到项目</h3><p class="orch-nb-sub" id="orchNbSub">从 Bot 工坊已配置好的 Bot 中勾选导入，一次可导入多位</p></div><button type="button" class="orch-bm-x" aria-label="关闭">×</button></div>'+
  '<div class="orch-nb-body">'+
  '<div id="nbLibPanel"><div class="orch-lib-bar"><label class="orch-lib-search"><svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/></svg><input id="nbLibSearch" type="text" placeholder="搜索名称、角色或技能…" autocomplete="off" aria-label="搜索 Bot 工坊"></label><button type="button" class="orch-lib-manage" id="nbLibManage" title="去 Bot 工坊新建或修改 Bot">去 Bot 工坊 ›</button></div>'+
  '<div class="orch-lib-tools"><span id="nbLibAvailInfo">勾选要加入当前项目的 Bot</span><span class="orch-lib-mini-acts"><button type="button" id="nbLibSelectAll">全选可选</button><button type="button" id="nbLibClear">清空</button></span></div>'+
  '<div class="orch-lib-list" id="nbLibList"></div></div>'+
  '<div id="nbCreatePanel" hidden>'+
  '<div class="orch-bs-grid2"><div class="orch-f-row"><label class="orch-f-label" for="orchBotName">名称</label><input id="orchBotName" class="orch-f-input" type="text" maxlength="24" placeholder="默认同角色名"><div id="orchBotNameErr" style="display:none;color:#D64545;font-size:12px;margin-top:5px">请填写名称或选择角色</div></div>'+
  '<div class="orch-f-row"><span class="orch-f-label">头像色调</span><div id="orchBotToneDots"></div></div></div>'+
  '<div class="orch-f-row"><span class="orch-f-label">角色</span><div class="orch-role-chips" id="orchRoleChips">'+
   '<button type="button" class="orch-role-chip" data-role="文献调研">文献调研</button><button type="button" class="orch-role-chip" data-role="科研绘图">科研绘图（Origin）</button>'+
   '<button type="button" class="orch-role-chip" data-role="数据分析">数据分析</button><button type="button" class="orch-role-chip" data-role="水文地球化学">水文地球化学</button>'+
   '<button type="button" class="orch-role-chip" data-role="实验设计">实验设计</button><button type="button" class="orch-role-chip" data-role="代码开发">代码开发</button>'+
   '<button type="button" class="orch-role-chip" data-role="论文写作">论文写作</button></div>'+
   '<input class="orch-f-input orch-f-role-input" id="orchBotRole" type="text" maxlength="24" placeholder="自定义角色名，或点上方标签填入" style="margin-top:8px"></div>'+
  '<div class="orch-bs-grid2"><div class="orch-f-row"><label class="orch-f-label" for="orchBotAgent">执行器 / Agent</label><select id="orchBotAgent" class="orch-f-input orch-f-select"></select></div>'+
  '<div class="orch-f-row"><label class="orch-f-label" for="orchBotModel">绑定模型</label><select id="orchBotModel" class="orch-f-input orch-f-select"></select></div></div>'+
  '<div class="orch-bs-grid2"><div class="orch-f-row" id="orchBotEffortRow"><label class="orch-f-label" for="orchBotEffort">思考档位</label><select id="orchBotEffort" class="orch-f-input orch-f-select"></select></div>'+
  '<div class="orch-f-row"><label class="orch-f-label" for="nbPerm">文件与工具权限</label><select id="nbPerm" class="orch-f-input orch-f-select"><option value="readonly">只读分析（不改动文件）</option><option value="confirm">修改前先确认（推荐）</option><option value="full">允许直接读写项目文件夹</option></select></div></div>'+
  '<p class="orch-bs-perm-tip" id="nbPermTip" style="margin:-6px 0 12px"></p>'+
  '<div class="orch-f-row"><label class="orch-f-label" for="nbWorkdir">工作文件夹</label><div class="orch-workdir-edit"><input id="nbWorkdir" class="orch-f-input" type="text" placeholder="默认跟随项目文件夹"><button type="button" class="orch-btn-ghost" id="nbWorkdirReset">跟随项目</button></div><p class="orch-bs-perm-tip">默认使用项目工作文件夹，也可为这位 Bot 指定独立目录</p></div>'+
  '<div class="orch-f-row"><label class="orch-f-label" for="nbSoul">职责 / 人格提示词</label><textarea id="nbSoul" class="orch-f-input orch-bs-soul" rows="3" placeholder="说明这位 Bot 负责什么、产出什么格式；选择角色标签时自动填入参考模板"></textarea></div>'+
  '<section class="obs-sec obs-skill-sec"><div class="obs-sec-head"><span class="obs-sec-title">技能</span><span class="obs-sec-count" id="nbSkillCount">已选 0 项</span></div><div class="obs-chips" id="nbSkillChips"></div><div class="obs-skill-picker"><button type="button" class="obs-add-btn" id="nbAddSkill" aria-expanded="false" aria-controls="nbSkillPop">＋ 添加技能</button></div><div class="obs-skill-pop" id="nbSkillPop" hidden><div class="obs-skill-search"><input type="text" id="nbSkillSearch" placeholder="搜索技能" autocomplete="off"></div><div class="obs-skill-list" id="nbSkillList"></div><div class="obs-skill-foot"><span data-nb-skill-foot-cnt>已选 0 项</span><button type="button" class="obs-skill-done" id="nbSkillDone">完成</button></div></div></section>'+
  '<section class="obs-sec obs-exp-sec"><div class="obs-sec-head"><span class="obs-sec-title">专家 / 专家团</span><span class="obs-sec-count">跟随当前 Bot</span></div><div class="obs-exp-seg" id="nbExpSeg"><button type="button" data-nb-exp-mode="" class="is-active on">不指定</button><button type="button" data-nb-exp-mode="expert">专家</button><button type="button" data-nb-exp-mode="team">专家团</button></div><div class="obs-exp-picker" id="nbExpPicker" hidden><button type="button" class="obs-exp-trigger" id="nbExpTrigger" aria-expanded="false" aria-controls="nbExpList"><span id="nbExpTriggerTxt">选择…</span><span class="obs-exp-chev">▾</span></button><div class="obs-exp-list" id="nbExpList" hidden></div></div><div class="obs-exp-card" id="nbExpCard"></div></section>'+
  '</div></div>'+
  '<div class="orch-bm-foot orch-bs-foot" id="nbFootLibrary"><span class="orch-nb-foot-hint" id="nbLibSelInfo">已选 0 位</span><div class="orch-bs-foot-r"><button type="button" class="orch-btn-ghost" id="nbLibCancel">取消</button><button type="button" class="orch-btn-primary" id="orchLibConfirm">导入所选</button></div></div>'+
  '<div class="orch-bm-foot orch-bs-foot" id="nbFootCreate" hidden><label class="orch-nb-foot-hint nb-save-lib"><input type="checkbox" id="nbAlsoSaveLib"> 同时保存到 Bot 库</label><div class="orch-bs-foot-r"><button type="button" class="orch-btn-ghost" id="orchBotCancel">取消</button><button type="button" class="orch-btn-primary" id="orchBotConfirm">加入项目团队</button></div></div></div>';
 document.body.appendChild(ov);
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(e.target===ov){closeBotModal();return}
  var nbTab=t.closest('[data-nb-tab]');if(nbTab){switchNbTab(nbTab.getAttribute('data-nb-tab'));return}
  if(t.closest('#nbLibCancel')){closeBotModal();return}
  if(t.closest('#nbLibManage')||t.closest('#nbEmptyGoHub')){closeBotModal(true);if(typeof window.onNav==='function')window.onNav({id:'bots',label:'Bot 工坊'});else if(window.YanbanBotHub)window.YanbanBotHub.showPage();return}
  if(t.closest('#orchLibConfirm')){confirmLibraryPick();return}
  if(t.closest('#nbLibClear')){orch._nbLibSelected=new Set();renderNbLibList();return}
  if(t.closest('#nbLibSelectAll')){orch._nbLibSelected=new Set(nbSelectableIds());renderNbLibList();return}
  var libRow=t.closest('[data-nb-lib-row]');
  if(libRow&&!t.closest('button')&&!t.closest('input')){
   var lid=libRow.getAttribute('data-nb-lib-row');if(libRow.classList.contains('is-used')){toast('该 Bot 已在当前项目团队中');return}
   var ck=libRow.querySelector('input[data-nb-lib-check]');if(ck){ck.checked=!ck.checked;toggleNbLibSel(lid,ck.checked)}
   return;
  }
  if(t.closest('#nbLibPanel')&&!t.closest('.orch-lib-search'))closeNbSkillPop(false);
  if(!t.closest('#nbSkillPop')&&!t.closest('#nbAddSkill')&&!t.closest('#nbSkillChips'))closeNbSkillPop(false);
  if(!t.closest('#nbExpList')&&!t.closest('#nbExpTrigger')&&!t.closest('#nbExpClear')&&!t.closest('[data-nb-exp-mode]'))closeNbExpList(false);
  if(t.closest('#nbSkillDone')){closeNbSkillPop(false);return}
  var chip=t.closest('.orch-role-chip');
  if(chip){
   var role=chip.dataset.role||'',roleInput=document.getElementById('orchBotRole'),nameInput=document.getElementById('orchBotName'),soul=document.getElementById('nbSoul');
   roleInput.value=role;
   if(!nameInput.value.trim()||nameInput.dataset.autoFilled==='1'){nameInput.value=role;nameInput.dataset.autoFilled='1'}
   if(soul&&(!soul.value.trim()||soul.dataset.touched!=='1'))soul.value=ROLE_PROMPTS[role]||role;
   ov.querySelectorAll('.orch-role-chip').forEach(function(c){c.classList.toggle('on',c===chip)});
   clearBotNameError();return;
  }
  if(t.closest('#orchBotCancel')||t.closest('.orch-bm-x')){closeBotModal();return}
  if(t.closest('#orchBotConfirm')){confirmBotModal();return}
  var nbTone=t.closest('#orchBotToneDots [data-tone]');
  if(nbTone){ov.querySelectorAll('#orchBotToneDots [data-tone]').forEach(function(d){var on=d===nbTone;d.classList.toggle('on',on);d.setAttribute('aria-pressed',on?'true':'false')});return}
  if(t.closest('#nbWorkdirReset')){var pr=proj();document.getElementById('nbWorkdir').value=pr?projectRoot(pr):'';return}
  var skDel=t.closest('[data-nb-skill-del]');
  if(skDel){var d=nbDraft(),dn=skDel.getAttribute('data-nb-skill-del');d.skills=d.skills.filter(function(x){return x!==dn});renderNbSkillChips();return}
  if(t.closest('#nbAddSkill')){var pop=document.getElementById('nbSkillPop');if(pop.hidden){closeNbExpList(false);openNbSkillPop()}else closeNbSkillPop(false);return}
  var seg=t.closest('[data-nb-exp-mode]');if(seg){nbExpModeClick(seg.getAttribute('data-nb-exp-mode')||'');return}
  if(t.closest('#nbExpClear')){nbClearExpert();return}
  if(t.closest('#nbExpTrigger')){var el=document.getElementById('nbExpList');if(el&&el.hidden){closeNbSkillPop(false);openNbExpList(false)}else closeNbExpList(false);return}
  var expOpt=t.closest('#nbExpList .obs-exp-opt');if(expOpt){nbPickExpert(expOpt.getAttribute('data-exp-id'));return}
  if(t.closest('.nb-exp-retry')){expertsPromise=null;openNbExpList(true);return}
 });
 ov.addEventListener('change',function(e){
  var t=e.target;if(!t)return;
  if(t.hasAttribute&&t.hasAttribute('data-nb-lib-check')){toggleNbLibSel(t.getAttribute('data-nb-lib-check'),t.checked);return}
  if(t.id==='orchBotModel'){syncBotEffortOptions(entryForChatId(t.value),'');return}
  if(t.id==='orchBotAgent'){
   var ms=document.getElementById('orchBotModel'),list=modelsForBotAgent(t.value),mSel=list.length?list[0].chatId:'';
   ms.innerHTML=botModelOptionsFor(mSel,t.value);ms.value=mSel;
   syncBotEffortOptions(entryForChatId(mSel),'');return;
  }
  if(t.id==='nbPerm'){var tip=document.getElementById('nbPermTip');if(tip)tip.textContent=PERM_TIPS_TEXT(t.value);return}
  if(t.hasAttribute&&t.hasAttribute('data-nb-skill-name')){
   var d=nbDraft(),n=t.getAttribute('data-nb-skill-name'),i=d.skills.indexOf(n);
   if(t.checked&&i<0)d.skills.push(n);else if(!t.checked&&i>=0)d.skills.splice(i,1);
   renderNbSkillChips();return;
  }
 });
 ov.addEventListener('input',function(e){
  var t=e.target;if(!t)return;
  if(t.id==='nbLibSearch'){renderNbLibList();return}
  if(t.id==='nbSkillSearch'){renderNbSkillList(t.value);return}
  if(t.id==='nbSoul'){t.dataset.touched='1';return}
 });
 document.getElementById('orchBotName').addEventListener('input',function(){this.dataset.autoFilled='0';clearBotNameError()});
 document.getElementById('orchBotRole').addEventListener('input',function(){
  var v=this.value.trim();ov.querySelectorAll('.orch-role-chip').forEach(function(c){c.classList.toggle('on',c.dataset.role===v)});
 });
 document.addEventListener('keydown',function(e){
  var modal=document.getElementById('orchBotOverlay');if(!modal||modal.hidden)return;
  if(e.key==='Tab'&&topModal()===modal){trapFocusIn(modal,e)}
  if((e.key==='Enter'||e.key===' ')&&e.target&&e.target.matches&&e.target.matches('.orch-lib-row')){e.preventDefault();e.target.click()}
 },true);
 return ov;
}
function clearBotNameError(){
 var inp=document.getElementById('orchBotName'),err=document.getElementById('orchBotNameErr');if(inp)inp.style.boxShadow='';if(err)err.style.display='none';
}
function syncBotEffortOptions(entryOrIdx,current){
 var entry=(entryOrIdx&&typeof entryOrIdx==='object')?entryOrIdx:(entryOrIdx===null?null:(orch.modelEntries[Number(entryOrIdx)||0]||realModelEntries()[Number(entryOrIdx)||0]));
 var effortRow=document.getElementById('orchBotEffortRow'),sel=document.getElementById('orchBotEffort');if(!effortRow||!sel)return;
 var levels=[];try{if(entry&&typeof modelEfforts==='function')levels=modelEfforts(entry.providerKey,entry.modelName)||[]}catch(e){levels=[]}
 if(!levels.length){effortRow.hidden=true;sel.innerHTML='';return}
 effortRow.hidden=false;
 sel.innerHTML=levels.map(function(lv){return '<option value="'+esc(String(lv.value||lv.id).toLowerCase())+'">'+esc(lv.zh||lv.id||lv.value)+'</option>'}).join('');
 var defIdx=levels.findIndex(function(lv){return lv.default});
 if(current){var ci=levels.findIndex(function(lv){return String(lv.value||lv.id).toLowerCase()===current});if(ci>=0)defIdx=ci}
 sel.selectedIndex=defIdx>=0?defIdx:0;
}
function nbSelectableIds(){
 var p=proj(),lib=window.YanbanBotHub?window.YanbanBotHub.list():[];
 return lib.filter(function(t){return !nbTemplateInProject(t,p)}).map(function(t){return String(t.id)});
}
function nbTemplateInProject(t,p){
 if(!p)return false;
 var list=bots(p),tid=String(t.id||''),nm=String(t.name||'').trim().toLowerCase();
 return list.some(function(b){return (b.templateId&&String(b.templateId)===tid)||String(b.name||'').trim().toLowerCase()===nm});
}
function toggleNbLibSel(id,on){
 if(!orch._nbLibSelected)orch._nbLibSelected=new Set();
 if(on)orch._nbLibSelected.add(String(id));else orch._nbLibSelected.delete(String(id));
 var row=document.querySelector('#nbLibList [data-nb-lib-row="'+CSS.escape(String(id))+'"]');
 if(row){row.classList.toggle('is-sel',on);row.setAttribute('aria-checked',on?'true':'false')}
 var info=document.getElementById('nbLibSelInfo'),btn=document.getElementById('orchLibConfirm'),n=orch._nbLibSelected.size;
 if(info)info.textContent='已选 '+n+' 位';if(btn)btn.disabled=n===0;
}
function switchNbTab(tab){
 var ov=document.getElementById('orchBotOverlay');if(!ov)return;
 tab='library';orch._nbTab=tab;
 closeNbSkillPop(false);closeNbExpList(false);
 var lp=document.getElementById('nbLibPanel'),cp=document.getElementById('nbCreatePanel'),lf=document.getElementById('nbFootLibrary'),cf=document.getElementById('nbFootCreate');
 if(lp)lp.hidden=false;if(cp)cp.hidden=true;if(lf)lf.hidden=false;if(cf)cf.hidden=true;
 var sub=document.getElementById('orchNbSub');
 if(sub)sub.textContent='从 Bot 工坊已配置好的 Bot 中勾选导入，一次可导入多位';
 renderNbLibList();
}
function renderNbLibList(){
 var box=document.getElementById('nbLibList');if(!box)return;
 var p=proj(),lib=window.YanbanBotHub?window.YanbanBotHub.list():[],q=String((document.getElementById('nbLibSearch')||{}).value||'').trim().toLowerCase();
 var sel=orch._nbLibSelected||(orch._nbLibSelected=new Set());
 var shown=lib.filter(function(t){return !q||(String(t.name||'')+' '+String(t.role||'')+' '+(Array.isArray(t.skills)?t.skills.join(' '):'')).toLowerCase().indexOf(q)!==-1});
 var info=document.getElementById('nbLibAvailInfo'),avail=nbSelectableIds();
 if(info)info.textContent='Bot 工坊共 '+lib.length+' 位 · '+(q?'匹配 '+shown.length+' 位':'可直接导入 '+avail.length+' 位');
 box.innerHTML=shown.length?shown.map(function(t){
  var used=nbTemplateInProject(t,p),on=sel.has(String(t.id))&&!used,sk=Array.isArray(t.skills)?t.skills:[],mTxt=t.modelName||'自动分配模型',permTxt={readonly:'只读',confirm:'改前确认',full:'可读写'}[t.permission||'confirm'];
  var caps=sk.slice(0,2).map(function(s){return '<span class="orch-lib-cap">'+esc(s)+'</span>'}).join('')+(sk.length>2?'<span class="orch-lib-cap">+'+(sk.length-2)+'</span>':'')+(t.expertName?'<span class="orch-lib-cap">'+esc(t.expertName)+'</span>':'');
  return '<div class="orch-lib-row'+(on?' is-sel':'')+(used?' is-used':'')+'" data-nb-lib-row="'+esc(t.id)+'" role="checkbox" aria-checked="'+(on?'true':'false')+'">'+
   '<input type="checkbox" data-nb-lib-check="'+esc(t.id)+'"'+(on?' checked':'')+(used?' disabled':'')+' aria-label="选择 '+esc(t.name)+'">'+
   '<span class="orch-avatar" data-tone="'+(Number(t.tone)%6||0)+'">'+esc(String(t.name||'助').slice(0,1))+'</span>'+
   '<div class="orch-lib-main"><div class="orch-lib-title"><b>'+esc(t.name)+'</b><span>'+esc(t.role||'助手')+'</span></div><div class="orch-lib-sub">'+esc(mTxt)+' · '+permTxt+(t.effort?' · '+esc(t.effort):'')+'</div>'+(caps?'<div class="orch-lib-caps">'+caps+'</div>':'')+'</div>'+
   (used?'<span class="orch-lib-used">已在项目</span>':'<span class="orch-lib-pickmark">'+(on?'✓':'')+'</span>')+
  '</div>';
 }).join(''):'<div class="orch-lib-empty">'+(lib.length?'没有匹配的 Bot，换个关键词试试。':'Bot 工坊还是空的，先去工坊创建并配置好 Bot。')+(lib.length?'':'<div style="margin-top:12px"><button type="button" class="orch-btn-primary" id="nbEmptyGoHub">去 Bot 工坊新建 Bot</button></div>')+'</div>';
 box.querySelectorAll('.orch-lib-row').forEach(function(r){r.setAttribute('tabindex','0')});
 var infoEl=document.getElementById('nbLibSelInfo'),btn=document.getElementById('orchLibConfirm');
 if(infoEl)infoEl.textContent='已选 '+sel.size+' 位';if(btn)btn.disabled=sel.size===0;
}
function confirmLibraryPick(){
 var p=proj();if(!p)return;
 var ids=Array.from(orch._nbLibSelected||[]),lib=window.YanbanBotHub?window.YanbanBotHub.list():[];
 var picked=lib.filter(function(t){return ids.indexOf(String(t.id))>=0});
 if(!picked.length){toast('请先勾选要加入的 Bot');return}
 var res=addGlobalBotsToProject(picked,p,{attachWindow:true});
 closeBotModal();
  if(res.skipped.length)toast('已导入 '+res.added.length+' 位 Bot，跳过 '+res.skipped.length+' 位已在项目中的成员');
  else toast('已从 Bot 工坊导入 '+res.added.length+' 位 Bot');
}
function addGlobalBotsToProject(templates,p,opts){
 opts=opts||{};if(!p||!Array.isArray(templates)||!templates.length)return {added:[],skipped:[]};
 var list=loadBots(p),isOpen=String(p.id)===String(proj()&&proj().id),added=[],skipped=[];
 templates.forEach(function(t){
  if(nbTemplateInProject(t,p)){skipped.push(t);return}
  var soul=t.soul||t.prompt||t.role||'';
  var inst={id:uid('bot'),templateId:String(t.id||''),name:t.name,role:t.role||t.name,model:t.model||'',providerKey:t.providerKey||'',modelName:t.modelName||'',agent:t.agent||'',effort:t.effort||'',permission:t.permission||'confirm',workdir:t.workdir||'',soul:soul,prompt:soul,instructions:soul,module:t.role||t.name,host:'local',hostLabel:'本机（Windows）',assignedBy:'Bot 库',status:'idle',tone:Number(t.tone)||0,skills:Array.isArray(t.skills)?t.skills.slice():[],expertType:t.expertType||'',expertId:t.expertId||'',expertName:t.expertName||'',expertPersona:t.expertPersona||''};
  list.push(normalizeBotRecord(inst));added.push(inst);
 });
 if(!added.length)return {added:added,skipped:skipped};
 saveBots(p);saveWindows(p);
 var ws=ensureProjectWindows(p),mainW=(ws.filter(function(w){return w&&w.isMain})[0]||ws[0]);
 var targetW=isOpen?activeWindow(p):mainW;
 if(targetW&&targetW.groupEnabled===true&&(opts.attachWindow||isOpen)){
  if(!targetW.botIds)targetW.botIds=[];added.forEach(function(b){if(targetW.botIds.map(String).indexOf(String(b.id))===-1)targetW.botIds.push(b.id)});
  saveWindows(p);
 }
 if(!p.groupMessages)loadGroupMsgs(p);
 var wid=targetW?targetW.id:'main';
 p.groupMessages.push({id:uid('m'),from:'system',system:true,windowId:wid,roomId:wid,text:added.length===1?('「'+added[0].name+'」已从 Bot 库加入项目团队'):('已从 Bot 库加入 '+added.length+' 位 Bot：'+added.map(function(b){return b.name}).join('、')),ts:Date.now()});saveGroupMsgs(p);
 if(isOpen&&document.getElementById('projectsPage')&&document.getElementById('projectsPage').classList.contains('orch-on')){try{render({scrollBottom:true})}catch(e){}}
 var teamOv=document.getElementById('orchBotTeamOverlay');if(teamOv&&!teamOv.hidden){try{renderBotTeam()}catch(e){}}
 return {added:added,skipped:skipped};
}
function openBotModal(){
 var ov=ensureBotOverlay(),modelSel=document.getElementById('orchBotModel'),nameInput=document.getElementById('orchBotName'),roleInput=document.getElementById('orchBotRole'),soul=document.getElementById('nbSoul');
 orch._lastFocus=document.activeElement;orch._bmReturnFocus=document.activeElement;
 orch._nbDraft={skills:[],expertType:'',expertId:'',expertName:'',expertPersona:''};
 orch._nbExpSeq=(orch._nbExpSeq||0)+1;lastExpOpts=[];
 modelSel.innerHTML=botModelOptionsFor('','');modelSel.value='';
 var agSel=document.getElementById('orchBotAgent');agSel.innerHTML=botAgentOptionsHtml('');agSel.value='';
 nameInput.value='';nameInput.dataset.autoFilled='';roleInput.value='';soul.value='';soul.dataset.touched='';clearBotNameError();
 ov.querySelectorAll('.orch-role-chip').forEach(function(c){c.classList.remove('on')});
 document.getElementById('nbPerm').value='confirm';document.getElementById('nbPermTip').textContent=PERM_TIPS_TEXT('confirm');
 var p=proj();document.getElementById('nbWorkdir').value=p?projectRoot(p):'';
 document.getElementById('orchBotToneDots').innerHTML=botToneDotsHtml(bots(p).length%6,'nbTone');
 closeNbSkillPop(false);closeNbExpList(false);renderNbSkillChips();renderNbExp();
 syncBotEffortOptions(null,'');
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 orch._nbLibSelected=new Set();
 var defaultTab='library';
 switchNbTab(defaultTab);
 ov.hidden=false;ov.classList.add('open');
 setTimeout(function(){if(defaultTab==='library'){var s=document.getElementById('nbLibSearch');if(s)s.focus()}else nameInput.focus()},30);
}
function nbDraft(){if(!orch._nbDraft)orch._nbDraft={skills:[],expertType:'',expertId:'',expertName:'',expertPersona:''};return orch._nbDraft}
function renderNbSkillChips(){
 var d=nbDraft(),chips=document.getElementById('nbSkillChips'),cnt=document.getElementById('nbSkillCount');
 if(cnt)cnt.textContent='已选 '+d.skills.length+' 项';
 if(chips)chips.innerHTML=d.skills.length?d.skills.map(function(n){return '<span class="obs-chip"><span>'+esc(n)+'</span><button type="button" class="obs-chip-x" data-nb-skill-del="'+esc(n)+'" aria-label="移除技能 '+esc(n)+'">×</button></span>'}).join(''):'<span class="obs-skill-empty">暂未选择技能</span>';
 document.querySelectorAll('#nbSkillList input[data-nb-skill-name]').forEach(function(ck){ck.checked=d.skills.indexOf(ck.getAttribute('data-nb-skill-name'))>=0});
 var fc=document.querySelector('[data-nb-skill-foot-cnt]');if(fc)fc.textContent='已选 '+d.skills.length+' 项';
}
function renderNbSkillList(query){
 var list=document.getElementById('nbSkillList');if(!list)return;
 var sk=nbDraft().skills,q=String(query||'').trim().toLowerCase(),sameQ=list._lastQ===q,keepTop=sameQ?list.scrollTop:0;
 list._lastQ=q;
 var opts=(skillCache||[]).filter(function(o){return !q||(o.name+' '+(o.label||'')+' '+o.desc).toLowerCase().indexOf(q)!==-1}).slice(0,30);
 list.innerHTML=opts.length?opts.map(function(o){
  return '<label class="obs-skill-opt"><input type="checkbox" data-nb-skill-name="'+esc(o.name)+'"'+(sk.indexOf(o.name)>=0?' checked':'')+'><span class="obs-skill-opt-txt"><b>'+esc(o.label || o.name)+'</b><small>'+esc(o.desc)+'</small></span></label>';
 }).join(''):'<div class="obs-skill-none">'+(skillCache&&skillCache.length?'无匹配技能':'正在读取技能库…')+'</div>';
 list.scrollTop=keepTop;
}
function openNbSkillPop(){
 var pop=document.getElementById('nbSkillPop'),btn=document.getElementById('nbAddSkill');if(!pop||!btn)return;
 closeNbExpList(false);pop.hidden=false;btn.setAttribute('aria-expanded','true');var nsl=document.getElementById('nbSkillList');if(nsl){nsl._lastQ=null;nsl.scrollTop=0}renderNbSkillList('');
 loadSkills().then(function(){if(!pop.hidden){var s=document.getElementById('nbSkillSearch');renderNbSkillList(s?s.value:'');renderNbSkillChips()}});
}
function closeNbSkillPop(focusBack){
 var pop=document.getElementById('nbSkillPop'),btn=document.getElementById('nbAddSkill');
 if(pop)pop.hidden=true;if(btn)btn.setAttribute('aria-expanded','false');
}
function nbRenderExpCard(b,card){
 if(!card)return;
 var mode=b.expertType||'';
 if(mode==='')card.innerHTML='<span class="obs-exp-none-tip">不指定专家，按 Bot 自身角色与提示词执行</span>';
 else if(b.expertId)card.innerHTML='<div class="obs-exp-card-in"><span class="obs-exp-ava">'+esc(String(b.expertName||'专').slice(0,1))+'</span><div class="obs-exp-card-main"><b>'+esc(b.expertName||b.expertId)+'</b><small>'+(mode==='team'?'专家团':'专家')+'</small></div><button type="button" class="obs-exp-clear" id="nbExpClear">清除</button></div>';
 else card.innerHTML='<span class="obs-exp-none-tip">暂未选择，请点击上方选择</span>';
}
function renderNbExp(){
 var d=nbDraft(),seg=document.getElementById('nbExpSeg');
 if(seg)seg.querySelectorAll('[data-nb-exp-mode]').forEach(function(btn){var on=(btn.getAttribute('data-nb-exp-mode')||'')===(d.expertType||'');btn.classList.toggle('is-active',on);btn.classList.toggle('on',on);btn.setAttribute('aria-pressed',on?'true':'false')});
 var pk=document.getElementById('nbExpPicker');if(pk)pk.hidden=!d.expertType;
 var tt=document.getElementById('nbExpTriggerTxt');if(tt)tt.textContent=d.expertName||(d.expertType==='team'?'选择一个专家团…':'选择一位专家…');
 nbRenderExpCard(d,document.getElementById('nbExpCard'));
}
function closeNbExpList(){
 var list=document.getElementById('nbExpList'),trg=document.getElementById('nbExpTrigger');
 if(list)list.hidden=true;if(trg)trg.setAttribute('aria-expanded','false');
}
function openNbExpList(fromRetry){
 var d=nbDraft(),mode=d.expertType||'expert',list=document.getElementById('nbExpList'),trg=document.getElementById('nbExpTrigger');
 if(!list||!trg)return;
 closeNbSkillPop(false);list.hidden=false;trg.setAttribute('aria-expanded','true');
 list.innerHTML='<div class="obs-exp-loading">正在读取专家库…</div>';
 var seq=++orch._nbExpSeq,forMode=mode;
 loadExperts().then(function(data){
  if(seq!==orch._nbExpSeq||nbDraft().expertType!==forMode)return;
  var list2=document.getElementById('nbExpList'),ov=document.getElementById('orchBotOverlay');if(!list2||!ov||ov.hidden)return;
  var arr=(forMode==='team'?data.teams:data.experts)||[];lastExpOpts=arr;
  if(!arr.length){list2.innerHTML='<div class="obs-exp-none-tip" style="padding:10px">暂无可选'+(forMode==='team'?'专家团':'专家')+'</div>';return}
  list2.innerHTML=expOptionRowsHtml(arr,forMode,nbDraft().expertId||'');
 }).catch(function(){if(seq===orch._nbExpSeq)list.innerHTML='<div class="obs-exp-fail" style="padding:10px 8px;font-size:12px;color:#C04545">专家库读取失败</div><button type="button" class="obs-exp-retry nb-exp-retry" style="margin:4px 8px 8px">重试</button>'});
}
function nbClearExpert(){
 var d=nbDraft(),listEl=document.getElementById('nbExpList'),wasOpen=listEl&&!listEl.hidden;
 d.expertId='';d.expertName='';d.expertPersona='';
 if(!wasOpen)d.expertType='';
 renderNbExp();
 if(wasOpen){
  if(listEl)listEl.querySelectorAll('.obs-exp-opt.is-sel').forEach(function(el){el.classList.remove('is-sel');el.setAttribute('aria-pressed','false')});
  return;
 }
 orch._nbExpSeq=(orch._nbExpSeq||0)+1;closeNbExpList();renderNbExp();
}
function nbExpModeClick(mode){
 var d=nbDraft(),cur=d.expertType||'';
 if(mode===cur){if(mode)openNbExpList(false);return}
 if(mode===''){nbClearExpert();return}
 d.expertId='';d.expertName='';d.expertPersona='';d.expertType=mode;renderNbExp();openNbExpList(false);
}
function nbPickExpert(id){
 var d=nbDraft(),mode=d.expertType||'expert',item=null;
 for(var i=0;i<lastExpOpts.length;i++)if(String(lastExpOpts[i].id||lastExpOpts[i].name)===String(id)){item=lastExpOpts[i];break}
 if(!item)item={id:id,name:id};
 d.expertId=String(item.id||item.name);d.expertName=String(item.name||item.id);d.expertType=mode;
 d.expertPersona=mode==='expert'?String(item.persona||item.intro||item.desc||item.description||'').slice(0,2000):'';
 renderNbExp();syncExpListSelection(document.getElementById('nbExpList'),d.expertId);
}
function closeBotModal(silent){
 closeNbSkillPop(false);closeNbExpList(false);orch._nbExpSeq=(orch._nbExpSeq||0)+1;orch._nbDraft=null;
 var ov=document.getElementById('orchBotOverlay');
 var focusWasIn=!!(ov&&!ov.hidden&&ov.contains(document.activeElement));
 if(!ov||ov.hidden){if(!silent)restoreBotFocus();return}
 ov.hidden=true;ov.classList.remove('open');
 if(!silent)restoreBotFocus();
 var teamOv=document.getElementById('orchBotTeamOverlay');
 if(teamOv&&!teamOv.hidden){renderBotTeam();if(!silent&&focusWasIn){var nb=document.getElementById('obtNewBot');if(nb)nb.focus()}}
}
function restoreBotFocus(){
 var last=orch._bmReturnFocus||orch._lastFocus;orch._bmReturnFocus=null;orch._lastFocus=null;
 if(last&&last.isConnected&&last.getClientRects().length>0&&typeof last.focus==='function'){try{last.focus();return}catch(e){}}
 var add=document.getElementById('orchAdd');if(add)try{add.focus()}catch(e){}
}
function confirmBotModal(){
 var p=proj();if(!p)return;
 var nameInput=document.getElementById('orchBotName'),roleVal=document.getElementById('orchBotRole').value.trim(),name=nameInput.value.trim()||roleVal,err=document.getElementById('orchBotNameErr');
 if(!name){nameInput.style.boxShadow='0 0 0 3px rgba(214,69,69,.35)';if(err)err.style.display='block';nameInput.focus();return}
 var role=roleVal||name,entry=entryForChatId(document.getElementById('orchBotModel').value),effortRow=document.getElementById('orchBotEffortRow');
 var soul=document.getElementById('nbSoul').value.trim()||ROLE_PROMPTS[role]||role,wd=normSlashes(document.getElementById('nbWorkdir').value);
 if(wd===normSlashes(projectRoot(p)))wd='';
 var ag=document.getElementById('orchBotAgent').value||'',toneDot=document.querySelector('#orchBotToneDots [data-tone].on'),d=nbDraft();
 var perm=document.getElementById('nbPerm').value||'confirm';
 var bot={id:uid('bot'),name:name,role:role,agent:ag,model:entry?entry.chatId:'',providerKey:entry?entry.providerKey:'',modelName:entry?entry.modelName:'',effort:(!entry||effortRow.hidden)?'':document.getElementById('orchBotEffort').value,permission:perm,workdir:wd,soul:soul,instructions:soul,prompt:soul,module:role,host:'local',hostLabel:'本机（Windows）',assignedBy:'主人手动建',status:'idle',tone:toneDot?(Number(toneDot.getAttribute('data-tone'))||0):bots(p).length%6,skills:(d.skills||[]).slice(),expertType:d.expertId?d.expertType:'',expertId:d.expertId||'',expertName:d.expertName||'',expertPersona:d.expertType==='expert'?(d.expertPersona||''):''};
 bots(p).push(bot);
 var ar=activeWindow(p);
 if(ar&&ar.groupEnabled===true){if(!ar.botIds)ar.botIds=[];if(ar.botIds.indexOf(bot.id)===-1)ar.botIds.push(bot.id)}
 saveBots(p);saveWindows(p);closeBotModal();
 if(!p.groupMessages)loadGroupMsgs(p);
 var wid=ar?ar.id:String(orch.activeRoomId||'main');
 p.groupMessages.push({id:uid('m'),from:'system',system:true,windowId:wid,roomId:wid,text:ar&&ar.groupEnabled?('「'+name+'」已加入窗口「'+ar.name+'」'):('「'+name+'」已加入项目团队（当前为普通对话窗口，未自动开启群聊）'),ts:Date.now()});saveGroupMsgs(p);
 var alsoLib=document.getElementById('nbAlsoSaveLib');
 if(alsoLib&&alsoLib.checked&&window.YanbanBotHub&&typeof window.YanbanBotHub.addFromBots==='function'){
  window.YanbanBotHub.addFromBots([bot]);toast('「'+name+'」已加入当前项目，并同步保存到 Bot 库');
 }else toast(ar&&ar.groupEnabled?('「'+name+'」已加入窗口「'+ar.name+'」'):'已加入项目 Bot 团队（当前普通窗口未开启群聊）');
 var teamOv2=document.getElementById('orchBotTeamOverlay');if(teamOv2&&!teamOv2.hidden){var nb2=document.getElementById('obtNewBot');if(nb2&&document.activeElement===document.body)nb2.focus()}
}

/* ---------- 窗口设置弹窗 #orchRoomMgrOverlay 与删除确认 ---------- */
function ensureRoomMgrOverlay(){
 var ov=document.getElementById('orchRoomMgrOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-rm-mask';ov.id='orchRoomMgrOverlay';ov.hidden=true;
 ov.innerHTML='<div class="orch-rm-modal orch-rm-single win-settings-modal" role="dialog" aria-modal="true" aria-labelledby="orchRmTitle">'+
  '<button type="button" class="orch-rm-x" id="orchRmClose" aria-label="关闭">×</button>'+
  '<h3 id="orchRmTitle">窗口设置</h3>'+
  '<p class="orch-rm-sub">窗口名称、消息与产物相互独立；项目 Bot 池、模型和思考档位全项目共享。</p>'+
  '<div class="orch-rm-body">'+
   '<label class="orch-rm-label" for="orchRmName">窗口名称</label><input class="orch-rm-input" id="orchRmName" type="text" maxlength="40" placeholder="输入窗口名称">'+
   '<div class="orch-rm-err" id="orchRmErr" role="alert" style="display:none"></div>'+
   '<label class="orch-rm-label" for="orchRmGoal">目标 / 主题</label><input class="orch-rm-input" id="orchRmGoal" type="text" maxlength="120" placeholder="一句话说明本窗口要完成什么（可留空）">'+
   '<div class="win-grp-box" id="orchWinGrpBox"></div>'+
   '<div class="orch-rm-members-sec" id="orchRmMembersSec">'+
    '<div class="orch-rm-members-head"><span id="orchRmMembersLabel">群成员</span><span><button type="button" class="pjw-link-btn" id="orchRmPickAll">全选</button> <span id="orchRmCount"></span></span></div>'+
    '<div class="win-grp-disabled-tip" id="orchRmDisabledTip" hidden>启用群聊后可勾选群成员</div>'+
    '<div class="orch-rm-pick-list" id="orchRmMembers"></div>'+
    '<p class="orch-rm-tip">提示：成员模型与思考档位可在输入框上方「发给」面板或成员设置（右上角齿轮）中修改，保存后实时同步。</p>'+
   '</div>'+
  '</div>'+
  '<div class="orch-rm-foot"><button type="button" class="win-del-btn" id="orchWinDelete">删除窗口</button><div class="orch-rm-foot-r"><button type="button" class="orch-btn-ghost" id="orchRmCancel">取消</button><button type="button" class="pjw-btn-pri orch-btn-primary" id="orchRmSaveRoom">保存窗口设置</button></div></div>'+
 '</div>';
 document.body.appendChild(ov);
 ov.addEventListener('input',function(e){if(e.target&&e.target.id==='orchRmName')showRmErr('')});
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(e.target===ov){closeRoomMgr();return}
  if(t.closest('#orchRmClose')||t.closest('#orchRmCancel')){closeRoomMgr();return}
  if(t.closest('#orchWinEnableGroup')){var mid=orch._roomMgr&&orch._roomMgr.windowId;enableWindowGroup(mid);return}
  if(t.closest('#orchWinDelete')){requestDeleteWindow();return}
  var pick=t.closest('[data-rm-bot]');
  if(pick){
   if(pick.disabled)return;
   var mgr=orch._roomMgr;if(!mgr||!mgr.working.groupEnabled)return;
   var bid=String(pick.getAttribute('data-rm-bot')),ids=(mgr.working.botIds||[]).map(String),ix=ids.indexOf(bid);
   if(ix>=0)ids.splice(ix,1);else ids.push(bid);
   mgr.working.botIds=ids;
   var on=ids.indexOf(bid)!==-1;
   pick.classList.toggle('on',on);pick.setAttribute('aria-pressed',on?'true':'false');
   var ck=pick.querySelector('.orch-rm-check');if(ck)ck.textContent=on?'✓':'';
   updateRmCount();return;
  }
  if(t.closest('#orchRmPickAll')){
   var curP=orch._roomMgr&&orch._roomMgr.working;if(!curP||!curP.groupEnabled)return;
   syncRmNameGoal();
   var poolIds=bots(proj()).map(function(b){return String(b.id)});
   var curIds=(curP.botIds||[]).map(String),allOn=poolIds.length>0&&poolIds.every(function(id){return curIds.indexOf(id)!==-1});
   curP.botIds=allOn?[]:poolIds.slice();renderRoomMgr();
   var pa=document.getElementById('orchRmPickAll');if(pa)pa.focus();
   return;
  }
  if(t.closest('#orchRmSaveRoom')){saveRoomMgr();return}
 });
 document.addEventListener('keydown',function(e){
  if(ov.hidden||e.key!=='Tab')return;
  if(topModal()!==ov)return;
  var modal=ov.querySelector('.win-settings-modal');if(modal)trapFocusIn(modal,e);
 },true);
 return ov;
}
function ensureWinConfirmOverlay(){
 var ov=document.getElementById('orchWinConfirmOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-rm-mask win-confirm-mask';ov.id='orchWinConfirmOverlay';ov.hidden=true;
 ov.innerHTML='<div class="win-confirm-modal" role="alertdialog" aria-modal="true" aria-labelledby="orchWinConfirmTitle" aria-describedby="orchWinConfirmDesc">'+
  '<h3 id="orchWinConfirmTitle"></h3>'+
  '<p id="orchWinConfirmDesc">删除后将从标签栏移除该窗口，且不再显示该窗口的聊天记录。项目 Bot 团队与文件夹不会被删除，已产出的文件仍保留在资料库。</p>'+
  '<div class="win-confirm-acts"><button type="button" class="orch-btn-ghost" id="orchWinCancelDel">取消</button><button type="button" class="win-del-confirm-btn" id="orchWinConfirmDel">删除窗口</button></div>'+
 '</div>';
 document.body.appendChild(ov);
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(t.closest('#orchWinCancelDel')){closeWinConfirm();return}
  if(t.closest('#orchWinConfirmDel')){confirmDeleteWindow();return}
 });
 document.addEventListener('keydown',function(e){
  if(ov.hidden||e.key!=='Tab')return;
  if(topModal()!==ov)return;
  var modal=ov.querySelector('.win-confirm-modal');if(modal)trapFocusIn(modal,e);
 },true);
 return ov;
}
function trapFocusIn(container,e){
 var focusables=Array.from(container.querySelectorAll('button,input,select,textarea,[tabindex]:not([tabindex="-1"])')).filter(function(n){return !n.disabled&&n.getClientRects().length>0});
 if(!focusables.length){e.preventDefault();return}
 var first=focusables[0],last=focusables[focusables.length-1],active=document.activeElement;
 if(!container.contains(active)){e.preventDefault();try{(e.shiftKey?last:first).focus()}catch(err){}return}
 if(e.shiftKey&&active===first){e.preventDefault();last.focus()}
 else if(!e.shiftKey&&active===last){e.preventDefault();first.focus()}
}
function openRoomMgr(windowId){
 var p=proj();if(!p)return;
 ensureProjectWindows(p);
 var w=windowId?findWindow(p,windowId):activeWindow(p);if(!w)w=activeWindow(p);if(!w)return;
 var ov=ensureRoomMgrOverlay();
 if(ov.hidden)orch._lastFocus=document.activeElement;
 orch._roomMgr={windowId:String(w.id),working:deepCopy(w)};
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 ov.hidden=false;ov.classList.add('open');
 renderRoomMgr();
 setTimeout(function(){var n=document.getElementById('orchRmName');if(n&&ov&&!ov.hidden){n.focus()}},20);
}
function closeRoomMgr(silent){
 var ov=document.getElementById('orchRoomMgrOverlay');
 if(ov){ov.hidden=true;ov.classList.remove('open')}
 orch._roomMgr=null;
 if(!silent){
  try{render()}catch(e){}
  restoreRoomFocus();
 }
}
function restoreRoomFocus(){
 var last=orch._lastFocus;orch._lastFocus=null;
 if(last&&last.isConnected&&last.offsetParent!==null){try{last.focus();return}catch(e){}}
 var st=document.getElementById('orchRoomSettings');
 if(st&&st.isConnected){try{st.focus();return}catch(e){}}
 focusActiveWinTab();
}
function syncRmNameGoal(){
 var mgr=orch._roomMgr;if(!mgr||!mgr.working)return;
 var nameEl=document.getElementById('orchRmName'),goalEl=document.getElementById('orchRmGoal');
 if(nameEl)mgr.working.name=nameEl.value;
 if(goalEl)mgr.working.goal=goalEl.value;
}
function showRmErr(msg){
 var err=document.getElementById('orchRmErr'),inp=document.getElementById('orchRmName');
 if(err){err.textContent=msg||'';err.style.display=msg?'block':'none'}
 if(inp)inp.setAttribute('aria-invalid',msg?'true':'false');
}
function updateRmCount(){
 var c=document.getElementById('orchRmCount');if(c)c.textContent='已选 '+document.querySelectorAll('#orchRmMembers .orch-rm-pick[aria-pressed="true"]:not(:disabled)').length+' 位';
}
function renderRoomMgr(){
 var p=proj(),mgr=orch._roomMgr;if(!p||!mgr||!mgr.working)return;
 var sel=mgr.working,grp=sel.groupEnabled===true;
 var nameEl=document.getElementById('orchRmName'),goalEl=document.getElementById('orchRmGoal');
 if(nameEl&&document.activeElement!==nameEl)nameEl.value=sel.name||'';
 else if(nameEl&&sel.name===undefined)nameEl.value='';
 if(goalEl&&document.activeElement!==goalEl)goalEl.value=sel.goal||'';
 var box=document.getElementById('orchWinGrpBox');
 if(box){
  if(!grp)box.innerHTML='<p class="win-grp-desc">开启后本窗口固定为一个 Bot 群聊，开启后不能改回普通对话；其他窗口不受影响</p><button id="orchWinEnableGroup" class="orch-btn-primary" type="button">启用群聊</button>';
  else box.innerHTML='<div class="win-grp-on-row"><span class="win-grp-badge">已开启群聊</span><span class="win-grp-on-desc">每个窗口最多一个群聊；进入本窗口即进入该群聊</span></div>';
 }
 var sec=document.getElementById('orchRmMembersSec');if(sec)sec.classList.toggle('is-disabled',!grp);
 var tip=document.getElementById('orchRmDisabledTip');if(tip)tip.hidden=grp;
 var pa=document.getElementById('orchRmPickAll');if(pa)pa.disabled=!grp;
 var ml=document.getElementById('orchRmMembersLabel');if(ml)ml.textContent=grp?'群成员':'成员（普通对话不启用群成员）';
 var ids=(sel.botIds||[]).map(String);
 var listEl=document.getElementById('orchRmMembers');
 listEl.innerHTML=bots(p).map(function(b){
  var on=ids.indexOf(String(b.id))!==-1;
  return '<button type="button" class="orch-rm-pick'+(on&&grp?' on':'')+'" data-rm-bot="'+esc(b.id)+'" aria-pressed="'+(on?'true':'false')+'"'+(grp?'':' disabled')+'><span class="orch-rm-check">'+(on&&grp?'✓':'')+'</span><span class="orch-rm-pick-name">'+esc(b.name)+'<small>'+esc(b.role||'')+'</small></span></button>';
 }).join('')||'<div class="orch-dim" style="font-size:12px;padding:6px 0">项目暂无 Bot，可先关闭窗口点「＋ 导入 Bot」从 Bot 工坊导入。</div>';
 updateRmCount();
 var ws=ensureProjectWindows(p),delBtn=document.getElementById('orchWinDelete');
 if(delBtn){delBtn.disabled=ws.length<=1;delBtn.title=ws.length<=1?'项目至少保留 1 个窗口':'删除当前窗口（不删除项目 Bot 与文件）'}
 if(!grp)showRmErr('');
}
function saveRoomMgr(){
 var p=proj(),mgr=orch._roomMgr;if(!p||!mgr)return;
 syncRmNameGoal();
 var nameEl=document.getElementById('orchRmName'),goalEl=document.getElementById('orchRmGoal');
 var name=nameEl?nameEl.value.trim():'';
 if(!name){showRmErr('请输入窗口名称');if(nameEl)nameEl.focus();return}
 var ws=ensureProjectWindows(p),target=null;
 for(var i=0;i<ws.length;i++)if(String(ws[i].id)===String(mgr.windowId))target=ws[i];
 if(!target){closeRoomMgr();toast('该窗口已不存在');return}
 var dup=ws.some(function(o){return String(o.id)!==String(target.id)&&String(o.name||'').trim().toLowerCase()===name.toLowerCase()});
 if(dup){showRmErr('已有同名窗口，请使用其他名称');if(nameEl)nameEl.focus();return}
 target.name=name;
 target.goal=goalEl?String(goalEl.value||''):String(mgr.working.goal||'');
 if(target.groupEnabled===true)target.botIds=(mgr.working.botIds||[]).map(String);
 saveWindows(p);
 closeRoomMgr(true);render();
 focusActiveWinTab();
 toast('窗口设置已保存');
}
function requestDeleteWindow(){
 var p=proj(),mgr=orch._roomMgr;if(!p||!mgr)return;
 var ws=ensureProjectWindows(p);
 if(ws.length<=1){toast('项目至少保留 1 个窗口，无法删除');return}
 var w=findWindow(p,mgr.windowId);if(!w){closeRoomMgr();return}
 syncRmNameGoal();
 var nameEl=document.getElementById('orchRmName');
 var shownName=(nameEl&&nameEl.value.trim())||w.name;
 var ov=ensureWinConfirmOverlay();
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 ov._targetWindowId=String(w.id);ov._originName=w.name;
 document.getElementById('orchWinConfirmTitle').textContent='删除窗口「'+shownName+'」？';
 ov.hidden=false;ov.classList.add('open');
 setTimeout(function(){var c=document.getElementById('orchWinCancelDel');if(c&&ov&&!ov.hidden)c.focus()},20);
}
function closeWinConfirm(silent){
 var ov=document.getElementById('orchWinConfirmOverlay');
 var wasOpen=ov&&!ov.hidden;
 if(ov){ov.hidden=true;ov.classList.remove('open')}
 if(!silent&&wasOpen){var del=document.getElementById('orchWinDelete');if(del&&!del.disabled)try{del.focus()}catch(e){}}
}
function confirmDeleteWindow(){
 var p=proj();if(!p)return;
 var ws=ensureProjectWindows(p);
 if(ws.length<=1){closeWinConfirm(true);toast('项目至少保留 1 个窗口，无法删除');return}
 var ov=ensureWinConfirmOverlay(),wid=String(ov._targetWindowId||'');
 var oldIdx=-1;
 for(var i=0;i<ws.length;i++)if(String(ws[i].id)===wid){oldIdx=i;break}
 if(oldIdx<0){closeWinConfirm(true);closeRoomMgr();render();return}
 var target=ws[oldIdx],tname=target.name;
 var tombs=loadTombstones(p.id);tombs.push({id:target.id,name:target.name,deletedAt:Date.now()});saveTombstones(p.id,tombs);
 ws.splice(oldIdx,1);p.windows=ws;p.rooms=ws;
 saveWindows(p);
 delete orch._drafts[draftKeyOf(p.id,wid)];
 var rmap=recMapFor(p);if(rmap&&Object.prototype.hasOwnProperty.call(rmap,wid)){delete rmap[wid];saveRecMap(p)}
 var newWs=ensureProjectWindows(p);
 if(String(orch.activeRoomId)===wid){
  var ni=Math.min(oldIdx,newWs.length-1);if(ni<0)ni=0;
  orch.activeRoomId=orch.activeWindowId=newWs[ni].id;
  try{localStorage.setItem(activeWinStorageKey(p.id),String(orch.activeRoomId))}catch(e){}
 }
 closeWinConfirm(true);closeRoomMgr(true);render();focusActiveWinTab();
 toast('已删除窗口「'+tname+'」，产出文件仍保留在资料库');
}
function createWindow(name){
 var p=proj();if(!p)return null;
 var ws=ensureProjectWindows(p);
 var base=(name&&String(name).trim())?String(name).trim():'新窗口';
 var used={};ws.forEach(function(w){used[String(w.name).trim().toLowerCase()]=true});
 var finalName=base,n=2;
 if(!name){while(used[finalName.toLowerCase()]){finalName='新窗口 '+n;n++}}
 else if(used[finalName.toLowerCase()]){while(used[finalName.toLowerCase()]){finalName=base+' '+n;n++}}
 var w={id:uid('win'),name:finalName,goal:'',groupEnabled:false,botIds:bots(p).map(function(b){return String(b.id)}),connectors:[],createdAt:Date.now(),isMain:false};
 ws.push(w);p.windows=ws;p.rooms=ws;
 saveWindows(p);
 switchWindow(w.id);
 openRoomMgr(w.id);
 setTimeout(function(){var nm=document.getElementById('orchRmName');if(nm){nm.focus();try{nm.select()}catch(e){}}},30);
 toast('已创建新窗口，可直接修改名称');
 return w;
}
function enableWindowGroup(windowId){
 var p=proj();if(!p)return null;
 ensureProjectWindows(p);
 var w=findWindow(p,windowId||orch.activeRoomId);if(!w)return null;
 if(w.groupEnabled===true){switchWindow(w.id);return w}
 w.groupEnabled=true;
 w.botIds=bots(p).map(function(b){return String(b.id)});
 saveWindows(p);
 if(orch._roomMgr&&String(orch._roomMgr.windowId)===String(w.id)){orch._roomMgr.working.groupEnabled=true;syncRmNameGoal()}
 render();
 var ov=document.getElementById('orchRoomMgrOverlay');
 if(ov&&!ov.hidden&&orch._roomMgr){renderRoomMgr()}
 toast('已开启群聊，后续不能改回普通对话');
 return w;
}
/* ---------- Bot 设置弹窗（与成员卡、「发给谁」面板实时同步） ---------- */
function gearIconSvg(){return '<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="3"/><path d="M19.4 15a1.65 1.65 0 0 0 .33 1.82l.06.06a2 2 0 1 1-2.83 2.83l-.06-.06a1.65 1.65 0 0 0-1.82-.33 1.65 1.65 0 0 0-1 1.51V21a2 2 0 1 1-4 0v-.09A1.65 1.65 0 0 0 9 19.4a1.65 1.65 0 0 0-1.82.33l-.06.06a2 2 0 1 1-2.83-2.83l.06-.06A1.65 1.65 0 0 0 4.68 15a1.65 1.65 0 0 0-1.51-1H3a2 2 0 1 1 0-4h.09A1.65 1.65 0 0 0 4.6 9a1.65 1.65 0 0 0-.33-1.82l-.06-.06a2 2 0 1 1 2.83-2.83l.06.06A1.65 1.65 0 0 0 9 4.68a1.65 1.65 0 0 0 1-1.51V3a2 2 0 1 1 4 0v.09a1.65 1.65 0 0 0 1 1.51 1.65 1.65 0 0 0 1.82-.33l.06-.06a2 2 0 1 1 2.83 2.83l-.06.06A1.65 1.65 0 0 0 19.4 9a1.65 1.65 0 0 0 1.51 1H21a2 2 0 1 1 0 4h-.09a1.65 1.65 0 0 0-1.51 1z"/></svg>'}
function ensureBotSettingsOverlay(){
 var ov=document.getElementById('orchBotSettingsOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-modal-mask orch-bs-mask';ov.id='orchBotSettingsOverlay';ov.hidden=true;
 ov.innerHTML='<div class="orch-bs-modal" role="dialog" aria-modal="true" aria-labelledby="orchBsTitle">'+
  '<div class="orch-bs-head"><div class="orch-bs-head-t"><h3 id="orchBsTitle">Bot 设置</h3><p>修改立即保存，与成员卡、「发给谁」面板同步；下一轮任务即按新配置执行</p></div><button type="button" class="orch-bm-x" id="obsClose" aria-label="关闭">×</button></div>'+
  '<div class="orch-bs-body">'+
   '<div class="obs-scope-note">技能与专家属于当前 Bot，在任何窗口使用它都生效；连接器在窗口内由所有成员共享。</div>'+
   '<div class="orch-bs-grid2"><div class="orch-f-row"><label class="orch-f-label" for="obsName">名称</label><input id="obsName" class="orch-f-input" maxlength="24"></div><div class="orch-f-row"><label class="orch-f-label" for="obsRole">角色</label><input id="obsRole" class="orch-f-input" maxlength="24"></div></div>'+
   '<div class="orch-bs-grid2"><div class="orch-f-row"><label class="orch-f-label" for="obsAgent">执行器 / Agent</label><select id="obsAgent" class="orch-f-input orch-f-select"></select></div><div class="orch-f-row"><label class="orch-f-label" for="obsModel">绑定模型</label><select id="obsModel" class="orch-f-input orch-f-select"></select></div></div>'+
   '<div class="orch-bs-grid2"><div class="orch-f-row" id="obsEffortWrap"></div><div class="orch-f-row"><span class="orch-f-label">头像色调</span><div id="obsToneDots"></div></div></div>'+
   '<div class="orch-f-row"><label class="orch-f-label" for="obsWorkdir">工作文件夹</label><div class="orch-workdir-edit"><input id="obsWorkdir" class="orch-f-input" type="text" placeholder="跟随项目工作文件夹"><button type="button" class="orch-btn-ghost" id="obsWorkdirReset">跟随项目</button></div><p class="orch-bs-perm-tip">默认跟随项目文件夹；单独填写后仅该 Bot 使用此目录</p></div>'+
   '<div class="orch-f-row"><label class="orch-f-label" for="obsPerm">文件与工具权限</label><select id="obsPerm" class="orch-f-input orch-f-select"><option value="readonly">只读分析（不改动文件）</option><option value="confirm">修改前先确认（推荐）</option><option value="full">允许直接读写项目文件夹</option></select><p class="orch-bs-perm-tip" id="obsPermTip"></p></div>'+
   '<div class="orch-f-row"><label class="orch-f-label" for="obsSoul">职责 / 人格提示词</label><textarea id="obsSoul" class="orch-f-input orch-bs-soul" rows="4" placeholder="说明这位 Bot 负责什么、产出什么格式"></textarea></div>'+
   '<section class="obs-sec obs-skill-sec"><div class="obs-sec-head"><span class="obs-sec-title">技能</span><span class="obs-sec-count" id="obsSkillCount">已选 0 项</span></div><div class="obs-chips" id="obsSkillChips"></div><div class="obs-skill-picker" id="obsSkillPicker"><button type="button" class="obs-add-btn" id="obsAddSkill" aria-expanded="false" aria-controls="obsSkillPop">＋ 添加技能</button></div><div class="obs-skill-pop" id="obsSkillPop" hidden><div class="obs-skill-search"><input type="text" placeholder="搜索技能" autocomplete="off"></div><div class="obs-skill-list" id="obsSkillList"></div><div class="obs-skill-foot"><span data-skill-foot-cnt>已选 0 项</span><button type="button" class="obs-skill-done" id="obsSkillDone">完成</button></div></div></section>'+
   '<section class="obs-sec obs-exp-sec"><div class="obs-sec-head"><span class="obs-sec-title">专家 / 专家团</span><span class="obs-sec-count">跟随当前 Bot</span></div><div class="obs-exp-seg" id="obsExpSeg"><button type="button" data-exp-mode="" class="is-active on">不指定</button><button type="button" data-exp-mode="expert" class="">专家</button><button type="button" data-exp-mode="team" class="">专家团</button></div><div class="obs-exp-picker" id="obsExpPicker" hidden><button type="button" class="obs-exp-trigger" id="obsExpTrigger" aria-expanded="false" aria-controls="obsExpList"><span id="obsExpTriggerTxt">选择…</span><span class="obs-exp-chev">▾</span></button><div class="obs-exp-list" id="obsExpList" hidden></div></div><div class="obs-exp-card" id="obsExpCard"></div></section>'+
  '</div>'+
  '<div class="orch-bm-foot orch-bs-foot"><button type="button" class="pjw-link-btn" id="obsRemoveRoom">移出当前窗口</button><div class="orch-bs-foot-r"><button type="button" class="orch-btn-ghost" id="obsCancel">取消未保存文本</button><button type="button" class="orch-btn-primary" id="obsDone">完成</button></div></div></div>';
 document.body.appendChild(ov);
 var PERM_TIPS={readonly:'只读取和分析项目文件夹内容，不会改动或新建文件。',confirm:'修改或新建文件前先向你确认；查资料无需确认。',full:'可直接在项目文件夹内读写文件并执行分析任务。'};
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(!t.closest('#obsExpList')&&!t.closest('#obsExpTrigger')&&!t.closest('[data-exp-mode]')&&!t.closest('#obsExpClear'))closeExpList(false);
  if(t.closest('#obsSkillDone')){closeSkillPop(false);return}
  if(e.target===ov||t.closest('#obsClose')||t.closest('#obsDone')){closeBotSettings();return}
  var toneBtn=t.closest('#obsToneDots [data-tone]');
  if(toneBtn){var tb=curCfgBot(),tp=proj();if(tb){tb.tone=Number(toneBtn.getAttribute('data-tone'))||0;saveBots(tp);var td=document.getElementById('obsToneDots');if(td)td.innerHTML=botToneDotsHtml(tb.tone,'obsTone');render()}return}
  if(t.closest('#obsWorkdirReset')){var wp=proj(),wb=curCfgBot();if(wp&&wb){wb.workdir='';saveBots(wp);var wi=document.getElementById('obsWorkdir');if(wi)wi.value=projectRoot(wp);toast('已恢复跟随项目工作文件夹')}return}
  var skillX=t.closest('[data-skill-del]');
  if(skillX){var pb=curCfgBot(),sp=proj();if(pb){var delName=skillX.getAttribute('data-skill-del');pb.skills=(Array.isArray(pb.skills)?pb.skills:[]).filter(function(x){return x!==delName});saveBots(sp);renderObsSkillChips(pb)}return}
  if(t.closest('#obsAddSkill')){toggleSkillPop();return}
  var segBtn=t.closest('[data-exp-mode]');
  if(segBtn){onExpModeClick(segBtn.getAttribute('data-exp-mode')||'');return}
  if(t.closest('#obsExpClear')){clearObsExpert(true);return}
  if(t.closest('#obsExpTrigger')){toggleExpList();return}
  var expOpt=t.closest('.obs-exp-opt');
  if(expOpt){pickObsExpert(expOpt.getAttribute('data-exp-id'));return}
  if(t.closest('.obs-exp-retry')){expertsPromise=null;openExpList(true);return}
  if(t.closest('#obsCancel')){openBotSettings(orch._cfgBotId);toast('已恢复为该 Bot 当前保存的配置');return}
  if(t.closest('#obsRemoveRoom')){
   var p=proj(),id=orch._cfgBotId,r=activeWindow(p);
   if(r&&r.groupEnabled===true){r.botIds=(r.botIds||[]).filter(function(x){return String(x)!==String(id)});saveWindows(p);closeBotSettings();render();toast('已移出当前窗口（Bot 仍保留在项目团队中）')}
   return;
  }
 });
 ov.addEventListener('change',function(e){
  var t=e.target,p=proj();if(!t||!p)return;var b=bots(p).filter(function(x){return String(x.id)===String(orch._cfgBotId)})[0];if(!b)return;
  if(t.hasAttribute&&t.hasAttribute('data-skill-name')){
   var skn=t.getAttribute('data-skill-name'),arr=Array.isArray(b.skills)?b.skills.slice():[],ix=arr.indexOf(skn);
   if(t.checked&&ix===-1)arr.push(skn);else if(!t.checked&&ix!==-1)arr.splice(ix,1);
   b.skills=arr;saveBots(p);renderObsSkillChips(b);return;
  }
  if(t.id==='obsAgent'){
   var ag=t.value,list=modelsForBotAgent(ag),ok=!b.model||list.some(function(en){return en.chatId===b.model}),nm=ok?b.model:(list.length?list[0].chatId:'');
   applyBotModel(b.id,nm);b.agent=ag;saveBots(p);refreshObsEffortWrap(b);
   var ms2=document.getElementById('obsModel');if(ms2)ms2.innerHTML=botModelOptionsFor(b.model,b.agent);
   if(ms2)ms2.value=b.model||'';
   return;
  }
  if(t.id==='obsWorkdir'){b.workdir=normSlashes(t.value);saveBots(p);t.value=b.workdir||projectRoot(p);toast('已更新该 Bot 工作文件夹');return}
  if(t.id==='obsModel'){applyBotModel(b.id,t.value);b.agent='';saveBots(p);var ags=document.getElementById('obsAgent');if(ags)ags.value='';return}
  if(t.id==='obsEffort'){applyBotEffort(b.id,t.value);return}
  if(t.id==='obsPerm'){b.permission=t.value;saveBots(p);var tip=document.getElementById('obsPermTip');if(tip)tip.textContent=PERM_TIPS[b.permission]||'';toast('权限已更新');}
 });
 ov.addEventListener('input',function(e){
  var t=e.target,p=proj();if(!t||!p)return;
  if(t.closest&&t.closest('.obs-skill-search')){renderSkillList(t.value);return}
  var b=bots(p).filter(function(x){return String(x.id)===String(orch._cfgBotId)})[0];if(!b)return;
  if(t.id==='obsName'){var v=t.value.trim();if(v){b.name=v;if(!b.modelName)b.modelName=b.modelName;saveBots(p);var nm=document.querySelector('[data-member-card="'+CSS.escape(String(b.id))+'"] .orch-member-name');if(nm)nm.textContent=v}}
  else if(t.id==='obsRole'){b.role=t.value.trim()||b.name;saveBots(p)}
  else if(t.id==='obsSoul'){b.soul=t.value;b.prompt=t.value;saveBots(p)}
 });
 document.addEventListener('keydown',function(e){
  if(ov.hidden||e.key!=='Tab')return;
  if(topModal()!==ov)return;
  var modal=ov.querySelector('.orch-bs-modal');if(modal)trapFocusIn(modal,e);
 },true);
 return ov;
}
function openBotSettings(botId){
 var p=proj();if(!p)return;var b=bots(p).filter(function(x){return String(x.id)===String(botId)})[0];if(!b){toast('未找到该 Bot');return}
 var ov=ensureBotSettingsOverlay();
 if(!ov.hidden&&ov.contains(document.activeElement)){
  /* 已在弹窗内重开（如取消未保存文本）时保留原返回焦点 */
 }else if(orch._bsReturnBtn){orch._bsReturnFocus=orch._bsReturnBtn;orch._bsReturnBtn=null}
 else if(document.activeElement&&document.activeElement!==document.body){orch._bsReturnFocus=document.activeElement}
 normalizeBotRecord(b);orch._cfgBotId=String(botId);
 var headName=ov.querySelector('#orchBsTitle');if(headName)headName.textContent='Bot 设置 · '+b.name;
 document.getElementById('obsName').value=b.name||'';
 document.getElementById('obsRole').value=b.role||'';
 var ms=document.getElementById('obsModel');ms.innerHTML=botModelOptionsFor(b.model||'',b.agent||'');ms.value=b.model||'';
 var ags=document.getElementById('obsAgent');if(ags){ags.innerHTML=botAgentOptionsHtml(b.agent||'');ags.value=b.agent||''}
 var td=document.getElementById('obsToneDots');if(td)td.innerHTML=botToneDotsHtml(b.tone,'obsTone');
 refreshObsEffortWrap(b);
 document.getElementById('obsWorkdir').value=b.workdir||projectRoot(p);
 var perm=b.permission||'confirm';document.getElementById('obsPerm').value=perm;
 document.getElementById('obsPermTip').textContent=PERM_TIPS_TEXT(perm);
 document.getElementById('obsSoul').value=b.soul||b.prompt||'';
 closeSkillPop(false);closeExpList(false);++expReqSeq;
 renderObsSkillChips(b);renderObsExp(b);
 ov.hidden=false;ov.classList.add('open');
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 syncObsRemoveBtn();
}
function syncObsRemoveBtn(){
 var btn=document.getElementById('obsRemoveRoom');if(!btn)return;
 var p=proj(),aw=p&&activeWindow(p),id=orch._cfgBotId;
 var show=!!(p&&aw&&aw.groupEnabled===true&&id&&(aw.botIds||[]).map(String).indexOf(String(id))!==-1);
 btn.style.display=show?'':'none';btn.hidden=!show;
}
function PERM_TIPS_TEXT(v){return {readonly:'只读取和分析项目文件夹内容，不会改动或新建文件。',confirm:'修改或新建文件前先向你确认；查资料无需确认。',full:'可直接在项目文件夹内读写文件并执行分析任务。'}[v]||''}
function closeBotSettings(silent){
 closeSkillPop(false);closeExpList(false);++expReqSeq;
 var ov=document.getElementById('orchBotSettingsOverlay');
 if(ov){ov.hidden=true;ov.classList.remove('open')}
 var bid=orch._cfgBotId;orch._cfgBotId=null;
 if(!silent){
  try{render()}catch(e){}
  var teamOv=document.getElementById('orchBotTeamOverlay');if(teamOv&&!teamOv.hidden){try{renderBotTeam()}catch(e){}}
  restoreBotSettingsFocus(bid);
 }
}
function restoreBotSettingsFocus(botId){
 var rf=orch._bsReturnFocus;orch._bsReturnFocus=null;
 if(rf&&rf.isConnected&&rf.getClientRects().length>0&&!rf.closest('[hidden]')){try{rf.focus();return}catch(e){}}
 var safeB=String(botId||'').replace(/"/g,'');
 var teamBtn=safeB?document.querySelector('#orchBotTeamOverlay [data-obt-settings="'+safeB+'"]'):null;
 if(teamBtn&&teamBtn.isConnected&&!teamBtn.closest('[hidden]')){try{teamBtn.focus();return}catch(e){}}
 var el=botId?document.querySelector('#orchView [data-bot-cfg="'+safeB+'"]'):null;
 if(el&&el.isConnected){try{el.focus();return}catch(e){}}
 var add=document.getElementById('orchAdd');if(add&&add.isConnected){try{add.focus()}catch(e){}}
}
window.__orchOpenBotSettings=function(botId,pObj){
 if(pObj&&(!proj()||String(proj().id)!==String(pObj.id))&&window.__orchOpen){window.__orchOpen(pObj)}
 openBotSettings(botId);
};
window.__orchUpdateBotConfig=function(botId,cfg){
 var p=proj();if(!p||!cfg)return false;
 var b=bots(p).filter(function(x){return String(x.id)===String(botId)})[0];if(!b)return false;
 if(cfg.model!==undefined)applyBotModel(botId,cfg.model);
 if(cfg.effort!==undefined)applyBotEffort(botId,cfg.effort);
 return true;
};

/* ---------- 弹窗层级：统一 topModal 与 Tab trap ---------- */
function visibleModals(){
 var ids=['orchWinConfirmOverlay','orchWinConnOverlay','orchBotTeamOverlay','orchBotSettingsOverlay','orchBotOverlay','orchRoomMgrOverlay'],out=[];
 ids.forEach(function(id){var el=document.getElementById(id);if(el&&!el.hidden&&el.getClientRects().length>0)out.push(el)});
 out.sort(function(a,b){var za=Number(getComputedStyle(a).zIndex)||0,zb=Number(getComputedStyle(b).zIndex)||0;return zb-za||((b._openSeq||0)-(a._openSeq||0))});
 return out;
}
function topModal(){var l=visibleModals();return l.length?l[0]:null}

/* ---------- Bot 设置：技能与专家 / 专家团 ---------- */
var skillCache=[],skillLoadingPromise=null,skillPopOutsideOn=false;
var expertsPromise=null,expReqSeq=0,lastExpOpts=[];
function curCfgBot(){var p=proj();return p?bots(p).filter(function(x){return String(x.id)===String(orch._cfgBotId)})[0]||null:null}
function normSkillOptions(arr){
 var out=[],seen={};
 (Array.isArray(arr)?arr:[]).forEach(function(s){if(!s||typeof s!=='object')return;var n=String(s.name||s.id||'').trim();if(!n||seen[n])return;seen[n]=true;if(typeof window.resolveSkillDisplay==='function'){var d=window.resolveSkillDisplay(s);out.push({name:n,label:d.title,desc:d.desc,disabled:s.enabled===false})}else{out.push({name:n,label:n,desc:String(s.description||s.desc||''),disabled:s.enabled===false})}});
 return out;
}
function fallbackSkillOptions(){
 return Array.isArray(window.SKILLS)?window.SKILLS.slice(0,12).map(function(s){return {name:String(s.name||s.id||''),label:String(s.name||s.id||''),desc:String(s.desc||s.description||''),disabled:false}}):[];
}
function loadSkills(){
 if(Array.isArray(window.__YANBAN_SKILLS__)&&window.__YANBAN_SKILLS__.length){skillCache=normSkillOptions(window.__YANBAN_SKILLS__);if(!skillCache.length)skillCache=fallbackSkillOptions();return Promise.resolve(skillCache)}
 if(skillCache.length)return Promise.resolve(skillCache);
 if(skillLoadingPromise)return skillLoadingPromise;
 skillLoadingPromise=fetch('/migration/ecosystem',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'skill_library'})})
  .then(function(r){return r.json()})
  .then(function(d){
   var arr=(d&&(d.installed||d.skills))||[];if(!Array.isArray(arr))arr=[];
   window.__YANBAN_SKILLS__=arr;skillCache=normSkillOptions(arr);
   if(!skillCache.length)skillCache=fallbackSkillOptions();
   return skillCache;
  })
  .catch(function(e){skillLoadingPromise=null;skillCache=fallbackSkillOptions();return skillCache});
 return skillLoadingPromise;
}
function renderObsSkillChips(b){
 var chips=document.getElementById('obsSkillChips'),cnt=document.getElementById('obsSkillCount');
 var sk=b&&Array.isArray(b.skills)?b.skills:[];
 if(cnt)cnt.textContent='已选 '+sk.length+' 项';
 if(chips)chips.innerHTML=sk.length?sk.map(function(n){return '<span class="obs-chip"><span>'+esc(n)+'</span><button type="button" class="obs-chip-x" data-skill-del="'+esc(n)+'" aria-label="移除技能 '+esc(n)+'">×</button></span>'}).join(''):'<span class="obs-skill-empty">暂未选择技能</span>';
 document.querySelectorAll('#obsSkillList input[data-skill-name]').forEach(function(ck){ck.checked=sk.indexOf(ck.getAttribute('data-skill-name'))!==-1});
 var fc=document.querySelector('[data-skill-foot-cnt]');if(fc)fc.textContent='已选 '+sk.length+' 项';
}
function renderSkillList(query){
 var list=document.getElementById('obsSkillList');if(!list)return;
 var b=curCfgBot(),sk=b&&Array.isArray(b.skills)?b.skills:[];
 var q=String(query||'').trim().toLowerCase(),sameQ=list._lastQ===q,keepTop=sameQ?list.scrollTop:0;
 list._lastQ=q;
 var opts=(skillCache||[]).filter(function(o){return !q||(o.name+' '+(o.label||'')+' '+o.desc).toLowerCase().indexOf(q)!==-1}).slice(0,30);
 list.innerHTML=opts.length?opts.map(function(o){
  var on=sk.indexOf(o.name)!==-1;
  return '<label class="obs-skill-opt"><input type="checkbox" data-skill-name="'+esc(o.name)+'"'+(on?' checked':'')+'><span class="obs-skill-opt-txt"><b>'+esc(o.label || o.name)+'</b><small>'+esc(o.desc)+'</small></span></label>';
 }).join(''):'<div class="obs-skill-none">'+(skillCache.length?'无匹配技能':'正在读取技能库…')+'</div>';
 list.scrollTop=keepTop;
}
function onSkillDocPointerDown(e){
 var pop=document.getElementById('obsSkillPop');
 if(!pop||pop.hidden){unbindSkillPopOutside();return}
 var t=e.target;if(t&&t.closest&&(t.closest('#obsSkillPop')||t.closest('#obsAddSkill')||t.closest('#obsSkillChips')))return;
 closeSkillPop(false);
}
function bindSkillPopOutside(){if(skillPopOutsideOn)return;skillPopOutsideOn=true;document.addEventListener('pointerdown',onSkillDocPointerDown,true)}
function unbindSkillPopOutside(){if(!skillPopOutsideOn)return;skillPopOutsideOn=false;document.removeEventListener('pointerdown',onSkillDocPointerDown,true)}
function openSkillPop(){
 var pop=document.getElementById('obsSkillPop'),btn=document.getElementById('obsAddSkill');if(!pop||!btn)return;
 closeExpList(false);
 pop.hidden=false;btn.setAttribute('aria-expanded','true');
 var sl=document.getElementById('obsSkillList');if(sl){sl._lastQ=null;sl.scrollTop=0}
 renderSkillList('');
 bindSkillPopOutside();
 loadSkills().then(function(){
  var p2=document.getElementById('obsSkillPop'),inp=p2&&p2.querySelector('.obs-skill-search input');
  if(p2&&!p2.hidden)renderSkillList(inp?inp.value:'');
 });
}
function closeSkillPop(focusBack){
 unbindSkillPopOutside();
 var pop=document.getElementById('obsSkillPop'),btn=document.getElementById('obsAddSkill');
 if(pop)pop.hidden=true;if(btn)btn.setAttribute('aria-expanded','false');
 if(focusBack&&btn&&!btn.closest('[hidden]')){try{btn.focus()}catch(e){}}
}
function toggleSkillPop(){
 var pop=document.getElementById('obsSkillPop');if(!pop)return;
 if(pop.hidden){
  openSkillPop();
  var inp=pop.querySelector('.obs-skill-search input');if(inp)inp.focus();
 }else closeSkillPop(false);
}
function loadExperts(){
 if(expertsPromise)return expertsPromise;
 expertsPromise=fetch('/migration/experts',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'list'})})
  .then(function(r){if(!r.ok)throw new Error('HTTP '+r.status);return r.json()})
  .then(function(d){
   var ex=(d&&Array.isArray(d.experts))?d.experts:[],tm=(d&&Array.isArray(d.teams))?d.teams:[];
   var out={experts:ex,teams:tm};
   if(ex.length||tm.length){try{window.__YANBAN_EXPERTS__=out}catch(e){}}
   return out;
  })
  .catch(function(err){
   var cached=window.__YANBAN_EXPERTS__;
   if(cached&&((Array.isArray(cached.experts)&&cached.experts.length)||(Array.isArray(cached.teams)&&cached.teams.length)))return {experts:cached.experts||[],teams:cached.teams||[]};
   if(Array.isArray(window.EXPERTS)&&window.EXPERTS.length)return {experts:window.EXPERTS.map(function(e){return {id:e.name,name:e.name,description:e.desc||'',persona:e.intro||e.desc||''}}),teams:[]};
   expertsPromise=null;throw err;
  });
 return expertsPromise;
}
function closeExpList(focusBack){
 var list=document.getElementById('obsExpList'),trg=document.getElementById('obsExpTrigger');
 if(list)list.hidden=true;if(trg)trg.setAttribute('aria-expanded','false');
 if(focusBack&&trg&&!trg.closest('[hidden]')){try{trg.focus()}catch(e){}}
}
function toggleExpList(){
 var list=document.getElementById('obsExpList');if(!list)return;
 if(list.hidden)openExpList(false);else closeExpList(false);
}
function expOptionRowsHtml(arr,forMode,selectedId){
 return arr.map(function(x){
  var id=String(x.id||x.name||''),name=String(x.name||x.id||'');
  var desc=String(x.description||x.desc||'');
  if(forMode==='team'&&Array.isArray(x.members))desc=x.members.length+' 位专家'+(desc?' · '+desc:'');
  var on=!!selectedId&&String(selectedId)===id;
  return '<button type="button" class="obs-exp-opt'+(on?' is-sel':'')+'" data-exp-id="'+esc(id)+'" aria-pressed="'+(on?'true':'false')+'"><span class="obs-exp-ava">'+esc(name.slice(0,1)||'专')+'</span><span class="obs-exp-opt-txt"><b>'+esc(name)+'</b><small>'+esc(desc)+'</small></span><span class="obs-exp-side"><span class="obs-exp-tag">'+(forMode==='team'?'专家团':'专家')+'</span><span class="obs-exp-check" aria-hidden="true"><svg viewBox="0 0 16 16" width="12" height="12" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" stroke-linejoin="round"><path d="M3.2 8.4 6.5 11.6 12.8 4.6"/></svg></span></span></button>';
 }).join('');
}
function syncExpListSelection(list,selectedId){
 if(!list)return;
 list.querySelectorAll('.obs-exp-opt[data-exp-id]').forEach(function(btn){
  var on=!!selectedId&&btn.getAttribute('data-exp-id')===String(selectedId);
  btn.classList.toggle('is-sel',on);btn.setAttribute('aria-pressed',on?'true':'false');
 });
}
function openExpList(fromRetry){
 var mode=(curCfgBot()&&curCfgBot().expertType)||'';
 if(!mode){var b=curCfgBot();mode=b&&b.expertType||'expert'}
 var list=document.getElementById('obsExpList'),trg=document.getElementById('obsExpTrigger');
 if(!list||!trg)return;
 closeSkillPop(false);
 list.hidden=false;trg.setAttribute('aria-expanded','true');
 list.innerHTML='<div class="obs-exp-loading">正在读取专家库…</div>';
 var seq=++expReqSeq,botId=orch._cfgBotId,forMode=mode;
 loadExperts().then(function(data){
  var ov=document.getElementById('orchBotSettingsOverlay'),b=curCfgBot();
  if(seq!==expReqSeq||orch._cfgBotId!==botId||!ov||ov.hidden||!b||b.expertType!==forMode)return;
  var arr=(forMode==='team'?data.teams:data.experts)||[];
  lastExpOpts=arr;
  if(!arr.length){list.innerHTML='<div class="obs-exp-none-tip" style="padding:10px">暂无可选'+(forMode==='team'?'专家团':'专家')+'</div>';return}
  list.innerHTML=expOptionRowsHtml(arr,forMode,b.expertId||'');
 }).catch(function(){
  if(seq!==expReqSeq)return;
  list.innerHTML='<div class="obs-exp-fail" style="padding:10px 8px;font-size:12px;color:#C04545">专家库读取失败</div><button type="button" class="obs-exp-retry" style="margin:4px 8px 8px">重试</button>';
 });
}
function renderObsExp(b){
 var ov=document.getElementById('orchBotSettingsOverlay');if(!ov)return;
 var mode=b.expertType||'';
 ov.querySelectorAll('#obsExpSeg [data-exp-mode]').forEach(function(btn){
  var on=btn.getAttribute('data-exp-mode')===mode;
  btn.classList.toggle('is-active',on);btn.classList.toggle('on',on);btn.setAttribute('aria-pressed',on?'true':'false');
 });
 var picker=document.getElementById('obsExpPicker');if(picker)picker.hidden=(mode==='');
 var trgTxt=document.getElementById('obsExpTriggerTxt');
 if(trgTxt)trgTxt.textContent=b.expertName|| (mode==='team'?'选择一个专家团…':'选择一位专家…');
 var card=document.getElementById('obsExpCard');
 if(card){
  if(mode==='')card.innerHTML='<span class="obs-exp-none-tip">不指定专家，按 Bot 自身角色与提示词执行</span>';
  else if(b.expertId)card.innerHTML='<div class="obs-exp-card-in"><span class="obs-exp-ava">'+esc(String(b.expertName||'专').slice(0,1))+'</span><div class="obs-exp-card-main"><b>'+esc(b.expertName||b.expertId)+'</b><small>'+(mode==='team'?'专家团':'专家')+'</small></div><button type="button" class="obs-exp-clear" id="obsExpClear">清除</button></div>';
  else card.innerHTML='<span class="obs-exp-none-tip">暂未选择，请点击上方选择</span>';
 }
}
function clearObsExpert(focusSeg){
 var b=curCfgBot(),p=proj();if(!b||!p)return;
 var listEl=document.getElementById('obsExpList'),wasOpen=listEl&&!listEl.hidden;
 b.expertId='';b.expertName='';b.expertPersona='';
 if(!wasOpen)b.expertType='';
 saveBots(p);
 if(wasOpen){
  renderObsExp(b);
  if(listEl)listEl.querySelectorAll('.obs-exp-opt.is-sel').forEach(function(el){el.classList.remove('is-sel');el.setAttribute('aria-pressed','false')});
  if(focusSeg){var first=lastExpOpts&&lastExpOpts[0],opt=first&&listEl?listEl.querySelector('.obs-exp-opt'):null;if(opt)try{opt.focus({preventScroll:true})}catch(e){}}
  return;
 }
 ++expReqSeq;closeExpList(false);renderObsExp(b);
 if(focusSeg){var seg=document.querySelector('#obsExpSeg [data-exp-mode=""]');if(seg)seg.focus()}
}
function onExpModeClick(mode){
 var b=curCfgBot(),p=proj();if(!b||!p)return;
 var cur=b.expertType||'';
 if(mode===cur){
  if(mode==='')return;
  openExpList(false);
  var trg=document.getElementById('obsExpTrigger');if(trg)trg.focus();
  return;
 }
 if(mode===''){
  clearObsExpert(true);return;
 }
 b.expertId='';b.expertName='';b.expertPersona='';b.expertType=mode;
 saveBots(p);renderObsExp(b);openExpList(false);
 var t2=document.getElementById('obsExpTrigger');if(t2)t2.focus();
}
function pickObsExpert(id){
 var b=curCfgBot(),p=proj();if(!b||!p)return;
 var mode=b.expertType||'expert',item=null;
 for(var i=0;i<lastExpOpts.length;i++)if(String(lastExpOpts[i].id||lastExpOpts[i].name)===String(id)){item=lastExpOpts[i];break}
 if(!item)item={id:id,name:id};
 b.expertId=String(item.id||item.name);b.expertName=String(item.name||item.id);b.expertType=mode;
 b.expertPersona=mode==='expert'?String(item.persona||item.intro||item.desc||item.description||'').slice(0,2000):'';
 saveBots(p);renderObsExp(b);syncExpListSelection(document.getElementById('obsExpList'),b.expertId);
}

/* ---------- 项目 Bot 团队弹窗 ---------- */
function ensureBotTeamOverlay(){
 var ov=document.getElementById('orchBotTeamOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-modal-mask obt-mask';ov.id='orchBotTeamOverlay';ov.hidden=true;
 ov.innerHTML='<div class="obt-modal" role="dialog" aria-modal="true" aria-labelledby="obtTitle">'+
  '<div class="orch-bs-head"><div class="orch-bs-head-t"><h3 id="obtTitle">项目 Bot 团队</h3><p>项目内共享的 Bot；设置修改后立即对所有窗口生效</p></div><button type="button" class="orch-bm-x" id="obtClose" aria-label="关闭">×</button></div>'+
  '<div class="obt-body"><div class="obt-toolbar"><span class="obt-count">共 0 位 Bot</span><button type="button" class="orch-btn-primary" id="obtNewBot">＋ 导入 Bot</button></div><div class="obt-list" id="obtList"></div></div>'+
  '<div class="obt-foot"><span class="obt-foot-note" id="obtFootNote"></span><button type="button" class="orch-btn-primary" id="obtEnableGroup">在当前窗口启用群聊</button><button type="button" class="orch-btn-primary" id="obtDone">完成</button></div></div>';
 document.body.appendChild(ov);
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(e.target===ov||t.closest('#obtClose')||t.closest('#obtDone')){closeBotTeam();return}
  if(t.closest('#obtNewBot')){openBotModal();return}
  var setBtn=t.closest('.obt-settings');
  if(setBtn){orch._bsReturnBtn=setBtn;orch._bsReturnFocus=setBtn;openBotSettings(setBtn.getAttribute('data-obt-settings'));return}
  var tog=t.closest('.obt-toggle-member');
  if(tog){
   var p=proj(),w=p&&activeWindow(p);if(!p||!w||w.groupEnabled!==true)return;
   var bid=String(tog.getAttribute('data-obt-toggle')),ids=(w.botIds||[]).map(String).filter(function(x,i,a){return a.indexOf(x)===i});
   var ix=ids.indexOf(bid);if(ix>=0)ids.splice(ix,1);else ids.push(bid);
   w.botIds=ids;saveWindows(p);
   var on=ids.indexOf(bid)!==-1;
   tog.textContent=on?'移出当前窗口':'加入当前窗口';tog.setAttribute('aria-pressed',on?'true':'false');
   return;
  }
  if(t.closest('#obtEnableGroup')){
   var p2=proj(),wid=ov._windowId;if(!p2||!wid)return;
   var w2=findWindow(p2,wid);closeBotTeam(true);
   if(w2){if(orch.activeRoomId!==w2.id)switchWindow(w2.id);enableWindowGroup(w2.id);switchWindow(w2.id)}
   var ent=document.querySelector('#orchView .win-bots-entry')||document.getElementById('orchAdd');if(ent)try{ent.focus()}catch(e){}
   return;
  }
 });
 document.addEventListener('keydown',function(e){
  if(ov.hidden||e.key!=='Tab')return;
  if(topModal()!==ov)return;
  var modal=ov.querySelector('.obt-modal');if(modal)trapFocusIn(modal,e);
 },true);
 return ov;
}
function renderBotTeam(){
 var ov=document.getElementById('orchBotTeamOverlay');if(!ov||ov.hidden)return;
 var p=proj();if(!p)return;
 var aw=activeWindow(p),isGroup=!!(aw&&aw.groupEnabled===true),bs=bots(p);
 var cnt=ov.querySelector('.obt-count');if(cnt)cnt.textContent='共 '+bs.length+' 位 Bot';
 var list=ov.querySelector('.obt-list');
 if(list)list.innerHTML=bs.map(function(b,i){
  var sk=Array.isArray(b.skills)?b.skills:[],hasExp=(b.expertType==='expert'||b.expertType==='team')&&b.expertName;
  var caps=sk.length?('技能 '+sk.length+(hasExp?' · '+b.expertName:'')):(hasExp?String(b.expertName):'');
  var bid=String(b.id),memberIds=(aw&&aw.botIds||[]).map(String),on=memberIds.indexOf(bid)!==-1;
  return '<div class="obt-row" data-bot-id="'+esc(bid)+'">'+
   '<div class="obt-ava">'+avatarHtml(b.name,i)+'</div>'+
   '<div class="obt-info"><div class="obt-name">'+esc(b.name||'Bot')+'</div><div class="obt-role">'+esc(b.role||'助理')+'</div>'+(caps?'<div class="obt-caps">'+esc(caps)+'</div>':'')+'</div>'+
   '<div class="obt-acts"><button type="button" class="obt-settings" data-obt-settings="'+esc(bid)+'">设置</button>'+
   (isGroup?'<button type="button" class="obt-toggle-member" data-obt-toggle="'+esc(bid)+'" aria-pressed="'+(on?'true':'false')+'">'+(on?'移出当前窗口':'加入当前窗口')+'</button>':'')+'</div></div>';
 }).join('')||'<div class="obt-empty">项目内还没有 Bot，点上方「＋ 导入 Bot」从 Bot 工坊勾选导入</div>';
 var note=document.getElementById('obtFootNote');
 if(note)note.textContent=isGroup?'群聊已开启 · 成员调整立即生效':'普通对话未启用成员席位；开启后不能改回普通对话';
 var eg=document.getElementById('obtEnableGroup');if(eg)eg.hidden=isGroup;
 var obtModal=ov.querySelector('.obt-modal');if(obtModal)obtModal.classList.toggle('is-plain',!isGroup);
}
function openBotTeam(){
 var p=proj();if(!p)return;ensureProjectWindows(p);var w=activeWindow(p);
 var ov=ensureBotTeamOverlay();
 if(ov.hidden)ov._returnFocus=document.activeElement;
 ov._pid=String(p.id);ov._windowId=String(w?w.id:'');
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 ov.hidden=false;ov.classList.add('open');
 renderBotTeam();
 setTimeout(function(){var nb=document.getElementById('obtNewBot');if(nb&&!ov.hidden)try{nb.focus()}catch(e){}},20);
}
function closeBotTeam(silent){
 var ov=document.getElementById('orchBotTeamOverlay');if(!ov||ov.hidden)return;
 ov.hidden=true;ov.classList.remove('open');
 if(!silent){
  try{render()}catch(e){}
  var rf=ov._returnFocus;
  if(rf&&rf.isConnected&&rf.getClientRects().length>0&&!rf.closest('[hidden]')){try{rf.focus();return}catch(e){}}
  var fb=document.querySelector('#orchView .win-bots-entry')||document.getElementById('orchAdd');if(fb)try{fb.focus()}catch(e){}
 }
}

/* ---------- 窗口共享连接器弹窗 ---------- */
function ensureWinConnOverlay(){
 var ov=document.getElementById('orchWinConnOverlay');if(ov)return ov;
 ov=document.createElement('div');ov.className='orch-modal-mask wcn-mask';ov.id='orchWinConnOverlay';ov.hidden=true;
 ov.innerHTML='<div class="wcn-modal" role="dialog" aria-modal="true" aria-labelledby="wcnTitle">'+
  '<div class="wcn-head"><div><h3 id="wcnTitle">窗口连接器</h3><p class="wcn-sub">连接器在当前窗口内共享：开启后本窗口所有成员都能访问对应权限。</p></div><button type="button" class="orch-bm-x" id="wcnClose" aria-label="关闭">×</button></div>'+
  '<div class="wcn-list">'+WIN_CONNS.map(function(c){
   return '<div class="wcn-row" data-conn-id="'+c.key+'" data-conn-key="'+c.key+'"><span class="wcn-ico">'+connIconSvg(c.key)+'</span><div class="wcn-info"><div class="wcn-name">'+esc(c.name)+'</div><div class="wcn-desc">'+esc(c.desc)+'</div></div><button type="button" class="wcn-switch" role="switch" aria-checked="false" aria-label="在当前窗口启用 '+esc(c.name)+'"><span class="wcn-knob"></span></button></div>';
  }).join('')+'</div>'+
  '<div class="wcn-foot"><button type="button" class="orch-btn-primary" id="wcnDone">完成</button><p class="wcn-tip">本窗口配置独立保存，不影响其他窗口</p></div></div>';
 document.body.appendChild(ov);
 ov.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  if(e.target===ov||t.closest('#wcnClose')||t.closest('#wcnDone')){closeWinConn();return}
  var row=t.closest('.wcn-row');if(row&&ov.contains(row)){toggleWinConn(row.getAttribute('data-conn-id'));return}
 });
 document.addEventListener('keydown',function(e){
  if(ov.hidden||e.key!=='Tab')return;
  if(topModal()!==ov)return;
  var modal=ov.querySelector('.wcn-modal');if(modal)trapFocusIn(modal,e);
 },true);
 return ov;
}
function syncWinConnRows(ov,w){
 if(!ov||!w)return;
 var cs=winConnList(w);
 ov.querySelectorAll('.wcn-row').forEach(function(row){
  var on=cs.indexOf(row.getAttribute('data-conn-id'))!==-1;
  row.classList.toggle('is-on',on);
  var sw=row.querySelector('.wcn-switch');if(sw)sw.setAttribute('aria-checked',on?'true':'false');
 });
}
function openWinConn(returnEl){
 var p=proj();if(!p)return;var w=activeWindow(p);if(!w)return;
 var ov=ensureWinConnOverlay();
 ov._pid=String(p.id);ov._windowId=String(w.id);ov._wcnReturnFocus=returnEl||document.activeElement;
 closeRecPop();closeAtPop();
 orch._overlaySeq=(orch._overlaySeq||0)+1;ov._openSeq=orch._overlaySeq;
 ov.hidden=false;ov.classList.add('open');
 syncWinConnRows(ov,w);
 var pill=document.getElementById('orchToolConnectors');if(pill)pill.setAttribute('aria-expanded','true');
 setTimeout(function(){var c=document.getElementById('wcnClose');if(c&&!ov.hidden)try{c.focus()}catch(e){}},20);
}
function closeWinConn(silent){
 var ov=document.getElementById('orchWinConnOverlay');
 if(!ov||ov.hidden)return;
 ov.hidden=true;ov.classList.remove('open');
 var pill=document.getElementById('orchToolConnectors');if(pill)pill.setAttribute('aria-expanded','false');
 if(!silent){
  var rf=ov._wcnReturnFocus;
  if(rf&&rf.isConnected&&rf.getClientRects().length>0&&!rf.closest('[hidden]')){try{rf.focus();return}catch(e){}}
  var p2=document.getElementById('orchToolConnectors');if(p2)try{p2.focus()}catch(e){}
 }
}
function toggleWinConn(key){
 if(!connMeta(key))return;
 var ov=document.getElementById('orchWinConnOverlay');if(!ov)return;
 var pid=String(ov._pid||''),p=proj();
 if(!p||String(p.id)!==pid){var list=(window.__orchProjects||[]);p=list.filter(function(x){return String(x.id)===pid})[0]||null}
 if(!p)return;
 var w=findWindow(p,ov._windowId||'');if(!w)return;
 var cs=winConnList(w).slice(),ix=cs.indexOf(key);
 if(ix>=0)cs.splice(ix,1);else cs.push(key);
 w.connectors=cs;saveWindows(p);
 if(!ov.hidden)syncWinConnRows(ov,w);
 var aw=activeWindow(p);
 if(aw&&String(aw.id)===String(w.id)){
  var view=document.getElementById('orchView');
  var pill2=document.getElementById('orchToolConnectors');
  if(pill2){
   pill2.classList.toggle('has-on',cs.length>0);
   var badge=pill2.querySelector('.wcp-badge');
   if(cs.length){if(badge)badge.textContent=String(cs.length);else{var sp=document.createElement('span');sp.className='wcp-badge';sp.textContent=String(cs.length);pill2.appendChild(sp)}}
   else if(badge)badge.parentNode.removeChild(badge);
  }
  if(view){
   var minis=view.querySelector('.wpb-conn-minis');if(minis)minis.innerHTML=connMinisInnerHtml(cs);
   var strip=view.querySelector('.win-conn-strip'),newHtml=connStripHtmlFor(cs);
   if(!cs.length){if(strip)strip.parentNode.removeChild(strip)}
   else if(strip){var tmp=document.createElement('div');tmp.innerHTML=newHtml;var nt=tmp.firstChild;if(nt){var ntTxt=nt.querySelector('.wcs-txt'),stTxt=strip.querySelector('.wcs-txt');if(ntTxt&&stTxt)stTxt.textContent=ntTxt.textContent;strip.setAttribute('title',nt.getAttribute('title')||'')}}
   else{var head=view.querySelector('.orch-members-head');if(head)head.insertAdjacentHTML('afterend',newHtml)}
  }
 }
}

/* ---------- 事件委派（一次绑定，重绘不丢） ---------- */
function isVisOverlay(el){return !!el&&!el.hidden&&el.getClientRects().length>0}
function onGlobalEscAndTrap(e){
 if(e.key!=='Escape')return;
 var lp=document.getElementById('libPreviewOverlay');
 if(lp&&lp.getClientRects().length>0)return; /* library 统一处理并阻止连关 */
 var tm=topModal();
 if(tm){
  if(tm.id==='orchBotOverlay'){
   var nsp=document.getElementById('nbSkillPop');
   if(nsp&&!nsp.hidden){e.preventDefault();e.stopImmediatePropagation();closeNbSkillPop(false);return}
   var nel=document.getElementById('nbExpList');
   if(nel&&!nel.hidden){e.preventDefault();e.stopImmediatePropagation();closeNbExpList();return}
  }
  if(tm.id==='orchBotSettingsOverlay'){
   var pop=document.getElementById('obsSkillPop');
   if(pop&&!pop.hidden){e.preventDefault();e.stopImmediatePropagation();closeSkillPop(true);return}
   var expList=document.getElementById('obsExpList');
   if(expList&&!expList.hidden){e.preventDefault();e.stopImmediatePropagation();closeExpList(true);return}
  }
  e.preventDefault();e.stopImmediatePropagation();
  if(tm.id==='orchWinConfirmOverlay')closeWinConfirm();
  else if(tm.id==='orchWinConnOverlay')closeWinConn();
  else if(tm.id==='orchBotTeamOverlay')closeBotTeam();
  else if(tm.id==='orchBotSettingsOverlay')closeBotSettings();
  else if(tm.id==='orchBotOverlay')closeBotModal();
  else if(tm.id==='orchRoomMgrOverlay')closeRoomMgr();
  return;
 }
 var po=document.getElementById('projOverlay');
 if(po&&(po.classList.contains('open')||isVisOverlay(po))){
  var dp=document.getElementById('pjwDirPicker');
  if(dp&&!dp.hidden){e.preventDefault();e.stopImmediatePropagation();dp.hidden=true;return}
  if(typeof window.closeProjModal==='function'){e.preventDefault();e.stopImmediatePropagation();window.closeProjModal()}
  return;
 }
 if(orch._atOpen){
  e.preventDefault();e.stopImmediatePropagation();closeAtPop();return;
 }
 if(orch._recOpen){
  e.preventDefault();e.stopImmediatePropagation();
  closeRecPop();
  var rb=document.getElementById('orchRecBtn');if(rb){try{rb.focus({preventScroll:true})}catch(e2){}}
 }
}

function initEvents(){
 var el=document.getElementById('orchView');if(!el)return;
 document.addEventListener('keydown',onGlobalEscAndTrap,true);
 el.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;

  if(t.closest('#orchToolConnectors,.win-conn-pill')){e.preventDefault();openWinConn(t.closest('#orchToolConnectors,.win-conn-pill'));return}
  if(t.closest('.win-conn-mini')||t.closest('.win-conn-strip')){e.preventDefault();openWinConn(t.closest('.win-conn-mini')||t.closest('.win-conn-strip'));return}
  if(t.closest('.win-bots-entry')){e.preventDefault();openBotTeam();return}
  if(t.closest('.orch-members-manage')){e.preventDefault();openBotTeam();return}
  if(t.closest('#orchRoomSettings')){orch._lastFocus=t.closest('#orchRoomSettings');openRoomMgr(orch.activeRoomId);return}
  if(t.closest('#orchNewWindowBtn')){createWindow();return}
  if(t.closest('#orchProjArchBtn')){e.preventDefault();e.stopPropagation();if(window.YanbanArchive)window.YanbanArchive.openProjectWindows(proj().id);return}
  var tab=t.closest('.orch-room-tabs [data-window-id]');
  if(tab){switchWindow(tab.getAttribute('data-window-id'),{focusTab:true});return}
  if(t.closest('[data-enable-group]')){enableWindowGroup(t.closest('[data-enable-group]').getAttribute('data-window-id')||orch.activeRoomId);return}
  if(t.closest('#orchPathCopy')){
   var root=projectRoot(proj());
   if(navigator.clipboard&&navigator.clipboard.writeText){navigator.clipboard.writeText(root).catch(function(){}).then(function(){toast('已复制项目文件夹路径')},function(){toast('项目文件夹路径：'+root)})}
   else toast('项目文件夹路径：'+root);
   return;
  }
  if(t.closest('#orchPathOpen')||t.closest('#orchPathPill')){
   if(orch.splitPanel==='files')render();else setSplitPanel('files');
   return;
  }
  var dirRow=t.closest('[data-dir-toggle]');
  if(dirRow){
   var dn=dirRow.dataset.dirToggle,next=!orch._collapsedDirs[dn];orch._collapsedDirs[dn]=next;
   var grp=dirRow.closest('.orch-file-group');if(grp)grp.classList.toggle('collapsed',next);
   dirRow.setAttribute('aria-expanded',next?'false':'true');
   return;
  }
  var fileRow=t.closest('[data-file]');
  if(fileRow){
   var input=document.getElementById('orchInput'),fp=fileRow.dataset.file;
   if(input){
    var s=input.selectionStart==null?input.value.length:input.selectionStart,en=input.selectionEnd==null?s:input.selectionEnd;
    input.setRangeText(fp+' ',s,en,'end');input.focus();
    orch._drafts[draftKeyOf(orch.projId,orch.activeRoomId)]=input.value;updateHint();
   }
   return;
  }
  if(t.closest('#orchFilesRefresh')){render();toast('已刷新目录内容');return}
  if(t.closest('#orchBack')){close();return}
  if(t.closest('#orchAdd')){openBotModal();return}
  if(t.closest('#orchSend')){e.preventDefault();e.stopPropagation();sendCurrentTask();return}
  if(t.closest('select')||t.closest('option'))return;
  if(t.closest('#orchRecBtn')){e.preventDefault();e.stopPropagation();closeAtPop();toggleRecPop();return}
  if(t.closest('#orchAtBtn')){e.preventDefault();e.stopPropagation();closeAtPop();if(!orch._recOpen){orch._recScrollTop=0;orch._recOpen=true;renderRecPop();updateHint()}return}
  if(t.closest('#orchRecDone')){closeRecPop();var inp3=document.getElementById('orchInput');if(inp3){try{inp3.focus({preventScroll:true})}catch(_){inp3.focus()}}return}
  if(t.closest('#orchAtDone')){e.preventDefault();finishAtPop();return}
  if(t.closest('[data-rec-none]')){setEffectiveRecIds(proj(),[]);syncRecPopSelection();updateHint();return}
  var allT=t.closest('[data-rec-all]');
  if(allT){e.preventDefault();setEffectiveRecIds(proj(),roomBots(proj()).map(function(b){return String(b.id)}));syncRecPopSelection();updateHint();return}
  var masterT=t.closest('[data-rec-master]');
  if(masterT){
   e.preventDefault();
   if(t.tagName!=='INPUT'){var mp=proj(),mRbs=roomBots(mp),mIds=effectiveRecIds(mp),mAll=mRbs.length>0&&mIds.length===mRbs.length;setEffectiveRecIds(mp,mAll?[]:mRbs.map(function(b){return String(b.id)}))}
   syncRecPopSelection();updateHint();return;
  }
  var recRow=t.closest('[data-rec-row]');
  if(recRow){
   if(e.target.closest&&e.target.closest('select,.orch-rec-ctrls'))return;
   e.preventDefault();
   var rid=String(recRow.dataset.recRow),ids=effectiveRecIds(proj()).slice(),ix=ids.indexOf(rid);
   if(ix>=0)ids.splice(ix,1);else ids.push(rid);
   setEffectiveRecIds(proj(),ids);syncRecPopSelection();updateHint();return;
  }
  var recAdd=t.closest('[data-rec-add]');
  if(recAdd){
   e.preventDefault();e.stopPropagation();
   var aid=String(recAdd.dataset.recAdd),ab=bots(proj()).filter(function(x){return String(x.id)===aid})[0];
   addRecipientBot(aid,true);
   toast('本次任务只发给「'+(ab?ab.name:'')+'」（点上方「发给」可改选多人或全部）');
   var inp4=document.getElementById('orchInput');if(inp4)inp4.focus();
   return;
  }
  var botCfg=t.closest('[data-bot-cfg]');
  if(botCfg){openBotSettings(botCfg.dataset.botCfg);return}
  var atItem=t.closest('.orch-at-item[data-at-idx]');if(atItem){e.preventDefault();e.stopPropagation();toggleAtCandidate(Number(atItem.dataset.atIdx)||0);return}
  if(t.closest('#orchToolTerminal')){setSplitPanel('term');return}
  if(t.closest('#orchToolBrowser')){if(window.__yanbanBrowserPanel&&window.__yanbanBrowserPanel.open)window.__yanbanBrowserPanel.open();else toast('浏览器面板正在准备，请稍后重试');return}
  if(t.closest('#orchToolFiles')){setSplitPanel('files');return}
  if(t.closest('#orchToolDiff')){setSplitPanel('diff');return}
  if(t.closest('#orchToolSplit')){orch.splitPanel=orch.splitPanel?null:(orch.lastSplitPanel||'diff');orch.split=!!orch.splitPanel;var nd=orch.splitPanel==='diff'&&!orch.diffLoaded;render();if(nd)loadDiff();return}
  if(t.closest('#orchToolMembers')){orch.members=!orch.members;render();return}
  if(t.closest('#orchToolUsage')){var ub=document.getElementById('usageBtn');if(ub)ub.click();return}
  if(t.closest('#orchSplitClose')){orch.splitPanel=null;orch.split=false;render();return}

 });
 el.addEventListener('change',function(e){
  var t=e.target;if(!t||!t.getAttribute)return;
  var msel=t.getAttribute('data-bot-model-sel');if(msel){applyBotModel(msel,t.value);return}
  var esel=t.getAttribute('data-bot-effort-sel');if(esel){applyBotEffort(esel,t.value);return}
 });
 el.addEventListener('keydown',function(e){
  var tab=e.target&&e.target.closest&&e.target.closest('.orch-room-tabs [role="tab"]');
  if(tab){
   var tabs=Array.from(el.querySelectorAll('.orch-room-tabs [role="tab"]')),idx=tabs.indexOf(tab),nextIdx=-1;
   if(e.key==='ArrowRight')nextIdx=(idx+1)%tabs.length;
   else if(e.key==='ArrowLeft')nextIdx=(idx-1+tabs.length)%tabs.length;
   else if(e.key==='Home')nextIdx=0;
   else if(e.key==='End')nextIdx=tabs.length-1;
   if(nextIdx>=0&&tabs[nextIdx]){e.preventDefault();switchWindow(tabs[nextIdx].getAttribute('data-window-id'),{focusTab:true});return}
   if(e.key==='Enter'||e.key===' '){return}
  }
  var row=e.target&&e.target.closest&&e.target.closest('[data-rec-row]');
  if(row&&(e.key==='Enter'||e.key===' ')&&!(e.target.closest&&e.target.closest('select'))){e.preventDefault();row.click();return}
  var memberTop=e.target&&e.target.closest&&e.target.closest('.orch-member-top[data-bot-cfg]');
  if(memberTop&&(e.key==='Enter'||e.key===' ')&&e.target===memberTop){e.preventDefault();openBotSettings(memberTop.getAttribute('data-bot-cfg'));return}
  if(e.target&&e.target.closest&&e.target.closest('[data-at-bot]')&&(e.key==='Enter'||e.key===' ')){e.preventDefault();e.target.click();return}
  if(e.key==='Escape'&&orch._recOpen){e.preventDefault();e.stopPropagation();closeRecPop();var rb0=document.getElementById('orchRecBtn');if(rb0)rb0.focus();return}
  if(!e.target||e.target.id!=='orchInput')return;
  if(orch._atOpen){
   var list=atCandidates(),pop=el.querySelector('.orch-at-pop');
   if(e.key==='ArrowDown'||e.key==='ArrowUp'){
    e.preventDefault();
    if(list.length&&pop){
     orch._atIndex=e.key==='ArrowDown'?(orch._atIndex+1)%list.length:(orch._atIndex-1+list.length)%list.length;
     pop.querySelectorAll('.orch-at-item[data-at-idx]').forEach(function(row,ix){row.classList.toggle('active',ix===orch._atIndex)});
     var act=pop.querySelector('.orch-at-item.active');if(act&&act.scrollIntoView)act.scrollIntoView({block:'nearest'});
    }
    return;
   }
   if(e.key==='Enter'&&!e.shiftKey){e.preventDefault();e.stopPropagation();toggleAtCandidate(orch._atIndex);return}
  }
  if(e.key==='Enter'&&!e.shiftKey&&!e.isComposing&&e.keyCode!==229){e.preventDefault();sendCurrentTask()}
 });
 el.addEventListener('input',function(e){
  if(e.target&&e.target.id==='orchInput'){
   orch._draft=e.target.value;orch._drafts[draftKeyOf(orch.projId,orch.activeRoomId)]=e.target.value;updateHint();
   var p=proj(),aw=p&&activeWindow(p);
   var m=(aw&&aw.groupEnabled)?matchInputAt(e.target):null;
   if(m)openAtPop(m.start,m.end,m.query);else closeAtPop();
  }
 });
 document.addEventListener('click',function(e){
  var t=e.target;if(!t||!t.closest)return;
  var inModal=!!t.closest('.orch-modal-mask,.orch-rm-mask,.bth-mask,.cp-overlay,#settingsOverlay,#projOverlay,#plugOverlay,#memOverlay,#usagePanel');
  if(inModal)return;
  if(orch._atOpen&&!t.closest('.orch-at-pop')&&!t.closest('#orchInput')&&!t.closest('#orchAtBtn')&&!t.closest('#orchSend'))closeAtPop();
  if(orch._recOpen&&!t.closest('#orchRecPop')&&!t.closest('#orchRecBtn')&&!t.closest('#orchAtBtn')&&!t.closest('#orchSend')&&!t.closest('.orch-members-card'))closeRecPop();
 });
 document.addEventListener('click',function(e){
  if(!e.target||!e.target.closest)return;
  var card=e.target.closest('#projBody [data-proj-card]');if(!card)return;
  if(e.target.closest('[data-proj-more],[data-proj-orch],[data-proj-rename],[data-proj-delete],[data-proj-roles],[data-proj-new-chat],[data-proj-task],.proj-menu'))return;
  e.preventDefault();e.stopImmediatePropagation();
  openProjectCard(card);
 },true);
 document.addEventListener('keydown',function(e){
  if(e.key==='Enter'&&e.target&&e.target.matches&&e.target.matches('#projBody [data-proj-card]')){e.preventDefault();e.target.click()}
 },true);
 window.__orchEnsureProjectWindows=function(p){return applyWinArchiveFlags(p,ensureProjectWindows(p))};
 window.__orchSaveProjectWindows=saveWindows;
}
async function openProjectCard(card){
 var id=String(card.dataset.projCard||''),titleEl=card.querySelector('h3'),name=titleEl?titleEl.textContent:id,p=null;
 try{var list=(window.__task6&&window.__task6.projects)?window.__task6.projects():[];p=list.filter(function(x){return String(x.id)===id})[0]||null}catch(e){}
 if(!p){try{p=(window.__orchProjects||[]).filter(function(x){return String(x.id)===id})[0]||null}catch(e){}}
 if(!p){try{var res=await fetch('/migration/projects',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'list'})}).then(function(r){return r.json()});var arr=Array.isArray(res)?res:((res&&res.projects)||res.items||[]);p=arr.filter(function(x){return String(x.id)===id})[0]||null}catch(e){}}
 if(!p)p={id:id,name:name};
 if(!p.name)p.name=name;
 if(window.hydrateProjectMeta)window.hydrateProjectMeta(p);
 loadBots(p);
 window.__orchProjects=(window.__task6&&window.__task6.projects)?window.__task6.projects():(window.__orchProjects||[p]);
 window.__orchRenderProjects=window.renderProjects;
 window.__orchOpen(p);
}
window.__orchEnsureProjectWindows=function(p){var ws=ensureProjectWindows(p);return applyWinArchiveFlags(p,ws)};
window.__orchSaveProjectWindows=saveWindows;
window.__orchDebug={
 activeRoom:function(){return activeWindow(proj())},
 roomBots:function(){return roomBots(proj())},
 rooms:function(){return ensureProjectWindows(proj())},
 windows:function(){return ensureProjectWindows(proj())},
 activeWindow:function(){return activeWindow(proj())},
 refreshView:function(){try{render()}catch(e){}},
 closeWorkspace:function(){try{close()}catch(e){}},
 switchWindow:function(id){return switchWindow(id)},
 createWindow:function(name){return createWindow(name)},
 enableGroup:function(id){return enableWindowGroup(id)},
 openWindowSettings:function(id){return openRoomMgr(id)},
 appendTest:function(t,ids,optionalWindowId){
  try{var p=proj();var tg=(t||bots(p)).slice();var wid=optionalWindowId||activeWindow(p).id;var r=appendSimOutputs(p,tg,wid);return {ok:true,added:r,files:loadProjFiles(p).files.length}}
  catch(e){return {ok:false,err:String(e&&e.stack||e)}}
 },
 state:orch,
 openBotTeam:openBotTeam,closeBotTeam:closeBotTeam,openBotModal:openBotModal,openWinConn:openWinConn,closeWinConn:closeWinConn,openBotSettings:openBotSettings,topModal:topModal
};
window.YanbanBotPool={
 listProjects:function(){
  var list=[];try{if(window.__task6&&typeof window.__task6.projects==='function')list=window.__task6.projects()||[]}catch(e){}
  if(!Array.isArray(list)||!list.length)list=window.__orchProjects||[];
  if(!Array.isArray(list)||!list.length){try{var ls=JSON.parse(localStorage.getItem('yanban-projects-v1')||'[]');if(Array.isArray(ls)&&ls.length)list=ls}catch(e){}}
  return Array.isArray(list)?list.filter(function(p){return p&&p.id}):[];
 },
 projectBots:function(p){if(!p)return[];return loadBots(p).slice()},
 openProject:function(){return proj()},
 openProjectModal:function(){openBotModal()},
 addGlobalBotsToProject:addGlobalBotsToProject,
 saveProjectBots:saveBots,
 modelOptionsFor:botModelOptionsFor,
 agentOptionsHtml:botAgentOptionsHtml,
 modelsForAgent:modelsForBotAgent,
 effortInnerHtml:effortOptionsInnerHtml,
 entryForChatId:entryForChatId,
 loadSkills:loadSkills,
 loadExperts:loadExperts
};
if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',initEvents);else initEvents();
})();
