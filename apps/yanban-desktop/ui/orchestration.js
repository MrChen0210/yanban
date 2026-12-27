/* 项目子编排（参考 Orca 显示 + 主人14:08细化流程）：
   Muse布置→协作窗口多助理讨论定案→新建项目→项目下多窗口 bot+角色（助理分配/主人手动填）信息共享
   →整合+单独验收 bot。管理：一助理管全部 或 一对一管 bot。
   本地结构先行：worktree/派活/讨论同步后端未接通（豆包第17批），不假装真执行。 */
(function(){
var orch={projId:null,botId:null};
var ROLES=[['产品','需求与范围'],['项目经理','排期与协调'],['设计','界面与交互'],['研究','调研与方案'],['前端','界面实现'],['后端','接口与数据'],['测试验收','验收与回归'],['评审','代码评审'],['安全','安全检查'],['运维','部署与运行'],['文档','说明与记录']];
var MODELS=['DeepSeek V4.1 Flash','Claude Code','Codex','Antigravity'];
var FLOW=['布置任务','协作讨论定案','新建项目','角色分配','整合验收'];
function esc(t){return String(t||'').replace(/[&<>"]/g,function(c){return{'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;'}[c]})}
function proj(){return (window.__orchProjects||[]).filter(function(p){return p.id===orch.projId})[0]}
function bots(p){if(!p.bots)p.bots=[];return p.bots}
function save(){if(window.__orchSaveProjects)window.__orchSaveProjects()}
function statusLabel(s){return{idle:'待命',running:'运行中',done:'已完成',blocked:'待确认'}[s]||'待命'}
window.__orchOpen=function(p){orch.projId=p.id;orch.botId=bots(p).length?p.bots[0].id:null;
 document.getElementById('projBody').style.display='none';
 document.getElementById('orchView').style.display='block';render()};
function close(){document.getElementById('orchView').style.display='none';document.getElementById('projBody').style.display='';if(window.__orchRenderProjects)window.__orchRenderProjects()}
function mkBot(role,model,manager,by){
 return{id:Date.now()+Math.floor(Math.random()*9999),name:role+' bot',role:role,module:role,model:model||MODELS[0],
  manager:manager||'总控助理（管全部）',assignedBy:by||'助理分配',status:'idle',worktree:'待后端创建'}}
function realModels(){var list=[];if(typeof T3_PROVIDERS!=='undefined'){T3_PROVIDERS.forEach(function(p){if(!p.enabled||p.status!=='Available')return;(p.models||[]).forEach(function(m){var id=(typeof chatModelIdFor==='function')?chatModelIdFor(p.key,m.name,m.id):(m.chatId||m.id);if(id&&list.indexOf(id)===-1)list.push(id)})})}return list.length?list:MODELS}
function addBot(role,model,manager,by){var p=proj();if(!p)return;var b=mkBot(role,model,manager,by);bots(p).push(b);orch.botId=b.id;save();render()}
function autoSplit(){var p=proj();if(!p)return;
 ['产品','前端','后端','测试验收'].forEach(function(r,i){
  if(!bots(p).some(function(b){return b.role===r}))bots(p).push(mkBot(r,MODELS[i%MODELS.length],'总控助理（管全部）','助理分配'))});
 orch.botId=bots(p)[0].id;save();render();toast('已按软件开发分工生成角色 bot（本地预览，后端未接通）')}
function flowStep(p){
 if(!bots(p).length)return 2;
 if(bots(p).some(function(b){return b.status==='running'||b.status==='blocked'}))return 3;
 if(bots(p).every(function(b){return b.status==='done'}))return 4;
 return 3;
}
function render(){
 var p=proj(),el=document.getElementById('orchView');if(!p||!el)return;
 var bs=bots(p),cur=bs.filter(function(b){return b.id===orch.botId})[0]||bs[0];
 var step=flowStep(p),accept=bs.filter(function(b){return b.role==='测试验收'})[0];
 var doneN=bs.filter(function(b){return b.status==='done'}).length;
 el.innerHTML=
 '<div class="orch-head"><button class="orch-back" id="orchBack">‹ 项目</button><h2>'+esc(p.name)+'</h2>'+
 '<span class="orch-badge">角色本地保存 · 派活走真实模型接口</span><span class="orch-sp"></span>'+
 '<button class="btn" id="orchAuto">按分工生成角色</button><button class="btn btn-primary" id="orchAdd">＋ 新建子窗口</button></div>'+
 '<ol class="orch-flow">'+FLOW.map(function(f,i){return '<li class="'+(i<step?'done':i===step?'on':'')+'"><span>'+(i+1)+'</span>'+f+'</li>'}).join('')+'</ol>'+
 '<p class="orch-note">每个子窗口绑定一个真实已接通模型；发送任务时调用后端 delegate_task 真实执行并回写状态与结果（可在「助理协作 · Bot 编排与同步 → 派活记录」回读账本）。独立 worktree 与文件 diff 尚未接通后端，不在此伪造。</p>'+
 '<div class="orch-layout"><aside class="orch-side"><div class="orch-side-title">项目</div>'+
 '<div class="orch-proj">'+esc(p.name)+'</div><div class="orch-side-title">子窗口 · Bots（角色）</div>'+
 (bs.length?bs.map(function(b){return '<button class="orch-bot'+(cur&&b.id===cur.id?' on':'')+'" data-bot="'+b.id+'"><span class="orch-dot '+b.status+'"></span><span class="orch-bot-main"><b>'+esc(b.name)+'</b><small>'+esc(b.role)+' · '+esc(b.model)+'</small><small>管：'+esc(b.manager)+' · '+esc(b.assignedBy)+'</small></span><span class="orch-status">'+statusLabel(b.status)+'</span></button>'}).join(''):'<div class="orch-empty">还没有子窗口<br>点「按分工生成角色」或手动新建</div>')+
 '<div class="orch-side-title">整合验收</div><div class="orch-accept">'+
 (bs.length?'已完成 '+doneN+' / '+bs.length+' 个 bot<br>验收 bot：'+(accept?esc(accept.name)+'（'+statusLabel(accept.status)+'）':'未设，点按分工生成')+'<br><span class="orch-dim">全部完成后整合，由验收 bot 单独验收</span>':'生成角色后这里看整合与验收状态')+
 '</div></aside><main class="orch-main">'+
 (cur?'<div class="orch-panes"><section class="orch-pane"><header>'+esc(cur.name)+' · 对话</header><div class="orch-chat"><p>角色：'+esc(cur.role)+'</p><p>模型：'+esc(cur.model)+'</p><p>管理：'+esc(cur.manager)+'（'+esc(cur.assignedBy)+'）</p>'+(cur.lastOutput?'<div class="orch-dim" style="white-space:pre-wrap">最近输出：'+esc(cur.lastOutput.slice(0,2000))+'</div>':'<p class="orch-dim">输入任务后点发送，将真实调用绑定的模型执行。</p>')+'</div><div class="orch-composer"><input id="orchInput" placeholder="给这个 bot 发任务（真实调用模型）"><button class="btn" id="orchSend">发送</button></div></section>'+
 '<section class="orch-pane"><header>改动 diff</header><div class="orch-diff"><p class="orch-dim">worktree：'+esc(cur.worktree)+'</p><p class="orch-dim">后端接通后显示该 bot 文件改动，可逐行评论发回；整合时汇总到项目。</p></div></section></div>'
 :'<div class="orch-empty big">选择或新建一个子窗口</div>')+
 '</main></div>';
 document.getElementById('orchBack').onclick=close;
 document.getElementById('orchAuto').onclick=autoSplit;
 document.getElementById('orchAdd').onclick=function(){
  var rm=realModels();
  var role=prompt('角色（'+ROLES.map(function(r){return r[0]}).join('/')+'，别的方向可填别的模块）','前端');if(!role)return;
  var model=prompt('绑定的已接通模型 ID（可选：'+rm.slice(0,4).join(' / ')+'）',rm[0]);
  var mgr=prompt('谁管这个 bot（填助理名一对一管，留空=总控助理管全部）','');
  addBot(role,model||realModels()[0],mgr?mgr+'（一对一）':'总控助理（管全部）','主人手动填');
 };
 el.querySelectorAll('[data-bot]').forEach(function(n){n.onclick=function(){orch.botId=+n.dataset.bot;render()}});
 var send=document.getElementById('orchSend');
 if(send)send.onclick=async function(){
  var goal=(document.getElementById('orchInput')||{}).value||'';
  if(!goal.trim()){toast('请先填写要派给该 bot 的任务');return}
  if(!window.__yanbanDelegateReal){toast('派活模块未加载');return}
  send.disabled=true;send.textContent='模型执行中…';
  var target=bots(p).filter(function(x){return x.id===orch.botId})[0]||cur;
  target.model=(target.model&&target.model.indexOf(' ')===-1)?target.model:realModels()[0];
  try{
   var run=await window.__yanbanDelegateReal(goal,[target],target.model);
   var n=(run.nodes||[]).filter(function(x){return x.depth>0})[0]||{};
   target.status=n.status==='completed'?'done':'blocked';target.lastOutput=n.output||n.error||run.final_output||'';
   save();render();
   toast('已完成模型派发（运行 ID '+(run.run_id||'')+'，状态 '+run.status+'）');
  }catch(e){target.status='blocked';save();render();toast('派发失败：'+String(e&&e.message||e))}
  finally{send.disabled=false;send.textContent='发送'}
 };
}
})();
