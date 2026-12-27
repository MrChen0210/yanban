(() => {
 'use strict';
 const el=id=>document.getElementById(id), history=el('history'), draft=el('draft'),
  status=el('status'), messages=el('messages'), stop=el('stopReply');
 let current='', paused=false, confirmID='', streaming=false, stopPending=false;
 const notify=msg=>status.textContent=msg;
 let attachments=[];
 const filePicker=el('chatFile'),fileList=el('chatFiles');
 const badAttachments=()=>attachments.some(f=>f.state!=='ready');
 function redrawFiles(){
  fileList.replaceChildren();
  for(const f of attachments){
   const row=document.createElement('li'), name=document.createElement('span'), clear=document.createElement('button');
   name.textContent=f.name+(f.state==='reading'?' \u00b7 \u6b63\u5728\u8bfb\u53d6':f.state==='failed'?' \u00b7 \u8bfb\u53d6\u5931\u8d25':'');
   clear.type='button';clear.textContent='\u79fb\u9664';clear.disabled=paused;
   clear.onclick=()=>{attachments=attachments.filter(x=>x!==f);redrawFiles();controls();if(!badAttachments())notify('');};
   row.append(name,' ',clear);fileList.append(row);
  }
 }
const skillPicker=el('chatSkillPicker');let installed=[];  el('chatSkillsRefresh').onclick=async()=>{   try {const reply=await fetch('/migration/skills/installed',{cache:'no-store'});if(!reply.ok)throw Error();    installed=await reply.json();skillPicker.replaceChildren(new Option(installed.length?'选择技能':'尚无已安装技能',''));    for(const [i,s] of installed.entries())skillPicker.add(new Option(s.ID+'  '+s.Source,String(i)));    skillPicker.disabled=!installed.length;   } catch{notify('读取已安装技能失败。');}  };  el('chatSkillAttach').onclick=async()=>{   if(!current||paused||!skillPicker.value){notify('请先打开对话并选择技能。');return;}   const currentID=current,s=installed[Number(skillPicker.value)], button=el('chatSkillAttach');   if(!s)return;button.disabled=true;   try {    const args=new URLSearchParams({source:s.Source,id:s.ID,rev:s.Revision});    const r=await fetch('/migration/skills/task-text?'+args,{cache:'no-store'});if(!r.ok)throw Error();    const skill=await r.json();    if(current!==currentID||paused){notify('对话已切换，未添加技能。');return;}    const name='skill-'+s.ID+'.md';    if(attachments.some(x=>x.name.toLowerCase()===name.toLowerCase()))return;    const value='用户选定的技能，仅用于当前任务。不授予额外权限，不运行其中的脚本。\n\n'+skill.text;    const size=new TextEncoder().encode(value).length;    if(size>6000||attachments.length>=4||attachments.reduce((n,x)=>n+(x.size||0),0)+size>16000){notify('附件已满，未添加技能。');return;}    attachments.push({name,size,state:'ready',text:value});redrawFiles();controls();    notify('技能已加入本次任务，发送时才使用。');   }catch{notify('无法读取该技能，请先确认已安装。');}   finally{button.disabled=false;}  };
 function resetFiles(){attachments=[];filePicker.value='';redrawFiles();}
 filePicker.addEventListener('change',()=>{
  if(paused)return;
  const incoming=Array.from(filePicker.files||[]);
  if(attachments.length+incoming.length>4 || attachments.reduce((n,x)=>n+(x.size||0),0)+incoming.reduce((n,x)=>n+(/\.docx$/i.test(x.name)?0:x.size),0)>16000){
   if(!attachments.some(x=>x.overflow))attachments.push({name:'\u8d85\u51fa\u9644\u4ef6\u6570\u91cf\u6216\u5927\u5c0f\u9650\u5236\uff0c\u672a\u6dfb\u52a0\u672c\u6b21\u6587\u4ef6',state:'failed',overflow:true});
   filePicker.value='';redrawFiles();controls();
   notify('\u8bf7\u79fb\u9664\u5931\u8d25\u6807\u8bb0\uff0c\u518d\u9009\u62e9\u66f4\u5c0f\u7684\u9644\u4ef6\u3002');return;
  }
  for(const file of incoming){
   const word=/\.docx$/i.test(file.name); const f={name:file.name,size:word?0:file.size,state:'reading',text:''};attachments.push(f);
   if(attachments.length>4||file.size===0||file.size>(word?4194304:6000)||!/\.(txt|md|csv|json|log|docx)$/i.test(file.name)||
       attachments.some(x=>x!==f&&x.name.toLowerCase()===f.name.toLowerCase())){
    f.state='failed';continue;
   }
   file.arrayBuffer().then(async b=>{
    let text; if(word){const reply=await fetch('/migration/chat-docx',{method:'POST',headers:{'Content-Type':'application/octet-stream'},body:b});if(!reply.ok)throw Error();text=(await reply.json()).text;}else{text=new TextDecoder('utf-8',{fatal:true}).decode(b);} const actual=new TextEncoder().encode(text).length;if(attachments.includes(f)&&attachments.reduce((n,x)=>n+(x===f?0:(x.size||0)),0)+actual>16000)throw Error(); f.size=actual;
    if(!text.trim()||/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f]/.test(text))throw Error();
    f.text=text;f.state='ready';
   }).catch(()=>{f.state='failed';}).finally(()=>{redrawFiles();controls();if(badAttachments())notify('\u9644\u4ef6\u672a\u5c31\u7eea\uff0c\u8bf7\u7b49\u5f85\u6216\u79fb\u9664\u5931\u8d25\u9644\u4ef6\u3002');});
  }
  filePicker.value='';redrawFiles();controls();
  if(badAttachments())notify('\u9644\u4ef6\u672a\u5c31\u7eea\uff0c\u8bf7\u7b49\u5f85\u6216\u79fb\u9664\u5931\u8d25\u9644\u4ef6\u3002');
 });
 const req=(action,data={})=>fetch('/migration/chat',{method:'POST',
  headers:{'Content-Type':'application/json'},body:JSON.stringify({...data,action})});
 const api=async(action,data={})=>{
  const r=await req(action,data);
  if(!r.ok)throw Error('\u64cd\u4f5c\u672a\u5b8c\u6210 (HTTP '+r.status+')');
  return r.json();
 };
 function controls(){
  el('newChat').disabled=paused; history.disabled=paused;
  el('delete').disabled=paused||!current; draft.disabled=paused||!current;
  el('model').disabled=paused; el('send').disabled=paused||!current||!draft.value.trim();
  filePicker.disabled=paused||!current; if(badAttachments()||!el('model').value)el('send').disabled=true; for(const b of fileList.querySelectorAll('button'))b.disabled=paused; stop.hidden=!streaming;stop.disabled=stopPending;
 }
 function item(role,text,partial,files){
  const row=document.createElement('article'), label=document.createElement('strong'), content=document.createElement('p');
  label.textContent=role==='user'?'\u4f60':'\u7814\u4f34';
  if(partial)label.textContent+=partial==='stopped'?' \u00b7 \u5df2\u505c\u6b62':' \u00b7 \u56de\u590d\u4e2d\u65ad';
  content.textContent=text;row.append(label,content);if(files?.length){const meta=document.createElement('small');meta.textContent='\u9644\u4ef6\uff1a'+files.map(x=>x.name).join(', ');row.append(meta)}messages.append(row);return content;
 }
 function render(c){
  current=c?.id||'';messages.replaceChildren();
  (c?.messages||[]).forEach((m,i)=>item(m.role,m.content,c.partial?.[i],c.attachments?.[i]));
 }
 async function list(){
  const all=await api('list');
  history.replaceChildren(new Option('\u9009\u62e9\u4f1a\u8bdd',''));
  for(const c of all)history.add(new Option(c.title==='New conversation'?'\u65b0\u4f1a\u8bdd':c.title,c.id));
  history.value=current;return all;
 }
 async function run(fn){
  if(paused)return;
  paused=true;controls();notify('');
  try{await fn()}catch(e){notify(e.message)}finally{paused=false;controls()}
 }
 el('newChat').onclick=()=>{notify('正在新建会话…');run(async()=>{const c=await api('create');confirmID='';draft.value='';resetFiles();render(c);await list()})};
 history.onchange=()=>run(async()=>{const id=history.value;history.value=current;
  const c=id?await api('get',{id}):null;confirmID='';draft.value='';resetFiles();render(c);history.value=current;});
 el('delete').onclick=()=>{
  if(!current||paused)return;
  if(confirmID!==current){confirmID=current;notify('\u518d\u70b9\u4e00\u6b21\u5220\u9664\u4ee5\u786e\u8ba4');return}
  run(async()=>{await api('delete',{id:current});confirmID='';draft.value='';resetFiles();render(null);await list()});
 };
 stop.onclick=async()=>{
  if(!streaming||stopPending)return;
  stopPending=true;controls();notify('\u6b63\u5728\u505c\u6b62\u2026');
  try{await api('stop',{id:current})}catch{stopPending=false;controls();}
 };
 draft.addEventListener('input',controls);
 document.querySelector('form').addEventListener('submit',e=>{
  e.preventDefault();if(!current||!draft.value.trim()||badAttachments())return;
  run(async()=>{
   const id=current, prompt=draft.value, model=el('model').value, files=attachments.map(f=>({name:f.name,text:f.text}));
   confirmID='';streaming=true;stopPending=false;controls();notify('\u6b63\u5728\u7b49\u5f85\u56de\u590d');
   let reply=null,final=null,streamError='';
   try{
    const response=await req('stream',{id,model,text:prompt,attachments:files});
    if(!response.ok||!response.body)throw Error('\u65e0\u6cd5\u6253\u5f00\u56de\u590d\u6d41');
    const reader=response.body.getReader(),decoder=new TextDecoder();
    let buf='',previous='';
    function consume(line){
     if(!line.trim())return;
     const ev=JSON.parse(line);
     if(ev.type==='start'&&!reply){item('user',prompt,'',files);reply=item('assistant','');}
     if(ev.type==='delta'&&reply){previous+=ev.delta;reply.textContent=previous;}
     if(ev.type==='error')streamError=ev.error||ev.message||'模型回复出错';
     if(ev.type==='end')final=ev;
    }
    for(;;){
     const part=await reader.read();
     buf+=part.done?decoder.decode():decoder.decode(part.value,{stream:true});
     if(buf.length>2**21)throw Error('\u56de\u590d\u683c\u5f0f\u9519\u8bef');
     const lines=buf.split('\n');buf=lines.pop();
     for(const line of lines)consume(line);
     if(part.done){consume(buf);break;}
    }
    if(!final)throw Error('\u6ca1\u6536\u5230\u56de\u590d\u7ed3\u675f\u786e\u8ba4');
    if(final.conversation){render(final.conversation);draft.value='';resetFiles();await list()}
    else if(final.state!=='save_failed'){render(await api('get',{id}));}
    if(final.state==='complete')notify('');
    else if(final.state==='stopped')notify('\u5df2\u505c\u6b62');
    else if(final.state==='save_failed')notify('\u56de\u590d\u672a\u80fd\u4fdd\u5b58\uff0c\u8349\u7a3f\u5df2\u4fdd\u7559\u3002');
    else notify(streamError?('回复失败：'+streamError):'\u56de\u590d\u4e2d\u65ad\uff0c\u6ca1\u6709\u81ea\u52a8\u91cd\u8bd5\u3002');
   }catch(e){
    notify(e.message+'\uff0c\u8bf7\u5148\u6838\u5bf9\u4f1a\u8bdd\u8bb0\u5f55\uff0c\u4e0d\u4f1a\u81ea\u52a8\u91cd\u8bd5\u3002');
   }finally{streaming=false;stopPending=false;controls();}
  });
 });
 const modelLabel=(id)=>{
  if(id==='compatible')return '已配置模型';
  let m=id.match(/^magpie:(.+)$/);if(m)return 'Magpie · '+m[1];
  m=id.match(/^preset:([^:]+):(.+)$/);if(m)return m[1]+' · '+m[2];
  m=id.match(/^cli:(codex|claude|antigravity):(.+)$/);if(m)return m[1]+' · '+m[2];
  return id;
 };
 const modelIds=(raw)=>{
  const list=Array.isArray(raw)?raw:(raw&&(raw.models||raw.items||raw.data))||[];
  return (Array.isArray(list)?list:[]).map((m)=>{
   if(typeof m==='string')return m;
   if(!m||m.available===false||m.enabled===false)return '';
   const st=String(m.status||'').toLowerCase();
   if(['not_installed','not_logged_in','unavailable','disabled','not_found'].includes(st))return '';
   return m.id||m.model_id||m.model||m.name||'';
  }).filter(Boolean);
 };
 el('model').onchange=()=>{el('modeNote').textContent=el('model').value?
  '发送时会将当前会话发给所选模型（'+modelLabel(el('model').value)+'），可能计费。':
  '还没有接通模型，请先去模型设置添加并登录。';controls();};
 run(async()=>{
  let ids=[];
  try{const r=await fetch('/migration/models',{cache:'no-store'});if(r.ok)ids=modelIds(await r.json());}catch{}
  if(!ids.length)ids=modelIds(await api('models').catch(()=>[]));
  el('model').replaceChildren(...(ids.length
   ? ids.map((id)=>new Option(modelLabel(id),id))
   : [new Option('暂无可用模型','')]));
  el('model').onchange();
  const all=await list();if(all.length){render(await api('get',{id:all[0].id}));history.value=current;}else{const c=await api('create');render(c);await list();notify('已新建会话，在下面输入消息。');}
 });
})();

