(() => {
 const el=id=>document.getElementById(id), field=el('endpoint'), img=el('providerIcon'),
  visual=el('iconFallback'), button=el('getProviderIcon'), feedback=el('iconFeedback');
 const key='yanban.provider.icon.v1';
 let latest=0;
 const valid=data=>typeof data==='string'&&data.length<180000&&/^data:image\/(?:png|x-icon);base64,[A-Za-z0-9+/]+={0,2}$/.test(data);
 function show(data){
  const ok=valid(data);img.hidden=!ok;visual.hidden=ok;
  if(ok)img.src=data;else img.removeAttribute('src');
 }
 function cached(){
  latest++;button.disabled=false;feedback.textContent='';show('');
  try{const saved=JSON.parse(localStorage.getItem(key)||'null');if(saved?.endpoint===field.value.trim())show(saved.icon);}catch{}
 }
 field.addEventListener('input',cached);
 el('vendor').addEventListener('change',cached);
 document.addEventListener('yanban-provider-loaded',cached);
 button.onclick=async()=>{
  if(!field.reportValidity())return;
  const url=field.value.trim(), sequence=++latest;
  button.disabled=true;feedback.textContent='\u6b63\u5728\u53d6\u56fe\u6807\u2026';
  try{
   const response=await fetch('/migration/provider-icon',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({endpoint:url})});
   if(!response.ok)throw Error();
   const data=await response.json();
   if(sequence!==latest||url!==field.value.trim())return;
   show(data.icon);
   if(valid(data.icon)){
    try{localStorage.setItem(key,JSON.stringify({endpoint:url,icon:data.icon}));}catch{}
    feedback.textContent='\u5df2\u53d6\u5f97\u56fe\u6807';
   }else{feedback.textContent='\u8be5\u5730\u5740\u672a\u63d0\u4f9b\u53ef\u7528\u56fe\u6807\uff0c\u4fdd\u7559\u9ed8\u8ba4\u56fe\u6807\u3002';}
  }catch{if(sequence===latest)feedback.textContent='\u56fe\u6807\u83b7\u53d6\u5931\u8d25\uff0c\u4e0d\u5f71\u54cd\u6a21\u578b\u4f7f\u7528\u3002';}
  finally{if(sequence===latest)button.disabled=false;}
 };
 cached();
})();

