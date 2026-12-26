(() => {
 const get=id=>document.getElementById(id), panel=get('taskPanel'), box=get('taskRows'),
  title=get('taskTitle'), files=get('taskFiles'), criteria=get('taskCriteria'), worker=get('taskWorker'),
  reviewer=get('taskReviewer'), state=get('taskState'), send=get('taskSubmit');
 const id=()=>Array.from(crypto.getRandomValues(new Uint8Array(16)),x=>x.toString(16).padStart(2,'0')).join('');
 const states={queued:'\u5f85\u9886\u53d6',editing:'\u4fee\u6539\u4e2d',review:'\u5f85\u9a8c\u6536',
  changes_requested:'\u9000\u56de\u4fee\u6539',approved:'\u5df2\u9a8c\u6536',cancelled:'\u5df2\u53d6\u6d88'};
 const rpc=async (path,body)=>{
  const response=await fetch('/migration/'+path,{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(body),cache:'no-store'});
  if(!response.ok)throw Error(String(response.status));return response.json();
 };
 let mark='',memberMark='', busy=false,pending=null;
 async function refresh(){
  try{
   const [tasks,people]=await Promise.all([rpc('room-task',{action:'list'}),rpc('room-pair',{action:'list'})]);
   panel.hidden=false;
   const members=people.members.filter(x=>x.state==='bound'), names=new Map(members.map(x=>[x.id,x.name]));
   const mk=JSON.stringify(members);
   if(mk!==memberMark){
    memberMark=mk;
    for(const select of [worker,reviewer]){
     const old=select.value;select.replaceChildren(new Option('\u9009\u62e9\u5df2\u8fde\u63a5\u52a9\u7406',''));
     for(const who of members)select.add(new Option(who.name,who.id));
     if(names.has(old))select.value=old;
    }
   }
   if(!busy)send.disabled=members.length<2;
   const key=JSON.stringify(tasks.tasks)+mk;if(key===mark)return;mark=key;box.replaceChildren();
   for(const t of tasks.tasks){
    const row=document.createElement('li'), heading=document.createElement('strong'), desc=document.createElement('p');
    heading.textContent=t.Title+' \u00b7 '+(states[t.State]||t.State);
    desc.textContent=[(names.get(t.Worker)||t.Worker)+' \u2192 '+(names.get(t.Reviewer)||t.Reviewer),
      t.Criteria,t.Revision,t.WorkerProof,t.ReviewNote].filter(Boolean).join(' | ');
    row.append(heading,desc);
    if(!['approved','cancelled'].includes(t.State)){
     const btn=document.createElement('button');btn.type='button';btn.textContent='\u53d6\u6d88\u4efb\u52a1';
     btn.onclick=()=>mutate('cancel',{task_id:t.ID,operation_id:id()});row.append(btn);
    }
    box.append(row);
   }
  }catch{}
 }
 async function mutate(action,params){
  if(busy)return false;
  busy=true;send.disabled=true;state.textContent='';
  try{
   await rpc('room-task',{action,params});state.textContent='\u5df2\u4fdd\u5b58';return true;
  }catch{state.textContent='\u672a\u786e\u8ba4\uff0c\u8bf7\u68c0\u67e5\u540e\u91cd\u8bd5';return false;}
  finally{busy=false;await refresh();}
 }
 send.onclick=async()=>{
  const input={title:title.value.trim(),files:files.value.split(/\r?\n/).map(x=>x.trim()).filter(Boolean),
    note:criteria.value.trim(),worker:worker.value,reviewer:reviewer.value};
  if(!input.title||!input.files.length||!input.note||!input.worker||!input.reviewer||input.worker===input.reviewer){
   state.textContent='\u8bf7\u586b\u5199\u6807\u9898\u3001\u6587\u4ef6\u8303\u56f4\u3001\u9a8c\u6536\u6761\u4ef6\uff0c\u5e76\u9009\u62e9\u4e0d\u540c\u7684\u52a9\u7406\u3002';return;
  }
  const stamp=JSON.stringify(input);
  if(!pending||pending.stamp!==stamp)pending={stamp,params:{...input,task_id:id(),operation_id:id()}};
  if(await mutate('assign',pending.params)){pending=null;title.value=files.value=criteria.value='';}
 };
 refresh();setInterval(refresh,2500);
})();

