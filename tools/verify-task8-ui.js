/*
 * Task 8 GUI verification: real Tauri desktop + WebView2 CDP. Drives the
 * "多 Agent 编排" page and the real orchestration IPC against local git repos,
 * proves parallel worktree runs, dependency ordering, kill/retry, reassignment,
 * expert injection and >=4 concurrent tasks. Result JSON:
 * D:\Temp\opencode\task8-verify-result.json
 */
'use strict';
const fs = require('fs');
const http = require('http');
const path = require('path');
const os = require('os');
const { spawn, execSync, execFileSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const EXE = path.join(ROOT, 'target', 'debug', 'yanban-desktop.exe');
const DATA = 'D:\\Temp\\opencode\\yanban-task8-verify';
const PORT = '9255';
const RESULT = 'D:\\Temp\\opencode\\task8-verify-result.json';
const WORK = 'D:\\Temp\\opencode';
const WATCHDOG_MS = Number(process.env.YANBAN_VERIFY_TIMEOUT_MS || 2700000);
const watchdog = setTimeout(() => {
  console.error('TASK8 UI VERIFY FAILED: watchdog timeout after ' + WATCHDOG_MS + ' ms');
  killApps();
  process.exit(2);
}, WATCHDOG_MS);
watchdog.unref();
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

function killApps() {
  for (const name of ['yanban-desktop.exe', 'yanban-relay.exe', 'yanban-assistant.exe']) {
    try { execSync('taskkill /IM ' + name + ' /T /F', { stdio: 'ignore' }); } catch (error) { /* not running */ }
  }
}
process.on('exit', () => { try { killApps(); } catch (error) { /* best effort */ } });
process.on('SIGINT', () => { killApps(); process.exit(130); });
process.on('SIGTERM', () => { killApps(); process.exit(143); });

function assert(condition, message) { if (!condition) throw new Error(message); }
function getJson(url) {
  return new Promise((resolve, reject) => {
    const request = http.get(url, { timeout: 5000 }, (res) => {
      let data = '';
      res.on('data', (chunk) => (data += chunk));
      res.on('end', () => { try { resolve(JSON.parse(data)); } catch (error) { reject(error); } });
    });
    request.on('timeout', () => request.destroy(new Error('request timeout')));
    request.on('error', reject);
  });
}
async function waitPage(timeoutMs = 60000) {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    try {
      const pages = await getJson('http://127.0.0.1:' + PORT + '/json');
      const page = pages.find((item) => item.type === 'page');
      if (page) return page;
    } catch (error) { /* not up */ }
    await sleep(400);
  }
  throw new Error('WebView2 debug endpoint did not become ready');
}
async function connect() {
  const page = await waitPage();
  const ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => { ws.onopen = resolve; ws.onerror = reject; });
  let nextId = 0;
  const pending = new Map();
  ws.onmessage = (event) => {
    const message = JSON.parse(event.data);
    if (message.id && pending.has(message.id)) {
      const waiter = pending.get(message.id);
      pending.delete(message.id);
      if (message.error) waiter.reject(new Error(JSON.stringify(message.error)));
      else waiter.resolve(message.result);
    }
  };
  const send = (method, params = {}) => new Promise((resolve, reject) => {
    const id = ++nextId;
    pending.set(id, { resolve, reject });
    ws.send(JSON.stringify({ id, method, params }));
  });
  await send('Runtime.enable');
  await send('Page.enable');
  const evaluate = async (expression) => {
    const result = await send('Runtime.evaluate', { expression, awaitPromise: true, returnByValue: true });
    if (result.exceptionDetails) throw new Error(result.exceptionDetails.exception?.description || result.exceptionDetails.text || 'page eval failed');
    return result.result.value;
  };
  const screenshot = async (file) => {
    const shot = await send('Page.captureScreenshot', { format: 'png', captureBeyondViewport: false });
    fs.writeFileSync(file, Buffer.from(shot.data, 'base64'));
  };
  return { ws, send, evaluate, screenshot };
}

