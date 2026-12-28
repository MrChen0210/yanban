/* 项目群（一个项目窗口就是一个群，bot 是群成员；群顶栏照主人定版：
   新建 bot 加入群 / 终端 / 浏览器 / 文件 / diff / 分屏 / 群成员 / 用量）。
   派活走后端 delegate_task 真模型；diff 读后端编排运行账本
   （orchestration_run_list/get 的 changed_files + diff_summary）；
   浏览器/用量开主界面真面板；群成员/分屏是本页真切换。
   终端与项目文件后端尚无（无终端会话、项目未绑定文件夹），点击如实说明，不假开。 */
(function(){
var orch={projId:null,botId:null,split:true,members:true,diffHtml:null};
var ROLES=[['产品','需求与范围'],['项目经理','排期与协调'],['设计','界面与交互'],['研究','调研与方案'],['前端','界面实现'],['后端','接口与数据'],['测试验收','验收与回归'],['评审','代码评审'],['安全','安全检查'],['运维','部署与运行'],['文档','说明与记录']];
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
 return{id:Date.now()+Math.floor(Math.random()*9999),name:role+' bot',role:role,module:role,model:model||'',
  manager:manager||'总控助理（管全部）',assignedBy:by||'助理分配',status:'idle'}}
/* 只认后端真目录里的已接通模型；没有就返回空，不写死假模型名冒充绑定。 */
function realModels(){var list=[];if(typeof T3_PROVIDERS!=='undefined'){T3_PROVIDERS.forEach(function(p){if(!p.enabled||p.status!=='Available')return;(p.models||[]).forEach(function(m){var id=(typeof chatModelIdFor==='function')?chatModelIdFor(p.key,m.name,m.id):(m.chatId||m.id);if(id&&list.indexOf(id)===-1)list.push(id)})})}return list}
function addBot(role,model,manager,by){var p=proj();if(!p)return;var b=mkBot(role,model,manager,by);bots(p).push(b);orch.botId=b.id;save();render()}
function autoSplit(){var p=proj();if(!p)return;
 var rm=realModels();
 if(!rm.length){toast('还没有已接通的模型：先在「设置 · 模型」里接通，再生成角色 bot');return}
 ['产品','前端','后端','测试验收'].forEach(function(r,i){
  if(!bots(p).some(function(b){return b.role===r}))bots(p).push(mkBot(r,rm[i%rm.length],'总控助理（管全部）','助理分配'))});
 orch.botId=bots(p)[0].id;save();render();toast('已按软件开发分工生成角色 bot，绑定已接通模型')}
function flowStep(p){
 if(!bots(p).length)return 2;
 if(bots(p).some(function(b){return b.status==='running'||b.status==='blocked'}))return 3;
 if(bots(p).every(function(b){return b.status==='done'}))return 4;
 return 3;
}
function orchApi(body){
 return fetch('/migration/orchestration',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body)})
  .then(function(r){return r.json().catch(function(){return null}).then(function(d){
   if(!r.ok)throw new Error((d&&d.error)||('请求失败 '+r.status));return d})});
}
/* diff 真读后端编排账本：最近一次运行的每个子任务改动文件 + diff 摘要。
   没有运行记录就如实说没有，不编造改动。 */
