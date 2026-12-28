// version.json is the authority; Go embeds apps/yanban-desktop/version.txt.
const fs=require('fs'),path=require('path');
const root=path.resolve(__dirname,'..');
const v=JSON.parse(fs.readFileSync(path.join(root,'version.json'),'utf8'));
if(!/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.test(v.version)||v.channel!=='stable')throw Error('Invalid product version/channel');
fs.writeFileSync(path.join(root,'apps/yanban-desktop/version.txt'),v.version+'\n');
console.log(`Product ${v.version}, channel ${v.channel}; Windows version.txt synchronized.`);
