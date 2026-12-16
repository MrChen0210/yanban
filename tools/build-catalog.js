#!/usr/bin/env node
/*
 * 生成研伴「云端目录」样例：release/catalog-v1.json + release/catalog-v1/<id>.md
 *
 * 数据来源：crates/yanban-core/data/agency-agents-zh/experts.json（MIT 许可）。
 * 仅收录白名单许可（MIT）条目；每个专家生成一份可直接被 experts::import_markdown 解析的
 * .md 载荷，catalog 条目的 sha256/size 与载荷字节严格一致，便于本地 HTTP 回环真实下载测试。
 *
 * 用法：node tools/build-catalog.js
 */
'use strict';
const fs = require('fs');
const path = require('path');
const crypto = require('crypto');

const ROOT = path.resolve(__dirname, '..');
const SRC = path.join(ROOT, 'crates/yanban-core/data/agency-agents-zh/experts.json');
const OUT_DIR = path.join(ROOT, 'release');
const PAYLOAD_DIR = path.join(OUT_DIR, 'catalog-v1');
const OUT_FILE = path.join(OUT_DIR, 'catalog-v1.json');
const RELEASE_TAG = 'catalog-v1';
const REPO = 'MrChen0210/yanban';

// 需与 Rust ALLOWED_LICENSES 一致的白名单（这里仅生成 MIT）。
const ALLOWED = new Set(['MIT', 'Apache-2.0', 'BSD-2-Clause', 'BSD-3-Clause', 'ISC', 'MPL-2.0', '0BSD', 'CC0-1.0', 'Unlicense', 'Zlib']);
const DEPARTMENTS = ['academic','company','design','engineering','finance','game-development','gis','healthcare','hr','legal','marketing','paid-media','product','project-management','research','sales','security','spatial-computing','specialized','supply-chain','support','testing'];
const DEPT_CN = {academic:'学术',company:'企业',design:'设计',engineering:'工程',finance:'财务','game-development':'游戏开发',gis:'地理信息',healthcare:'医疗健康',hr:'人力资源',legal:'法律',marketing:'营销','paid-media':'付费媒体',product:'产品','project-management':'项目管理',research:'研究',sales:'销售',security:'安全','spatial-computing':'空间计算',specialized:'专项','supply-chain':'供应链',support:'支持',testing:'测试'};

function sha256(buf) { return crypto.createHash('sha256').update(buf).digest('hex'); }
function licenseAllowed(l) {
  if (!l) return false;
  return String(l).split(/[\s/|+()]+/).filter(Boolean).some(t => !/^(or|and)$/i.test(t) && [...ALLOWED].some(a => a.toLowerCase() === t.toLowerCase()));
}
function sanitizeId(orig) {
  let id = 'custom-' + String(orig);
  id = id.replace(/[^A-Za-z0-9_-]/g, '-').toLowerCase();
  if (id.length > 120) id = id.slice(0, 120);
  // Expert.validate 要求 id 仅小写字母/数字/-，这里下划线也去掉
  id = id.replace(/_/g, '-').replace(/-+/g, '-').replace(/^-|-$/g, '');
  return id;
}
function trimStr(s, max) {
  const str = String(s == null ? '' : s).replace(/\r\n/g, '\n');
  return str.length > max ? str.slice(0, max) : str;
}
function frontmatterString(v) { return JSON.stringify(String(v)); } // 带引号的 JSON 字符串，import 的 scalar 可正确解析

