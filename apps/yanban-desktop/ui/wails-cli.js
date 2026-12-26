(() => {
 const by = id => document.getElementById(id);
 const button = by('probeCli'), notice = by('cliNotice');
 let busy = false;
 function row(cli, actionLabel, action) {
  const el = document.createElement('li');
  const label = document.createElement('span');
  label.textContent = cli.detected
   ? cli.name + ' · 已检测到（登录后可用）'
   : cli.name + ' · 未安装';
  const btn = document.createElement('button');
  btn.type = 'button';
  btn.textContent = actionLabel;
  btn.dataset.cliAction = action;
  btn.dataset.cliId = cli.id;
  btn.disabled = busy;
  el.append(label, document.createTextNode(' '), btn);
  return el;
 }
 function render(all) {
  const found = all.filter(x => x.detected);
  const not = all.filter(x => !x.detected);
  by('localCLI').replaceChildren(...(found.length
   ? found.map(x => row(x, '登录 ' + x.name, 'login'))
   : [Object.assign(document.createElement('li'), { textContent: '本机还没有检测到 CLI，从下面选一个点「安装」即可自动安装。' })]));
  by('supportedCLI').replaceChildren(...(not.length
   ? not.map(x => row(x, '安装 ' + x.name, 'install'))
   : [Object.assign(document.createElement('li'), { textContent: '支持的 CLI 都已安装。' })]));
 }
 async function refresh() {
  const req = await fetch('/migration/cli', { cache: 'no-store' });
  if (!req.ok) throw Error();
  render(await req.json());
 }
 async function act(action, id, btn) {
  if (busy) return;
  busy = true;
  btn.disabled = true;
  const old = btn.textContent;
  btn.textContent = action === 'install' ? '正在自动安装，请稍候…' : '正在打开浏览器登录…';
  notice.textContent = action === 'install'
   ? '正在自动安装（官方渠道），网络慢时可能要几分钟，请不要关闭研伴。'
   : '';
  try {
   const req = await fetch('/migration/cli/' + action, {
    method: 'POST', headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ id })
   });
   const data = await req.json().catch(() => ({}));
   notice.textContent = data.message || (req.ok ? '完成。' : '操作失败，请重试。');
   if (action === 'login' && req.ok && data.id) await pollLogin(data.id);
   await refresh().catch(() => {});
  } catch {
   notice.textContent = '操作失败：无法连接本机服务，请重试。';
   btn.textContent = old;
  } finally {
   busy = false;
   document.querySelectorAll('[data-cli-action]').forEach(b => { b.disabled = false; });
  }
 }

 async function pollLogin(sid) {
  let promptedFor = '';
  for (let i = 0; i < 300; i++) {
   await new Promise(r => setTimeout(r, 2000));
   const req = await fetch('/migration/cli/login/status?id=' + encodeURIComponent(sid), { cache: 'no-store' }).catch(() => null);
   if (!req || !req.ok) continue;
   const st = await req.json().catch(() => null);
   if (!st) continue;
   notice.textContent = st.message || '';
   if (st.url) {
    const a = document.createElement('a');
    a.href = st.url; a.target = '_blank'; a.rel = 'noreferrer';
    a.textContent = ' 浏览器没打开？点这里打开登录页';
    notice.appendChild(a);
   }
   if (st.needs_input && promptedFor !== (st.output || '')) {
    promptedFor = st.output || '';
    const input = document.createElement('input');
    input.placeholder = '验证码'; input.autocomplete = 'one-time-code';
    const submit = document.createElement('button');
    submit.type = 'button'; submit.textContent = '提交验证码';
    const cancel = document.createElement('button');
    cancel.type = 'button'; cancel.textContent = '取消登录';
    notice.append(document.createElement('br'), input, submit, cancel);
    const code = await new Promise(resolve => {
     submit.onclick = () => resolve(input.value.trim());
     cancel.onclick = () => resolve(null);
     input.onkeydown = e => { if (e.key === 'Enter') resolve(input.value.trim()); };
     input.focus();
    });
    if (code === null) {
     await fetch('/migration/cli/login/cancel', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: sid }) }).catch(() => {});
     notice.textContent = '已取消登录，本机原登录未受影响。';
     return;
    }
    if (code) await fetch('/migration/cli/login/input', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ id: sid, text: code }) }).catch(() => {});
    continue;
   }
   if (st.state !== 'running') return;
  }
 }
 document.addEventListener('click', e => {
  const btn = e.target.closest('[data-cli-action]');
  if (btn) act(btn.dataset.cliAction, btn.dataset.cliId, btn);
 });
 button.onclick = async () => {
  if (busy) return;
  busy = true; button.disabled = true; notice.textContent = '';
  try { await refresh(); }
  catch { notice.textContent = '暂时无法检测，可重试。'; }
  finally { busy = false; button.disabled = false; }
 };
 refresh().catch(() => { notice.textContent = '暂时无法检测，可重试。'; });
})();
