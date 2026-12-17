// Shared phone layout. Events delegate to the same commands as the desktop controls.
(() => {
  const narrow = matchMedia('(max-width: 760px), (max-height: 500px) and (pointer: coarse)');
  const sidebar = $('sidebar'), drawer = $('phone-open'), shade = $('phone-shade');
  const settings = sidebar.querySelector('[data-panel="settings"]');
  function closeSheets() {
    $('composer-menu').classList.add('hidden');
    $('voice-menu')?.classList.add('hidden');$('voice-options')?.setAttribute('aria-expanded','false');
    $('project-popup')?.classList.add('hidden');$('project-trigger')?.setAttribute('aria-expanded','false');
    if (!$('picker-popup').classList.contains('hidden')) $('picker-trigger').click();
    setContext(false);
  }
  function toggleDrawer(open) {
    open = open && narrow.matches;
    if (open) closeSheets();
    document.body.classList.toggle('drawer-open', open);
    drawer.setAttribute('aria-expanded', String(open));
    sidebar.inert = narrow.matches && !open;
    $('workspace').inert = open;
    if (open) $('phone-close').focus({preventScroll:true});
    else if (sidebar.contains(document.activeElement) && narrow.matches) drawer.focus({preventScroll:true});
  }
  function syncView() {
    const panel = activePanel();
    const nav = sidebar.querySelector('.nav-item.active');
    // 仅在对话页（is-chat）显示任务标题；首页（is-home）固定「研伴」，避免显示「新任务」。
    if (panel) $('phone-title').textContent = nav?.textContent || '研伴';
    else if ($('workspace').classList.contains('is-chat')) $('phone-title').textContent = current?.title || '研伴';
    else $('phone-title').textContent = '研伴';
    if (panel) $('page-panel').scrollTop = 0;
    if (narrow.matches) {toggleDrawer(false); closeSheets();}
  }
  drawer.onclick = () => toggleDrawer(true);
  $('phone-close').onclick = shade.onclick = () => toggleDrawer(false);
  $('phone-new').onclick = () => $('new-task').click();
  $('phone-return').onclick = () => setView();
  const pairing = () => {toggleDrawer(false);window.ModelUI.openSettings('pairing');};
  $('phone-pair').onclick = pairing;
  sidebar.addEventListener('click', e => {
    if (e.target.closest('.nav-item,.task-item,#new-task')) toggleDrawer(false);
  },true);
  // Keep ordinary taps and scrolling native. Swiping, multitouch and cancellation abort a hold.
  let hold, suppressed;
  function cancel() { if (hold) clearTimeout(hold.timer); hold = null; }
  // Touch release may click the menu under the finger. Track this gesture
  // through release, even when the finger stays down for several seconds.
  window.addEventListener('pointerdown',()=>{cancel();suppressed=null;},true);
  sidebar.addEventListener('pointerdown', e => {
    if (!narrow.matches || !e.isPrimary || e.button!==0 || e.pointerType==='mouse') return;
    const button = e.target.closest('.task-item,[data-panel="settings"]');
    if (!button) return;
    hold={id:e.pointerId,x:e.clientX,y:e.clientY,timer:setTimeout(()=>{
      if (!button.isConnected) return cancel();
      suppressed={id:hold.id, x:hold.x, y:hold.y, until:Infinity};
      cancel();
      if (button===settings) pairing();
      else button.closest('.recent-row').querySelector('.task-more').click();
    },650)};
  });
  window.addEventListener('pointermove',e=>{
    if(hold && (e.pointerId!==hold.id || Math.hypot(e.clientX-hold.x,e.clientY-hold.y)>10)) cancel();
  },{passive:true});
  window.addEventListener('pointerup',e=>{
    cancel();
    if (suppressed?.id===e.pointerId) {
      suppressed={id:e.pointerId, x:e.clientX, y:e.clientY, until:performance.now()+1100};
    }
  },true);
  window.addEventListener('pointercancel',()=>{cancel();suppressed=null;},true);
  window.addEventListener('blur',()=>{cancel();suppressed=null;});
  sidebar.addEventListener('scroll',cancel,true);
  sidebar.addEventListener('contextmenu',e=>{
    if(narrow.matches && (hold || suppressed && performance.now()<suppressed.until)) {e.preventDefault();e.stopPropagation();}
  },true);
  window.addEventListener('click',e=>{
    if (suppressed && performance.now()<suppressed.until && e.detail>0 &&
        (e.pointerId===suppressed.id || Math.hypot(e.clientX-suppressed.x,e.clientY-suppressed.y)<16)) {
      e.preventDefault(); e.stopImmediatePropagation(); suppressed=null;
    }
  },true);
  const pickerClose = document.createElement('button');pickerClose.type='button';pickerClose.className='phone-only';
  pickerClose.textContent='完成';pickerClose.id='picker-done';pickerClose.onclick=()=>$('picker-trigger').click();
  document.querySelector('.picker-head').append(pickerClose);
  const select=document.createElement('select');select.className='phone-only';select.id='phone-sections';
  select.setAttribute('aria-label','切换设置分区');
  for(const b of $('settings-navigation').children) select.add(new Option(b.textContent,b.id));
  select.onchange=()=>$(select.value).click();
  $('settings-title').before(select);
  const syncSection=()=>{select.value=$('settings-navigation').querySelector('.selected')?.id||'settings-nav-general';};
  new MutationObserver(syncSection).observe($('settings-title'),{childList:true});syncSection();
  function updateSheet() {
    const menu=!$('composer-menu').classList.contains('hidden');
    const visible=menu || !$('picker-popup').classList.contains('hidden') || !$('context-panel').classList.contains('hidden');
    $('menu-toggle').setAttribute('aria-expanded',String(menu));
    document.body.classList.toggle('phone-sheet',visible && narrow.matches);
    $('stream').inert=visible && narrow.matches;
    if(menu && narrow.matches) $('composer-menu').scrollTop=0;
  }
  const sheets=new MutationObserver(updateSheet);
  for(const id of ['composer-menu','picker-popup','context-panel']) sheets.observe($(id),{attributes:true,attributeFilter:['class']});
  $('phone-dim').onclick=closeSheets;
  document.addEventListener('keydown',e=>{
    if(e.key!=='Escape'||!narrow.matches||document.querySelector('dialog[open],.modal:not(.hidden),.context-menu:not(.hidden)'))return;
    if(document.body.classList.contains('drawer-open'))toggleDrawer(false);else closeSheets();
  });
  const resize=()=>{toggleDrawer(false);updateSheet();};narrow.addEventListener('change',resize);resize();
  if (/Android/i.test(navigator.userAgent)) {
    const form=document.createElement('form');form.className='settings-card';
    form.innerHTML='<h2>本机星驰通道</h2><label class="settings-label">模型 ID<input name="model" required maxlength="160" value="gpt-6.3-astra"></label><label class="settings-label">API 密钥<input type="password" name="key" autocomplete="off" required></label><button class="text-button" type="submit">保存到 Android 安全存储</button><p role="status"></p>';
    const status=form.querySelector('[role=status]');
    form.onsubmit=async event=>{
      event.preventDefault();const key=form.elements.namedItem('key'),button=form.querySelector('button');
      button.disabled=true;
      try {
        const request=invoke('save_credentials',{channel:'xingchi',baseUrl:app.xingchi_base_url,model:form.elements.namedItem('model').value.trim(),token:key.value,actor:''});
        key.value='';await request;await refreshApp();await window.ModelUI.discover();
        status.textContent='已保存，请在目录中确认通道可用状态。';
      } catch {status.textContent='保存或探测失败，请检查本机安全存储和网络。';}
      finally {button.disabled=false;key.value='';}
    };
    $('registry-channels').before(form);
  }
  window.CompactUI={syncView};syncView();
})();
