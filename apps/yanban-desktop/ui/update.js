// Rendering + IPC only. Version selection, retries, verification and gating live in Rust.
(() => {
  const $=id=>document.getElementById(id);
  const invoke=(command)=>window.__TAURI__.core.invoke(command);
  const labels={idle:'自动检查已启用',checking:'检查中…',latest:'已是最新版本',available:'发现新版本',downloading:'下载中',verifying:'正在校验签名与完整性',pending_restart:'下载与校验完成，待重启',pending_system:'等待系统安装确认',installing:'安装中',post_restart:'重启后验证中',complete:'更新完成',rolling_back:'正在回滚',rolled_back:'已回滚到上一版',failed:'更新失败'};
  let busy=false,actionError='';
  function render(s) {
    document.title='研伴 '+s.current_version;
    $('update-current').textContent=`当前版本 ${s.current_version} · ${s.channel} 通道`;
    $('update-status').textContent=(s.phase==='idle'&&!s.automatic?'尚未配置自动更新通道':labels[s.phase]||s.phase)+(s.available_version?` · ${s.available_version}`:'')+(s.phase==='downloading'?` · ${Math.floor(s.downloaded/Math.max(1,s.total)*100)}%`:'')+(s.phase==='pending_restart'?' · 已下载校验完成，悬停可重启安装':'');
    $('update-progress').hidden=!['downloading','verifying'].includes(s.phase);
    // 校验/待重启 = 已下载完，进度条给满 100，不卡下载末尾的 99%
    $('update-progress').value=['verifying','pending_restart','pending_system'].includes(s.phase)?100:Math.max(0,Math.min(100,s.downloaded/Math.max(1,s.total)*100));
    $('update-error').textContent=actionError||s.error||'';
    $('install-update').disabled=busy; $('download-update').disabled=busy;
    $('download-update').hidden=!['available','failed'].includes(s.phase)||!s.available_version;
    $('install-update').hidden=!['pending_restart','pending_system'].includes(s.phase);
    $('check-update').disabled=busy||['checking','downloading','verifying','installing','post_restart'].includes(s.phase);
    // Hover hint when a verified update is downloaded and waiting to restart.
    // Does not change any button behaviour; only adds native tooltip + aria label.
    const restartHint = s.phase === 'pending_restart'
      ? '更新已在后台下载并通过签名校验：悬停此提示，点击「安装并重启」即可完成升级（不会弹出安装向导）'
      : '';
    for (const id of ['update-status', 'account-update-status', 'install-update']) {
      const el = $(id);
      if (!el) continue;
      if (restartHint) { el.title = restartHint; el.setAttribute('aria-label', restartHint); el.classList.add('has-restart-hint'); }
      else { el.removeAttribute('title'); el.classList.remove('has-restart-hint'); }
    }
    $('update-notes').textContent=s.release_notes||'';
    $('update-preview').textContent=s.preview?'Android 布局预览验证 · 真机与模拟器未验':'';
    if($('account-update-status'))$('account-update-status').textContent=$('update-current').textContent+' · '+$('update-status').textContent+(s.error?' · '+s.error:'');
  }
  async function refresh(){try{render(await invoke('update_status'));}catch(e){$('update-error').textContent=String(e);}}
  async function action(cmd){if(busy)return;busy=true;actionError='';for(const id of ['check-update','download-update','install-update'])$(id).disabled=true;try{await invoke(cmd);}catch(e){actionError=String(e);}finally{busy=false;await refresh();}}
  $('check-update').onclick=()=>action('check_update');
  $('download-update').onclick=()=>action('download_update');
  $('install-update').onclick=()=>action('install_update');
  if($('account-check-update'))$('account-check-update').onclick=()=>action('check_update');
  window.__TAURI__?.event.listen('update-status',event=>render(event.payload));
  refresh();
  // Poll only while an update page is visible; progress comes directly from Rust.
  setInterval(()=>{if($('update-status').getClientRects().length||$('account-update-status')?.getClientRects().length)refresh();},500);
})();