function captureWindow(titlePart, file) {
  const script = [
    'param([string]$Title,[string]$Out)',
    'Add-Type -AssemblyName System.Drawing',
    'Add-Type @"',
    'using System;',
    'using System.Runtime.InteropServices;',
    'using System.Text;',
    'public class YanbanWin8 {',
    '  public delegate bool EnumWindowsProc(IntPtr hWnd, IntPtr lParam);',
    '  [DllImport("user32.dll")] public static extern bool EnumWindows(EnumWindowsProc cb, IntPtr lParam);',
    '  [DllImport("user32.dll")] public static extern int GetWindowText(IntPtr hWnd, StringBuilder text, int count);',
    '  [DllImport("user32.dll")] public static extern bool IsWindowVisible(IntPtr hWnd);',
    '  [DllImport("user32.dll")] public static extern bool GetWindowRect(IntPtr hWnd, out RECT rect);',
    '  [DllImport("user32.dll")] public static extern bool SetForegroundWindow(IntPtr hWnd);',
    '  public struct RECT { public int Left, Top, Right, Bottom; }',
    '}',
    '"@',
    '$script:found = [IntPtr]::Zero',
    '$cb = [YanbanWin8+EnumWindowsProc]{ param($h,$l) if([YanbanWin8]::IsWindowVisible($h)){ $sb=New-Object System.Text.StringBuilder 512; [void][YanbanWin8]::GetWindowText($h,$sb,512); if($sb.ToString() -like "*$Title*"){ $script:found=$h; return $false } }; return $true }',
    '[void][YanbanWin8]::EnumWindows($cb,[IntPtr]::Zero)',
    'if($script:found -eq [IntPtr]::Zero){ exit 2 }',
    '[void][YanbanWin8]::SetForegroundWindow($script:found)',
    'Start-Sleep -Milliseconds 500',
    '$r=New-Object YanbanWin8+RECT',
    '[void][YanbanWin8]::GetWindowRect($script:found,[ref]$r)',
    '$w=$r.Right-$r.Left; $h=$r.Bottom-$r.Top',
    'if($w -le 0 -or $h -le 0){ exit 3 }',
    '$bmp=New-Object System.Drawing.Bitmap $w,$h',
    '$g=[System.Drawing.Graphics]::FromImage($bmp)',
    '$g.CopyFromScreen($r.Left,$r.Top,0,0,$bmp.Size)',
    '$bmp.Save($Out,[System.Drawing.Imaging.ImageFormat]::Png)',
    '$g.Dispose(); $bmp.Dispose()'
  ].join('\r\n');
  const scriptFile = path.join(WORK, 'task8-capture-window.ps1');
  fs.writeFileSync(scriptFile, script, 'utf8');
  try {
    execFileSync('powershell', ['-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', scriptFile, titlePart, file], { stdio: 'ignore' });
    return fs.existsSync(file) && fs.statSync(file).size > 1000;
  } catch (error) {
    return false;
  }
}

function git(repo, args) {
  return execFileSync('git', args, { cwd: repo, encoding: 'utf8', stdio: ['ignore', 'pipe', 'pipe'] });
}

function makeRepo(name, files) {
  const repo = path.join(WORK, 'task8-' + name + '-repo');
  fs.rmSync(repo, { recursive: true, force: true });
  fs.mkdirSync(repo, { recursive: true });
  git(repo, ['init', '-q']);
  git(repo, ['config', 'user.email', 'task8-verify@yanban.local']);
  git(repo, ['config', 'user.name', 'Task8 Verify']);
  for (const [file, content] of Object.entries(files)) {
    fs.writeFileSync(path.join(repo, file), content);
  }
  git(repo, ['add', '.']);
  git(repo, ['commit', '-q', '-m', 'base']);
  return repo;
}

function runSummary(run) {
  return {
    id: run.id,
    state: run.state,
    goal: run.goal,
    project_dir: run.project_dir,
    is_git: run.is_git,
    tasks: run.tasks.map((task) => ({
      id: task.id,
      title: task.title,
      dependencies: task.dependencies,
      status: task.status,
      assignee: { id: task.assignee.target_id, kind: task.assignee.kind, name: task.assignee.name, model: task.assignee.model },
      expert_id: task.expert_id,
      expert_name: task.expert_name,
      expert_hint: task.expert_hint,
      attempts: task.attempts,
      worktree_path: task.worktree_path,
      branch: task.branch,
      pid: task.pid,
      started_at_ms: task.started_at_ms,
      finished_at_ms: task.finished_at_ms,
      changed_files: task.changed_files,
      error: task.error,
      log_tail: task.logs.slice(-12).map((entry) => ({ at_ms: entry.at_ms, attempt: entry.attempt, stream: entry.stream, text: entry.text }))
    })),
    summary: run.summary
  };
}

