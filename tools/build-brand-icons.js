#!/usr/bin/env node
// Regenerate crates/yanban-core/src/branding_data.rs from the local LobeHub PNG set.
// Runtime logic lives in Rust; this is a build-time asset converter only.
'use strict';
const fs = require('fs');
const path = require('path');
const root = path.resolve(__dirname, '..');
const sourceArg = process.argv.indexOf('--source');
const src = sourceArg >= 0 ? path.resolve(process.argv[sourceArg + 1]) : path.join(root, 'apps/yanban-desktop/ui/brand-icons');
const out = path.join(root, 'crates/yanban-core/src/branding_data.rs');
const files = fs.existsSync(src) ? fs.readdirSync(src).filter(f => f.endsWith('.png')).sort() : [];
if (!files.length) {
  console.error('No brand PNGs found at ' + src);
  process.exit(1);
}
const lines = [
  '// Generated from LobeHub Icons (MIT) static PNG set; do not edit by hand.',
  '// Regenerate with node tools/build-brand-icons.js when the source set changes.',
  'pub static BRAND_ICONS: &[(&str, &str)] = &[',
];
for (const file of files) {
  const slug = file.slice(0, -4);
  const data = fs.readFileSync(path.join(src, file)).toString('base64');
  lines.push(`    ("${slug}", "data:image/png;base64,${data}"),`);
}
lines.push('];', '');
fs.writeFileSync(out, lines.join('\n'));
console.log(`Wrote ${files.length} brand icons to ${path.relative(root, out)}`);
