#!/usr/bin/env node
/*
 * Release helper (task 15): generate the `update-stable.json` manifest and
 * SHA256SUMS.txt that the client reads from the GitHub Release. The manifest
 * carries the version, structured What's New notes, the setup asset name/size
 * and the full changelog URL. SHA-256 is still verified against SHA256SUMS.txt
 * on the client, so both files must be uploaded together.
 */
'use strict';
const crypto = require('crypto');
const fs = require('fs');
const path = require('path');

function usage() {
  console.error('usage: node tools/build-update-manifest.js --version <x.y.z> --setup <setup.exe> [--apk <app.apk>] [--notes-file <notes.md>] [--output <update-stable.json>] [--sums <SHA256SUMS.txt>] [--full-changelog <url>] [--published-at <YYYY-MM-DD>]');
  process.exit(2);
}

const args = process.argv.slice(2);
const options = {};
for (let i = 0; i < args.length; i += 1) {
  const key = args[i];
  if (!key.startsWith('--')) usage();
  const value = args[i + 1];
  if (value === undefined) usage();
  options[key.slice(2)] = value;
  i += 1;
}
if (!options.version || !/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.test(options.version)) usage();
if (!options.setup || !fs.existsSync(options.setup)) usage();
if (!options.setup.toLowerCase().endsWith('.exe')) usage();

function sha256(file) {
  return crypto.createHash('sha256').update(fs.readFileSync(file)).digest('hex');
}
function parseNotes(text) {
  const notes = { new: [], improved: [], fixed: [] };
  let section = 'new';
  for (const raw of String(text || '').split(/\r?\n/)) {
    const line = raw.trim();
    if (!line) continue;
    if (line.startsWith('#')) {
      if (/新功能|新增|重点/.test(line)) section = 'new';
      else if (/优化|改进/.test(line)) section = 'improved';
      else if (/修复/.test(line)) section = 'fixed';
      else if (/资产|校验|验证|状态说明|已知限制|安装说明|协议/.test(line)) section = null;
      continue;
    }
    if (section === null) continue;
    if (/^协议[:：]/.test(line)) continue;
    const bullet = line.replace(/^[-*•]\s*/, '').trim();
    if (bullet) notes[section].push(bullet);
  }
  if (!notes.new.length && !notes.improved.length && !notes.fixed.length) {
    for (const line of String(text || '').split(/\r?\n/).map((item) => item.trim()).filter(Boolean)) {
      if (!line.startsWith('#')) notes.new.push(line);
    }
  }
  return notes;
}

const setup = path.resolve(options.setup);
const setupName = path.basename(setup);
const setupSize = fs.statSync(setup).size;
const setupSha = sha256(setup);
const version = options.version;
const publishedAt = options.published_at || options['published-at'] || new Date().toISOString().slice(0, 10);
const output = path.resolve(options.output || 'update-stable.json');
const sums = path.resolve(options.sums || path.join(path.dirname(output), 'SHA256SUMS.txt'));
const notesFile = options['notes-file'] && fs.existsSync(options['notes-file']) ? fs.readFileSync(options['notes-file'], 'utf8') : '';
const fullChangelog = options['full-changelog'] || `https://github.com/MrChen0210/yanban/releases/tag/v${version}`;

const assetOf = (file) => ({
  name: path.basename(file),
  url: `https://github.com/MrChen0210/yanban/releases/download/v${version}/${path.basename(file)}`,
  size: fs.statSync(file).size,
  sha256: sha256(file)
});
const manifest = {
  schema_version: 1,
  version,
  published_at: publishedAt,
  release_notes: parseNotes(notesFile),
  full_changelog_url: fullChangelog,
  windows: {
    name: setupName,
    url: `https://github.com/MrChen0210/yanban/releases/download/v${version}/${setupName}`,
    size: setupSize,
    sha256: setupSha
  },
  sha256sums_url: `https://github.com/MrChen0210/yanban/releases/download/v${version}/SHA256SUMS.txt`
};
fs.mkdirSync(path.dirname(output), { recursive: true });
fs.writeFileSync(output, JSON.stringify(manifest, null, 2) + '\n');

// 1.3.13 v2 清单：补丁/完整版只放这里，v1 原样给旧客户端。
let v2Output = null;
if (options['v2-output'] || options.full || options.patch) {
  v2Output = path.resolve(options['v2-output'] || path.join(path.dirname(output), 'update-stable-v2.json'));
  const v2 = {
    schema_version: 2,
    version,
    published_at: publishedAt,
    release_notes: manifest.release_notes,
    full_changelog_url: fullChangelog,
    windows: manifest.windows,
    sha256sums_url: manifest.sha256sums_url
  };
  if (options.full) {
    if (!fs.existsSync(options.full)) usage();
    v2.full = assetOf(path.resolve(options.full));
  }
  if (options.patch) {
    if (!fs.existsSync(options.patch)) usage();
    for (const key of ['patch-base-version', 'patch-base-sha256', 'patch-target-sha256', 'patch-target-size']) {
      if (!options[key]) usage();
    }
    v2.patch = {
      ...assetOf(path.resolve(options.patch)),
      base_version: options['patch-base-version'],
      base_sha256: options['patch-base-sha256'],
      target_sha256: options['patch-target-sha256'],
      target_size: Number(options['patch-target-size'])
    };
  }
  fs.writeFileSync(v2Output, JSON.stringify(v2, null, 2) + '\n');
}

const sumsLines = [`${setupSha} *${setupName}`];
if (options.full) sumsLines.push(`${sha256(path.resolve(options.full))} *${path.basename(options.full)}`);
if (options.patch) sumsLines.push(`${sha256(path.resolve(options.patch))} *${path.basename(options.patch)}`);
if (options.apk && fs.existsSync(options.apk)) {
  const apk = path.resolve(options.apk);
  sumsLines.push(`${sha256(apk)} *${path.basename(apk)}`);
}
sumsLines.push(`${sha256(output)} *${path.basename(output)}`);
if (v2Output) sumsLines.push(`${sha256(v2Output)} *${path.basename(v2Output)}`);
fs.writeFileSync(sums, sumsLines.join('\n') + '\n');
console.log(`wrote ${output} and ${sums} (${setupName}, ${setupSize} bytes, sha256=${setupSha})`);
