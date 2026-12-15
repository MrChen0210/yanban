// Rendering only. All HTML passes through a local sanitizer; source text is retained for copy.
(() => {
  let seq=0;
  // Use SVG text labels so sanitizing foreignObject cannot remove node text.
  let diagramLibrary;
  function loadDiagrams(){
    if(!diagramLibrary) diagramLibrary=new Promise((resolve,reject)=>{
      const script=document.createElement('script');
      script.src='vendor/mermaid.js';
      script.onerror=reject;
      script.onload=()=>{try{mermaid.initialize({startOnLoad:false,securityLevel:'strict',theme:'neutral',maxTextSize:30000,htmlLabels:false,flowchart:{htmlLabels:false}});resolve(mermaid);}catch(error){reject(error);}};
      document.head.append(script);
    }).catch(error=>{diagramLibrary=null;throw error;});
    return diagramLibrary;
  }
  function render(root,text){
    root.classList.add('rich-text');
    if(!window.marked||!window.DOMPurify){root.textContent=text;return;}
    // Raw source HTML is rendered as text, then the resulting Markdown is sanitized.
    const safe=text.replace(/<[^>]*>/g,m=>m.replaceAll('&','&amp;').replaceAll('<','&lt;').replaceAll('>','&gt;'));
    root.innerHTML=DOMPurify.sanitize(marked.parse(safe,{gfm:true,breaks:true}),{USE_PROFILES:{html:true},FORBID_TAGS:['img','iframe','style','input','form'],FORBID_ATTR:['style']});
    for(const a of root.querySelectorAll('a')){const href=a.getAttribute('href')||'';if(!href.toLowerCase().startsWith('https://')){a.removeAttribute('href');continue;}a.target='_blank';a.rel='noopener noreferrer';a.onclick=e=>{if(window.Workbench?.openUrl){e.preventDefault();window.Workbench.openUrl(href);}};}
    for(const code of root.querySelectorAll('pre > code')){
      const pre=code.parentElement;const raw=code.textContent;const copy=document.createElement('button');copy.className='code-copy';copy.textContent='复制代码';copy.onclick=async()=>{await copyText(raw);copy.textContent='已复制代码';};pre.prepend(copy);
      if(code.classList.contains('language-mermaid')&&raw.length<30000){
        const frame=document.createElement('div');frame.className='mermaid-frame';pre.after(frame);
        const id='ybdiagram'+(++seq);loadDiagrams().then(lib=>frame.isConnected?lib.render(id,raw):null).then(result=>{if(!result||!frame.isConnected)return;frame.innerHTML=DOMPurify.sanitize(result.svg,{USE_PROFILES:{svg:true,svgFilters:true},FORBID_TAGS:['foreignObject','script'],FORBID_ATTR:['onclick','onload']});pre.classList.add('diagram-source');}).catch(()=>{frame.textContent='Mermaid语法无法渲染，请检查源码。';});
      }else if(window.hljs){try{hljs.highlightElement(code)}catch(_){}}
    }
    if(window.renderMathInElement){renderMathInElement(root,{delimiters:[{left:'$$',right:'$$',display:true},{left:'\\[',right:'\\]',display:true},{left:'\\(',right:'\\)',display:false},{left:'$',right:'$',display:false}],throwOnError:false,trust:false,maxExpand:1000,ignoredTags:['script','style','textarea','pre','code']});}
  }
  window.RichText={render};
})();
