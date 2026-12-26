(() => {
 const dlg=document.getElementById('skillInstallDialog'), status=document.getElementById('skillInstallStatus');
 const submit=document.getElementById('skillInstallConfirm'), pre=document.getElementById('skillInstallText');
 let chosen, pending, origin;
 function error(status){
  return status===422?'该技能包含预览版不支持的附件或脚本。':status===404?'未找到支持的技能文件。':status===409?'已安装，或来源已变化。请重新查看。':'暂时读不到技能来源，请重试。';
 }
 document.getElementById('skillResults').addEventListener('click',async e=>{
  const b=e.target.closest('button[data-skill-id]');
  if(!b||dlg.open)return;
  pending=new AbortController();const req=pending;origin=b;chosen=null;
  pre.textContent='';status.textContent='正在读取公开仓库…';submit.disabled=true;dlg.showModal();
  try{
   const q=new URLSearchParams({id:b.dataset.skillId,source:b.dataset.skillSource});
   const r=await fetch('/migration/skills/inspect?'+q,{cache:'no-store',signal:req.signal});
   if(!r.ok){if(pending===req)status.textContent=error(r.status);return;}
   const data=await r.json();
   if(pending!==req||typeof data.Text!=='string')return;
   const {Source,ID,Revision,Digest}=data;chosen={Source,ID,Revision,Digest};
   status.textContent=Source+' · '+Revision.slice(0,12);pre.textContent=data.Text;submit.disabled=false;
  }catch{if(pending===req&&!req.signal.aborted)status.textContent=error(0);}
 });
 dlg.addEventListener('close',()=>{pending?.abort();pending=null;chosen=null;origin?.focus();});
 dlg.addEventListener('cancel',e=>{if(dlg.dataset.installing==='true')e.preventDefault();});
 const close=document.getElementById('skillInstallClose');
 close.addEventListener('click',()=>dlg.close());
 submit.addEventListener('click',async ()=>{
  if(!chosen||submit.disabled)return;
  submit.disabled=true;close.disabled=true;dlg.dataset.installing='true';status.textContent='正在安装…';
  try{
   const r=await fetch('/migration/skills/install',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(chosen)});
   if(!r.ok){status.textContent=error(r.status);return;}
   status.textContent='已安装 '+chosen.ID+'。可在对话页选用。';
   if(origin)origin.textContent='已安装／查看';
  }catch{status.textContent=error(0);}
  finally{close.disabled=false;delete dlg.dataset.installing;}
 });
})();