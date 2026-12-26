(() => {
 const form = document.getElementById('skillSearch');
 const list = document.getElementById('skillResults');
 const status = document.getElementById('skillStatus');
 const input = form.elements.q;
 let current;
 function row(item) {
  const li=document.createElement('li');
  const title=document.createElement('strong');
  title.textContent=item.skillId;
  const source=document.createElement('span');
  source.textContent=item.source;
  const url=new URL(item.url);
  if(url.origin!=='https://skills.sh'||url.pathname!=='/'+item.source+'/'+item.skillId) return null;
  const link=document.createElement('a');link.href=url.href;
  link.target='_blank';link.rel='noopener noreferrer';link.textContent='查看来源';
  const button=document.createElement('button');button.type='button';button.textContent='预览与安装';button.dataset.skillId=item.skillId;button.dataset.skillSource=item.source;li.append(title,source,link,button);
  return li;
 }
 form.addEventListener('submit', async event=>{
  event.preventDefault();
  current?.abort();
  const q=input.value.trim();
  list.replaceChildren();
  if([...q].length<2){status.textContent='至少输入两个字符。';return;}
  const request = new AbortController();
  current=request;
  form.setAttribute('aria-busy','true');
  status.textContent='正在搜索…';
  try{
   const response=await fetch('/migration/skills/search?'+new URLSearchParams({q}),{signal:request.signal,cache:'no-store'});
   if(!response.ok) throw Error();
   const matches=await response.json();
   if(current!==request||request.signal.aborted)return;
   const rows=matches.map(row).filter(Boolean);
   list.append(...rows);
   status.textContent=rows.length?'找到 '+rows.length+' 个技能。':'没有找到技能，试试其他关键词。';
  }catch{
   if(current===request&&!request.signal.aborted)status.textContent='暂时连不上技能目录，请重试。';
  }finally{
   if(current===request){form.removeAttribute('aria-busy');current=null;}
  }
 });
 input.addEventListener('input',()=>{
  if(current){current.abort();current=null;form.removeAttribute('aria-busy');}
  list.replaceChildren();status.textContent='';
 });
})();
