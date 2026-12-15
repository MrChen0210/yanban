// version.json is the authority. All build-system copies are generated here.
const fs=require('fs'),path=require('path');
const root=path.resolve(__dirname,'..');
const v=JSON.parse(fs.readFileSync(path.join(root,'version.json'),'utf8'));
if(!/^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$/.test(v.version)||v.channel!=='stable')throw Error('Invalid product version/channel');
const cargo=path.join(root,'Cargo.toml');
fs.writeFileSync(cargo,fs.readFileSync(cargo,'utf8').replace(/(\[workspace\.package\]\s*version\s*=\s*)"[^"]+"/,`$1"${v.version}"`));
for(const p of ['apps/yanban-desktop/tauri.conf.json','apps/yanban-mobile/src-tauri/tauri.conf.json']){
  const file=path.join(root,p),c=JSON.parse(fs.readFileSync(file,'utf8'));c.version=v.version;
  if(p.includes('desktop'))c.app.windows[0].title=`研伴 ${v.version}`;
  fs.writeFileSync(file,JSON.stringify(c,null,2)+'\n');
}
const lockPath=path.join(root,'Cargo.lock');
let lock=fs.readFileSync(lockPath,'utf8');
for(const name of ['yanban-cli','yanban-core','yanban-desktop','yanban-mobile','yanban-setup']){
  const re=new RegExp('(name = "'+name+'"\\r?\\nversion = ")[^"]+(")');
  if(!re.test(lock))throw Error('Cargo.lock package missing: '+name);
  lock=lock.replace(re,'$1'+v.version+'$2');
}
fs.writeFileSync(lockPath,lock);
console.log(`Product ${v.version}, channel ${v.channel}; Windows/Android/Cargo synchronized.`);