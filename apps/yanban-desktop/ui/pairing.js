// Render only. Codes, expiry, single-use exchange and revocation belong to Rust.
window.mountPairing = (root) => {
  const $ = id => document.getElementById('pair-'+id);
  const invoke = (cmd,args) => window.__TAURI__.core.invoke(cmd,args);
  root.insertAdjacentHTML('beforeend',
    '<p class="preferences-description">让小豆、Muse 或其他支持 MCP 的助理管理研伴。配对后，助理可以查看全部对话、派发任务、更改设置和开关。只向信任的助理提供配对码。</p>'+
    '<section class="pair-card"><div class="pair-header"><div><h2 id="pair-name">尚未配对</h2><div id="pair-last"></div></div><button class="text-button" id="pair-unbind" hidden>解绑</button></div>'+
    '<div id="pair-ask" hidden>解绑后，原助理将失去访问权。<button class="text-button" id="pair-revoke">确认解绑</button><button class="text-button" id="pair-keep">取消</button></div>'+
    '<div class="pair-tabs" role="group" aria-label="连接方式"><button id="pair-local" aria-pressed="true">本机直连</button><button id="pair-cloud" aria-pressed="false">跨设备中继</button></div>'+
    '<label id="pair-target" hidden>中继地址<input id="pair-address" placeholder="主机名或 IP:3473" autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="260"></label>'+
    '<p id="pair-hint"></p><div class="pair-ticket" id="pair-ticket" hidden><img id="pair-qr" alt="研伴一次性配对二维码"><div><strong>一次性配对码</strong><div id="pair-code" dir="ltr"></div><div id="pair-expiry"></div><button class="text-button" id="pair-copy">复制配对码</button></div></div>'+
    '<div class="pair-footer"><button class="pair-primary" id="pair-begin">生成配对码</button><button id="pair-cancel" hidden class="text-button">取消配对</button><span role="status" id="pair-status"></span></div></section>'+
    '<details class="pair-help"><summary>如何接入 MCP 助理</summary><p>在助理的 MCP 设置中添加标准输入输出服务，命令选 yanban-assistant.exe。也可以选择已安装的研伴桌面程序，参数填 --mcp-assistant。</p><p>让助理调用 pair，扫描二维码或输入配对码和助理名称，在助理端确认授权。跨设备手输时还要填写相同的中继地址。连接会自动恢复，研伴需保持运行。</p><p>换绑在新助理确认后生效。授权仅限研伴业务功能，涉及本机密钥、系统权限和安全确认的操作仍需本人处理。</p></details>');
  const legacy=document.createElement('details');legacy.className='pair-help';legacy.innerHTML='<summary>Muse 本机兼容接口</summary>';
  legacy.append(document.getElementById('muse-status').closest('.settings-card'),document.getElementById('settings-notice'));root.append(legacy);
  let state=null, cloud=false, busy=false, generation=0, expiry=0, lastInviteExpiry=0, timer;
  const savedRelay=()=>{try{return localStorage.getItem('yanban-relay')||''}catch(_){return ''}};
  const setText=(key,value)=>{if($(key).textContent!==value)$(key).textContent=value;};
  function erase(){expiry=0;$('ticket').hidden=true;$('qr').removeAttribute('src');setText('code','');}
  function relayState(s){return (s&&s.relay&&s.relay.state)||'';}
  function relayError(s){return (s&&s.relay&&s.relay.last_error)||'';}
  function render(s){
    if(!state){if(s.bound?.relay||!s.local_ready)cloud=true;}
    state=s;
    // Prefill the relay address so cross-device pairing does not require retyping:
    // bound relay > build/config default relay > last relay the user used.
    const prefill=s.bound?.relay||s.default_relay||savedRelay();
    if(prefill&&!$('address').value)$('address').value=prefill;
    const b=s.bound,i=s.pending;
    if(i)lastInviteExpiry=i.expires_ms;
    if(!i||i.expires_ms!==expiry)erase();
    const sig=relayState(s),err=relayError(s);
    const relayHint=sig==='unreachable'?('中继不可达：'+(err||'无法连接中继服务')+'。请核对地址、端口与网络。'):sig==='peer_offline'?('对端离线：'+(err||'助理未在等待窗口内加入中继')):'';
    $('unbind').hidden=!b;if(!b)$('ask').hidden=true;
    setText('name',b?'已配对 · '+b.assistant:'尚未配对');
    setText('last',b?[(b.relay?'云中继 · '+b.relay:'本机直连'),b.ready?'可接收请求':'等待连接',s.last_seen_ms?'最近通信 '+new Date(s.last_seen_ms).toLocaleTimeString():'等待助理访问'].join(' · '):'每台研伴可绑定一位助理');
    $('local').setAttribute('aria-pressed',String(!cloud));$('cloud').setAttribute('aria-pressed',String(cloud));
    $('target').hidden=!cloud;$('address').disabled=!!i;
    setText('hint',relayHint||(cloud?'两端都连接同一台云服务器。中继仅转发端到端加密的数据，不保存对话。':'助理和研伴在同一台电脑上运行，不经过云端。'+(s.local_port===3472?'':' 手动输入时请指定端口 '+s.local_port+'。')));
    $('cancel').hidden=!i;
    setText('begin',i?'重新生成':b?'换绑助理':'生成配对码');
    $('begin').disabled=busy||(!cloud&&!s.local_ready);
    if(i){setText('expiry',Math.max(0,Math.ceil((i.expires_ms-Date.now())/1000))+' 秒后失效');setText('status',sig==='unreachable'?'中继不可达：请检查地址与网络':sig==='peer_offline'?'对端离线：等待助理加入中继':i.ready?'等待助理确认':cloud?'正在连接中继…':'等待本机端口');}
    else {const expired=!b&&lastInviteExpiry>0&&Date.now()>lastInviteExpiry;setText('status',expired?'配对码已失效：请重新生成':!cloud&&!s.local_ready?'本机端口不可用':b?'再次配对将替换当前助理':'配对码 3 分钟内有效');}
  }
  async function refresh(){const current=generation;if(busy)return;try{const s=await invoke('pairing_status');if(current===generation&&!busy)render(s);}catch(e){setText('status',String(e));}}
  async function run(fn){if(busy)return;busy=true;generation++;$('begin').disabled=true;try{await fn();render(await invoke('pairing_status'));}catch(e){setText('status',String(e));}finally{busy=false;$('begin').disabled=!cloud&&!state?.local_ready;}}
  for(const key of ['local','cloud'])$(key).onclick=()=>run(async()=>{if((key==='cloud')===cloud)return;if(state?.pending)await invoke('pairing_clear',{unbind:false});erase();lastInviteExpiry=0;cloud=key==='cloud';});
  $('begin').onclick=()=>run(async()=>{const addr=$('address').value.trim();if(cloud&&addr){try{localStorage.setItem('yanban-relay',addr)}catch(_){}}const r=await invoke('pairing_begin',{relay:cloud?addr:null});expiry=r.expires_ms;setText('code',r.code);$('qr').src=r.qr;$('ticket').hidden=false;});
  $('copy').onclick=async()=>{try{await navigator.clipboard.writeText($('code').textContent);setText('copy','已复制');}catch{setText('copy','请选中配对码复制');}setTimeout(()=>setText('copy','复制配对码'),2200);};
  $('unbind').onclick=()=>{$('ask').hidden=false;};$('keep').onclick=()=>{$('ask').hidden=true;};
  for(const key of ['cancel','revoke'])$(key).onclick=()=>run(async()=>{await invoke('pairing_clear',{unbind:key==='revoke'});erase();lastInviteExpiry=0;});
  window.PairingPage={open(){clearInterval(timer);refresh();timer=setInterval(()=>{if(!root.getClientRects().length){clearInterval(timer);return;}refresh();},1000);}};
};
