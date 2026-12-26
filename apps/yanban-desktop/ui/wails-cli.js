(() => {
 const by=id=>document.getElementById(id), button=by('probeCli');
 let busy=false;
 function row(text){const el=document.createElement('li');el.textContent=text;return el;}
 async function refresh(){
  if(busy)return;
  busy=true;button.disabled=true;by('cliNotice').textContent='';
  try{
   const req=await fetch('/migration/cli',{cache:'no-store'});if(!req.ok)throw Error();
   const all=await req.json(), found=all.filter(x=>x.detected);
   const not=all.filter(x=>!x.detected);
   by('localCLI').replaceChildren(...(found.length?found.map(x=>row(x.name+' \u00b7 \u5df2\u68c0\u6d4b\uff0c\u767b\u5f55\u548c\u6267\u884c\u672a\u9a8c\u8bc1')):[row('\u672a\u68c0\u6d4b\u5230\u672c\u673a CLI\uff1b\u88c5\u597d\u4e0b\u9762\u4efb\u4e00\u4e2a\u5e76\u767b\u5f55\u540e\uff0c\u70b9\u300c\u91cd\u65b0\u68c0\u6d4b\u300d')]));
   by('supportedCLI').replaceChildren(...(not.length?not.map(x=>row(x.name+' \u00b7 \u672a\u68c0\u6d4b\u5230')):[row('\u6e05\u5355\u4e2d\u7684 CLI \u5747\u5df2\u68c0\u6d4b')]));
  }catch{by('cliNotice').textContent='\u6682\u65f6\u65e0\u6cd5\u68c0\u6d4b\uff0c\u53ef\u91cd\u8bd5\u3002';}
  finally{busy=false;button.disabled=false;}
 }
 button.onclick=refresh;refresh();
})();

