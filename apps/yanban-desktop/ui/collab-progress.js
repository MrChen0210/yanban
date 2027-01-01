/* 助理协作：任务清单卡片（整体进度 + 单 Bot 进度）与按需审批卡片。
 * 机制参考 Orca / Alma：内部助理讨论静默推进清单，只有需要主人审批才跳出审批提示，结果由单一负责人汇报。
 * 样式参考 WorkBuddy / ZCode：轻边框白卡、细进度条、完成项勾选并划线。 */
(function(){
'use strict';
var CHECK_SVG='<svg width="11" height="11" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="3.2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m5 12.5 4.5 4.5L19 7.5"/></svg>';
var LIST_SVG='<svg width="15" height="15" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M9 6h11M9 12h11M9 18h11"/><path d="m3.5 5.5 1 1 2-2M3.5 11.5l1 1 2-2M3.5 17.5l1 1 2-2"/></svg>';
var CHEV_SVG='<svg width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>';
var SHIELD_SVG='<svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3 4.5 6v5.5c0 4.6 3.2 8.4 7.5 9.5 4.3-1.1 7.5-4.9 7.5-9.5V6Z"/><path d="M12 8v4M12 15h.01"/></svg>';

var lastBoardSig='',pairingApproval=null,lastPairFetch=0,pairFetchBusy=false;
var panelOpen=false,manualPanelToggle=false;
var notifiedKeys=Object.create(null);

function esc(s){return String(s==null?'':s).replace(/[&<>"']/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]})}
function dispName(n){try{if(typeof window.collabDisplayName==='function')return window.collabDisplayName(n)}catch(e){}return n}
function avatarHtml(name){try{if(typeof window.collabAvatarHtml==='function')return window.collabAvatarHtml(name,'collab-ava ctb-ava')}catch(e){}return ''}
function memberList(){return Array.isArray(window.collabMembersList)?window.collabMembersList:[]}

function normSt(s){
 s=String(s||'').toLowerCase();
 if(s==='done'||s==='completed'||s==='approved')return 'done';
 if(s==='active'||s==='running'||s==='working'||s==='review'||s==='in_progress')return 'active';
 return 'pending';
}

function deriveProgress(){
 var gp=window.collabProgressData;
 if(gp&&Array.isArray(gp.items)&&gp.items.length){
  var items=gp.items.map(function(it,i){
   var owners=Array.isArray(it.owners)?it.owners:[];
   return{id:String(it.id||('i'+i)),title:String(it.title||'任务项'),status:normSt(it.status),owners:owners,topic:it.topic||'',note:it.note||''};
  });
  var bots=[];
  if(Array.isArray(gp.bots)){
   bots=gp.bots.map(function(b){
    var bi=Array.isArray(b.items)?b.items:[];
    return{name:String(b.name||'助理'),status:gp.status,items:bi.map(function(x){return{text:String(x.text||''),status:normSt(x.status)}}).filter(function(x){return x.text})};
   });
  }
  return{goal:String(gp.goal||''),lead:String(gp.lead||''),status:String(gp.status||'running'),items:items,bots:bots,fromBackend:true};
 }
 // 真后端未下发独立 progress 时：用真实协作任务 tasks 与当前轮次 turns 合成进度视图。
 var items=[],tasks=Array.isArray(window.collabTaskList)?window.collabTaskList:[];
 tasks.slice(0,10).forEach(function(t,i){
  items.push({id:'t'+i,title:String(t.title||'协作任务'),status:normSt(t.status),owners:t.owner?[t.owner]:[],topic:'',note:t.status==='failed'?'失败':''});
 });
 var turns=(window.collabState&&Array.isArray(window.collabState.turns))?window.collabState.turns:[];
 turns.forEach(function(t,i){
  if(t.state&&t.state!=='idle'&&t.state!=='stopped'){
   var member=dispName(t.member);
   items.push({id:'turn'+i,title:(t.note&&String(t.note).slice(0,40))||('推进当前轮次任务'),status:'active',owners:[member],topic:member+' 正在处理当前任务',note:''});
  }
 });
 if(!items.length)return null;
 var botMap={};
 items.forEach(function(it){it.owners.forEach(function(o){var n=dispName(o);if(!botMap[n])botMap[n]=[];botMap[n].push({text:it.title,status:it.status})})});
 var bots=Object.keys(botMap).map(function(n){return{name:n,status:'running',items:botMap[n]}});
 var st=items.every(function(x){return x.status==='done'})?'done':'running';
 return{goal:items[0].title,lead:items[0].owners[0]||'',status:st,items:items,bots:bots,fromBackend:false};
}

var deciding=new Set(),decided=new Set();
function allApprovals(){
 var out=[];
 var list=Array.isArray(window.collabApprovalsList)?window.collabApprovalsList:[];
 list.forEach(function(a){
  if(a&&(!a.status||a.status==='pending'))out.push({source:'task',id:String(a.id||''),title:String(a.title||'操作审批'),reason:String(a.reason||''),requester:String(a.requester||'')});
 });
 if(pairingApproval&&pairingApproval.id){
  out.push({source:'pairing',id:String(pairingApproval.id),title:'接入审批 · 助理「'+dispName(pairingApproval.assistant||pairingApproval.name||'')+'」请求连接',reason:'该助理请求加入助理协作房间并收发任务消息，需你确认允许后才能接入。',requester:''});
 }
 // 消息流里若带有 approval 标记的消息也视为待审批项
 var byId=window.collabMsgsById||{};
 Object.keys(byId).forEach(function(k){
  var m=byId[k];
  if(m&&(m.kind==='approval'||m.approval===true)&&(m.status!=='approved'&&m.status!=='rejected')){
   out.push({source:'task',id:'msg-'+m.id,title:'操作审批 · '+dispName(m.from),reason:String(m.text||''),requester:String(m.from||'')});
  }
 });
 var seen=new Set();
 return out.filter(function(a){
  var key=a.source+':'+a.id;
  if(!a.id||seen.has(key)||decided.has(key))return false;
  seen.add(key);return true;
 });
}

function notifyNewApprovals(approvals){
 approvals.forEach(function(a){
  var key=a.source+':'+a.id;
  if(notifiedKeys[key])return;
  notifiedKeys[key]=1;
  try{if(typeof window.toast==='function')window.toast('需要你的审批：'+a.title)}catch(e){}
 });
}

function renderApprovalCard(a){
 return '<div class="ctb-approval" data-ap-key="'+esc(a.source+':'+a.id)+'">'+
  '<div class="ctb-ap-ico">'+SHIELD_SVG+'</div>'+
  '<div class="ctb-ap-main"><div class="ctb-ap-head"><span class="ctb-ap-badge">需审批</span><b class="ctb-ap-title">'+esc(a.title)+'</b></div>'+
  (a.reason?'<div class="ctb-ap-reason">'+esc(a.reason)+'</div>':'')+'</div>'+
  '<div class="ctb-ap-acts"><button type="button" class="ctb-act ctb-reject" data-ctb-decide="reject" data-ap-id="'+esc(a.id)+'" data-ap-source="'+esc(a.source)+'"'+(a.requester?' data-ap-req="'+esc(a.requester)+'"':'')+'>拒绝</button>'+
  '<button type="button" class="ctb-act ctb-allow" data-ctb-decide="allow" data-ap-id="'+esc(a.id)+'" data-ap-source="'+esc(a.source)+'"'+(a.requester?' data-ap-req="'+esc(a.requester)+'"':'')+'>批准</button></div></div>';
}

function renderProgressCard(p,collapsed){
 var items=p.items||[];
 var total=items.length,done=items.filter(function(x){return x.status==='done'}).length;
 var pct=total?Math.round(done/total*100):0;
 var stLabel=p.status==='done'?'已完成':(p.status==='awaiting_approval'?'待审批':(p.status==='stopped'?'已暂停':'进行中'));
 var stCls=p.status==='done'?'is-done':(p.status==='awaiting_approval'?'is-wait':(p.status==='stopped'?'is-stop':'is-run'));
 var listHtml=items.map(function(it){
  var cls=it.status==='done'?'is-done':(it.status==='active'?'is-active':'is-pending');
  var box=it.status==='done'?'<span class="ctb-box">'+CHECK_SVG+'</span>':(it.status==='active'?'<span class="ctb-box"><i></i></span>':'<span class="ctb-box"></span>');
  var right='';
  if(it.note)right='<span class="ctb-item-note">'+esc(it.note)+'</span>';
  else if(it.status==='active'){
   var who=(it.owners||[]).filter(Boolean).map(dispName).join('、');
   right='<span class="ctb-item-st">'+esc((it.owners||[]).length>1?'讨论中':'进行中')+(who?' · '+esc(who):'')+'</span>';
  }else if(it.status==='pending')right='<span class="ctb-item-wait">待处理</span>';
  var topicLine=(it.status==='active'&&it.topic)?'<div class="ctb-topic">当前讨论：'+esc(it.topic)+'</div>':'';
  return '<li class="ctb-item '+cls+'"><div class="ctb-item-row">'+box+'<span class="ctb-item-text">'+esc(it.title)+'</span>'+right+'</div>'+topicLine+'</li>';
 }).join('');

 var botsHtml='';
 if(p.bots&&p.bots.length){
  var cards=p.bots.map(function(b){
   var bt=b.items||[],bd=bt.filter(function(x){return x.status==='done'}).length,bp=bt.length?Math.round(bd/bt.length*100):0;
   var bSt=b.items.some(function(x){return x.status==='active'})?'进行中':(bd===bt.length&&bt.length?'已完成':(p.status==='awaiting_approval'?'等待审批':'待推进'));
   var li=bt.map(function(x){
    var c=x.status==='done'?'is-done':(x.status==='active'?'is-active':'');
    var ico=x.status==='done'?'<span class="ctb-mini-ico">'+CHECK_SVG+'</span>':(x.status==='active'?'<span class="ctb-mini-ico is-dot"><i></i></span>':'<span class="ctb-mini-ico is-ring"></span>');
    return '<li class="ctb-mini-item '+c+'">'+ico+'<span class="ctb-mini-txt">'+esc(x.text)+'</span></li>';
   }).join('');
   return '<div class="ctb-bot-card"><div class="ctb-bot-top">'+avatarHtml(b.name)+'<b class="ctb-bot-name">'+esc(dispName(b.name))+'</b><span class="ctb-bot-st">'+esc(bSt)+'</span><span class="ctb-bot-cnt">'+bd+'/'+bt.length+'</span></div>'+
    '<div class="ctb-mini-bar"><i style="width:'+bp+'%"></i></div><ul class="ctb-mini-list">'+li+'</ul></div>';
  }).join('');
  botsHtml='<div class="ctb-bots-sec"><div class="ctb-sec-title"><span>各助理任务进度</span><span class="ctb-sec-sub">单 Bot 完成一项勾一项</span></div><div class="ctb-bots-grid">'+cards+'</div></div>';
 }

 return '<div class="ctb-card">'+
  '<div class="ctb-head ctb-float-head">'+
   '<span class="ctb-title-ico">'+LIST_SVG+'</span><span class="ctb-title">任务清单</span>'+
   '<span class="ctb-status-pill '+stCls+'">'+stLabel+'</span>'+
   '<span class="ctb-count">'+done+'/'+total+'</span>'+
   '<span class="ctb-head-bar"><i style="width:'+pct+'%"></i></span>'+
   '<button type="button" class="ctb-close" title="收起任务清单" aria-label="收起任务清单">×</button></div>'+
  '<div class="ctb-body"><ul class="ctb-list">'+listHtml+'</ul>'+botsHtml+'</div></div>';
}

function stMeta(status){
 return status==='done'?{label:'已完成',cls:'is-done'}:(status==='awaiting_approval'?{label:'待审批',cls:'is-wait'}:(status==='stopped'?{label:'已暂停',cls:'is-stop'}:{label:'进行中',cls:'is-run'}));
}

function positionFloats(){
 var page=document.getElementById('collabPage'),head=document.querySelector('#collabPage .collab-head'),comp=document.querySelector('#collabPage .collab-composer');
 if(!page||!head||!comp)return;
 var pr=page.getBoundingClientRect(),hr=head.getBoundingClientRect(),cr=comp.getBoundingClientRect();
 var tf=document.getElementById('collabTaskFloat');
 if(tf){
  var avail=Math.floor(cr.top-hr.bottom-22);
  tf.style.top=(hr.bottom-pr.top+6)+'px';
  tf.style.maxHeight=Math.max(200,Math.min(540,avail))+'px';
 }
 var af=document.getElementById('collabApprovalFloat');
 if(af){
  af.style.left=(cr.left-pr.left)+'px';
  af.style.width=cr.width+'px';
  af.style.bottom=Math.max(8,Math.floor(pr.bottom-cr.top)+8)+'px';
 }
}

function renderBoard(force){
 var trig=document.getElementById('collabTaskTrigger');
 var tf=document.getElementById('collabTaskFloat');
 var af=document.getElementById('collabApprovalFloat');
 if(!trig||!tf||!af)return;
 var p=deriveProgress();
 var approvals=allApprovals();
 notifyNewApprovals(approvals);
 var st=approvals.length?{label:'待审批',cls:'is-wait'}:(p?stMeta(p.status):{label:'',cls:''});
 if(!p&&!approvals.length){
  trig.hidden=true;tf.hidden=true;af.hidden=true;panelOpen=false;lastBoardSig='empty';return;
 }
 if(p){
  var items=p.items||[],done=items.filter(function(x){return x.status==='done'}).length,total=items.length;
  var pct=total?Math.round(done/total*100):0;
  trig.hidden=false;
  trig.classList.toggle('is-ap-wait',approvals.length>0);
  trig.classList.toggle('is-open',panelOpen);
  trig.setAttribute('aria-expanded',panelOpen?'true':'false');
  trig.title=panelOpen?'收起任务清单浮层':'展开查看任务清单与单 Bot 进度（不占用聊天区）';
  trig.innerHTML='<span class="ctb-trig-ico">'+LIST_SVG+'</span><span class="ctb-trig-label">任务清单</span>'+
   '<span class="ctb-pill-st ctb-pill-status">'+st.label+'</span>'+
   '<span class="ctb-trig-cnt">'+done+'/'+total+'</span>'+
   '<span class="ctb-trig-bar"><i style="width:'+pct+'%"></i></span>'+
   (approvals.length?'<span class="ctb-trig-ap">'+approvals.length+' 项待审批</span>':'')+
   '<span class="ctb-trig-chev">'+CHEV_SVG+'</span>';
 }else{
  trig.hidden=true;
  if(!approvals.length)panelOpen=false;
 }
 tf.hidden=!panelOpen||!p;
 af.hidden=!approvals.length;
 var sig=JSON.stringify([panelOpen,approvals.map(function(a){return[a.id,a.status||'pending',a.reason]}),p]);
 if(!force&&sig===lastBoardSig){positionFloats();return}
 lastBoardSig=sig;
 tf.innerHTML=p?renderProgressCard(p,false):'';
 af.innerHTML=approvals.length?approvals.map(renderApprovalCard).join(''):'';
 af.querySelectorAll('[data-ap-key]').forEach(function(card){
  if(deciding.has(card.dataset.apKey))card.querySelectorAll('button').forEach(function(btn){btn.disabled=true});
 });
 positionFloats();
 requestAnimationFrame(positionFloats);
}

function refreshPairingApproval(force){
 var now=Date.now();
 if(pairFetchBusy||(!force&&now-lastPairFetch<2400))return;
 if(typeof window.invokeAsst!=='function')return;
 pairFetchBusy=true;lastPairFetch=now;
 Promise.resolve(window.invokeAsst('pairing_status')).then(function(r){
  pairFetchBusy=false;
  var next=r&&r.approval?r.approval:null;
  var prevJ=JSON.stringify(pairingApproval||null),nextJ=JSON.stringify(next||null);
  if(prevJ!==nextJ){pairingApproval=next;renderBoard(true)}
 }).catch(function(){pairFetchBusy=false});
}

function decideApproval(btn){
 var id=btn.getAttribute('data-ap-id'),src=btn.getAttribute('data-ap-source'),req=btn.getAttribute('data-ap-req')||'';
 var allow=btn.getAttribute('data-ctb-decide')==='allow';
 var card=btn.closest('.ctb-approval');
 if(card){card.querySelectorAll('button').forEach(function(b){b.disabled=true});btn.textContent='处理中…'}
 var key=src+':'+id;
 if(!id||deciding.has(key)||decided.has(key))return;
 deciding.add(key);
 Promise.resolve().then(function(){return src==='pairing'
  ?window.invokeAsst('pairing_approve',{id:id,allow:allow})
  :window.invokeAsst('collab_approval_decide',{approval_id:id,allow:allow,requester:req})
 }).then(function(result){
  if(!result||result.ok!==true)throw Error(result?.message||'未收到有效回执');
  deciding.delete(key);if(src==='task')decided.add(key);
  if(src==='pairing'){pairingApproval=null;refreshPairingApproval(true)}
  else{
   if(Array.isArray(window.collabApprovalsList))window.collabApprovalsList=window.collabApprovalsList.filter(function(x){return String(x.id)!==String(id)});
   if(window.collabProgressData){window.collabProgressData.approvals=(window.collabProgressData.approvals||[]).filter(function(x){return String(x.id)!==String(id)});}
  }
  lastBoardSig='';
  renderBoard(true);
  if(typeof window.refreshCollab==='function')Promise.resolve(window.refreshCollab()).catch(function(){});
  try{if(typeof window.toast==='function')window.toast(allow?'已批准该请求':'已拒绝该请求')}catch(e){}
 }).catch(function(err){
  deciding.delete(key);lastBoardSig='';renderBoard(true);
  try{if(typeof window.toast==='function')window.toast('审批提交失败：'+String(err&&err.message||err))}catch(e){}
 });
}

function setPanelOpen(v){
 panelOpen=!!v;
 if(panelOpen){var tf=document.getElementById('collabTaskFloat');if(tf&&tf.innerHTML.trim())tf.hidden=false}
 renderBoard(true);
}

function init(){
 var trig=document.getElementById('collabTaskTrigger'),tf=document.getElementById('collabTaskFloat'),af=document.getElementById('collabApprovalFloat');
 if(trig&&!trig.dataset.ctbBound){
  trig.dataset.ctbBound='1';
  trig.addEventListener('click',function(e){e.preventDefault();e.stopPropagation();setPanelOpen(!panelOpen)});
 }
 [tf,af].forEach(function(box){
  if(box&&!box.dataset.ctbBound){
   box.dataset.ctbBound='1';
   box.addEventListener('click',function(e){
    var t=e.target;if(!t||!t.closest)return;
    var dec=t.closest('[data-ctb-decide]');
    if(dec){e.preventDefault();e.stopPropagation();if(!dec.disabled)decideApproval(dec);return}
    if(t.closest('.ctb-close')){e.preventDefault();setPanelOpen(false);return}
   });
  }
 });
 document.addEventListener('click',function(e){
  if(!panelOpen)return;
  var t=e.target;
  if(tf&&!tf.hidden&&tf.contains(t))return;
  if(trig&&trig.contains(t))return;
  setPanelOpen(false);
 },true);
 document.addEventListener('keydown',function(e){
  if(e.key==='Escape'&&panelOpen){e.stopPropagation();setPanelOpen(false)}
 },true);
 window.addEventListener('resize',function(){try{positionFloats()}catch(e){}});
 renderBoard(true);
 setInterval(function(){
  try{
   if(window.state&&window.state.view!=='collab')return;
   var p=window.collabProgressData;
   var turns=(window.collabState&&window.collabState.turns)||[];
   var activeTurns=turns.some(function(t){return t.state==='working'||t.state==='stuck'});
   var running=(p&&p.status==='running')||activeTurns||(Array.isArray(window.collabApprovalsList)&&window.collabApprovalsList.length>0);
   refreshPairingApproval(false);
   if(running||pairingApproval){if(typeof window.refreshCollab==='function')window.refreshCollab()}
   else if(panelOpen)positionFloats();
  }catch(e){}
 },1200);
 window.__collabBoardDebug={render:function(){renderBoard(true)},open:function(v){setPanelOpen(v)},isOpen:function(){return panelOpen},getProgress:deriveProgress,approvals:allApprovals};
}

if(document.readyState==='loading')document.addEventListener('DOMContentLoaded',function(){init()});
else init();
window.renderCollabTaskBoard=function(){renderBoard(false)};
})();
