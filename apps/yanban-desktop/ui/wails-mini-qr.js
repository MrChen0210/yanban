(() => {
 const by=id=>document.getElementById(id), image=by('miniQRImage'), status=by('miniQRStatus');
 const start=by('miniQRStart'), cancel=by('miniQRCancel'), forget=by('miniQRForget');
const tasks=by('miniTasks'), taskList=by('miniTaskList'), load=by('miniTaskLoad'), taskStatus=by('miniTaskStatus');  load.onclick=async()=>{   load.disabled=true;taskStatus.textContent='正在读取小程序任务';   try{    const result=await fetch('/migration/wechat/tasks',{cache:'no-store'});    if(!result.ok)throw Error();    const {items}=await result.json();    const state={pending:'待处理',running:'运行中',completed:'已完成',failed:'失败',cancelled:'已取消'};    taskList.replaceChildren();    for(const item of items){     const row=document.createElement('li'), title=document.createElement('strong'), detail=document.createElement('p');     title.textContent=(item.title||'未命名任务')+'  '+(state[item.status]||item.status);     detail.textContent=(item.result||'')+(item.result_truncated?'（结果摘要）':'');     row.append(title);if(detail.textContent)row.append(detail);taskList.append(row);    }    taskStatus.textContent=items.length?'只读显示当前账号的任务。':'暂无小程序任务。';   }catch{taskStatus.textContent='暂时读不到任务，请重试。';}   finally{load.disabled=false;}  };
 let timer, generation=0;
 async function request(action) {
  const settings=action?{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({Action:action})}:{};
  const res=await fetch('/migration/wechat/qr',{...settings,cache:'no-store'});
  if(!res.ok)throw Error();
  return res.json();
 }
 function render(view) {
  clearTimeout(timer);
  const state=view.state; tasks.hidden=state!=='confirmed';
  forget.hidden=state!=='confirmed'; start.hidden=state==='confirmed'||state==='unconfigured';
  start.disabled=false;
  start.textContent=state==='pending'||state==='expired'?'刷新二维码':'生成登录二维码';
  cancel.hidden=state!=='pending';cancel.disabled=false;
  image.hidden=state!=='pending'||!/^data:image\/png;base64,[A-Za-z0-9+/=]+$/.test(view.image||'');
  if(image.hidden)image.removeAttribute('src');else if(image.getAttribute('src')!==view.image)image.src=view.image;
  status.textContent=({unconfigured:'微信登录还没开通：登录服务未配置，暂时不能扫码登录。',idle:'生成二维码后，用微信扫码并在研伴小程序确认。',pending:'等待手机确认…',expired:'二维码已过期或已使用，请刷新后重扫。',confirmed:'本次扫码已确认。本机加密保存登录，有效期内重启无需再扫码。这里只查看任务，不领取或执行。'})[state]||'登录状态不可用。';
  if(state==='pending')timer=setTimeout(()=>run('poll'),1400);
 }
 async function run(action) {
  clearTimeout(timer);
  const id=++generation;
  if(action==='start'||action==='cancel'){start.disabled=true;cancel.disabled=true;}
  try{
   const view=await request(action);
   if(id===generation)render(view);
  }catch{
   if(id!==generation)return;
   status.textContent='暂时连不上登录服务，请重试。';start.disabled=false;cancel.disabled=false;
   if(action==='poll'&&!cancel.hidden)timer=setTimeout(()=>run('poll'),2500);
  }
 }
 start.onclick=()=>run('start');cancel.onclick=()=>run('cancel');forget.onclick=()=>run('forget');void run();
})();