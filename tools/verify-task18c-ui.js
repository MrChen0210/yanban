'use strict';
/*
 * Task 18C real-GUI acceptance orchestrator.
 * Each scenario launches the real Tauri WebView2 app, drives real Rust IPC and
 * real OS calls, and writes its own JSON with checks and screenshots. The
 * scenarios are kept separate so B23/B24 can use the deterministic local model
 * channel while B41 uses the production VoxCPM2 package and real inference.
 */
const fs = require('fs');
const path = require('path');
const { spawnSync } = require('child_process');

const ROOT = path.resolve(__dirname, '..');
const OUT = process.env.YANBAN_T18C_RESULT || 'D:\\Temp\\opencode\\task18c-accept-result.json';
const scenarios = ['b26', 'b40', 'b23', 'b24', 'b41'];
const results = [];
let ok = true;

for (const scenario of scenarios) {
  const data = 'D:\\Temp\\opencode\\yanban-t18c-accept-' + scenario;
  const result = 'D:\\Temp\\opencode\\task18c-accept-' + scenario + '.json';
  const start = Date.now();
  console.log('=== scenario ' + scenario + ' ===');
  const child = spawnSync(process.execPath, [path.join(__dirname, 'probe-task18c.js')], {
    cwd: ROOT,
    env: { ...process.env, PROBE: scenario, PROBE_DATA: data, PROBE_OUT: result },
    stdio: 'inherit',
    timeout: scenario === 'b41' ? 2400000 : 600000,
  });
  let payload = null;
  try { payload = JSON.parse(fs.readFileSync(result, 'utf8')); } catch (error) { payload = { ok: false, error: 'missing result file' }; }
  payload.scenario = scenario;
  payload.elapsed_ms = Date.now() - start;
  results.push(payload);
  if (child.status !== 0 || !payload.ok) ok = false;
  if (!payload.ok) { console.error('SCENARIO FAILED ' + scenario + ': ' + payload.error); }
}

const aggregate = {
  ok,
  finished_at: new Date().toISOString(),
  scenarios: results.map((item) => ({ scenario: item.scenario, ok: item.ok, error: item.error, elapsed_ms: item.elapsed_ms, checks: item.checks, screenshots: item.screenshots })),
  total_checks: results.reduce((sum, item) => sum + ((item.checks || []).length), 0),
  passed_checks: results.reduce((sum, item) => sum + ((item.checks || []).filter((check) => check.ok).length), 0),
};
fs.writeFileSync(OUT, JSON.stringify(aggregate, null, 2), 'utf8');
console.log('TASK18C RESULT', ok ? 'PASS' : 'FAIL', aggregate.passed_checks + '/' + aggregate.total_checks, OUT);
process.exit(ok ? 0 : 1);