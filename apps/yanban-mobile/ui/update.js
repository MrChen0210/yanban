// Rendering + IPC only. Version selection, retries, verification and gating live in Rust.
(() => {
  const $=id=>document.getElementById(id);
  const invoke=(command)=>window.__TAURI__.core.invoke(command);
  const labels={idle:'自动检查已启用',checking:'检查中…',latest:'已是最新版本',available:'发现新版本',downloading:'下载中',verifying:'正在校验签名与完整性',pending_restart:'下载与校验完成，待重启',pending_system:'等待系统安装确认',installing:'安装中',post_restart:'重启后验证中',complete:'更新完成',rolling_back:'正在回滚',rolled_back:'已回滚到上一版',failed:'更新失败'};
  let busy=false,actionError='',lastErr=null;
  // 只取一句话用于展示，详情另放 <details>，避免 URL/原始错误刷屏（§11.3 / 工作流 B 更新页）。
  function oneLine(raw){
    let s=String(raw==null?'':raw).replace(/\s+/g,' ').trim();
    if(!s)return '';
    const m=s.match(/^.*?[。.!?！？](\s|$)/);
    let line=m?m[0].trim():s;
    line=line.replace(/https?:\/\/\S+/g,'更新服务器').replace(/[（(]?\s*code[=:]\s*-?\d+\s*[)）]?/gi,'').trim();
    if(line.length>60)line=line.slice(0,60)+'…';
    return line||'更新失败，请稍后重试';
  }
  function errorExtra(){
    let n=$('update-error-extra');
    if(!n){n=document.createElement('div');n.id='update-error-extra';const box=$('update-error');if(box&&box.parentNode)box.parentNode.insertBefore(n,box.nextSibling);}
    return n;
  }
  function renderError(raw){
    const box=$('update-error');if(!box)return;
    const text=String(raw==null?'':raw);
    if(text===lastErr)return;
    lastErr=text;
    const extra=errorExtra();
    box.textContent=oneLine(text);
    extra.replaceChildren();extra.hidden=!text;
    if(!text)return;
    const norm=text.replace(/\s+/g,' ').trim();
    if(norm && norm!==oneLine(text)){
      const det=document.createElement('details');det.className='update-error-details';
      const sum=document.createElement('summary');sum.textContent='详情';det.appendChild(sum);
      const pre=document.createElement('div');pre.className='update-error-detail-text';pre.textContent=text;det.appendChild(pre);
      extra.appendChild(det);
    }
    if(!busy){
      const retry=document.createElement('button');retry.type='button';retry.className='text-button update-retry';retry.textContent='重试';
      retry.onclick=()=>action('check_update');
      extra.appendChild(retry);
    }
  }
  function render(s) {
    document.title='研伴 '+s.current_version;
    $('update-current').textContent=`当前版本 ${s.current_version} · ${s.channel} 通道`;
    $('update-status').textContent=(s.phase==='idle'&&!s.automatic?'尚未配置自动更新通道':labels[s.phase]||s.phase)+(s.available_version?` · ${s.available_version}`:'')+(s.phase==='downloading'?` · ${Math.floor(s.downloaded/Math.max(1,s.total)*100)}%`:'');
    $('update-progress').hidden=!['downloading','verifying'].includes(s.phase);
    $('update-progress').value=s.downloaded/Math.max(1,s.total)*100;
    renderError(actionError||s.error||'');
    $('install-update').disabled=busy; $('download-update').disabled=busy;
    $('download-update').hidden=!['available','failed'].includes(s.phase)||!s.available_version;
    $('install-update').hidden=!['pending_restart','pending_system'].includes(s.phase);
    $('check-update').disabled=busy||['checking','downloading','verifying','installing','post_restart'].includes(s.phase);
    $('update-notes').textContent=s.release_notes||'';
    $('update-preview').textContent=s.preview?'Android 布局预览验证 · 真机与模拟器未验':'';
    if($('account-update-status'))$('account-update-status').textContent=$('update-current').textContent+' · '+$('update-status').textContent+(s.error?' · '+oneLine(s.error):'');
  }
  async function refresh(){try{render(await invoke('update_status'));}catch(e){lastErr=null;renderError(String(e));}}
  async function action(cmd){if(busy)return;busy=true;actionError='';lastErr=null;for(const id of ['check-update','download-update','install-update'])$(id).disabled=true;try{await invoke(cmd);}catch(e){actionError=String(e);}finally{busy=false;await refresh();}}
  $('check-update').onclick=()=>action('check_update');
  $('download-update').onclick=()=>action('download_update');
  $('install-update').onclick=()=>action('install_update');
  if($('account-check-update'))$('account-check-update').onclick=()=>action('check_update');
  window.__TAURI__?.event.listen('update-status',event=>{lastErr=null;render(event.payload);});
  refresh();
  // Poll only while an update page is visible; progress comes directly from Rust.
  setInterval(()=>{if($('update-status').getClientRects().length||$('account-update-status')?.getClientRects().length)refresh();},500);
})();
