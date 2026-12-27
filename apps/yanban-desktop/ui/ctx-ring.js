/* 上下文圆环（活代码）：注入输入框工具栏，点击打开上下文用量面板 */
(function(){
function ensure(){
 document.querySelectorAll('.voice-group').forEach(function(g){
  if(g.parentNode.querySelector('.ctx-ring-wrap'))return;
  var w=document.createElement('span');w.className='ctx-ring-wrap';
  w.innerHTML='<button class="ctx-ring" aria-label="上下文用量" title="上下文用量"><svg viewBox="0 0 16 16" width="18" height="18"><circle cx="8" cy="8" r="6.5" fill="none" stroke="var(--border)" stroke-width="2"/><circle class="ctx-arc" cx="8" cy="8" r="6.5" fill="none" stroke="var(--accent,#0e6b5c)" stroke-width="2" stroke-linecap="round" stroke-dasharray="10 41" transform="rotate(-90 8 8)"/></svg></button>';
  w.querySelector('.ctx-ring').onclick=function(e){e.stopPropagation();var p=document.getElementById('ctxPanel');if(p)p.classList.toggle('open')};
  g.parentNode.insertBefore(w,g);
 });
}
new MutationObserver(ensure).observe(document.body,{childList:true,subtree:true});
ensure();
document.addEventListener('click',function(e){var c=document.getElementById('ctxPanelClose');if(e.target===c){var p=document.getElementById('ctxPanel');if(p)p.classList.remove('open')}});
})();