function buildMarkdown(e, id) {
  const name = trimStr(e.name, 160);
  const description = trimStr(e.description, 2048);
  const prompt = trimStr(e.system_prompt, 40 * 1024); // 保证整包 < 64KiB
  const tags = Array.isArray(e.tags) && e.tags.length ? e.tags.slice(0, 6).map(t => trimStr(t, 80)).filter(Boolean) : [DEPT_CN[e.department] || e.department];
  const examples = (Array.isArray(e.example_questions) ? e.example_questions : []).slice(0, 3).map(q => trimStr(q, 1024)).filter(Boolean);
  const source = {
    package: 'agency-agents-zh',
    url: 'https://github.com/MrChen0210/agency-agents-zh',
    revision: String(require_meta().revision || ''),
    path: `${e.department}/${String(e.id)}.md`,
    license_notice: 'MIT License (agency-agents-zh upstream: original English by Michael Sitarzewski, Chinese localization by jnMetaCode). 不授予工具权限。',
  };
  const lines = [];
  lines.push('---');
  lines.push('id: ' + frontmatterString(id));
  lines.push('name: ' + frontmatterString(name));
  lines.push('description: ' + frontmatterString(description));
  lines.push('version: ' + frontmatterString(trimStr(e.version || '1.0.0', 40)));
  lines.push('tags: ' + JSON.stringify(tags));
  lines.push('default_skills: []');
  lines.push('default_connectors: []');
  lines.push('example_questions: ' + JSON.stringify(examples));
  const emoji = trimStr(e.emoji || '🧭', 64);
  const color = /^[A-Za-z0-9#-]{1,40}$/.test(e.color || '') ? e.color : 'blue';
  lines.push('emoji: ' + frontmatterString(emoji));
  lines.push('color: ' + frontmatterString(color));
  lines.push('department: ' + frontmatterString(String(e.department || 'specialized')));
  lines.push('source: ' + JSON.stringify(source));
  lines.push('---');
  lines.push(prompt.endsWith('\n') ? prompt.trimEnd() : prompt);
  lines.push('');
  return Buffer.from(lines.join('\n'), 'utf8');
}

let META = null;
function require_meta() {
  if (!META) META = JSON.parse(fs.readFileSync(SRC, 'utf8'));
  return META;
}

function pickExperts(all) {
  // 每个部门取一个（保证覆盖面），再用其余补齐到 24 条；全部按 id 排序，结果确定。
  const eligible = all
    .filter(e => e && e.id && e.name && e.description && e.system_prompt)
    .filter(e => e.department && DEPARTMENTS.includes(e.department))
    .filter(e => licenseAllowed((e.source && e.source.license_notice && /MIT/i.test(e.source.license_notice)) ? 'MIT' : ''))
    .sort((a, b) => String(a.id).localeCompare(String(b.id)));
  const byDept = new Map();
  for (const e of eligible) { if (!byDept.has(e.department)) byDept.set(e.department, e); }
  const chosen = [];
  const seen = new Set();
  for (const d of DEPARTMENTS) { const e = byDept.get(d); if (e && !seen.has(e.id)) { chosen.push(e); seen.add(e.id); } }
  for (const e of eligible) { if (chosen.length >= 24) break; if (!seen.has(e.id)) { chosen.push(e); seen.add(e.id); } }
  return chosen.slice(0, 24);
}

function main() {
  const data = JSON.parse(fs.readFileSync(SRC, 'utf8'));
  if (!data || !Array.isArray(data.experts)) throw new Error('experts.json 结构无效');
  META = data;
  const picked = pickExperts(data.experts);
  if (picked.length < 20) throw new Error('可用 MIT 专家不足 20：' + picked.length);

  fs.mkdirSync(PAYLOAD_DIR, { recursive: true });
  // 清理旧的载荷，避免残留
  for (const f of fs.readdirSync(PAYLOAD_DIR)) { if (f.endsWith('.md')) fs.rmSync(path.join(PAYLOAD_DIR, f)); }

  const entries = [];
  const usedIds = new Set();
  for (const e of picked) {
    let id = sanitizeId(e.id);
    while (usedIds.has(id)) id = id + '-x';
    usedIds.add(id);
    const bytes = buildMarkdown(e, id);
    if (bytes.length > 60 * 1024) { console.warn('跳过超 60KiB 的专家', e.id, bytes.length); continue; }
    fs.writeFileSync(path.join(PAYLOAD_DIR, id + '.md'), bytes);
    entries.push({
      id,
      kind: 'expert',
      name: trimStr(e.name, 160),
      description: trimStr(e.description, 500),
      category: e.department,
      version: '1.0.0',
      license: 'MIT',
      download_url: `https://github.com/${REPO}/releases/download/${RELEASE_TAG}/${id}.md`,
      sha256: sha256(bytes),
      size: bytes.length,
      entry: id + '.md',
      visibility: 'public',
    });
  }
  if (entries.length < 20) throw new Error('生成的专家条目不足 20：' + entries.length);

  // —— B1：追加 1 条技能样例（可被 SkillLibrary::import_bytes 解析的最小 SKILL.md）——
  const skillId = 'skill-cloud-code-review';
  const skillMd = [
    '---',
    'id: cloud-code-review',
    'name: 云端代码审查',
    'description: 按风险审查代码变更，给出可执行的修复建议',
    'version: 1.0.0',
    'trigger: 需要审查代码变更的风险与兼容性时',
    'category: 开发',
    'scripts: []',
    'resources: []',
    '---',
    '按严重程度排序列出具体问题，给出触发条件、影响与修复建议；没有代码或执行证据时明确限制，不伪造审查结论。',
    '',
  ].join('\n');
  const skillBytes = Buffer.from(skillMd, 'utf8');
  fs.writeFileSync(path.join(PAYLOAD_DIR, skillId + '.md'), skillBytes);
  entries.push({
    id: skillId,
    kind: 'skill',
    name: '云端代码审查',
    description: '按风险审查代码变更，给出可执行的修复建议',
    category: 'engineering',
    version: '1.0.0',
    license: 'MIT',
    download_url: `https://github.com/${REPO}/releases/download/${RELEASE_TAG}/${skillId}.md`,
    sha256: sha256(skillBytes),
    size: skillBytes.length,
    entry: skillId + '.md',
    visibility: 'public',
  });

  // —— B1：追加 1 条连接器样例（内联 connector Config，映射 connectors::Config）——
  const connId = 'connector-cloud-mcp';
  const connConfig = {
    id: 'custom-cloud-mcp',
    name: '云端示例 MCP',
    transport: 'http',
    command: '',
    args: [],
    url: 'https://mcp.example.com/v1',
    env_refs: {},
    auth_ref: null,
    root: '',
    public_only: false,
    timeout_ms: 15000,
  };
  const connBytes = Buffer.from(JSON.stringify(connConfig, null, 2) + '\n', 'utf8');
  fs.writeFileSync(path.join(PAYLOAD_DIR, connId + '.json'), connBytes);
  entries.push({
    id: connId,
    kind: 'connector',
    name: '云端示例 MCP',
    description: '示例：通过内联配置写入连接器（请替换为真实 MCP 地址）',
    category: '开发',
    version: '1.0.0',
    license: 'MIT',
    download_url: `https://github.com/${REPO}/releases/download/${RELEASE_TAG}/${connId}.json`,
    sha256: sha256(connBytes),
    size: connBytes.length,
    entry: connId + '.json',
    visibility: 'public',
    connector: connConfig,
  });

  const manifest = {
    schema_version: 1,
    generated_at: new Date().toISOString(),
    catalog_version: '1.0.0',
    source: 'agency-agents-zh (MIT)',
    base_url: `https://github.com/${REPO}/releases/download/${RELEASE_TAG}/`,
    entries,
  };
  fs.writeFileSync(OUT_FILE, JSON.stringify(manifest, null, 2) + '\n');
  const kinds = entries.reduce((m, e) => (m[e.kind] = (m[e.kind] || 0) + 1, m), {});
  console.log(`生成 ${entries.length} 条目录（${JSON.stringify(kinds)}）-> ${path.relative(ROOT, OUT_FILE)}`);
  console.log(`载荷目录 -> ${path.relative(ROOT, PAYLOAD_DIR)}`);
}

main();
