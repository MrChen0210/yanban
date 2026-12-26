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
  btn.textContent = action === 'install' ? '正在自动安装，请稍候…' : '正在打开登录窗口…';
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
   await refresh().catch(() => {});
  } catch {
   notice.textContent = '操作失败：无法连接本机服务，请重试。';
   btn.textContent = old;
  } finally {
   busy = false;
   document.querySelectorAll('[data-cli-action]').forEach(b => { b.disabled = false; });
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