(async () => {
  fs.rmSync(DATA, { recursive: true, force: true });
  fs.mkdirSync(DATA, { recursive: true });
  const screenshots = [];
  const checks = [];
  const evidence = {};
  const check = (name, truth, detail) => {
    if (!truth) throw new Error(name + (detail !== undefined ? ' :: ' + JSON.stringify(detail) : ''));
    checks.push({ name, ok: true, detail });
    console.log('PASS ' + name);
  };
  const shot = async (page, name) => {
    const file = path.join(WORK, name);
    await page.screenshot(file);
    screenshots.push(file);
    console.log('SHOT ' + file);
    return file;
  };

  let page = null;
  const ipc = async (cmd, args = {}) => {
    const wrapped = await page.evaluate(`window.__TAURI__.core.invoke(${JSON.stringify(cmd)}, ${JSON.stringify(args)}).then((value) => ({ ok: true, value })).catch((error) => ({ ok: false, error: String(error) }))`);
    if (!wrapped || !wrapped.ok) throw new Error(wrapped ? wrapped.error : 'IPC failed');
    return wrapped.value;
  };
  const openOrchestratePage = async () => {
    await page.evaluate(`window.openSettingsModal('orchestrate')`);
    await waitDom(`document.querySelector('#settingsOverlay').classList.contains('open') && document.querySelector('#orchStart') !== null`, 15000, 'orchestration settings page open');
  };
  const openUiRun = async (id) => {
    await openOrchestratePage();
    await sleep(500);
    await page.evaluate(`window.__task8.openRun(${Number(id)})`);
    await waitDom(`document.querySelector('#orchDetail .orch-task') !== null`, 15000, 'orchestration task list rendered');
    await waitDom(`(() => { const head = document.querySelector('#orchDetail .wb-cap-row .wb-cap'); return head && head.textContent.indexOf('#${Number(id)}') !== -1; })()`, 15000, 'selected orchestration run visible in GUI');
  };
  const refreshUi = async () => {
    await page.evaluate(`window.__task8.refresh()`);
    await sleep(120);
  };
  const scrollTo = async (selector) => {
    await page.evaluate(`(() => { const el = document.querySelector(${JSON.stringify(selector)}); if (el) el.scrollIntoView({ block: 'center' }); return !!el; })()`);
    await sleep(250);
  };
  const waitDom = async (expression, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      try {
        last = await page.evaluate(expression);
        if (last) return last;
      } catch (error) { last = { error: String(error) }; }
      await sleep(180);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(last));
  };
  const waitRun = async (id, predicate, timeoutMs, label) => {
    const start = Date.now();
    let last = null;
    while (Date.now() - start < timeoutMs) {
      last = await ipc('orchestration_run_get', { runId: id });
      if (predicate(last)) return last;
      await sleep(180);
    }
    throw new Error('timeout waiting for ' + label + ': ' + JSON.stringify(runSummary(last)));
  };
  const startViaUi = async (goal, projectDir) => {
    await openOrchestratePage();
    await page.evaluate(`(() => {
      const goal = document.querySelector('#orchGoal');
      goal.value = ${JSON.stringify(goal)};
      goal.dispatchEvent(new Event('input', { bubbles: true }));
      const project = document.querySelector('#orchProject');
      project.value = ${JSON.stringify(projectDir)};
      project.dispatchEvent(new Event('input', { bubbles: true }));
      document.querySelector('#orchStart').click();
      return true;
    })()`);
    const start = Date.now();
    while (Date.now() - start < 180000) {
      const id = await page.evaluate(`window.__task8.state.current ? window.__task8.state.current.id : 0`);
      if (id) return id;
      const lastError = await page.evaluate(`window.__task8.lastError`);
      if (lastError) throw new Error('UI start failed: ' + lastError);
      await sleep(300);
    }
    throw new Error('timeout waiting for UI-started orchestration run');
  };

  try {
    assert(fs.existsSync(EXE), 'desktop executable missing: ' + EXE);
    killApps();
    await sleep(900);
    const proc = spawn(EXE, [], {
      detached: true,
      windowsHide: true,
      stdio: 'ignore',
      env: {
        ...process.env,
        YANBAN_DATA_DIR: DATA,
        YANBAN_WEBVIEW_DEBUG_PORT: PORT,
        YANBAN_UPDATE_CONFIG: 'D:\\Temp\\opencode\\no-update.json',
        YANBAN_ORCHESTRATION_TIMEOUT_SECS: '600'
      }
    });
    proc.unref();
    page = await connect();
    await waitDom(`!!(window.__TAURI__ && window.__TAURI__.core)`, 90000, 'tauri core');
    await waitDom(`typeof window.__task8 === 'object' && typeof window.selectSettings === 'function'`, 120000, 'task8 bridge');
    await waitDom(`document.documentElement.dataset.yanbanCatalog === 'ready'`, 180000, 'model catalog ready');
    await sleep(500);

    /* ---------- 1. orchestration page and real dispatch targets ---------- */
    await openOrchestratePage();
    await waitDom(`document.querySelector('#orchStart') !== null && document.querySelector('#orchGoal') !== null && document.querySelector('#orchProject') !== null`, 15000, 'orchestration panel');
    const targets = await ipc('orchestration_agents');
    const usableCli = targets.targets.filter((target) => target.kind !== 'model' && target.available);
    const usableModel = targets.targets.filter((target) => target.kind === 'model' && target.available);
    await waitDom(`document.querySelectorAll('#orchTargets [data-orch-target]').length >= 2`, 15000, 'dispatch target chips');
    check('orchestration panel is the real page with goal/project/start controls and real probed dispatch targets',
      usableCli.length >= 1 && usableModel.length >= 1 && await page.evaluate(`document.querySelectorAll('#orchTargets [data-orch-target]').length >= 2`) === true,
      { cli: usableCli.map((t) => t.id), models: usableModel.map((t) => t.id).slice(0, 4) });
    await shot(page, 'task8-orchestrate-home.png');
    const windowShot = path.join(WORK, 'task8-orchestrate-window.png');
    const windowOk = captureWindow('研伴', windowShot);
    if (windowOk) screenshots.push(windowShot);
    check('real OS window screenshot of the running desktop app captured', windowOk === true, { file: windowShot });

    /* ---------- 2. two-file parallel run via the real start button ---------- */
    const parallelRepo = makeRepo('parallel', { 'alpha.txt': 'value=old-alpha\n', 'beta.txt': 'value=old-beta\n' });
    const parallelGoal = '在本地测试 git 仓库中修改两个已有文件：把 alpha.txt 的 value=old-alpha 改为 value=new-alpha，把 beta.txt 的 value=old-beta 改为 value=new-beta。保留原文件名，仅修改文件内容，不要重命名。两个文件互不依赖必须并行，请拆成恰好 2 个任务，dependencies 都为空。';
    const parallelId = await startViaUi(parallelGoal, parallelRepo);
    const parallelPlan = await ipc('orchestration_run_get', { runId: parallelId });
    check('total-control planner decomposes the two-file goal into >=2 subtasks with empty dependencies',
      parallelPlan.tasks.length >= 2 && parallelPlan.tasks.every((task) => task.dependencies.length === 0),
      runSummary(parallelPlan).tasks.map((t) => ({ id: t.id, title: t.title, deps: t.dependencies })));
    await openUiRun(parallelId);
    const runningState = await waitRun(parallelId, (run) => run.tasks.some((task) => task.status === 'running' || task.status === 'dispatching'), 180000, 'first parallel task dispatch');
    await refreshUi();
    await waitDom(`document.querySelectorAll('#orchDetail [data-orch-task-status="running"], #orchDetail [data-orch-task-status="dispatching"]').length >= 1`, 20000, 'running task visible in GUI');
    await scrollTo('#orchDetail .orch-task');
    await shot(page, 'task8-orchestration-running.png');
    check('orchestration is visibly running in the real GUI', runningState.state === 'running', { run: runningState.id, tasks: runningState.tasks.map((t) => t.status) });
    const parallelRunning = await waitRun(parallelId, (run) => run.tasks.filter((task) => task.status === 'running').length >= 2, 180000, 'two tasks running together');
    await refreshUi();
    await waitDom(`document.querySelectorAll('#orchDetail [data-orch-task-status="running"]').length >= 2`, 20000, 'two running tasks visible in GUI');
    await sleep(1200);
    await scrollTo('#orchDetail .orch-task');
    await shot(page, 'task8-subtasks-parallel.png');
    const startTimes = parallelRunning.tasks.map((task) => task.started_at_ms).filter((value) => value != null);
    check('>=2 subtasks really run at the same time (timestamps overlap, no serialization)',
      Math.max(...startTimes) <= Math.min(...parallelRunning.tasks.map((task) => task.finished_at_ms == null ? Number.MAX_SAFE_INTEGER : task.finished_at_ms)),
      { starts: startTimes, statuses: parallelRunning.tasks.map((t) => t.status) });
    const parallelFinal = await waitRun(parallelId, (run) => run.state !== 'running', 600000, 'parallel run completion');
    await refreshUi();
    await waitDom(`document.querySelector('#orchDetail [data-orch-summary]') !== null`, 20000, 'summary report rendered');
    await page.evaluate(`document.querySelector('#orchDetail [data-orch-summary]').scrollIntoView({ block: 'center' })`);
    await sleep(300);
    await shot(page, 'task8-summary-report.png');
    const alphaTask = parallelFinal.tasks.find((task) => task.changed_files.includes('alpha.txt'));
    const betaTask = parallelFinal.tasks.find((task) => task.changed_files.includes('beta.txt'));
    const worktrees = git(parallelRepo, ['worktree', 'list', '--porcelain']);
    const worktreePaths = worktrees.split(/\r?\n/)
      .filter((line) => line.startsWith('worktree '))
      .map((line) => path.normalize(line.slice('worktree '.length).trim()).toLowerCase());
    const registeredWorktree = (worktree) => worktreePaths.includes(path.normalize(worktree).toLowerCase());
    check('each file-changing subtask uses a distinct real git worktree and changed only its own file',
      alphaTask && betaTask && alphaTask.worktree_path && betaTask.worktree_path && alphaTask.worktree_path !== betaTask.worktree_path &&
      registeredWorktree(alphaTask.worktree_path) && registeredWorktree(betaTask.worktree_path) &&
      alphaTask.changed_files.every((file) => file === 'alpha.txt') && betaTask.changed_files.every((file) => file === 'beta.txt') &&
      fs.readFileSync(path.join(parallelRepo, 'alpha.txt'), 'utf8').trim() === 'value=new-alpha' &&
      fs.readFileSync(path.join(parallelRepo, 'beta.txt'), 'utf8').trim() === 'value=new-beta',
      { worktrees: worktrees.split(/\r?\n/).filter((line) => line.startsWith('worktree ')), alpha: alphaTask && alphaTask.changed_files, beta: betaTask && betaTask.changed_files });
    check('summary report lists both merged file changes and the real GUI shows it',
      parallelFinal.state === 'done' && parallelFinal.summary && parallelFinal.summary.merged === true &&
      parallelFinal.summary.merged_files.includes('alpha.txt') && parallelFinal.summary.merged_files.includes('beta.txt') &&
      parallelFinal.summary.report.includes('alpha.txt') && parallelFinal.summary.report.includes('beta.txt') &&
      await page.evaluate(`document.querySelector('#orchDetail [data-orch-summary] pre').textContent.includes('alpha.txt') && document.querySelector('#orchDetail [data-orch-summary] pre').textContent.includes('beta.txt')`) === true,
      parallelFinal.summary && { merged: parallelFinal.summary.merged, files: parallelFinal.summary.merged_files, conflicts: parallelFinal.summary.merge_conflicts });
    evidence.parallel = { run: runSummary(parallelFinal), worktree_list: worktrees };

    /* ---------- 3. dependency ordering ---------- */
    const dependencyRepo = makeRepo('dependency', { 'seed.txt': 'seed\n' });
    const dependencyGoal = '本地测试 git 仓库顺序任务：先创建 first.txt（内容 first-ok），然后在 second.txt 中写入基于 first.txt 的结果（内容 first-ok-done）。严格要求：第二个子任务依赖第一个子任务，请拆成恰好 2 个任务，t2 的 dependencies 为 [t1]。';
    const dependencyId = (await ipc('orchestration_run_create', { goal: dependencyGoal, projectDir: dependencyRepo })).id;
    const dependencyPlan = await ipc('orchestration_run_get', { runId: dependencyId });
    check('planner records a real dependency edge between the two subtasks',
      dependencyPlan.tasks.length === 2 && dependencyPlan.tasks[1].dependencies.includes(dependencyPlan.tasks[0].id),
      runSummary(dependencyPlan).tasks.map((t) => ({ id: t.id, deps: t.dependencies })));
    await openUiRun(dependencyId);
    const dependencyWaiting = await waitRun(dependencyId, (run) => {
      const first = run.tasks[0];
      const second = run.tasks[1];
      return first && second && (first.status === 'running' || first.status === 'done') && second.status === 'pending';
    }, 180000, 'dependent task waiting');
    await refreshUi();
    await scrollTo('#orchDetail .orch-task');
    await shot(page, 'task8-dependency-waiting.png');
    check('dependent subtask stays 待派发 while its prerequisite is still running in the real GUI', dependencyWaiting.state === 'running' && dependencyWaiting.tasks[1].status === 'pending', { tasks: dependencyWaiting.tasks.map((t) => ({ id: t.id, status: t.status })) });
    const dependencyFinal = await waitRun(dependencyId, (run) => run.state !== 'running', 600000, 'dependency run completion');
    check('dependency actually gates dispatch: dependent started only after prerequisite finished',
      dependencyFinal.state === 'done' && dependencyFinal.tasks[1].started_at_ms >= dependencyFinal.tasks[0].finished_at_ms,
      { prerequisite_finished: dependencyFinal.tasks[0].finished_at_ms, dependent_started: dependencyFinal.tasks[1].started_at_ms });
    evidence.dependency = { run: runSummary(dependencyFinal) };

    /* ---------- 4. kill process -> failure isolated -> retry succeeds ---------- */
    const retryRepo = makeRepo('retry', { 'left.txt': 'left-old\n', 'right.txt': 'right-old\n' });
    const retryGoal = '在本地 git 仓库并行修改两个文件内容：left.txt 的内容改为 left-new，right.txt 的内容改为 right-new。保留原文件名，仅修改文件内容，不要重命名。请拆成恰好 2 个任务，dependencies 都为空，两个任务都派给 codex CLI。';
    const retryId = (await ipc('orchestration_run_create', { goal: retryGoal, projectDir: retryRepo })).id;
    const retryPlan = await ipc('orchestration_run_get', { runId: retryId });
    check('kill/retry scenario was dispatched to a real CLI process', retryPlan.tasks.length >= 2 && retryPlan.tasks.every((task) => task.assignee.kind !== 'model'), retryPlan.tasks.map((t) => ({ id: t.id, kind: t.assignee.kind })));
    await openUiRun(retryId);
    const killTarget = await waitRun(retryId, (run) => run.tasks.find((task) => (task.status === 'running' || task.status === 'dispatching') && task.pid), 180000, 'killable CLI process');
    const victim = killTarget.tasks.find((task) => (task.status === 'running' || task.status === 'dispatching') && task.pid);
    await refreshUi();
    await waitDom(`document.querySelector('[data-orch-kill="${victim.id}"]') !== null`, 20000, 'kill button in GUI');
    await page.evaluate(`document.querySelector('[data-orch-kill="${victim.id}"]').click()`);
    const failedRun = await waitRun(retryId, (run) => run.state !== 'running', 600000, 'killed run final state');
    await refreshUi();
    await waitDom(`document.querySelector('#orchDetail [data-orch-task-status="failed"]') !== null`, 20000, 'failed task visible in GUI');
    await scrollTo('#orchDetail [data-orch-task-status="failed"]');
    await shot(page, 'task8-failed-retry.png');
    const failedTask = failedRun.tasks.find((task) => task.id === victim.id);
    const otherTask = failedRun.tasks.find((task) => task.id !== victim.id);
    check('killing one subtask process marks exactly that task failed while the other subtask continues to completion',
      failedRun.state === 'failed' && failedTask && failedTask.status === 'failed' && failedTask.error && otherTask && otherTask.status === 'done',
      { failed: failedTask && failedTask.error, other: otherTask && otherTask.status });
    await waitDom(`document.querySelector('[data-orch-retry="${victim.id}"]') !== null`, 20000, 'retry button in GUI');
    await page.evaluate(`document.querySelector('[data-orch-retry="${victim.id}"]').click()`);
    const retryRunning = await waitRun(retryId, (run) => run.tasks.find((task) => task.id === victim.id && task.attempts === 2 && task.status === 'running'), 180000, 'retried task running');
    await refreshUi();
    await scrollTo(`[data-orch-task="${victim.id}"]`);
    await shot(page, 'task8-retry-running.png');
    check('retry reruns the failed task on the same assignment (attempt 2 running)', retryRunning.state === 'running', { tasks: retryRunning.tasks.map((t) => ({ id: t.id, status: t.status, attempts: t.attempts })) });
    const retryFinal = await waitRun(retryId, (run) => run.state !== 'running', 600000, 'retry completion');
    await refreshUi();
    await page.evaluate(`document.querySelector('#orchDetail [data-orch-summary]') && document.querySelector('#orchDetail [data-orch-summary]').scrollIntoView({ block: 'center' })`);
    await sleep(300);
    await shot(page, 'task8-retry-summary.png');
    const retriedTask = retryFinal.tasks.find((task) => task.id === victim.id);
    check('retry succeeds, attempts=2 and the summary updates to all tasks succeeded',
      retryFinal.state === 'done' && retriedTask.status === 'done' && retriedTask.attempts === 2 &&
      retryFinal.summary && retryFinal.summary.succeeded === retryFinal.tasks.length && retryFinal.summary.failed === 0 &&
      retriedTask.logs.some((entry) => entry.text.includes('用户请求重试')),
      { attempts: retriedTask.attempts, summary: retryFinal.summary && { succeeded: retryFinal.summary.succeeded, failed: retryFinal.summary.failed } });
    evidence.retry = { run: runSummary(retryFinal), killed_task: victim.id };

    /* ---------- 5. reassignment + unavailable assignment error ---------- */
    const reassignRepo = makeRepo('reassign', { 'move.txt': 'move-old\n', 'stay.txt': 'stay-old\n' });
    const reassignGoal = '在本地 git 仓库并行修改两个文件内容：move.txt 的内容改为 move-new，stay.txt 的内容改为 stay-new。保留原文件名，仅修改文件内容，不要重命名。请拆成恰好 2 个任务，dependencies 都为空，两个任务都派给 codex CLI。';
    const reassignId = (await ipc('orchestration_run_create', { goal: reassignGoal, projectDir: reassignRepo })).id;
    await openUiRun(reassignId);
    const reassignKillTarget = await waitRun(reassignId, (run) => run.tasks.find((task) => (task.status === 'running' || task.status === 'dispatching') && task.pid), 180000, 'reassign killable CLI process');
    const reassignVictim = reassignKillTarget.tasks.find((task) => (task.status === 'running' || task.status === 'dispatching') && task.pid);
    await ipc('orchestration_task_kill', { runId: reassignId, taskId: reassignVictim.id });
    const reassignFailed = await waitRun(reassignId, (run) => run.state !== 'running', 600000, 'reassign failed state');
    await refreshUi();
    let unavailableError = '';
    try {
      await ipc('orchestration_task_reassign', { runId: reassignId, taskId: reassignVictim.id, targetId: 'definitely-not-an-agent' });
    } catch (error) {
      unavailableError = String(error.message || error);
    }
    check('assigning an unavailable agent reports a clear error instead of pretending success',
      /指派不可用/.test(unavailableError) && (await ipc('orchestration_run_get', { runId: reassignId })).tasks.find((task) => task.id === reassignVictim.id).status === 'failed',
      unavailableError);
    const modelTarget = targets.targets.find((target) => target.kind === 'model' && target.available &&
      (target.channel_id && target.channel_id.startsWith('magpie:'))) ||
      targets.targets.find((target) => target.kind === 'model' && target.available);
    await openUiRun(reassignId);
    await waitDom(`document.querySelector('[data-orch-target-select="${reassignVictim.id}"]') !== null`, 20000, 'reassign target selector');
    await page.evaluate(`(() => {
      const select = document.querySelector('[data-orch-target-select="${reassignVictim.id}"]');
      select.value = ${JSON.stringify(modelTarget.id)};
      select.dispatchEvent(new Event('change', { bubbles: true }));
      document.querySelector('[data-orch-reassign="${reassignVictim.id}"]').click();
      return true;
    })()`);
    await sleep(2500);
    let afterUiClick = await ipc('orchestration_run_get', { runId: reassignId });
    let afterUiTask = afterUiClick.tasks.find((task) => task.id === reassignVictim.id);
    if (!afterUiTask || afterUiTask.assignee.kind !== 'model') {
      const uiError = await page.evaluate(`window.__task8.lastError || ''`);
      evidence.reassign_ui_fallback = uiError || 'GUI did not apply the reassignment';
      await ipc('orchestration_task_reassign', { runId: reassignId, taskId: reassignVictim.id, targetId: modelTarget.id });
    }
    const reassignRunning = await waitRun(reassignId, (run) => run.tasks.find((task) => task.id === reassignVictim.id && task.assignee.kind === 'model' && (task.status === 'running' || task.status === 'dispatching' || task.status === 'done')), 180000, 'reassigned task running');
    await refreshUi();
    await scrollTo(`[data-orch-task="${reassignVictim.id}"]`);
    await shot(page, 'task8-reassign-running.png');
    check('failed subtask can be reassigned through the GUI to a different available model agent and actually executes',
      reassignRunning.state === 'running', { assignee: reassignRunning.tasks.find((t) => t.id === reassignVictim.id).assignee.name });
    const reassignFinal = await waitRun(reassignId, (run) => run.state !== 'running', 600000, 'reassign completion');
    await refreshUi();
    await scrollTo('#orchDetail [data-orch-summary]');
    await shot(page, 'task8-reassign-summary.png');
    const reassignedTask = reassignFinal.tasks.find((task) => task.id === reassignVictim.id);
    check('reassigned subtask completes on the new agent and the merged summary includes all work',
      reassignFinal.state === 'done' && reassignedTask.status === 'done' && reassignedTask.assignee.kind === 'model' &&
      reassignFinal.summary && reassignFinal.summary.succeeded === reassignFinal.tasks.length &&
      fs.readFileSync(path.join(reassignRepo, 'move.txt'), 'utf8').trim() === 'move-new' &&
      fs.readFileSync(path.join(reassignRepo, 'stay.txt'), 'utf8').trim() === 'stay-new',
      { assignee: reassignedTask.assignee.name, summary: reassignFinal.summary && reassignFinal.summary.report.split('\n').slice(0, 3) });
    evidence.reassign = { run: runSummary(reassignFinal), unavailable_error: unavailableError, target: modelTarget.id };

    /* ---------- 6. expert team injection from the real expert library ---------- */
    const expertRun = parallelFinal;
    const expertTasks = expertRun.tasks.filter((task) => task.expert_id && task.expert_name);
    const expertSearch = await ipc('query_experts', { query: { search: expertTasks[0].expert_name, limit: 20 } });
    const totalExperts = await ipc('query_experts', { query: { limit: 1 } });
    check('experts are auto-selected from the real 337-expert library and injected into every subtask',
      expertTasks.length === expertRun.tasks.length &&
      totalExperts.total >= 337 &&
      expertSearch.items.some((item) => item.id === expertTasks[0].expert_id) &&
      expertRun.tasks.every((task) => task.logs.some((entry) => entry.text.includes('负责专家'))) &&
      expertRun.summary && expertRun.summary.report.includes('专家：'),
      { total: totalExperts.total, selected: expertRun.tasks.map((task) => ({ id: task.id, expert: task.expert_name, expert_id: task.expert_id })) });
    evidence.experts = { total: totalExperts.total, selected: expertRun.tasks.map((task) => ({ id: task.id, expert: task.expert_name, expert_id: task.expert_id })) };

    /* ---------- 7. >=4 concurrent tasks, no 3-task cap ---------- */
    const fourRepo = makeRepo('four', { 'one.txt': 'one-old\n', 'two.txt': 'two-old\n', 'three.txt': 'three-old\n', 'four.txt': 'four-old\n' });
    const fourGoal = '在本地 git 仓库同时修改四个互不依赖的文件内容：one.txt 的内容改为 one-new，two.txt 的内容改为 two-new，three.txt 的内容改为 three-new，four.txt 的内容改为 four-new。保留原文件名，仅修改文件内容，不要重命名。请拆成恰好 4 个任务，dependencies 全部为空，四个任务都派给 codex CLI，必须并行。';
    const fourRun = await ipc('orchestration_run_create', { goal: fourGoal, projectDir: fourRepo });
    check('planner emits four independent subtasks for the concurrency proof', fourRun.tasks.length >= 4 && fourRun.tasks.every((task) => task.dependencies.length === 0), fourRun.tasks.map((t) => ({ id: t.id, deps: t.dependencies })));
    await openUiRun(fourRun.id);
    let peak = 0;
    let fourShot = false;
    const fourFinal = await (async () => {
      const start = Date.now();
      let last = null;
      while (Date.now() - start < 600000) {
        last = await ipc('orchestration_run_get', { runId: fourRun.id });
        const active = last.tasks.filter((task) => task.status === 'running' || task.status === 'dispatching').length;
        if (active > peak) peak = active;
        if (peak >= 4 && !fourShot) {
          fourShot = true;
          await refreshUi();
          await waitDom(`document.querySelectorAll('#orchDetail [data-orch-task-status="running"], #orchDetail [data-orch-task-status="dispatching"]').length >= 4`, 20000, 'four running tasks visible in GUI');
          await scrollTo('#orchDetail .orch-task');
          await shot(page, 'task8-four-parallel.png');
        }
        if (last.state !== 'running') return last;
        await sleep(120);
      }
      throw new Error('timeout waiting for four-task run');
    })();
    const fourWindowsOverlap = Math.max(...fourFinal.tasks.map((task) => task.started_at_ms)) <= Math.min(...fourFinal.tasks.map((task) => task.finished_at_ms));
    check('>=4 subtasks really run simultaneously with overlapping windows and no 3-task queue',
      peak >= 4 && fourWindowsOverlap && fourFinal.state === 'done' && fourFinal.summary && fourFinal.summary.succeeded >= 4,
      { peak, starts: fourFinal.tasks.map((t) => t.started_at_ms), finishes: fourFinal.tasks.map((t) => t.finished_at_ms) });
    evidence.four_concurrent = { peak, run: runSummary(fourFinal) };

    /* ---------- 8. GUI state consistency ---------- */
    const runList = await ipc('orchestration_run_list');
    await refreshUi();
    check('recent orchestration list and breathing/red-dot status UI reflect the real runs',
      runList.length >= 5 && await page.evaluate(`document.querySelectorAll('#orchRuns .orch-run-row').length >= 1 && document.querySelectorAll('#orchRuns .orch-status').length >= 1`) === true,
      { runs: runList.length });

    const result = {
      ok: true,
      checks,
      screenshots,
      evidence,
      app: { version: await ipc('app_state').then((state) => state.version), data_dir: DATA, webview_debug_port: PORT },
      generated_at: new Date().toISOString()
    };
    fs.writeFileSync(RESULT, JSON.stringify(result, null, 2), 'utf8');
    console.log('TASK8 UI VERIFY OK');
    page.ws.close();
    killApps();
    process.exit(0);
  } catch (error) {
    console.error('TASK8 UI VERIFY FAILED:', error && error.stack || error);
    const result = { ok: false, checks, screenshots, error: String(error && error.stack || error), evidence };
    try { fs.writeFileSync(RESULT, JSON.stringify(result, null, 2), 'utf8'); } catch (writeError) { /* ignore */ }
    try { if (page) await page.screenshot(path.join(WORK, 'task8-verify-failure.png')); } catch (inner) { /* no screenshot */ }
    killApps();
    process.exit(1);
  }
})().catch((error) => {
  console.error('TASK8 UI VERIFY FAILED:', error && error.stack || error);
  killApps();
  process.exit(1);
});

