(() => {
 for (const group of document.querySelectorAll('.yb-plugin-tabs')) {
  const tabs = [...group.querySelectorAll('[role=tab]')];
  const select = tab => {
   for (const single of tabs) {
    const active = single === tab;
    single.setAttribute('aria-selected', String(active));
    single.tabIndex = active ? 0 : -1;
    document.getElementById(single.getAttribute('aria-controls')).hidden = !active;
   }
  };
  group.addEventListener('click', event => {
   const tab = event.target.closest('[role=tab]');
   if (tabs.includes(tab)) select(tab);
  });
  group.addEventListener('keydown', event => {
   const index = tabs.indexOf(event.target);
   if (index < 0) return;
   const step = event.key === 'ArrowLeft' ? -1 : event.key === 'ArrowRight' ? 1 : 0;
   const next = event.key === 'Home' ? 0 : event.key === 'End' ? tabs.length-1 :
    step ? (index+step+tabs.length)%tabs.length : -1;
   if (next < 0) return;
   event.preventDefault();
   select(tabs[next]);
   tabs[next].focus();
  });
 }
})();
