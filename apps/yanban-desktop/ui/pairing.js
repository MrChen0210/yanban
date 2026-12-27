// Render only. Codes, expiry, single-use exchange and revocation belong to Rust.
// 助理连接：点「连接」生成提示词，复制发给助理就行。
window.mountPairing = (root) => {
  const $ = id => document.getElementById('pair-'+id);
  const invoke = (cmd,args) => window.__TAURI__.core.invoke(cmd,args);
  const escHtml=value=>String(value==null?'':value).replace(/[&<>"']/g,ch=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch]));
  root.insertAdjacentHTML('beforeend',
    '<p class="preferences-description pair-intro">选一个助理，点「连接」生成提示词，复制发给助理；助理回连后在这里点「允许」。</p>'+
    '<section class="pair-card"><div class="pair-header"><div><h2 id="pair-name">尚未连接</h2><div id="pair-last"></div></div><button class="text-button btn btn-secondary btn-sm" id="pair-unbind" hidden>解绑</button></div>'+
    '<div id="pair-ask" hidden>解绑后，原助理将失去访问权。<button class="text-button btn btn-secondary btn-sm" id="pair-revoke">确认解绑</button><button class="text-button btn btn-secondary btn-sm" id="pair-keep">取消</button></div>'+
    '<label id="pair-assistant-row">助理名称<select id="pair-assistant"></select></label>'+
    '<div class="pair-ticket" id="pair-ticket" hidden><div class="pair-ticket-main"><strong>提示词已生成</strong><div id="pair-code" dir="ltr" hidden></div><div id="pair-expiry">复制提示词发给助理，助理连接后在这里点「允许」。</div>'+
    '<button class="text-button btn btn-secondary btn-sm" id="pair-copy-instruction">复制提示词</button>'+
    '</div></div>'+
    '<div class="pair-footer"><button class="pair-primary btn btn-primary btn-lg" id="pair-begin">连接</button><button id="pair-cancel" hidden class="text-button btn btn-secondary btn-sm">取消</button><span role="status" id="pair-status"></span></div></section>');
  const museStatus=document.getElementById('muse-status');
  if(museStatus){
    const legacy=document.createElement('details');legacy.className='pair-help';legacy.innerHTML='<summary>Muse 本机兼容接口</summary>';
    legacy.append(museStatus.closest('.settings-card'));
    const notice=document.getElementById('settings-notice');if(notice)legacy.append(notice);
    root.append(legacy);
  }
  let state=null, busy=false, generation=0, expiry=0, timer, instruction='', remoteUrl='';
  const savedRelay=()=>{try{return localStorage.getItem('yanban-relay')||''}catch(_){return ''}};
  const setText=(key,value)=>{if($(key).textContent!==value)$(key).textContent=value;};
  function erase(){expiry=0;instruction='';remoteUrl='';$('ticket').hidden=true;setText('code','');}
  function assistantName(){const sel=$('assistant');return sel&&sel.value?sel.value.trim():'';}
  function currentAssistantName(){return assistantName()||'自定义助理';}
  function instructionWithAssistant(){
    const name=currentAssistantName();
    if(!instruction)return instruction;
    if(/助理名称：[^\n]*/.test(instruction))return instruction.replace(/助理名称：[^\n]*/, '助理名称：'+name);
    return instruction+'\n助理名称：'+name;
  }
  async function loadAssistants(){
    const sel=$('assistant');if(!sel)return;
    let items=[];
    try{const data=await invoke('assistant_list');items=(data&&data.assistants)||[];}catch(e){}
    if(!items.length)items=(window.ASST_AGENTS||[]).slice();
    const current=sel.value;
    sel.innerHTML=items.map(a=>'<option value="'+escHtml(a.name||a.id)+'">'+escHtml(a.name||a.id)+'</option>').join('');
    if(current&&items.some(a=>(a.name||a.id)===current))sel.value=current;
  }
  const assistantSelect=$('assistant');
  if(assistantSelect){
    const fallback=(window.ASST_AGENTS||[]).slice();
    if(!assistantSelect.options.length&&fallback.length){
      assistantSelect.innerHTML=fallback.map(a=>'<option value="'+escHtml(a.name||a.id)+'">'+escHtml(a.name||a.id)+'</option>').join('');
    }
  }
  function render(s){
    state=s;
    const b=s.bound,i=s.pending;
    if(!i||i.expires_ms!==expiry)erase();
    $('unbind').hidden=!b;if(!b)$('ask').hidden=true;
    setText('name',b?'已连接 · '+b.assistant:'尚未连接');
    setText('last',b?(b.ready?'可接收请求':'等待连接'):'点「连接」生成提示词发给助理');
    $('cancel').hidden=!i;
    setText('begin',i?'重新连接':b?'换绑助理':'连接');
    $('begin').disabled=busy;
    if(i){setText('expiry','一直有效，配对成功或取消后作废');setText('status',i.ready?'等待助理确认':'正在连接中继…');}
    else setText('status',b?'再次连接将替换当前助理':'');
  }
  async function refresh(){const current=generation;if(busy)return;try{const s=await invoke('pairing_status');if(current===generation&&!busy)render(s);}catch(e){setText('status',String(e));}}
  async function run(fn){if(busy)return;busy=true;generation++;$('begin').disabled=true;try{await fn();render(await invoke('pairing_status'));}catch(e){setText('status',String(e));}finally{busy=false;$('begin').disabled=false;}}
  $('begin').onclick=()=>run(async()=>{const r=await invoke('pairing_begin',{relay:null,assistant:currentAssistantName()});expiry=r.expires_ms;instruction=r.instruction||'';remoteUrl=r.remote_url||'';setText('code',r.code);$('ticket').hidden=false;});
  const copy=async(value,btn,okText,failText)=>{if(!value){setText(btn,failText||'请先点「连接」');return;}try{await navigator.clipboard.writeText(value);setText(btn,okText);}catch{setText(btn,'复制失败，请重试');}setTimeout(()=>setText(btn,'复制提示词'),2200);};
  $('copy-instruction').onclick=()=>copy(instructionWithAssistant(),'copy-instruction','已复制提示词','请先点「连接」');
  $('unbind').onclick=()=>{$('ask').hidden=false;};$('keep').onclick=()=>{$('ask').hidden=true;};
  for(const key of ['cancel','revoke'])$(key).onclick=()=>run(async()=>{await invoke('pairing_clear',{unbind:key==='revoke'});erase();});
  window.PairingPage={open(){clearInterval(timer);loadAssistants();refresh();timer=setInterval(()=>{if(!root.getClientRects().length){clearInterval(timer);return;}refresh();},1000);}};
};
