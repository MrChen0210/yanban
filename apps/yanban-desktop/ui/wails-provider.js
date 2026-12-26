(() => {
 'use strict';
 const by=id=>document.getElementById(id);
 const [endpoint, model, key, vendor, save, list, test, picker, filter, options, count, feedback] =
 ['endpoint','model','key','vendor','save','list','test','picker','filter','options','count','feedback'].map(by);
 const form=document.querySelector('form');
 // 厂商预设（只填 API 密钥）：官方 OpenAI 兼容端点；无默认模型的厂商
 // 填完密钥点「获取模型」勾选，或在「更多设置」里手填模型 ID。
 const presets={
  openai:['https://api.openai.com/v1/chat/completions','gpt-5-mini','https://platform.openai.com/api-keys'],
  anthropic:['https://api.anthropic.com/v1/chat/completions','','https://console.anthropic.com'],
  gemini:['https://generativelanguage.googleapis.com/v1beta/openai/chat/completions','','https://aistudio.google.com/apikey'],
  deepseek:['https://api.deepseek.com/chat/completions','deepseek-flash','https://platform.deepseek.com'],
  kimi:['https://api.moonshot.cn/v1/chat/completions',''],
  qwen:['https://dashscope.aliyuncs.com/compatible-mode/v1/chat/completions',''],
  zhipu:['https://open.bigmodel.cn/api/paas/v4/chat/completions',''],
  volcengine:['https://ark.cn-beijing.volces.com/api/v3/chat/completions',''],
  openrouter:['https://openrouter.ai/api/v1/chat/completions','openrouter/free','https://openrouter.ai']
 };
 function syncKeyLink(){
  const preset=presets[vendor.value],box=by('keyLink');
  box.replaceChildren();
  if(preset&&preset[2]){
   const a=document.createElement('a');
   a.href=preset[2];a.target='_blank';a.rel='noreferrer';
   a.textContent='在此获取 API Key';
   box.append(' ',a);
  }
 }
 const messages={
  400:'\u68c0\u67e5 HTTPS \u5730\u5740\u548c\u6a21\u578b ID\uff1b\u6362\u5730\u5740\u9700\u8981\u91cd\u65b0\u586b Key\u3002',
  401:'API Key \u65e0\u6548\u6216\u6ca1\u6709\u8bfb\u53d6\u6a21\u578b\u5217\u8868\u7684\u6743\u9650\u3002',
  404:'\u8be5\u5730\u5740\u4e0d\u63d0\u4f9b\u6a21\u578b\u5217\u8868\uff0c\u4ecd\u53ef\u624b\u586b\u6a21\u578b ID\u3002',
  500:'\u65e0\u6cd5\u8bfb\u5199\u52a0\u5bc6\u8bbe\u7f6e\uff0c\u672a\u8986\u76d6\u539f\u6570\u636e\u3002'
 };
 let ids=[],loading=false,advanced=false; const advancedButton=by("providerAdvanced"); function syncProviderMode(){const preset=presets[vendor.value]; by("endpointField").hidden=!!preset&&!advanced;by("modelField").hidden=!!preset&&!!preset[1]&&!advanced; syncKeyLink();advancedButton.hidden=!preset;advancedButton.setAttribute("aria-expanded",String(advanced));} advancedButton.onclick=()=>{advanced=!advanced;syncProviderMode();};
 function hidePicker(){
  ids=[];filter.value='';options.replaceChildren();picker.hidden=true;
 }
 function showMatches(){
  const query=filter.value.trim().toLowerCase();
  const matches=ids.filter(id=>id.toLowerCase().includes(query));
  options.replaceChildren(...matches.slice(0,200).map(id=>new Option(id,id)));
  options.selectedIndex=-1;
  count.textContent=matches.length>200?'显示 '+matches.length+' 个模型，请继续缩小搜索':'显示 '+matches.length+' 个模型';
 }
 function disabled(on){
  loading=on;
  for(const el of [save,list,test,endpoint,model,key,vendor,filter,options])el.disabled=on;
 }
 async function call(action){
  const r=await fetch('/migration/provider',action?{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action,endpoint:endpoint.value,model:model.value,key:key.value})}:undefined);
  if(!r.ok)throw Error(messages[r.status]||(action==='models'?'\u53d6\u4e0d\u5230\u5217\u8868\uff0c\u53ef\u624b\u586b\u6a21\u578b ID\u3002':'\u64cd\u4f5c\u5931\u8d25 (HTTP '+r.status+')'));
  return r.json();
 }
 function render(cfg){
  endpoint.value=cfg.endpoint;model.value=cfg.model;key.value='';
  vendor.value=Object.keys(presets).find(id=>presets[id][0]===cfg.endpoint)||'';
  endpoint.readOnly=!!vendor.value;syncProviderMode(); document.dispatchEvent(new Event("yanban-provider-loaded"));
  key.placeholder=cfg.has_key?'\u5df2\u4fdd\u5b58\uff1b\u5730\u5740\u4e0d\u53d8\u65f6\u53ef\u7559\u7a7a':'\u8f93\u5165 API Key';
  by('deleteProvider').hidden=!cfg.has_key;
 }
 async function action(kind){
  if(loading || !(kind==='models'?endpoint.reportValidity():form.reportValidity()))return;
  disabled(true);
  feedback.textContent='\u6b63\u5728\u5904\u7406\u2026';
  if(kind==='models')hidePicker();
  try{
   const result=await call(kind);
   if(kind==='save'){render(result);feedback.textContent='\u5df2\u4fdd\u5b58'}
   else if(kind==='test'){feedback.textContent='\u6d4b\u8bd5\u901a\u8fc7\uff0c\u672a\u4fee\u6539\u5df2\u4fdd\u5b58\u914d\u7f6e'}
   else{
    ids=result; picker.hidden=ids.length===0;showMatches();
    feedback.textContent=ids.length?'\u8bf7\u641c\u7d22\u6216\u70b9\u9009\u6a21\u578b':'\u5217\u8868\u4e3a\u7a7a\uff0c\u53ef\u624b\u586b\u6a21\u578b ID';
   }
  }catch(e){feedback.textContent=e.message}
  finally{disabled(false)}
 }
 const vendorSearch=by('vendorSearch');
 if(vendorSearch)vendorSearch.addEventListener('input',()=>{
  const q=vendorSearch.value.trim().toLowerCase();
  let firstVisible='';
  for(const opt of vendor.options){
   const show=!q||opt.textContent.toLowerCase().includes(q)||opt.value.includes(q);
   opt.hidden=!show;
   if(show&&!firstVisible)firstVisible=opt.value;
  }
  if(vendor.selectedOptions[0]&&vendor.selectedOptions[0].hidden&&firstVisible!==''){
   vendor.value=firstVisible;vendor.dispatchEvent(new Event('change'));
  }
 });
 vendor.onchange=()=>{
  hidePicker();feedback.textContent='';
  const preset=presets[vendor.value];
  endpoint.readOnly=!!preset;advanced=false;syncProviderMode();
  if(preset && endpoint.value!==preset[0]){
   key.value='';key.placeholder='\u8f93\u5165 API Key'; endpoint.value=preset[0]; model.value=preset[1]||'';
   if(!preset[1])feedback.textContent='填好 API Key 后点「获取模型」选择模型，或手填模型 ID。';
  }
  syncProviderMode();
 };
 endpoint.addEventListener('input',()=>{hidePicker();key.value='';key.placeholder='\u8f93\u5165 API Key'});
 key.addEventListener('input',hidePicker);
 filter.addEventListener('input',showMatches);
 options.onchange=()=>{if(options.value)model.value=options.value};
 const deleteButton=by('deleteProvider');
 deleteButton.onclick=async()=>{
  if(loading||!confirm('确定要删除已保存的连接吗？地址、模型与密钥都会移除。'))return;
  disabled(true);feedback.textContent='\u6b63\u5728\u5904\u7406\u2026';
  try{
   const r=await fetch('/migration/provider',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({action:'delete'})});
   if(!r.ok)throw Error(messages[r.status]||'\u64cd\u4f5c\u5931\u8d25 (HTTP '+r.status+')');
   render(await r.json());feedback.textContent='已删除保存的连接';
  }catch(e){feedback.textContent=e.message}
  finally{disabled(false)}
 };
 form.onsubmit=e=>{e.preventDefault();action('save')};
 list.onclick=()=>action('models');
 test.onclick=()=>action('test');
 disabled(true);
 call().then(cfg=>{render(cfg);disabled(false)},e=>{feedback.textContent=e.message});
})();
