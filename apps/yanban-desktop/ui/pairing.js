// Render only. Codes, expiry, single-use exchange and revocation belong to Rust.
window.mountPairing = (root) => {
  const $ = id => document.getElementById('pair-'+id);
  const invoke = (cmd,args) => window.__TAURI__.core.invoke(cmd,args);
  const escHtml=value=>String(value==null?'':value).replace(/[&<>"']/g,ch=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[ch]));
  const localConfigFor=name=>JSON.stringify({mcpServers:{[String(name||'yanban').trim()||'yanban']:{command:'<研伴安装路径>\\研伴.exe',args:['--mcp-assistant']}}});
  root.insertAdjacentHTML('beforeend',
    '<p class="preferences-description">让小豆、Dot、Muse 或其他支持 MCP 的助理管理研伴。配对后，助理可以查看全部对话、派发任务、更改设置和开关。只向信任的助理提供配对码，远程 MCP URL 是你的专属连接地址，不要外传。</p>'+
    '<section class="pair-card"><div class="pair-header"><div><h2 id="pair-name">尚未配对</h2><div id="pair-last"></div></div><button class="text-button btn btn-secondary btn-sm" id="pair-unbind" hidden>解绑</button></div>'+
    '<div id="pair-ask" hidden>解绑后，原助理将失去访问权。<button class="text-button btn btn-secondary btn-sm" id="pair-revoke">确认解绑</button><button class="text-button btn btn-secondary btn-sm" id="pair-keep">取消</button></div>'+
    '<div class="pair-tabs" role="group" aria-label="连接方式"><button id="pair-local" aria-pressed="true">本机直连</button><button id="pair-cloud" aria-pressed="false">云端远程 MCP</button></div>'+
    '<label id="pair-assistant-row">助理名称<select id="pair-assistant"></select></label>'+
    '<label id="pair-target" hidden>中继地址<input id="pair-address" placeholder="https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth" autocomplete="off" autocapitalize="off" spellcheck="false" maxlength="260"></label>'+
    '<p id="pair-hint"></p><div class="pair-ticket" id="pair-ticket" hidden><div class="pair-ticket-main"><strong>8 位配对码</strong><div id="pair-code" dir="ltr"></div><div id="pair-expiry"></div><button class="text-button btn btn-secondary btn-sm" id="pair-copy">复制配对码</button>'+
    '<div class="pair-paths">'+
    '<div class="pair-path" id="pair-cloud-path"><strong>云端助理（Dot / ChatGPT 连接器）</strong><div class="pair-instruction-note">复制远程 MCP URL，粘到连接器的「添加远程 MCP 服务器」，认证方式选 No authentication（无需认证）；再让助理调用 pair 输入 8 位配对码和助理名称，最后在研伴界面点「允许」。默认中继地址会推导为 …/yanbanMcp/mcp/&lt;token&gt; 的 HTTP 云函数入口。</div><input id="pair-remote-url" readonly placeholder="生成后显示远程 MCP URL"/><button class="text-button btn btn-secondary btn-sm" id="pair-copy-remote">复制远程 MCP URL</button></div>'+
    '<div class="pair-path" id="pair-local-path"><strong>本地助理（Claude Code / Codex 等）</strong><div class="pair-instruction-note">把下面 MCP 配置加入助理（将 &lt;研伴安装路径&gt; 换成实际安装目录），再复制接入指令发给助理；本地助理调用 pair 时把本地连接地址填到 relay 参数。</div><pre id="pair-local-config"></pre><button class="text-button btn btn-secondary btn-sm" id="pair-copy-local">复制本地 MCP 配置</button></div>'+
    '</div>'+
    '<button class="text-button btn btn-secondary btn-sm" id="pair-copy-instruction">复制接入指令</button><div class="pair-instruction-note">接入指令含专属标识、远程 MCP URL 与本地连接地址，不含配对码。</div>'+
    '</div></div>'+
    '<div class="pair-footer"><button class="pair-primary btn btn-primary btn-lg" id="pair-begin">生成配对码</button><button id="pair-cancel" hidden class="text-button btn btn-secondary btn-sm">取消配对</button><span role="status" id="pair-status"></span></div></section>'+
    '<details class="pair-help"><summary>如何接入 MCP 助理</summary>'+
    '<p><strong>云端助理（Dot / ChatGPT 连接器）：</strong>生成配对后复制上面的远程 MCP URL，粘到 ChatGPT 连接器的「添加远程 MCP 服务器」，认证方式选 No authentication（无需认证）；再让助理调用 pair，输入本页单独显示的 8 位配对码和助理名称（confirm=true），最后在研伴界面点「允许」。</p>'+
    '<p><strong>本地助理（Claude Code / Codex 等）：</strong>在助理的 MCP 设置中添加 stdio 服务，配置 <code id="pair-help-local-config"></code>（命令填研伴安装路径\\研伴.exe，参数填 --mcp-assistant）；复制接入指令发给助理，让它调用 pair 输入 8 位配对码和助理名称并把本地连接地址填到 relay 参数。</p>'+
    '<p>配对码 2 分钟内有效，链接刷新后旧链接作废；错码 5 次会锁定 10 分钟。远程 MCP URL 由中继地址推导：默认中继（…/yanbanAuth）生成 …/yanbanMcp/mcp/&lt;token&gt; 的 HTTP 云函数入口，自定义中继非此形态时回退为 &lt;中继&gt;/mcp/&lt;token&gt;；它是专属连接地址，不要外传。换绑在新助理确认后生效。授权仅限研伴业务功能，涉及本机密钥、系统权限和安全确认的操作仍需本人处理。研伴需保持运行，连接会自动恢复。</p></details>');
  const museStatus=document.getElementById('muse-status');
  if(museStatus){
    const legacy=document.createElement('details');legacy.className='pair-help';legacy.innerHTML='<summary>Muse 本机兼容接口</summary>';
    legacy.append(museStatus.closest('.settings-card'));
    const notice=document.getElementById('settings-notice');if(notice)legacy.append(notice);
    root.append(legacy);
  }
  let state=null, cloud=false, busy=false, generation=0, expiry=0, timer, instruction='', remoteUrl='';
  const savedRelay=()=>{try{return localStorage.getItem('yanban-relay')||''}catch(_){return ''}};
  const setText=(key,value)=>{if($(key).textContent!==value)$(key).textContent=value;};
  function erase(){expiry=0;instruction='';remoteUrl='';$('ticket').hidden=true;setText('code','');const u=$('remote-url');if(u)u.value='';}
  function assistantName(){const sel=$('assistant');return sel&&sel.value?sel.value.trim():'';}
  function currentAssistantName(){return assistantName()||'自定义助理（MCP）';}
  function syncLocalConfig(){
    const cfg=localConfigFor(currentAssistantName());
    const pre=$('local-config');if(pre)pre.textContent=cfg;
    const help=$('help-local-config');if(help)help.textContent=cfg;
  }
  function instructionWithAssistant(){
    const name=currentAssistantName();
    if(!instruction)return instruction;
    let text=instruction;
    if(/助理名称：[^\n]*/.test(text))text=text.replace(/助理名称：[^\n]*/, '助理名称：'+name);
    else text+='\n助理名称：'+name;
    const quoted=JSON.stringify(name);
    text=text.replace(/("mcpServers":\{)"(?:[^"\\]|\\.)*":\{/, '$1'+quoted+':{');
    return text;
  }
  async function loadAssistants(){
    const sel=$('assistant');if(!sel)return;
    let items=[];
    try{const data=await invoke('assistant_list');items=(data&&data.assistants)||[];}catch(e){}
    if(!items.length)items=(window.ASST_AGENTS||[]).slice();
    const current=sel.value;
    sel.innerHTML=items.map(a=>'<option value="'+escHtml(a.name||a.id)+'">'+escHtml(a.name||a.id)+'</option>').join('');
    if(current&&items.some(a=>(a.name||a.id)===current))sel.value=current;
    syncLocalConfig();
  }
  const assistantSelect=$('assistant');
  if(assistantSelect){
    assistantSelect.onchange=syncLocalConfig;
    const fallback=(window.ASST_AGENTS||[]).slice();
    if(!assistantSelect.options.length&&fallback.length){
      assistantSelect.innerHTML=fallback.map(a=>'<option value="'+escHtml(a.name||a.id)+'">'+escHtml(a.name||a.id)+'</option>').join('');
    }
  }
  syncLocalConfig();
  function render(s){
    if(!state){cloud=s.bound?Boolean(s.bound.relay):true;}
    state=s;
    // Prefill the relay address so cross-device pairing does not require retyping:
    // bound relay > build/config default relay > last relay the user used.
    const prefill=s.bound?.relay||s.default_relay||savedRelay();
    if(prefill&&!$('address').value)$('address').value=prefill;
    const b=s.bound,i=s.pending;
    if(!i||i.expires_ms!==expiry)erase();
    $('unbind').hidden=!b;if(!b)$('ask').hidden=true;
    setText('name',b?'已配对 · '+b.assistant:'尚未配对');
    setText('last',b?[(b.relay?'云中继 · '+b.relay:'本机直连'),b.remote?('远程 MCP '+(b.route_ready?'路由已就绪':'路由连接中')):'',b.ready?'可接收请求':'等待连接',s.last_seen_ms?'最近通信 '+new Date(s.last_seen_ms).toLocaleTimeString():'等待助理访问'].filter(Boolean).join(' · '):'每台研伴可绑定一位助理');
    $('local').setAttribute('aria-pressed',String(!cloud));$('cloud').setAttribute('aria-pressed',String(cloud));
    $('target').hidden=!cloud;$('address').disabled=!!i;
    setText('hint',cloud?'默认走云端中继（CloudBase HTTPS），一般不用改。两端都连接同一台云服务器，中继仅转发端到端加密的数据，不保存对话。':'助理和研伴在同一台电脑上运行，不经过云端。'+(s.local_port===3472?'':' 手动输入时请指定端口 '+s.local_port+'。'));
    $('cancel').hidden=!i;
    setText('begin',i?'重新生成':b?'换绑助理':'生成配对码');
    $('begin').disabled=busy||(!cloud&&!s.local_ready);
    if(i){setText('expiry',Math.max(0,Math.ceil((i.expires_ms-Date.now())/1000))+' 秒后失效');setText('status',i.ready?(i.remote&&!i.route_ready?'等待远程 MCP 路由就绪':'等待助理确认'):cloud?'正在连接中继…':'等待本机端口');}
    else setText('status',!cloud&&!s.local_ready?'本机端口不可用':b?'再次配对将替换当前助理':'配对码 2 分钟内有效');
  }
  async function refresh(){const current=generation;if(busy)return;try{const s=await invoke('pairing_status');if(current===generation&&!busy)render(s);}catch(e){setText('status',String(e));}}
  async function run(fn){if(busy)return;busy=true;generation++;$('begin').disabled=true;try{await fn();render(await invoke('pairing_status'));}catch(e){setText('status',String(e));}finally{busy=false;$('begin').disabled=!cloud&&!state?.local_ready;}}
  for(const key of ['local','cloud'])$(key).onclick=()=>run(async()=>{if((key==='cloud')===cloud)return;if(state?.pending)await invoke('pairing_clear',{unbind:false});erase();cloud=key==='cloud';});
  $('begin').onclick=()=>run(async()=>{const addr=$('address').value.trim();if(cloud&&addr){try{localStorage.setItem('yanban-relay',addr)}catch(_){}}const r=await invoke('pairing_begin',{relay:cloud?addr:('127.0.0.1:'+(state?.local_port||3472)),assistant:currentAssistantName()});expiry=r.expires_ms;instruction=r.instruction||'';remoteUrl=r.remote_url||'';setText('code',r.code);const u=$('remote-url');if(u)u.value=remoteUrl;const cp=$('cloud-path');if(cp)cp.hidden=!remoteUrl;$('ticket').hidden=false;});
  const copy=async(value,btn,okText,failText)=>{if(!value){setText(btn,failText||'请先生成配对');return;}try{await navigator.clipboard.writeText(value);setText(btn,okText);}catch{setText(btn,'复制失败，请重试');}setTimeout(()=>setText(btn,btn==='copy'?'复制配对码':btn==='copy-remote'?'复制远程 MCP URL':btn==='copy-local'?'复制本地 MCP 配置':'复制接入指令'),2200);};
  $('copy').onclick=()=>copy($('code').textContent,'copy','已复制','请选中配对码复制');
  $('copy-remote').onclick=()=>copy(remoteUrl,'copy-remote','已复制远程 MCP URL','请先生成配对');
  $('copy-local').onclick=()=>copy(localConfigFor(currentAssistantName()),'copy-local','已复制本地 MCP 配置','');
  $('copy-instruction').onclick=()=>copy(instructionWithAssistant(),'copy-instruction','已复制接入指令','请先生成配对');
  $('unbind').onclick=()=>{$('ask').hidden=false;};$('keep').onclick=()=>{$('ask').hidden=true;};
  for(const key of ['cancel','revoke'])$(key).onclick=()=>run(async()=>{await invoke('pairing_clear',{unbind:key==='revoke'});erase();});
  window.PairingPage={open(){clearInterval(timer);loadAssistants();refresh();timer=setInterval(()=>{if(!root.getClientRects().length){clearInterval(timer);return;}refresh();},1000);}};
};
