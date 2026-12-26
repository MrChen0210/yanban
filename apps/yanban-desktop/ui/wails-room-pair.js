(() => {
 const by=id=>document.getElementById(id), root=by('roomPair'), roster=by('roomPairRoster'),
  label=by('roomPairName'), url=by('roomPairURL'), msg=by('roomPairStatus'), add=by('roomPairAdd'), copy=by('roomPairCopy');
 const call=async data=>{
  const r=await fetch('/migration/room-pair',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify(data),cache:'no-store'});
  if(!r.ok)throw Error(String(r.status));return r.json();
 };
 const words={invite:'\u7b49\u5f85\u53d1\u8d77\u914d\u5bf9',pending:'\u7b49\u5f85\u4f60\u5141\u8bb8',approved:'\u6b63\u5728\u7ed1\u5b9a',
  bound:'\u5df2\u8fde\u63a5',denied:'\u5df2\u62d2\u7edd',expired:'\u5df2\u8fc7\u671f'};
 let shown='',locked=false;
 async function refresh(){
  try{
   const data=await call({action:'list'});root.hidden=false;
   const key=JSON.stringify(data.members);if(key===shown)return;shown=key;roster.replaceChildren();
   if(url.dataset.id && !data.members.some(x=>x.id===url.dataset.id&&['invite','pending','approved'].includes(x.state))){url.value='';url.hidden=true;if(copy)copy.hidden=true;url.dataset.id='';}
   for(const item of data.members){
    const li=document.createElement('li'), title=document.createElement('span');
    title.textContent=item.name+' \u00b7 '+(words[item.state]||item.state);
    li.append(title);
    const button=(action,text)=>{
     const b=document.createElement('button');b.type='button';b.textContent=text;
     b.onclick=()=>mutate({action,id:item.id});li.append(' ',b);
    };
    if(item.state==='pending'){button('allow','\u5141\u8bb8');button('deny','\u62d2\u7edd');}
    else if(item.state!=='approved')button('remove','\u79fb\u9664');
    roster.append(li);
   }
  }catch{}
 }
 async function mutate(data){
  if(locked)return;
  locked=true;add.disabled=true;msg.textContent='';
  try{
   const out=await call(data);
   if(out.url){url.value=out.url;url.hidden=false;if(copy)copy.hidden=false;url.dataset.id=out.id;label.value='';url.select();}
   msg.textContent=out.url?'\u8bf7\u590d\u5236\u94fe\u63a5\u5230\u6307\u5b9a\u52a9\u7406\uff0c\u4e0d\u8981\u5916\u4f20\u3002':'\u5df2\u63d0\u4ea4';
   await refresh();
  }catch{msg.textContent='\u64cd\u4f5c\u672a\u786e\u8ba4\uff0c\u8bf7\u68c0\u67e5\u8fde\u63a5\u540e\u91cd\u8bd5\u3002';}
  finally{locked=false;add.disabled=false;}
 }
 if(copy)copy.onclick=async()=>{try{await navigator.clipboard.writeText(url.value);msg.textContent='已复制专属链接，发给指定助理，不要外传。';}catch{url.select();msg.textContent='复制失败，链接已选中，请手动复制。';}};
 add.onclick=()=>{const name=label.value.trim();if(name)mutate({action:'invite',name});else label.focus();};
 refresh();setInterval(refresh,2000);
})();

