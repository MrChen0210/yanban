'use strict';
const fs=require('fs'),path=require('path');
const ROOT=path.resolve(__dirname,'..');
const OUT=path.join(ROOT,'verify142');
const skipDirs=new Set(['target','node_modules','.git','release-out','vendor','gen','dist','build']);
function skipDir(name){ return skipDirs.has(name) || /^verify\d+/.test(name); }
const exts=new Set(['.rs','.js','.ts','.tsx','.json','.md','.html','.css','.toml','.yml','.yaml','.ps1','.sh','.py','.txt','.cfg','.ini']);
const rules=[
 ['PRIVATE_KEY_BLOCK',/-----BEGIN [A-Z ]*PRIVATE KEY-----/g],
 ['AWS_ACCESS_KEY',/AKIA[0-9A-Z]{16}/g],
 ['GOOGLE_API_KEY',/AIza[0-9A-Za-z_-]{35}/g],
 ['OPENAI_SK',/sk-[A-Za-z0-9_-]{20,}/g],
 ['GITHUB_TOKEN',/gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,}/g],
 ['SLACK_TOKEN',/xox[baprs]-[A-Za-z0-9-]{10,}/g],
 ['PASSWORD_ASSIGN',/(?:password|passwd|pwd|pass)\s*[:=]\s*['"][^'"\r\n]{4,}['"]/gi],
 ['SECRET_TOKEN_ASSIGN',/(?:api_key|apikey|secret|token|access_key|accesskey|client_secret)\s*[:=]\s*['"][^'"\r\n]{8,}['"]/gi],
 ['PERSONAL_PATH',/[A-Za-z]:\\Users\\[^\\'"\s/]+/g]
];
const files=[];
(function walk(dir){
 for(const ent of fs.readdirSync(dir,{withFileTypes:true})){
  const p=path.join(dir,ent.name);
  if(ent.isDirectory()){ if(!skipDir(ent.name)) walk(p); continue; }
  const ext=path.extname(ent.name).toLowerCase();
  if(!exts.has(ext)) continue;
  if(/lock\.json$|package-lock|Cargo\.lock/i.test(ent.name)) continue;
  const st=fs.statSync(p); if(st.size>400000) continue;
  files.push(p);
 }
})(ROOT);
const hits=[];
for(const file of files){
 let text; try{ text=fs.readFileSync(file,'utf8'); }catch(e){ continue; }
 if(text.includes('\u0000')) continue;
 const rel=path.relative(ROOT,file);
 const lines=text.split(/\r?\n/);
 lines.forEach((line,i)=>{
  for(const [rule,re] of rules){
   re.lastIndex=0; let m;
   while((m=re.exec(line))){
    const redacted=line.replace(m[0],'***').trim().slice(0,120);
    hits.push({rule,file:rel,line:i+1,snippet:redacted});
    if(re.lastIndex===m.index) re.lastIndex++;
   }
  }
 });
}
const baselinePath=path.join(ROOT,'verify140b','secret-scan-hits.json');
let baseline=[]; try{ baseline=JSON.parse(fs.readFileSync(baselinePath,'utf8')).hits||[]; }catch(e){}
const key=h=>h.rule+'|'+h.file.replace(/\//g,'\\')+'|'+h.line;
const baselineKeys=new Set(baseline.map(key));
const newHits=hits.filter(h=>!baselineKeys.has(key(h)));
const taskFiles=[
 'apps/yanban-desktop/ui/buttons.css','apps/yanban-desktop/ui/index.html','apps/yanban-desktop/ui/pairing.js',
 'apps/yanban-desktop/ui/task6-bridge.js','apps/yanban-desktop/ui/task7-bridge.js','apps/yanban-desktop/ui/task8-bridge.js',
 'apps/yanban-desktop/ui/task11-bridge.js','apps/yanban-desktop/ui/task12-bridge.js','apps/yanban-desktop/ui/task15-bridge.js',
 'apps/yanban-desktop/ui/task16-bridge.js','apps/yanban-desktop/ui/task17-bridge.js','apps/yanban-desktop/ui/task18-bridge.js',
 'apps/yanban-desktop/ui/task20-bridge.js','apps/yanban-desktop/ui/task21-bridge.js','apps/yanban-desktop/ui/task23-bridge.js',
 'apps/yanban-desktop/ui/knowledge-bridge.js','apps/yanban-desktop/ui/custom-provider-ui.js','apps/yanban-desktop/ui/artifacts.js',
 'apps/yanban-desktop/ui/models-ui.js','apps/yanban-desktop/ui/browser-panel.js',
 'crates/yanban-core/src/pairing/mod.rs','crates/yanban-core/src/pairing/tests.rs',
 'apps/yanban-desktop/src/pairing_ipc.rs','tools/verify-141-ui.js','tools/verify-141-update.js',
 'release/RELEASE_NOTES_1.3.10.md','TASK141.md','TASK141-REPORT.md'
].map(f=>f.replace(/\//g,'\\'));
const taskHits=hits.filter(h=>taskFiles.includes(h.file));
const summary={scanned:files.length,rules:rules.map(r=>r[0]),baselineHits:baseline.length,hitCount:hits.length,newVsBaselineCount:newHits.length,taskFilesScanned:taskFiles,taskFileHits:taskHits,nonBaselineFileHits:newHits,hits};
fs.mkdirSync(OUT,{recursive:true});
fs.writeFileSync(path.join(OUT,'secret-scan-hits.json'),JSON.stringify(summary,null,2),'utf8');
fs.writeFileSync(path.join(OUT,'secret-scan-hits.txt'),['scanned='+summary.scanned,'baselineHits='+summary.baselineHits,'hitCount='+summary.hitCount,'newVsBaselineCount='+summary.newVsBaselineCount,'taskFileHits='+taskHits.length,...hits.map(h=>`${h.rule} ${h.file}:${h.line} ${h.snippet}`)].join('\n'),'utf8');
console.log(JSON.stringify({scanned:summary.scanned,baselineHits:summary.baselineHits,hitCount:summary.hitCount,newVsBaselineCount:summary.newVsBaselineCount,taskFileHits:taskHits.length,nonBaseline:newHits},null,2));