async function loadDiff(){
 orch.split=true;orch.diffHtml='<p class="orch-dim">正在读取后端编排运行账本…</p>';render();
 try{
  var runs=await orchApi({action:'orchestration_run_list'});
  if(!Array.isArray(runs)||!runs.length){
   orch.diffHtml='<p class="orch-dim">后端还没有编排运行记录，没有文件改动可显示。在「设置 · 编排」发起编排后，子任务的真实改动文件与 diff 摘要会显示在这里。</p>';
  }else{
   var latest=runs.slice().sort(function(a,b){return (b.created_at_ms||0)-(a.created_at_ms||0)})[0];
   var run=await orchApi({action:'orchestration_run_get',run_id:latest.id});
   var tasks=(run&&run.tasks)||[];
   var changed=tasks.filter(function(t){return (t.changed_files&&t.changed_files.length)||t.diff_summary});
   var head='<p>最近编排运行 #'+esc(run.id)+' · '+esc(run.goal||'')+'（状态 '+esc(run.state||'')+'）</p>';
   orch.diffHtml=head+(changed.length?changed.map(function(t){
    return '<p><b>'+esc(t.title||t.id)+'</b></p>'+
     ((t.changed_files&&t.changed_files.length)?'<p class="orch-dim">改动文件：'+t.changed_files.map(esc).join('、')+'</p>':'')+
     (t.diff_summary?'<pre class="orch-diff-pre">'+esc(t.diff_summary)+'</pre>':'');
   }).join(''):'<p class="orch-dim">这次运行没有产生文件改动。</p>');
  }
 }catch(e){orch.diffHtml='<p class="orch-dim">diff 读取失败：'+esc(e&&e.message||e)+'</p>'}
 render();
}
function render(){
 var p=proj(),el=document.getElementById('orchView');if(!p||!el)return;
 var bs=bots(p),cur=bs.filter(function(b){return b.id===orch.botId})[0]||bs[0];
 var step=flowStep(p),accept=bs.filter(function(b){return b.role==='测试验收'})[0];
 var doneN=bs.filter(function(b){return b.status==='done'}).length;
 el.innerHTML=
 '<div class="orch-head"><button class="orch-back" id="orchBack">‹ 项目</button><h2>'+esc(p.name)+'</h2>'+
 '<span class="orch-badge">角色本地保存 · 派活走真实模型接口</span><span class="orch-sp"></span>'+
 '<button class="btn" id="orchAuto">按分工生成角色</button><button class="btn btn-primary" id="orchAdd">＋ 新建 bot 加入群</button></div>'+
 '<div class="orch-topbar" role="toolbar" aria-label="项目群工具栏">'+
 '<button class="orch-tool" id="orchToolTerminal" title="终端尚未接通后端">终端</button>'+
 '<button class="orch-tool" id="orchToolBrowser">浏览器</button>'+
 '<button class="orch-tool" id="orchToolFiles" title="项目尚未绑定文件夹">文件</button>'+
 '<button class="orch-tool" id="orchToolDiff">diff</button>'+
 '<button class="orch-tool" id="orchToolSplit" aria-pressed="'+orch.split+'">分屏</button>'+
 '<button class="orch-tool" id="orchToolMembers" aria-pressed="'+orch.members+'">群成员</button>'+
 '<button class="orch-tool" id="orchToolUsage">用量</button></div>'+
 '<ol class="orch-flow">'+FLOW.map(function(f,i){return '<li class="'+(i<step?'done':i===step?'on':'')+'"><span>'+(i+1)+'</span>'+f+'</li>'}).join('')+'</ol>'+
 '<p class="orch-note">每个 bot 绑定一个真实已接通模型；发送任务时调用后端 delegate_task 真实执行并回写状态与结果（可在「助理协作 · Bot 编排与同步 → 派活记录」回读账本）。点顶栏 diff 读取后端编排运行的真实改动文件与 diff 摘要；终端与项目文件尚未接通后端，点击会如实说明。</p>'+
 '<div class="orch-layout'+(orch.members?'':' no-members')+'"><aside class="orch-side"'+(orch.members?'':' hidden')+'><div class="orch-side-title">项目</div>'+
 '<div class="orch-proj">'+esc(p.name)+'</div><div class="orch-side-title">群成员 · Bots（角色）</div>'+
 (bs.length?bs.map(function(b){return '<button class="orch-bot'+(cur&&b.id===cur.id?' on':'')+'" data-bot="'+b.id+'"><span class="orch-dot '+b.status+'"></span><span class="orch-bot-main"><b>'+esc(b.name)+'</b><small>'+esc(b.role)+' · '+esc(b.model||'未绑定模型')+'</small><small>管：'+esc(b.manager)+' · '+esc(b.assignedBy)+'</small></span><span class="orch-status">'+statusLabel(b.status)+'</span></button>'}).join(''):'<div class="orch-empty">群里还没有 bot<br>点「按分工生成角色」或「新建 bot 加入群」</div>')+
 '<div class="orch-side-title">整合验收</div><div class="orch-accept">'+
 (bs.length?'已完成 '+doneN+' / '+bs.length+' 个 bot<br>验收 bot：'+(accept?esc(accept.name)+'（'+statusLabel(accept.status)+'）':'未设，点按分工生成')+'<br><span class="orch-dim">全部完成后整合，由验收 bot 单独验收</span>':'生成角色后这里看整合与验收状态')+
 '</div></aside><main class="orch-main">'+
 (cur?'<div class="orch-panes'+(orch.split?'':' no-split')+'"><section class="orch-pane"><header>'+esc(cur.name)+' · 对话</header><div class="orch-chat"><p>角色：'+esc(cur.role)+'</p><p>模型：'+esc(cur.model)+'</p><p>管理：'+esc(cur.manager)+'（'+esc(cur.assignedBy)+'）</p>'+(cur.lastOutput?'<div class="orch-dim" style="white-space:pre-wrap">最近输出：'+esc(cur.lastOutput.slice(0,2000))+'</div>':'<p class="orch-dim">输入任务后点发送，将真实调用绑定的模型执行。</p>')+'</div><div class="orch-composer"><input id="orchInput" placeholder="给这个 bot 发任务（真实调用模型）"><button class="btn" id="orchSend">发送</button></div></section>'+
 (orch.split?'<section class="orch-pane"><header>改动 diff</header><div class="orch-diff" id="orchDiffBody">'+(orch.diffHtml||'<p class="orch-dim">点顶栏 diff，读取后端编排运行账本里的真实改动文件与 diff 摘要。这里的 bot 派活（delegate_task）只调用模型、不改文件，所以没有文件改动可显示。</p>')+'</div></section>':'')+'</div>'
 :'<div class="orch-empty big">选择或新建一个 bot 加入群</div>')+
 '</main></div>';
 document.getElementById('orchBack').onclick=close;
 /* 群顶栏：能真开的真开（浏览器/用量/diff/分屏/群成员），
    终端与文件后端尚无，如实说明不假开。 */
 document.getElementById('orchToolTerminal').onclick=function(){toast('终端还没接通：后端没有终端会话，项目也没绑定文件夹，不能假开')};
 document.getElementById('orchToolFiles').onclick=function(){toast('项目文件还没接通：项目尚未绑定文件夹，没有可打开的目录')};
 document.getElementById('orchToolBrowser').onclick=function(){
  if(window.__yanbanBrowserPanel)window.__yanbanBrowserPanel.open();
  else toast('浏览器面板未加载（Ctrl+Shift+B 也可打开）')};
 document.getElementById('orchToolUsage').onclick=function(){
  var b=document.getElementById('usageBtn');if(b)b.click();else toast('用量面板未加载')};
 document.getElementById('orchToolDiff').onclick=loadDiff;
 document.getElementById('orchToolSplit').onclick=function(){orch.split=!orch.split;render()};
 document.getElementById('orchToolMembers').onclick=function(){orch.members=!orch.members;render()};
 document.getElementById('orchAuto').onclick=autoSplit;
 document.getElementById('orchAdd').onclick=function(){
  var rm=realModels();
  if(!rm.length){toast('还没有已接通的模型：先在「设置 · 模型」里接通，再新建 bot');return}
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
  var rm=realModels();
  if(!rm.length){toast('还没有已接通的模型：先在「设置 · 模型」里接通再派发');send.disabled=false;send.textContent='发送';return}
  if(rm.indexOf(target.model)===-1)target.model=rm[0];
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
