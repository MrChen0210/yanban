/* 研伴 v1.1 · 导航补丁 + 发现页惰性挂载（设计文档 §7 / §11.1 / §11.3 / §11.4）
 * 只做增量接线，不覆盖 app.js 的 setView / openPanel / renderEco / safeMount。
 * 回滚 = 删除本文件并移除 index.html 引用。 */
(() => {
  const $ = id => document.getElementById(id);
  const openPanel = p => { try { window.openPanel && window.openPanel(p); } catch (e) { try { console.warn('[yanban] openPanel 失败：', e); } catch (_) {} } };
  const setView = p => { try { window.setView && window.setView(p); } catch (e) { try { console.warn('[yanban] setView 失败：', e); } catch (_) {} } };

  /* 助理：回首页。app.js 已绑定 #nav-tasks.onclick=setView()，此处 addEventListener 兜底，不覆盖原绑定。 */
  const navTasks = $('nav-tasks');
  if (navTasks) navTasks.addEventListener('click', () => setView());

  /* 发现页惰性挂载：首次进入才把 CloudCatalog.section('all') 追加进 #discovery-catalog；失败静默。 */
  let discoveryMounted = false;
  function mountDiscovery() {
    if (discoveryMounted) return;
    const host = $('discovery-catalog');
    if (!host) return;
    try {
      const CC = window.CloudCatalog;
      if (CC && typeof CC.section === 'function') {
        host.append(CC.section('all'));
        discoveryMounted = true;
      }
    } catch (e) {
      /* 目录不可达时不影响发现页的本地入口；不抛出 */
      try { console.warn('[yanban] 发现页目录挂载失败：', e); } catch (_) {}
    }
  }
  window.ShellUI = { mountDiscovery };

  /* 品牌区「发现应用」按钮 */
  const discoverBtn = $('discover-apps');
  if (discoverBtn) discoverBtn.addEventListener('click', () => { openPanel('discovery'); mountDiscovery(); });

  /* 侧栏「发现」：app.js 已绑定 openPanel('discovery')，这里只补目录挂载 */
  const navDiscovery = $('nav-discovery');
  if (navDiscovery) navDiscovery.addEventListener('click', () => mountDiscovery());

  /* 发现页入口卡（data-goto）：跳到对应面板；agents 额外触发 AgentHub.enter() */
  document.querySelectorAll('#panel-discovery .discover-entry[data-goto]').forEach(btn => {
    btn.addEventListener('click', () => {
      const goto = btn.dataset.goto;
      if (!goto) return;
      openPanel(goto);
      if (goto === 'discovery') mountDiscovery();
      if (goto === 'agents' && window.AgentHub && typeof window.AgentHub.enter === 'function') {
        try { window.AgentHub.enter(); } catch (e) { try { console.warn('[yanban] AgentHub.enter 失败：', e); } catch (_) {} }
      }
    });
  });

  /* 生态页末尾「进入完整管理」入口（§11.4）。复用各 Hub 的 show()，与既有 app.js 绑定一致。 */
  const ecoSkills = $('eco-open-skills');
  if (ecoSkills) ecoSkills.addEventListener('click', () => { if (window.SkillHub && typeof window.SkillHub.show === 'function') window.SkillHub.show(); });
  const ecoConnectors = $('eco-open-connectors');
  if (ecoConnectors) ecoConnectors.addEventListener('click', () => { if (window.ConnectorHub && typeof window.ConnectorHub.show === 'function') window.ConnectorHub.show(); });

  /* 发现页：工作台入口（这两个 dialog 由 workbench.js / productivity.js 提供，无 data-goto 页面）。 */
  const dw = $('discovery-open-workbench');
  if (dw) dw.addEventListener('click', () => { if (window.Workbench && typeof window.Workbench.open === 'function') window.Workbench.open(); });
  const dp = $('discovery-open-productivity');
  if (dp) dp.addEventListener('click', () => { if (window.Productivity && typeof window.Productivity.open === 'function') window.Productivity.open(); });
})();
