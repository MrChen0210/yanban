/*
 * Task 11: experts / skills / connectors / plugins, all backed by real Rust IPC.
 * The prototype DOM is kept as the visual baseline, but every list, status and
 * metric below comes from app_state / skill_library / connector_directory /
 * skill_market_search / plugin_view. No sample rows are rendered.
 */
(() => {
  'use strict';
  const tauri = window.__TAURI__;
  if (!tauri || !tauri.core) return;
  const invoke = (cmd, args) => tauri.core.invoke(cmd, args || {});
  const $ = (sel, root) => (root || document).querySelector(sel);
  const $$ = (sel, root) => Array.from((root || document).querySelectorAll(sel));
  const toast = (text) => { if (typeof window.toast === 'function') window.toast(String(text)); else console.log(text); };
  const esc = (text) => String(text == null ? '' : text).replace(/[&<>"']/g, (ch) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));
  const icon = (paths, size) => '<svg width="' + (size || 16) + '" height="' + (size || 16) + '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round">' + paths + '</svg>';
  const ICON = {
    plus: icon('<path d="M12 5v14M5 12h14"/>'),
    search: icon('<circle cx="11" cy="11" r="7"/><path d="m20 20-3.8-3.8"/>'),
    back: icon('<path d="m15 18-6-6 6-6"/>'),
    arrow: icon('<path d="M5 12h14M13 6l6 6-6 6"/>'),
    close: icon('<path d="M6 6l12 12M18 6 6 18"/>'),
    refresh: icon('<path d="M20 12a8 8 0 1 1-2.3-5.6M20 3.5V8h-4.5"/>'),
    check: icon('<path d="m4.5 12.5 5 5 10-11"/>'),
    filter: icon('<path d="M4 6h16M7 12h10M10 18h4"/>'),
    link: icon('<path d="M10 14a5 5 0 0 0 7.54.54l3-3a5 5 0 0 0-7.07-7.07l-1.72 1.71"/><path d="M14 10a5 5 0 0 0-7.54-.54l-3 3a5 5 0 0 0 7.07 7.07l1.71-1.71"/>'),
    shield: icon('<path d="M12 3 19 6v5c0 5-3.5 8.5-7 10-3.5-1.5-7-5-7-10V6Z"/><path d="m9 12 2 2 4-5"/>'),
    download: icon('<path d="M12 4v11m0 0 4-4m-4 4-4-4"/><path d="M5 20h14"/>'),
    plug: icon('<path d="M9 2.5v5M15 2.5v5M6 7.5h12V12a6 6 0 0 1-12 0Z"/><path d="M12 18v3.5"/>'),
    robot: icon('<circle cx="12" cy="8" r="3.6"/><path d="M5 20c1.4-3.4 4-5 7-5s5.6 1.6 7 5"/>'),
    wand: icon('<path d="M12 3.5 13.8 9 19.5 11 13.8 13 12 18.5 10.2 13 4.5 11 10.2 9Z"/><path d="M18.5 15.5l.8 2 2 .8-2 .8-.8 2-.8-2-2-.8 2-.8Z"/>'),
    doc: icon('<path d="M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9Z"/><path d="M14 3v6h6"/>'),
    folder: icon('<path d="M3 7a2 2 0 0 1 2-2h4l2 2.5h8A2 2 0 0 1 21 9.5V18a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z"/>'),
    x: icon('<path d="M6 6l12 12M18 6 6 18"/>', 12)
  };

  const CONN_ICONS = Object.assign({}, window.CONN_ICONS || {});
  if (!CONN_ICONS.git) CONN_ICONS.git = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="#fff"/><circle cx="8" cy="6" r="2.2" fill="none" stroke="#F05032" stroke-width="1.8"/><circle cx="8" cy="18" r="2.2" fill="none" stroke="#F05032" stroke-width="1.8"/><circle cx="17" cy="10" r="2.2" fill="none" stroke="#F05032" stroke-width="1.8"/><path d="M8 8.2v7.6M8 12h3.5c2.5 0 3.3-.6 3.3-2" stroke="#F05032" stroke-width="1.8" fill="none" stroke-linecap="round"/></svg>';
  if (!CONN_ICONS.firecrawl) {
    CONN_ICONS.firecrawl = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="#FFF3E8"/><path fill="#F97316" d="M12.2 3.5c.4 2.8-1.6 4.2-1.1 6.2.3 1.3 1.3 2 2.2 2.7-.1-1.4.5-2.2 1.4-3.1.3 2.1 2.8 3.4 2.8 6.1 0 3.1-2.4 5.6-5.5 5.6S6.5 18.5 6.5 15.4c0-2.2 1.1-3.7 2.4-5.2.8 1.1.7 2 .4 3 1.3-1.2 1.5-3.2.8-5.2-.5-1.5-.2-3.2 2.1-4.5Z"/></svg>';
  }
  if (!CONN_ICONS.qqmail) CONN_ICONS.qqmail = '<svg viewBox="0 0 24 24" aria-hidden="true"><rect width="24" height="24" rx="5" fill="#FFB800"/><rect x="4" y="7" width="16" height="10" rx="2" fill="#fff"/><path d="M4.8 8.2 12 13.2l7.2-5" stroke="#FFB800" stroke-width="1.8" fill="none" stroke-linecap="round" stroke-linejoin="round"/></svg>';

  const STYLE = document.createElement('style');
  STYLE.textContent = `
    .t11-page{display:none;flex:1 0 auto;min-width:0;background:var(--card);color:var(--ink)}
    .t11-page.on{display:block}
    .t11-inner{width:min(960px,calc(100% - 48px));margin:0 auto;padding:30px 0 72px}
    .t11-title-row{display:flex;align-items:center;justify-content:space-between;gap:12px}
    .t11-title-row h1{font-size:28px;font-weight:500;letter-spacing:.2px;margin:0}
    .t11-head-actions{display:flex;gap:8px;align-items:center}
    .t11-icon-btn{width:32px;height:32px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;color:var(--icon2)}
    .t11-icon-btn:hover{background:var(--hover)}
    .t11-tools{display:flex;align-items:center;gap:12px;margin-top:20px;flex-wrap:wrap}
    .t11-search{flex:1 1 260px;height:34px;background:var(--input);border-radius:10px;display:flex;align-items:center;gap:8px;padding:0 12px;color:var(--ph)}
    .t11-search:focus-within{outline:1px solid var(--border-strong);background:var(--card)}
    .t11-search input{border:none;outline:none;background:transparent;font:inherit;font-size:14px;color:var(--ink);width:100%;min-width:0}
    .t11-tabs{display:flex;gap:26px;border-bottom:1px solid var(--border);margin-top:22px}
    .t11-tab{border:0;background:transparent;border-bottom:2px solid transparent;padding:11px 2px;font-size:15px;color:var(--sub);font-weight:500}
    .t11-tab.active{color:var(--ink);border-bottom-color:var(--ink);font-weight:600}
    .t11-seg{display:inline-flex;background:var(--seg);border-radius:999px;padding:3px}
    .t11-viewswitch{display:inline-flex;align-items:center;gap:18px}
    .t11-viewswitch button{height:28px;padding:0 1px;font-size:14px;font-weight:500;color:var(--ph);background:transparent}
    .t11-viewswitch button.active{color:var(--ink);font-weight:600}
    .t11-seg button{height:26px;padding:0 14px;border-radius:999px;font-size:13px;font-weight:500;color:var(--sub)}
    .t11-seg button.active{background:var(--card);color:var(--ink);box-shadow:0 1px 3px rgba(0,0,0,.12)}
    .t11-pills{display:flex;flex-wrap:wrap;gap:8px;margin-top:14px}
    .t11-pill{height:28px;padding:0 12px;border-radius:999px;border:1px solid var(--border);background:var(--card);color:var(--icon2);font-size:12.5px;font-weight:500}
    .t11-pill.active{background:var(--primary);border-color:var(--primary);color:var(--on-primary)}
    .t11-muted{color:var(--sub);font-size:13px;line-height:1.65}
    .t11-expert-grid{display:grid;grid-template-columns:repeat(auto-fill,minmax(176px,1fr));gap:14px;margin-top:16px}
    .t11-expert-card{position:relative;background:var(--card);border:1px solid var(--border);border-radius:14px;padding:16px;cursor:pointer;min-height:196px;display:flex;flex-direction:column;gap:6px;transition:box-shadow .15s,transform .15s}
    .t11-expert-card:hover{box-shadow:0 8px 24px rgba(20,40,80,.10);transform:translateY(-1px)}
    .t11-expert-avatar{width:44px;height:44px;border-radius:50%;display:flex;align-items:center;justify-content:center;font-size:19px;background:linear-gradient(135deg,#E8F1FF,#D9E8FF);color:#2B579A;flex:0 0 auto}
    .t11-expert-name{font-size:15px;font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-expert-en{font-size:11px;color:var(--ph);white-space:nowrap;overflow:hidden;text-overflow:ellipsis;min-height:14px}
    .t11-expert-desc{font-size:12.5px;color:var(--sub);line-height:1.5;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden;min-height:38px}
    .t11-expert-tags{display:flex;gap:5px;flex-wrap:wrap;min-height:20px}
    .t11-expert-tags span{font-size:11px;color:var(--icon2);background:var(--hover);border-radius:999px;padding:2px 7px;max-width:100%;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-expert-usage{font-size:11.5px;color:var(--ph);margin-top:auto;display:flex;justify-content:space-between;gap:8px}
    .t11-summon{position:absolute;top:12px;right:12px;min-width:55px;height:24px;border-radius:999px;background:#111;color:#fff;font-size:12px;font-weight:500;padding:0 10px;opacity:0;pointer-events:none;transition:opacity .12s}
    .t11-expert-card:hover .t11-summon{opacity:1;pointer-events:auto}
    .t11-cache-badge{font-size:10.5px;color:#0E7C6B;background:#E4F4EC;border-radius:999px;padding:2px 7px}
    .t11-grid2{display:grid;grid-template-columns:1fr 1fr;column-gap:40px;margin-top:12px}
.t11-grid2>*{min-width:0}
    @media(max-width:760px){.t11-grid2{grid-template-columns:1fr}.t11-inner{width:calc(100% - 32px)}}
    .t11-skill-row{display:flex;gap:12px;align-items:flex-start;padding:14px 8px;border-bottom:1px solid var(--seg);min-height:78px}
    .t11-skill-icon{width:34px;height:34px;flex:0 0 34px;border-radius:9px;display:flex;align-items:center;justify-content:center;background:var(--hover);color:var(--icon2)}
    .t11-skill-main{flex:1;min-width:0}
    .t11-skill-name{font-size:14.5px;font-weight:600;display:flex;align-items:center;gap:7px;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-skill-en{font-size:11px;font-weight:400;color:var(--ph);white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-skill-desc{font-size:13px;color:var(--sub);margin-top:3px;line-height:1.5}
    .t11-skill-meta{font-size:11.5px;color:var(--ph);margin-top:3px}
    .t11-row-actions{display:flex;gap:8px;align-items:center;flex:0 0 auto}
    .t11-btn{height:29px;padding:0 12px;border-radius:999px;border:1px solid var(--border);background:var(--card);color:var(--ink);font-size:12.5px;font-weight:500;white-space:nowrap}
    .t11-btn:hover{border-color:var(--border-strong);background:var(--hover)}
    .t11-btn.primary{background:var(--primary);border-color:var(--primary);color:var(--on-primary)}
    .t11-btn.danger{color:var(--danger)}
    .t11-btn:disabled{opacity:.5;cursor:default}
    .t11-switch{width:26px;height:16px;flex:0 0 26px;border-radius:999px;background:#E6E6E6;position:relative;border:none;transition:background .16s}
    .t11-switch::after{content:"";position:absolute;left:2px;top:2px;width:12px;height:12px;border-radius:50%;background:#fff;box-shadow:0 1px 2px rgba(0,0,0,.2);transition:transform .16s}
    .t11-switch.on{background:#00C29A}
    .t11-switch.on::after{transform:translateX(10px)}
    .t11-conn-grid{display:grid;grid-template-columns:1fr 1fr;column-gap:44px;margin-top:16px}
    .t11-conn-item{display:flex;gap:13px;align-items:flex-start;padding:15px 6px;border-bottom:1px solid var(--seg);min-height:74px}
    .t11-conn-icon{width:32px;height:32px;flex:0 0 32px;border-radius:10px;overflow:hidden;border:1px solid var(--border);background:#fff;display:inline-flex;align-items:center;justify-content:center}
    .t11-conn-icon svg{display:block;width:32px;height:32px;flex:0 0 32px}
    .t11-conn-main{flex:1;min-width:0}
    .t11-conn-name{font-size:14.5px;font-weight:600;display:flex;align-items:center;gap:7px}
    .t11-conn-desc{font-size:12.5px;color:var(--sub);line-height:1.5;margin-top:2px;display:-webkit-box;-webkit-line-clamp:2;-webkit-box-orient:vertical;overflow:hidden}
    .t11-conn-side{flex:0 0 auto;display:flex;align-items:center;gap:7px;padding-top:2px}
    .t11-conn-state{font-size:11.5px;color:var(--ph);white-space:nowrap}
    .t11-conn-state.on{color:#0E7C6B}
    .t11-conn-dot{width:7px;height:7px;border-radius:50%;background:#B8B8B8;display:inline-block;margin-right:4px}
    .t11-conn-dot.on{background:#2FA36B}
    .t11-add-plus{width:26px;height:26px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;background:var(--hover);color:var(--ink)}
    .t11-overlay{position:fixed;inset:0;background:rgba(0,0,0,.45);display:none;align-items:center;justify-content:center;z-index:120;padding:20px}
    .t11-overlay.open{display:flex}
    .t11-modal{width:min(460px,100%);max-height:calc(100dvh - 40px);overflow-y:auto;background:var(--card);border-radius:16px;box-shadow:0 24px 64px rgba(0,0,0,.28);padding:24px;position:relative}
    .t11-modal.wide{width:min(960px,100%);border-radius:20px;padding:30px}
    .t11-modal-close{position:absolute;top:14px;right:14px;width:30px;height:30px;border-radius:8px;display:inline-flex;align-items:center;justify-content:center;color:var(--icon2)}
    .t11-modal-close:hover{background:var(--hover)}
    .t11-modal-head{display:flex;gap:16px;align-items:center;padding-right:36px}
    .t11-modal-head .t11-expert-avatar{width:84px;height:84px;font-size:34px}
    .t11-modal-head h2{font-size:21px;margin:0;display:flex;gap:8px;align-items:center}
    .t11-modal-meta{font-size:13px;color:var(--sub);margin-top:4px;line-height:1.6}
    .t11-modal-desc{font-size:14px;line-height:1.75;color:var(--icon2);margin-top:16px;white-space:pre-wrap}
    .t11-tagrow{display:flex;flex-wrap:wrap;gap:7px;margin-top:12px}
    .t11-tagrow span{font-size:12.5px;color:var(--icon2);background:var(--hover);border-radius:999px;padding:4px 11px}
    .t11-cap{margin-top:18px;border-top:1px solid var(--border);padding-top:14px}
    .t11-cap h3{font-size:13px;color:var(--icon2);font-weight:600;margin-bottom:8px}
    .t11-cap li{list-style:none;font-size:13.5px;line-height:1.6;color:var(--icon2);padding:4px 0 4px 18px;position:relative}
    .t11-cap li::before{content:"";position:absolute;left:2px;top:12px;width:6px;height:6px;border-radius:50%;background:var(--border-strong)}
    .t11-modal-actions{display:flex;justify-content:flex-end;gap:10px;margin-top:22px;flex-wrap:wrap}
    .t11-summon-overlay{position:fixed;inset:0;background:rgba(245,248,252,.92);display:none;align-items:center;justify-content:center;flex-direction:column;gap:16px;z-index:150;color:var(--ink)}
    .t11-summon-overlay.open{display:flex}
    .t11-spinner{width:40px;height:40px;border-radius:50%;border:3px solid #D7E4F5;border-top-color:var(--primary);animation:t11spin .8s linear infinite}
    @keyframes t11spin{to{transform:rotate(360deg)}}
    .t11-plug-section{margin-top:34px}
    .t11-plug-sec-head{display:flex;align-items:center;justify-content:space-between;margin-bottom:4px}
    .t11-plug-sec-head h2{font-size:16px;font-weight:600;margin:0}
    .t11-show-all{font-size:13.5px;color:var(--ink);padding:4px 6px;border-radius:8px}
    .t11-show-all:hover{background:var(--hover)}
    .t11-plugin-row{display:flex;gap:13px;align-items:flex-start;padding:14px 6px;border-bottom:1px solid var(--seg);min-height:74px}
    .t11-plugin-icon{width:34px;height:34px;flex:0 0 34px;border-radius:9px;display:flex;align-items:center;justify-content:center;background:var(--hover);color:var(--icon2)}
    .t11-plugin-main{flex:1;min-width:0}
    .t11-plugin-name{font-size:14.5px;font-weight:600;display:flex;gap:7px;align-items:center}
    .t11-plugin-desc{font-size:12.5px;color:var(--sub);line-height:1.5;margin-top:2px}
    .t11-plugin-meta{font-size:11.5px;color:var(--ph);margin-top:3px}
    .t11-cats{display:grid;grid-template-columns:repeat(4,1fr);column-gap:20px}
    .t11-cat{height:38px;display:flex;align-items:center;gap:9px;padding:0 8px;border-radius:8px;font-size:13.5px;text-align:left;color:var(--ink)}
    .t11-cat:hover{background:var(--hover)}
    .t11-add-wrap{position:relative;display:inline-flex}
    .t11-add{height:28px;padding:0 12px;border-radius:8px;background:var(--primary);color:var(--on-primary);font-size:13px;font-weight:500;display:inline-flex;align-items:center;gap:4px}
    .t11-add-menu{position:absolute;right:0;top:calc(100% + 6px);width:190px;background:var(--card);border:1px solid var(--border);border-radius:12px;box-shadow:0 8px 24px rgba(0,0,0,.14);padding:6px;z-index:30;display:none}
    .t11-add-menu.open{display:block}
    .t11-add-menu button{width:100%;height:32px;display:flex;align-items:center;gap:8px;padding:0 9px;border-radius:8px;font-size:13.5px;text-align:left;color:var(--ink)}
    .t11-add-menu button:hover{background:var(--input)}
    .t11-add-sep{height:1px;background:var(--hover);margin:6px 2px}
    .t11-empty{padding:30px 0;text-align:center;font-size:13px;color:var(--sub)}
    .t11-expert-chip{display:inline-flex;align-items:center;gap:6px;height:32px;padding:0 8px;border-radius:999px;background:transparent;color:var(--ink);font-size:13px;font-weight:400;max-width:180px}
    .t11-expert-chip:hover{background:#F0F0F0;color:#1470B4}
    .t11-expert-chip .ava{width:16px;height:16px;border-radius:4px;display:inline-flex;align-items:center;justify-content:center;background:#E8F1FF;font-size:11px;overflow:hidden;flex:0 0 16px}
    .t11-expert-chip .nm{white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-expert-chip .xx{display:none;width:10px;height:10px;color:#1470B4}
    .t11-expert-chip:hover .ava{display:none}
    .t11-expert-chip:hover .xx{display:inline-flex}
    .t11-conn-group{position:relative;display:inline-flex;align-items:center;justify-content:center;width:56px;height:32px;padding:0 8px;border-radius:16px;background:transparent;margin-left:4px;transition:background .15s ease}
    .t11-conn-group:hover{background:#F0F0F0}
    .t11-conn-mini{position:relative;z-index:1;width:16px;height:16px;flex:0 0 16px;border-radius:4px;overflow:visible;display:inline-flex;background:transparent}
    .t11-conn-mini+.t11-conn-mini{margin-left:-4px}
    .t11-conn-mini::before{content:"";position:absolute;left:50%;top:50%;width:18px;height:18px;border-radius:50%;background:#fff;transform:translate(-50%,-50%);z-index:-1}
    .t11-conn-mini:nth-child(1){z-index:1}.t11-conn-mini:nth-child(2){z-index:2}.t11-conn-mini:nth-child(3){z-index:3}.t11-conn-mini:nth-child(4){z-index:4}.t11-conn-mini:nth-child(5){z-index:5}
    .t11-conn-mini svg{position:relative;z-index:1;width:16px;height:16px;flex:0 0 16px;display:block;border-radius:4px;object-fit:contain}
    .t11-skill-chip{position:absolute;left:12px;top:10px;z-index:3;display:none;align-items:center;gap:6px;width:91px;height:23px;border-radius:999px;background:#F2F2F2;border:none;font-size:14px;color:#444;padding:0 7px;overflow:hidden;white-space:nowrap}
    .t11-skill-chip.on{display:inline-flex}
    .t11-skill-chip:hover{background:#E6E6E6;color:#1470B4;text-decoration:underline}
    .t11-skill-chip .ico{width:14px;height:14px;flex:0 0 14px;display:inline-flex;align-items:center;justify-content:center}
    .t11-skill-chip .nm{overflow:hidden;text-overflow:ellipsis;flex:1;text-align:left}
    .t11-skill-chip:hover .ico{color:#1470B4}
    .t11-skill-chip .ico .xx{display:none}
    .t11-skill-chip:hover .ico svg{display:none}
    .t11-skill-chip:hover .ico .xx{display:inline-flex}
    .t11-tooltip-menu{position:fixed;width:288px;height:320px;max-height:min(320px,70vh);background:var(--card);border:1px solid var(--border);border-radius:12px;box-shadow:0 14px 40px rgba(15,30,60,.18);z-index:140;display:none;flex-direction:column;overflow:hidden}
    .t11-tooltip-menu.open{display:flex}
    .t11-tooltip-head{padding:10px 12px 6px;font-size:12px;color:var(--ph);font-weight:600}
    .t11-tooltip-list{overflow-y:auto;padding:0 6px 6px}
    .t11-tooltip-row{width:100%;height:32px;display:flex;align-items:center;gap:8px;padding:0 8px;border-radius:8px;font-size:13px;color:var(--ink);text-align:left}
    .t11-tooltip-row:hover{background:var(--hover)}
    .t11-tooltip-row .mini{width:16px;height:16px;flex:0 0 16px;border-radius:4px;overflow:hidden;background:#fff;border:1px solid var(--border)}
    .t11-tooltip-row .mini svg{width:100%;height:100%;display:block}
    .t11-tooltip-row .nm{flex:1;min-width:0;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}
    .t11-tooltip-row .st{font-size:11px;color:var(--ph);white-space:nowrap}
    .t11-tooltip-row .linkst{color:var(--ph);font-size:11.5px;display:inline-flex;gap:3px;align-items:center}
    .t11-plug-search{flex:1 1 240px;height:34px;background:var(--input);border-radius:10px;display:flex;align-items:center;gap:8px;padding:0 12px;color:var(--ph)}
    .t11-plug-search input{border:none;outline:none;background:transparent;font:inherit;font-size:14px;color:var(--ink);width:100%}
    .t11-plug-seg{position:relative;display:flex;align-items:center;background:#F0F0EE;border-radius:999px;padding:3px}
    .t11-plug-seg button{height:28px;padding:0 14px;border-radius:999px;font-size:13px;font-weight:500;color:#6F6F6F}
    .t11-plug-seg button.active{background:#fff;color:#1F1F1F;box-shadow:0 1px 3px rgba(0,0,0,.12)}
    .t11-file-hidden{display:none}
  `;
  document.head.appendChild(STYLE);

  const state = {
    app: null,
    directory: null,
    skillView: null,
    pluginView: null,
    tab: 'expert',
    expertView: 'experts',
    expertSort: 'comprehensive',
    expertCategory: '',
    searches: { expert: '', skill: '', connector: '' },
    skillCategory: '',
    skillSort: 'comprehensive',
    skillMode: 'recommended',
    featuredOffset: 0,
    marketQuery: '',
    market: null,
    marketMessage: '',
    cacheInfo: null,
    pluginFilter: 'all',
    pluginQuery: '',
    pluginAll: false,
    selection: { expertId: 'general', skillIds: [], connectorIds: [] },
    busy: false
  };
  window.__yanbanSelection = state.selection;

  const scrollRoot = document.querySelector('#scroll');
  if (!scrollRoot) return;

  function makePage(id) {
    const section = document.createElement('section');
    section.className = 't11-page';
    section.id = id;
    scrollRoot.appendChild(section);
    return section;
  }

  const ecoPage = makePage('t11EcoPage');
  ecoPage.innerHTML = `
    <div class="t11-inner">
      <div class="t11-title-row">
        <h1>插件</h1>
        <div class="t11-head-actions">
          <button class="t11-btn btn btn-secondary" id="t11OpenPluginPage">插件市场</button>
          <button class="t11-icon-btn" id="t11EcoMore" aria-label="更多">${ICON.filter}</button>
        </div>
      </div>
      <div class="t11-tools">
        <label class="t11-search">${ICON.search}<input id="t11EcoSearch" type="search" placeholder="搜索专家" autocomplete="off" aria-label="搜索"></label>
      </div>
      <div class="t11-muted" id="t11ListCacheBadge" data-source="" role="status" style="margin-top:8px"></div>
      <div class="t11-tabs" role="tablist" aria-label="专家 / 技能 / 连接器">
        <button class="t11-tab active" id="t11TabExpert" data-t11-tab="expert" role="tab" aria-selected="true">专家</button>
        <button class="t11-tab" id="t11TabSkill" data-t11-tab="skill" role="tab" aria-selected="false">技能</button>
        <button class="t11-tab" id="t11TabConnector" data-t11-tab="connector" role="tab" aria-selected="false">连接器</button>
      </div>
      <div id="t11EcoBody"></div>
    </div>`;
  const ecoSearch = $('#t11EcoSearch', ecoPage);
  ecoSearch.addEventListener('input', () => { state.searches[state.tab] = ecoSearch.value; renderEcoBody(); });
  ecoPage.querySelectorAll('[data-t11-tab]').forEach((button) => {
    button.onclick = () => { state.searches[state.tab] = ecoSearch.value; state.tab = button.dataset.t11Tab; ecoSearch.value = state.searches[state.tab] || ''; renderEcoBody(); };
  });
  $('#t11OpenPluginPage', ecoPage).onclick = () => openPluginPage();

  const pluginPage = makePage('t11PluginsPage');
  pluginPage.innerHTML = `
    <div class="t11-inner">
      <div class="t11-title-row">
        <div>
          <button class="t11-btn btn btn-secondary" id="t11PluginBack" style="margin-bottom:10px;display:none">${ICON.back} 返回</button>
          <h1 id="t11PluginTitle">插件</h1>
        </div>
        <div class="t11-add-wrap">
          <button class="t11-add btn btn-primary" id="t11AddButton" aria-haspopup="menu" aria-expanded="false">添加 ${ICON.plus}</button>
          <div class="t11-add-menu" id="t11AddMenu" role="menu"></div>
        </div>
      </div>
      <div class="t11-tools">
        <label class="t11-plug-search">${ICON.search}<input id="t11PluginSearch" type="search" placeholder="搜索插件" autocomplete="off" aria-label="搜索插件"></label>
        <div class="t11-plug-seg" id="t11PluginSeg" role="tablist" aria-label="插件类型">
          <button class="active" data-t11-plugin-filter="all" role="tab" aria-selected="true">全部</button>
          <button data-t11-plugin-filter="connector" role="tab" aria-selected="false">连接器</button>
          <button data-t11-plugin-filter="skill" role="tab" aria-selected="false">Skills</button>
        </div>
        <button class="t11-icon-btn" id="t11PluginFilter" aria-label="筛选">${ICON.filter}</button>
      </div>
      <div id="t11PluginBody"></div>
    </div>`;
  const pluginSearch = $('#t11PluginSearch', pluginPage);
  pluginSearch.addEventListener('input', () => { state.pluginQuery = pluginSearch.value; renderPluginBody(); });
  pluginPage.querySelectorAll('[data-t11-plugin-filter]').forEach((button) => {
    button.onclick = () => { state.pluginFilter = button.dataset.t11PluginFilter; renderPluginBody(); };
  });
  $('#t11PluginBack', pluginPage).onclick = () => { state.pluginAll = false; renderPluginBody(); };
  $('#t11AddButton', pluginPage).onclick = (event) => {
    event.stopPropagation();
    const menu = $('#t11AddMenu', pluginPage);
    menu.classList.toggle('open');
    $('#t11AddButton', pluginPage).setAttribute('aria-expanded', String(menu.classList.contains('open')));
  };
  document.addEventListener('click', (event) => {
    if (!event.target.closest('#t11AddMenu') && !event.target.closest('#t11AddButton')) $('#t11AddMenu', pluginPage)?.classList.remove('open');
  });
  $('#t11PluginFilter', pluginPage).onclick = () => toast('筛选：全部/连接器/Skills 已在上方，真实过滤生效');

  const pluginFileInput = document.createElement('input');
  pluginFileInput.type = 'file';
  pluginFileInput.accept = '.json,.zip';
  pluginFileInput.className = 't11-file-hidden';
  pluginFileInput.id = 't11PluginFile';
  document.body.appendChild(pluginFileInput);
  pluginFileInput.onchange = async () => {
    const file = pluginFileInput.files && pluginFileInput.files[0];
    if (!file) return;
    try {
      toast('正在校验插件说明并安装…');
      const bytes = Array.from(new Uint8Array(await file.arrayBuffer()));
      state.pluginView = await invoke('plugin_upload', { filename: file.name, bytes });
      await loadApp();
      toast('插件已安装：' + file.name);
      renderPluginBody();
    } catch (error) { toast('插件安装失败：' + String(error)); }
    pluginFileInput.value = '';
  };

  function buildAddMenu() {
    const menu = $('#t11AddMenu', pluginPage);
    menu.innerHTML = '';
    const add = (label, iconHtml, fn) => {
      const button = document.createElement('button');
      button.type = 'button'; button.innerHTML = iconHtml + '<span>' + esc(label) + '</span>';
      button.onclick = () => { menu.classList.remove('open'); fn(); };
      menu.appendChild(button);
    };
    add('上传插件', ICON.doc, () => pluginFileInput.click());
    add('添加自定义连接器', ICON.link, () => editConnector(null));
    menu.appendChild(Object.assign(document.createElement('div'), { className: 't11-add-sep' }));
    add('创建插件', ICON.wand, () => toast('请上传插件压缩包（.zip），里面需包含 plugin.json 说明文件')) ;
    add('与研伴一起创建', ICON.robot, () => toast('可在对话中让研伴生成插件说明文件，再回到此页上传'));
    menu.appendChild(Object.assign(document.createElement('div'), { className: 't11-add-sep' }));
    add('添加市场', ICON.plus, () => { openEco('skill'); setTimeout(() => $('#t11MarketSearch')?.focus(), 80); });
  }
  buildAddMenu();

  const expertModal = document.createElement('div');
  expertModal.className = 't11-overlay'; expertModal.id = 't11ExpertModal';
  expertModal.innerHTML = '<div class="t11-modal wide" role="dialog" aria-modal="true"></div>';
  document.body.appendChild(expertModal);
  expertModal.addEventListener('click', (event) => { if (event.target === expertModal) closeOverlay(expertModal); });

  const connectorModal = document.createElement('div');
  connectorModal.className = 't11-overlay'; connectorModal.id = 't11ConnectorModal';
  connectorModal.innerHTML = '<div class="t11-modal" role="dialog" aria-modal="true"></div>';
  document.body.appendChild(connectorModal);
  connectorModal.addEventListener('click', (event) => { if (event.target === connectorModal) closeOverlay(connectorModal); });

  const summonOverlay = document.createElement('div');
  summonOverlay.className = 't11-summon-overlay'; summonOverlay.id = 't11SummonOverlay';
  summonOverlay.innerHTML = '<span class="t11-spinner"></span><strong>正在召唤专家...</strong><span class="t11-muted" id="t11SummonText"></span>';
  document.body.appendChild(summonOverlay);

  const menu = document.createElement('div');
  menu.className = 't11-tooltip-menu'; menu.id = 't11ConnectorMenu';
  document.body.appendChild(menu);
  document.addEventListener('click', (event) => {
    if (!event.target.closest('#t11ConnectorMenu') && !event.target.closest('.t11-conn-group')) menu.classList.remove('open');
  });

  function closeOverlay(overlay) { overlay.classList.remove('open'); }
  // 「本地文件」不再作为连接器出现在任何菜单/列表里（后端目录仍可能返回，UI 统一过滤；Firecrawl 保留）。
  const HIDDEN_CONNECTOR_IDS = new Set(['filesystem']);
  function visibleConnectorCards(cards) {
    return (cards || []).filter((card) => card && !HIDDEN_CONNECTOR_IDS.has(card.id) && card.name !== '本地文件');
  }
  document.addEventListener('keydown', (event) => {
    if (event.key !== 'Escape') return;
    const addMenu = $('#t11AddMenu', pluginPage);
    if (connectorModal.classList.contains('open')) closeOverlay(connectorModal);
    else if (expertModal.classList.contains('open')) closeOverlay(expertModal);
    else if (menu.classList.contains('open')) menu.classList.remove('open');
    else if (addMenu && addMenu.classList.contains('open')) {
      addMenu.classList.remove('open');
      $('#t11AddButton', pluginPage)?.setAttribute('aria-expanded', 'false');
    }
  });

  function fillModal(title, html) {
    const modal = $('#t11ExpertModal .t11-modal');
    modal.innerHTML = '<button class="t11-modal-close" aria-label="关闭">' + ICON.close + '</button>' + html;
    $('.t11-modal-close', modal).onclick = () => closeOverlay(expertModal);
    expertModal.classList.add('open');
  }

  function fillConnectorModal(html) {
    const modal = $('#t11ConnectorModal .t11-modal');
    modal.innerHTML = '<button class="t11-modal-close" aria-label="关闭">' + ICON.close + '</button>' + html;
    $('.t11-modal-close', modal).onclick = () => closeOverlay(connectorModal);
    connectorModal.classList.add('open');
  }

  function connectorIcon(id) { const alias = { 'tencent-docs':'txdoc','qq-mail':'qqmail','tencent-cloud':'cloudbase' }; return CONN_ICONS[alias[id] || id] || CONN_ICONS[id] || ''; }
  function connectorLabel(status) {
    return ({ unconfigured: '未配置', pending_auth: '待授权', connecting: '连接中', connected: '已连接', disabled: '已停用', unavailable: '不可用', error: '错误', not_installed: '未安装', not_logged_in: '未登录', blocked: '受限', pending_integration: '待接入', unknown: '未知' })[status] || status;
  }

  function showPage(page) {
    $$('.t11-page').forEach((item) => item.classList.toggle('on', item === page));
    const home = $('#home'); if (home) home.style.display = 'none';
    $('#placeholder')?.classList.remove('on');
    $('#projectsPage')?.classList.remove('on');
    $('#pluginsPage')?.classList.remove('on');
    $('#knowledgePage')?.classList.remove('on');
    $('#artifactsPage')?.classList.remove('on');
    $('#chat')?.classList.remove('on');
    $('#dock')?.classList.remove('on');
    if (window.state) window.state.view = page === pluginPage ? 't11plugins' : 't11eco';
  }
  function openEco(tab) {
    closeOverlay(expertModal); closeOverlay(connectorModal);
    state.searches[state.tab] = ecoSearch.value;
    state.tab = tab || state.tab;
    ecoSearch.value = state.searches[state.tab] || '';
    renderEcoBody();
    showPage(ecoPage);
    if (typeof window.setActiveNav === 'function') window.setActiveNav('plugins');
    $('#scroll').scrollTop = 0;
    if (window.innerWidth <= 760) $('#sidebar')?.classList.add('hidden');
  }
  function openPluginPage() {
    closeOverlay(expertModal); closeOverlay(connectorModal);
    state.pluginAll = false;
    renderPluginBody();
    showPage(pluginPage);
    if (typeof window.setActiveNav === 'function') window.setActiveNav('plugins');
    $('#scroll').scrollTop = 0;
  }
  window.__t11OpenEco = openEco;
  window.__t11OpenPlugins = openPluginPage;
  window.openPlugins = function (tab) { openEco(tab === 'skill' || tab === 'connector' || tab === 'expert' ? tab : 'expert'); };
  const priorOnNav = window.onNav;
  window.onNav = function (nav) {
    if (nav && nav.id === 'plugins') { openPluginPage(); return; }
    $$('.t11-page').forEach((item) => item.classList.remove('on'));
    return priorOnNav ? priorOnNav.apply(this, arguments) : undefined;
  };
  const priorShowView = window.showView;
  if (typeof priorShowView === 'function') {
    window.showView = function (view) {
      if (view !== 't11eco' && view !== 't11plugins') $$('.t11-page').forEach((item) => item.classList.remove('on'));
      return priorShowView.apply(this, arguments);
    };
  }

  function cacheTime(ms) {
    try { return new Date(ms).toLocaleString('zh-CN', { hour12: false }); } catch (_) { return String(ms); }
  }
  // 任务23：先用 list_cache 的本地缓存渲染首屏，再后台刷新真实目录；缓存为空正常走原路径。
  async function renderCachedLists() {
    try {
      const names = ['experts', 'skills', 'connectors'];
      const hits = await Promise.all(names.map((name) => invoke('list_cache_get', { name }).catch(() => ({ hit: false }))));
      const by = {};
      names.forEach((name, index) => { if (hits[index] && hits[index].hit) by[name] = hits[index]; });
      if (!Object.keys(by).length) { state.cacheInfo = null; return false; }
      if (by.experts) {
        state.app = state.app || {};
        state.app.experts = by.experts.items || [];
        state.app.teams = state.app.teams || [];
        state.app.ecosystem = state.app.ecosystem || { selection: { expert_id: state.selection.expertId, skill_ids: state.selection.skillIds, connector_ids: state.selection.connectorIds } };
      }
      if (by.skills) {
        state.skillView = state.skillView || {
          skills: by.skills.items || [], installed: [],
          policy: { disabled_global: [], disabled_agents: {}, selected_agents: {} },
          selection: state.selection, agents: [], injection: '', library_path: ''
        };
      }
      if (by.connectors && by.connectors.items && typeof by.connectors.items === 'object' && !Array.isArray(by.connectors.items) && Array.isArray(by.connectors.items.cards)) {
        state.directory = by.connectors.items;
      }
      const newest = Object.values(by).map((hit) => hit.meta.cached_at_ms || 0).sort((a, b) => b - a)[0];
      state.cacheInfo = { names: Object.keys(by), cached_at_ms: newest };
      renderEcoBody();
      const badge = $('#t11ListCacheBadge', ecoPage);
      if (badge) {
        badge.dataset.source = 'cache';
        badge.dataset.cachedAt = String(newest);
        badge.textContent = '本地缓存已先渲染（缓存时间 ' + cacheTime(newest) + '，' + Object.keys(by).join('/') + '）；正在后台刷新真实目录…';
      }
      return true;
    } catch (_) { state.cacheInfo = null; return false; }
  }
  window.__t11RenderFromCache = () => renderCachedLists();
  async function loadApp() {
    const fromCache = await renderCachedLists();
    state.app = await invoke('app_state');
    state.selection.expertId = state.app.ecosystem.selection.expert_id || 'general';
    state.selection.skillIds = Array.from(state.app.ecosystem.selection.skill_ids || []);
    state.selection.connectorIds = Array.from(state.app.ecosystem.selection.connector_ids || []);
    window.__yanbanSelection = state.selection;
    state.directory = await invoke('connector_directory');
    await Promise.all([loadSkills(), loadPlugins()]);
    renderComposerTools();
    renderEcoBody();
    renderPluginBody();
    const badge = $('#t11ListCacheBadge', ecoPage);
    if (badge) {
      badge.dataset.source = 'network';
      badge.dataset.refreshedAt = String(Date.now());
      badge.textContent = (fromCache ? '缓存首屏已更新为真实目录' : '真实目录已加载') + ' · ' + new Date().toLocaleTimeString('zh-CN', { hour12: false });
    }
    // 缓存为空时后台预热，下一次打开可走缓存。
    invoke('list_cache_warm').then((meta) => { window.__t21 && (window.__t21.listCache = meta); }).catch(() => {});
  }

  async function loadSkills() {
    try { state.skillView = await invoke('skill_library'); } catch (_) { state.skillView = null; }
  }
  async function loadPlugins() {
    try { state.pluginView = await invoke('plugin_view'); } catch (_) { state.pluginView = null; }
  }

  function expertMatches(expert, query) {
    if (!query) return true;
    return [expert.name, expert.description, expert.original_name, expert.department_name, (expert.tags || []).join(' ')].join(' ').toLowerCase().includes(query);
  }
  function currentExperts() {
    const list = (state.app && state.app.experts) || [];
    return list.slice().sort((a, b) => {
      if (state.expertSort === 'hot') return (b.usage_count || 0) - (a.usage_count || 0) || (b.last_used_at_ms || 0) - (a.last_used_at_ms || 0);
      if (state.expertSort === 'latest') return String(a.original_name || '').localeCompare(String(b.original_name || ''));
      return String(a.department_name || '').localeCompare(String(b.department_name || ''), 'zh-Hans-CN') || String(a.name).localeCompare(String(b.name), 'zh-Hans-CN');
    });
  }
  function expertCategories() {
    const list = (state.app && state.app.experts) || [];
    const map = new Map();
    for (const expert of list) {
      if (state.expertView === 'teams') continue;
      map.set(expert.department_name || '其他', (map.get(expert.department_name || '其他') || 0) + 1);
    }
    return [['', '全部'], ...Array.from(map.entries()).map(([name, count]) => [name, name + ' ' + count])];
  }

  function renderTabs() {
    ecoPage.querySelectorAll('[data-t11-tab]').forEach((button) => {
      const active = button.dataset.t11Tab === state.tab;
      button.classList.toggle('active', active);
      button.setAttribute('aria-selected', String(active));
    });
    ecoSearch.placeholder = state.tab === 'expert' ? (state.expertView === 'teams' ? '搜索专家团' : '搜索专家') : state.tab === 'skill' ? '搜索技能' : '搜索连接器';
    $('#t11OpenPluginPage', ecoPage).style.display = state.tab === 'expert' ? '' : 'none';
  }

  function renderEcoBody() {
    renderTabs();
    const body = $('#t11EcoBody', ecoPage);
    const query = ecoSearch.value.trim().toLowerCase();
    if (state.tab === 'expert') { body.innerHTML = expertHtml(query); bindExpertEvents(body); }
    else if (state.tab === 'skill') { body.innerHTML = skillHtml(query); bindSkillEvents(body); }
    else { body.innerHTML = connectorHtml(query); bindConnectorEvents(body); }
  }

  function expertHtml(query) {
    const experts = (state.app && state.app.experts) || [];
    const teams = (state.app && state.app.teams) || [];
    const cats = expertCategories();
    if (state.expertView === 'teams') {
      const list = teams.filter((team) => !query || [team.name, team.description, team.members.map((m) => m.expert_id).join(' ')].join(' ').toLowerCase().includes(query));
      return `<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:16px;flex-wrap:wrap">
        <div class="t11-viewswitch" role="tablist"><button data-t11-expert-view="experts" role="tab" aria-selected="false">专家</button><button class="active" data-t11-expert-view="teams" role="tab" aria-selected="true">专家团</button></div>
        <div class="t11-muted">专家团 ${teams.length} 个 · 真实数据</div></div>
        <div class="t11-pills">${cats.map(([id, label]) => `<button class="t11-pill${state.expertCategory === id ? ' active' : ''}" data-t11-expert-cat="${esc(id)}">${esc(label)}</button>`).join('')}</div>
        <div class="t11-grid2">${list.length ? list.map((team) => teamRow(team)).join('') : '<div class="t11-empty">没有找到匹配的专家团</div>'}</div>`;
    }
    const list = currentExperts().filter((expert) => (!state.expertCategory || expert.department_name === state.expertCategory) && expertMatches(expert, query));
    return `<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:16px;flex-wrap:wrap">
      <div class="t11-viewswitch" role="tablist"><button class="active" data-t11-expert-view="experts" role="tab" aria-selected="true">专家</button><button data-t11-expert-view="teams" role="tab" aria-selected="false">专家团</button></div>
      <div class="t11-seg" role="tablist" aria-label="排序"><button class="${state.expertSort === 'comprehensive' ? 'active' : ''}" data-t11-expert-sort="comprehensive" role="tab" aria-selected="${state.expertSort === 'comprehensive'}">综合</button><button class="${state.expertSort === 'hot' ? 'active' : ''}" data-t11-expert-sort="hot" role="tab" aria-selected="${state.expertSort === 'hot'}">最热</button><button class="${state.expertSort === 'latest' ? 'active' : ''}" data-t11-expert-sort="latest" role="tab" aria-selected="${state.expertSort === 'latest'}">最新</button></div>
    </div>
    <div class="t11-pills">${cats.map(([id, label]) => `<button class="t11-pill${state.expertCategory === id ? ' active' : ''}" data-t11-expert-cat="${esc(id)}">${esc(label)}</button>`).join('')}</div>
    <div class="t11-muted" style="margin-top:10px">共 ${experts.length} 位专家 · 当前显示 ${list.length} 位 · 已下载缓存 ${experts.filter((e) => e.downloaded).length} 位 · 使用量只有本地召唤记录或市场真实数据，没有来源时不编造。</div>
    <div class="t11-expert-grid">${list.length ? list.map((expert) => expertCard(expert)).join('') : '<div class="t11-empty">没有找到匹配的专家</div>'}</div>`;
  }
  function expertCard(expert) {
    const usage = expert.usage_count ? (expert.usage_count + ' 次本地召唤') : '使用量来源未提供';
    return `<article class="t11-expert-card" data-t11-expert="${esc(expert.id)}">
      <button class="t11-summon btn btn-primary btn-sm" data-t11-summon="${esc(expert.id)}">召唤</button>
      <div class="t11-expert-avatar">${esc(expert.emoji || '🧭')}</div>
      <div class="t11-expert-name">${esc(expert.name)}</div>
      <div class="t11-expert-en">${esc(expert.original_name || '')}</div>
      <div class="t11-expert-desc">${esc(expert.description)}</div>
      <div class="t11-expert-tags">${(expert.tags || []).slice(0, 3).map((tag) => `<span>${esc(tag)}</span>`).join('')}</div>
      <div class="t11-expert-usage"><span>${esc(usage)}</span>${expert.downloaded ? '<span class="t11-cache-badge">已缓存</span>' : ''}</div>
    </article>`;
  }
  function teamRow(team) {
    return `<article class="t11-skill-row" data-t11-team="${esc(team.id)}" tabindex="0">
      <span class="t11-skill-icon">${ICON.robot}</span>
      <div class="t11-skill-main"><div class="t11-skill-name">${esc(team.name)}</div><div class="t11-skill-desc">${esc(team.description)}</div><div class="t11-skill-meta">${team.members.length} 位成员 · 团长 ${esc((state.app.experts.find((e) => e.id === team.leader.expert_id) || {}).name || team.leader.expert_id)}</div></div>
      <div class="t11-row-actions"><button class="t11-btn btn btn-secondary" data-t11-team-detail="${esc(team.id)}">详情</button></div>
    </article>`;
  }

  function bindExpertEvents(root) {
    root.querySelectorAll('[data-t11-expert-view]').forEach((button) => { button.onclick = () => { state.expertView = button.dataset.t11ExpertView; state.expertCategory = ''; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-expert-sort]').forEach((button) => { button.onclick = () => { state.expertSort = button.dataset.t11ExpertSort; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-expert-cat]').forEach((button) => { button.onclick = () => { state.expertCategory = button.dataset.t11ExpertCat; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-expert]').forEach((card) => {
      card.onclick = () => showExpertDetail(card.dataset.t11Expert);
    });
    root.querySelectorAll('[data-t11-summon]').forEach((button) => {
      button.onclick = (event) => { event.stopPropagation(); summonExpert(button.dataset.t11Summon); };
    });
    root.querySelectorAll('[data-t11-team-detail]').forEach((button) => { button.onclick = (event) => { event.stopPropagation(); showTeamDetail(button.dataset.t11TeamDetail); }; });
  }

  async function showExpertDetail(id) {
    let expert = state.app.experts.find((item) => item.id === id);
    if (!expert) return;
    try {
      const detail = await invoke('expert_detail', { expertId: id });
      expert = Object.assign({}, expert, detail);
    } catch (error) { toast(String(error)); }
    const usage = expert.usage_count ? (expert.usage_count + ' 次本地召唤') : '使用量来源未提供';
    const examples = (expert.example_questions || []).map((question) => `<li>${esc(question)}</li>`).join('');
    fillModal('专家详情', `
      <div class="t11-modal-head">
        <span class="t11-expert-avatar">${esc(expert.emoji || '🧭')}</span>
        <div style="flex:1;min-width:0">
          <h2>${esc(expert.name)}</h2>
          <div class="t11-modal-meta">${esc(expert.original_name || '')}${expert.original_name ? ' · ' : ''}${esc(expert.department_name || '')} · v${esc(expert.version)} · ${esc(usage)}</div>
          <div class="t11-modal-meta">${expert.source_package ? '来源已认证 · ' + esc(expert.source_package) : expert.builtin ? '研伴内置' : '自定义来源'}${expert.downloaded ? ' · 已下载缓存' : ''}</div>
        </div>
        <button class="t11-btn primary btn btn-primary" id="t11ModalSummon">召唤</button>
      </div>
      <p class="t11-modal-desc">${esc(expert.description)}</p>
      <div class="t11-tagrow">${(expert.tags || []).map((tag) => `<span>${esc(tag)}</span>`).join('')}</div>
      <div class="t11-cap"><h3>专家帮你做</h3><ul>${examples || '<li>请直接输入你的任务，专家会按角色提示给出可核对的结果。</li>'}</ul></div>
      <div class="t11-cap"><h3>完整系统提示</h3><pre style="white-space:pre-wrap;max-height:220px;overflow:auto;font-size:12.5px;line-height:1.7">${esc(expert.system_prompt || '')}</pre></div>
      <div class="t11-modal-actions">
        ${expert.downloaded ? '<button class="t11-btn btn btn-secondary" id="t11DeleteCache">删除本地缓存</button>' : ''}
        <button class="t11-btn btn btn-secondary" id="t11ModalClose">关闭</button>
      </div>`);
    $('#t11ModalClose').onclick = () => closeOverlay(expertModal);
    $('#t11ModalSummon').onclick = () => summonExpert(id, expert.example_questions?.[0]);
    const del = $('#t11DeleteCache');
    if (del) del.onclick = async () => {
      try { await invoke('delete_expert_cache', { expertId: id }); await loadApp(); toast('已删除本地缓存'); closeOverlay(expertModal); }
      catch (error) { toast(String(error)); }
    };
  }

  async function showTeamDetail(id) {
    const team = (state.app.teams || []).find((item) => item.id === id);
    if (!team) return;
    const members = team.members.map((member, index) => {
      const expert = state.app.experts.find((item) => item.id === member.expert_id);
      return `<div class="t11-skill-row"><span class="t11-skill-icon">${esc(expert?.emoji || '🧭')}</span><div class="t11-skill-main"><div class="t11-skill-name">${esc(expert?.name || member.expert_id)} ${index === 0 ? '<span class="t11-cache-badge">团长</span>' : ''}</div><div class="t11-skill-desc">${esc(member.assignment || '')}</div></div></div>`;
    }).join('');
    fillModal('专家团', `<div class="t11-modal-head"><span class="t11-expert-avatar">${ICON.robot}</span><div><h2>${esc(team.name)}</h2><div class="t11-modal-meta">${esc(team.description)}</div></div></div><div class="t11-cap"><h3>成员与分工</h3>${members}</div><div class="t11-modal-actions"><button class="t11-btn btn btn-secondary" id="t11ModalClose">关闭</button></div>`);
    $('#t11ModalClose').onclick = () => closeOverlay(expertModal);
  }

  window.__t11SelectExpert = async function (id) {
    try {
      const result = await invoke('summon_expert', { expertId: id });
      state.app.ecosystem = result.ecosystem;
      state.selection.expertId = result.ecosystem.selection.expert_id;
      state.selection.skillIds = Array.from(result.ecosystem.selection.skill_ids || []);
      state.selection.connectorIds = Array.from(result.ecosystem.selection.connector_ids || []);
      window.__yanbanSelection = state.selection;
      renderComposerTools();
      const expert = (state.app.experts || []).find((e) => e.id === id);
      toast('已切换专家：' + (expert ? expert.name : id));
    } catch (error) { toast('切换专家失败：' + String(error)); }
  };
  async function summonExpert(id, question) {
    if (state.busy) return;
    state.busy = true;
    summonOverlay.classList.add('open');
    const text = $('#t11SummonText');
    text.textContent = '正在准备专家提示词，未缓存的专家会真实在线下载…';
    try {
      const result = await Promise.all([invoke('summon_expert', { expertId: id }), sleep(2500)]).then((values) => values[0]);
      state.app.ecosystem = result.ecosystem;
      state.selection.expertId = result.ecosystem.selection.expert_id;
      state.selection.skillIds = Array.from(result.ecosystem.selection.skill_ids || []);
      state.selection.connectorIds = Array.from(result.ecosystem.selection.connector_ids || []);
      window.__yanbanSelection = state.selection;
      renderComposerTools();
      if (typeof window.applySnapshot === 'function') window.applySnapshot(result.snapshot);
      if (typeof window.showView === 'function') window.showView('home');
      if (typeof window.setActiveNav === 'function') window.setActiveNav('new');
      const prefill = question || result.example_question || '';
      const composer = document.querySelector('#homeComposerWrap textarea') || document.querySelector('#dockComposerWrap textarea');
      if (composer && prefill) { composer.value = prefill; composer.dispatchEvent(new Event('input', { bubbles: true })); }
      closeOverlay(expertModal);
      await loadApp();
      toast('已召唤专家' + (result.downloaded ? '（已在线下载并缓存）' : ''));
    } catch (error) {
      toast('召唤失败：' + String(error));
    } finally {
      summonOverlay.classList.remove('open');
      state.busy = false;
    }
  }

  function skillCatalog() {
    const view = state.skillView;
    const builtin = (view && view.skills) || [];
    const installed = (view && view.installed) || [];
    const installedIds = new Set(installed.map((item) => item.skill.id));
    const all = builtin.map((skill) => ({ skill, installed: installedIds.has(skill.id), source: 'library' }));
    for (const item of installed) {
      if (!all.some((row) => row.skill.id === item.skill.id)) all.push({ skill: item.skill, installed: true, source: 'library', item });
    }
    return all;
  }
  function skillHtml(query) {
    const view = state.skillView;
    if (!view) return '<div class="t11-empty">技能库读取失败，请重试</div>';
    const rows = skillCatalog().filter(({ skill }) => {
      const categoryOk = !state.skillCategory || skill.category === state.skillCategory;
      const queryOk = !query || [skill.name, skill.original_name, skill.description, skill.trigger, skill.id].join(' ').toLowerCase().includes(query);
      return categoryOk && queryOk;
    });
    const sort = state.skillSort;
    rows.sort((a, b) => {
      if (sort === 'latest') return String(b.skill.version).localeCompare(String(a.skill.version));
      if (sort === 'installs' || sort === 'usage') return (b.installs || 0) - (a.installs || 0) || a.skill.name.localeCompare(b.skill.name, 'zh-Hans-CN');
      return a.skill.category.localeCompare(b.skill.category, 'zh-Hans-CN') || a.skill.name.localeCompare(b.skill.name, 'zh-Hans-CN');
    });
    const categories = [['', '全部'], ...Array.from(new Set(skillCatalog().map(({ skill }) => skill.category))).map((name) => [name, name])];
    const featured = rows.slice(state.featuredOffset % Math.max(1, rows.length), (state.featuredOffset % Math.max(1, rows.length)) + 4);
    const installedRows = rows.filter((row) => row.installed);
    const toggle = (id, label, active) => `<button class="t11-pill${active ? ' active' : ''}" data-t11-skill-mode="${id}" role="tab" aria-selected="${active}">${label}</button>`;
    const header = `<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:16px;flex-wrap:wrap">
      <div class="t11-muted">技能 ${view.skills.length} 项 · 已安装 ${view.installed.length} 项 · 当前显示 ${rows.length} 项（内置与已安装清单来自 Rust 技能库）</div>
      <div class="t11-seg" role="tablist">${['recommended:推荐', 'suites:套件', 'market:技能市场'].map((pair) => { const [id, label] = pair.split(':'); return toggle(id, label, state.skillMode === id); }).join('')}</div>
    </div>
    <div class="t11-pills">${categories.map(([id, label]) => `<button class="t11-pill${state.skillCategory === id ? ' active' : ''}" data-t11-skill-cat="${esc(id)}">${esc(label)}</button>`).join('')}</div>`;
    if (state.skillMode === 'market') {
      return header + marketSkillHtml();
    }
    if (state.skillMode === 'suites') {
      const suites = [
        { name: 'Superpowers 工作流套件', description: 'brainstorming → writing-plans → TDD → subagent 执行 → 审查 → 验证', ids: view.skills.filter((s) => s.id.startsWith('superpowers-')).map((s) => s.id) },
        { name: 'Ponytail 克制套件', description: '先复用/标准库/原生，最小实现，review/audit 命令', ids: view.skills.filter((s) => s.id.startsWith('ponytail')).map((s) => s.id) },
        { name: 'ECC 内置规则', description: '安全审查、持续学习 instinct、研究优先已内置常驻自动生效，不用召唤；开关在设置 → 智能体', ids: view.skills.filter((s) => s.id.startsWith('ecc-')).map((s) => s.id) },
        { name: '科研制图套件', description: '水文地球化学 PHREEQC、Origin、ArcGIS Pro、CAD', ids: view.skills.filter((s) => ['phreeqc', 'origin-scientific-plot', 'arcgis-pro', 'cad-drafting'].includes(s.id)).map((s) => s.id) }
      ];
      return header + `<div class="t11-grid2">${suites.map((suite) => {
        const enabled = suite.ids.filter((id) => !(view.policy.disabled_global || []).includes(id)).length;
        return `<article class="t11-skill-row"><span class="t11-skill-icon">${ICON.wand}</span><div class="t11-skill-main"><div class="t11-skill-name">${esc(suite.name)}</div><div class="t11-skill-desc">${esc(suite.description)}</div><div class="t11-skill-meta">${suite.ids.length} 个技能 · 已启用 ${enabled} 个 · 内置套件</div></div><div class="t11-row-actions"><button class="t11-btn btn btn-secondary" data-t11-suite="${esc(suite.name)}">查看</button></div></article>`;
      }).join('')}</div>`;
    }
    const marketBtn = `<div style="margin-top:16px;display:flex;gap:8px;align-items:center;flex-wrap:wrap"><button class="t11-btn primary btn btn-primary" id="t11MarketOpen">在 skills.sh 搜索「${esc(query || '常用技能')}」</button><span class="t11-muted">搜索结果来自 skills.sh 真实市场，显示安装量</span></div>`;
    return header + `<div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:20px;flex-wrap:wrap"><h2 style="font-size:16px;margin:0">精选技能</h2><button class="t11-btn btn btn-secondary" id="t11FeatureNext">${ICON.refresh} 换一批</button></div>
      <div class="t11-grid2">${featured.length ? featured.map((row) => skillRow(row)).join('') : '<div class="t11-empty">没有匹配的技能</div>'}</div>
      <div style="display:flex;align-items:center;justify-content:space-between;gap:12px;margin-top:26px;flex-wrap:wrap"><h2 style="font-size:16px;margin:0">已安装与推荐</h2><div class="t11-pills">${[['comprehensive', '综合'], ['usage', '使用量'], ['installs', '安装量'], ['latest', '最新']].map(([id, label]) => `<button class="t11-pill${state.skillSort === id ? ' active' : ''}" data-t11-skill-sort="${id}">${label}</button>`).join('')}</div></div>
      ${marketBtn}
      <div class="t11-grid2">${rows.length ? rows.map((row) => skillRow(row)).join('') : '<div class="t11-empty">没有匹配的技能</div>'}</div>`;
  }

  function skillRow(row) {
    const skill = row.skill;
    const view = state.skillView;
    const enabled = !(view.policy.disabled_global || []).includes(skill.id);
    const original = skill.original_name ? `<span class="t11-skill-en">${esc(skill.original_name)}</span>` : '';
    const marketInstall = row.installs != null ? `<span>安装量 ${row.installs.toLocaleString()}</span>` : '<span>使用量/安装量：来源未提供</span>';
    const buttons = [];
    if (row.installed) {
      buttons.push(`<button class="t11-btn ${enabled ? '' : ''}" data-t11-skill-toggle="${esc(skill.id)}" data-t11-skill-enabled="${enabled}">${enabled ? '已启用' : '已停用'}</button>`);
      buttons.push(`<button class="t11-btn danger btn btn-danger-soft" data-t11-skill-uninstall="${esc(skill.id)}">卸载</button>`);
    } else {
      buttons.push(`<button class="t11-btn btn btn-secondary" data-t11-skill-detail="${esc(skill.id)}">详情</button>`);
    }
    return `<article class="t11-skill-row" data-t11-skill="${esc(skill.id)}">
      <span class="t11-skill-icon">${ICON.wand}</span>
      <div class="t11-skill-main"><div class="t11-skill-name">${esc(skill.name)} ${original}</div><div class="t11-skill-desc">${esc(skill.description)}</div><div class="t11-skill-meta">${esc(skill.category)} · v${esc(skill.version)} · ${marketInstall}${skill.license ? ' · ' + esc(skill.license) : ''}</div></div>
      <div class="t11-row-actions"><button class="t11-btn btn btn-secondary" data-t11-skill-select="${esc(skill.id)}">${state.selection.skillIds.includes(skill.id) ? '已选' : '选择'}</button>${buttons.join('')}</div>
    </article>`;
  }

  function marketSkillHtml() {
    const query = state.marketQuery || ecoSearch.value.trim() || '';
    const rows = (state.market && state.market.items) || [];
    return `<div style="display:flex;gap:8px;align-items:center;margin-top:18px;flex-wrap:wrap"><input id="t11MarketSearch" class="t11-search" style="height:34px;padding:0 12px" type="search" value="${esc(query)}" placeholder="搜索 skills.sh 市场：pdf、excel、research…" autocomplete="off"><button class="t11-btn primary btn btn-primary" id="t11MarketGo">搜索市场</button></div>
      <div class="t11-muted" id="t11MarketNotice" style="margin-top:10px">${esc(state.marketMessage || '从 skills.sh 真实搜索并下载安装；安装前 AgentShield 扫描。')}</div>
      <div class="t11-muted" id="t11MarketCache" data-source="${esc((state.market && state.market.source) || '')}" style="margin-top:4px">${state.market ? esc((state.market.source === 'cache' ? '本次结果来自本地索引缓存' : state.market.source === 'cache_stale' ? '网络不可达，使用过期缓存' : '本次结果来自联网刷新') + (state.market.cached_at_ms ? ' · 缓存时间 ' + new Date(state.market.cached_at_ms).toLocaleString('zh-CN', { hour12: false }) : '') + (state.market.cache_note ? ' · ' + state.market.cache_note : '')) : ''}</div>
      <div class="t11-grid2" style="margin-top:12px">${rows.length ? rows.map((item) => `<article class="t11-skill-row"><span class="t11-skill-icon">${ICON.doc}</span><div class="t11-skill-main"><div class="t11-skill-name">${esc(item.name)}<span class="t11-skill-en">${esc(item.source)}</span></div><div class="t11-skill-desc">来源 ${esc(item.source)} · 技能 ID ${esc(item.skillId)}</div><div class="t11-skill-meta">安装量 ${Number(item.installs || 0).toLocaleString()}（skills.sh 真实数据）</div></div><div class="t11-row-actions"><button class="t11-btn primary btn btn-primary" data-t11-market-install="${esc(item.id)}">安装</button></div></article>`).join('') : '<div class="t11-empty">输入关键词并搜索 skills.sh 市场</div>'}</div>`;
  }

  function bindSkillEvents(root) {
    root.querySelectorAll('[data-t11-skill-mode]').forEach((button) => { button.onclick = () => { state.skillMode = button.dataset.t11SkillMode; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-skill-cat]').forEach((button) => { button.onclick = () => { state.skillCategory = button.dataset.t11SkillCat; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-skill-sort]').forEach((button) => { button.onclick = () => { state.skillSort = button.dataset.t11SkillSort; renderEcoBody(); }; });
    root.querySelectorAll('[data-t11-skill-select]').forEach((button) => {
      button.onclick = async () => {
        const id = button.dataset.t11SkillSelect;
        const set = new Set(state.selection.skillIds);
        set.has(id) ? set.delete(id) : set.add(id);
        state.selection.skillIds = Array.from(set);
        await persistSelection();
        renderEcoBody(); renderComposerTools();
      };
    });
    root.querySelectorAll('[data-t11-skill-toggle]').forEach((button) => {
      button.onclick = async () => {
        const id = button.dataset.t11SkillToggle;
        try { await invoke('set_skill_enabled', { skillId: id, agent: null, enabled: button.dataset.t11SkillEnabled !== 'true' }); await loadSkills(); renderEcoBody(); }
        catch (error) { toast(String(error)); }
      };
    });
    root.querySelectorAll('[data-t11-skill-uninstall]').forEach((button) => {
      button.onclick = async () => {
        try { await invoke('uninstall_skill', { skillId: button.dataset.t11SkillUninstall, force: button.dataset.t11ForceUninstall === '1' }); await loadSkills(); await loadApp(); renderEcoBody(); toast('已卸载技能'); }
        catch (error) {
          if (String(error).includes('本地副本已被修改')) { button.dataset.t11ForceUninstall = '1'; button.textContent = '强制卸载（含本地修改）'; toast(String(error)); }
          else toast(String(error));
        }
      };
    });
    root.querySelectorAll('[data-t11-skill-detail]').forEach((button) => {
      button.onclick = () => showSkillDetail(button.dataset.t11SkillDetail);
    });
    const feature = $('#t11FeatureNext', root);
    if (feature) feature.onclick = () => { state.featuredOffset += 4; renderEcoBody(); };
    const openMarket = $('#t11MarketOpen', root);
    if (openMarket) openMarket.onclick = () => { state.skillMode = 'market'; state.marketQuery = ecoSearch.value.trim(); renderEcoBody(); setTimeout(() => $('#t11MarketSearch')?.focus(), 50); };
    const go = $('#t11MarketGo', root);
    if (go) go.onclick = runMarketSearch;
    const input = $('#t11MarketSearch', root);
    if (input) input.onkeydown = (event) => { if (event.key === 'Enter') { state.marketQuery = input.value.trim(); runMarketSearch(); } };
    root.querySelectorAll('[data-t11-market-install]').forEach((button) => {
      button.onclick = async () => {
        button.disabled = true; button.textContent = '安装中…';
        try {
          const report = await invoke('skill_market_install', { marketId: button.dataset.t11MarketInstall });
          state.marketMessage = '市场安装：' + (report.message || ((report.installed ? '成功' : '失败')));
          await loadSkills(); await loadApp(); renderEcoBody();
          toast('安装 ' + report.installed + ' · 拒绝 ' + report.rejected + ' · ' + report.message);
        } catch (error) { state.marketMessage = '安装失败：' + String(error); toast(state.marketMessage); renderEcoBody(); }
      };
    });
    root.querySelectorAll('[data-t11-suite]').forEach((button) => { button.onclick = () => toast('套件成员为真实内置技能；可在下方逐个启停'); });
  }

  async function runMarketSearch() {
    const input = $('#t11MarketSearch');
    const query = (input ? input.value : state.marketQuery || '').trim();
    if (!query) { toast('请输入市场搜索关键词'); return; }
    state.marketQuery = query;
    state.marketMessage = '正在搜索 skills.sh 市场…';
    renderEcoBody();
    try {
      state.market = await invoke('skill_market_search', { query, limit: 30 });
      state.marketMessage = (state.market.source === 'cache' ? '已命中本地索引缓存（TTL 内未再请求网络）：' : state.market.source === 'cache_stale' ? '网络不可达，已用过期缓存：' : 'skills.sh 联网搜索完成：') + state.market.items.length + ' 条结果';
    } catch (error) {
      state.market = null;
      state.marketMessage = 'skills.sh 搜索失败：' + String(error);
    }
    renderEcoBody();
  }

  async function showSkillDetail(id) {
    const row = skillCatalog().find((item) => item.skill.id === id);
    if (!row) return;
    const skill = row.skill;
    fillModal('技能详情', `<div class="t11-modal-head"><span class="t11-expert-avatar">${ICON.wand}</span><div><h2>${esc(skill.name)}</h2><div class="t11-modal-meta">${esc(skill.original_name || '')} · v${esc(skill.version)} · ${esc(skill.category)}</div></div></div><p class="t11-modal-desc">${esc(skill.description)}\n\n触发：${esc(skill.trigger)}</p><div class="t11-cap"><h3>完整正文指令</h3><pre style="white-space:pre-wrap;max-height:300px;overflow:auto;font-size:12.5px;line-height:1.7">${esc(skill.instructions)}</pre></div><div class="t11-cap"><h3>许可证与来源</h3><ul><li>${esc(skill.license || '研伴内置技能')}</li></ul></div><div class="t11-modal-actions"><button class="t11-btn btn btn-secondary" id="t11ModalClose">关闭</button></div>`);
    $('#t11ModalClose').onclick = () => closeOverlay(expertModal);
  }

  function connectorHtml(query) {
    const cards = visibleConnectorCards(state.directory && state.directory.cards);
    const connRank = (card) => card.status === 'connected' ? 0
      : (['pending_auth', 'blocked', 'error', 'not_logged_in'].includes(card.status) ? 1 : 2);
    const rows = cards.filter((card) => !query || [card.name, card.description, card.id].join(' ').toLowerCase().includes(query))
      .slice().sort((a, b) => connRank(a) - connRank(b));
    return `<div class="t11-muted" style="margin-top:12px">连接器 ${cards.length} 项 · 已连接 ${cards.filter((card) => card.status === 'connected').length} 项 · 状态来自真实探测；Firecrawl 未配置密钥时会如实标注。</div>
      <div class="t11-conn-grid">${rows.length ? rows.map((card) => connectorRow(card)).join('') : '<div class="t11-empty">没有找到匹配的连接器</div>'}</div>`;
  }
  function connectorRow(card) {
    const status = card.status;
    const connected = status === 'connected';
    const configured = Boolean(card.config);
    let side;
    if (connected || status === 'disabled' || status === 'pending_auth' || status === 'blocked' || status === 'error' || status === 'not_logged_in') {
      side = `<span class="t11-conn-state ${connected ? 'on' : ''}"><span class="t11-conn-dot ${connected ? 'on' : ''}"></span>${esc(connected ? '已连接' : connectorLabel(status))}</span><button class="t11-switch ${connected ? 'on' : ''}" data-t11-conn-switch="${esc(card.id)}" role="switch" aria-checked="${connected}" aria-label="启停 ${esc(card.name)}"></button>`;
    } else if (status === 'unavailable' || status === 'pending_integration') {
      side = `<span class="t11-conn-state">${esc(status === 'pending_integration' ? '待接入' : '不可用')}</span>`;
    } else {
      side = `<button class="t11-add-plus" data-t11-conn-add="${esc(card.id)}" title="连接「${esc(card.name)}」" aria-label="连接「${esc(card.name)}」">${ICON.plus}</button>`;
    }
    return `<article class="t11-conn-item" data-t11-connector="${esc(card.id)}" tabindex="0">
      <span class="t11-conn-icon">${connectorIcon(card.id)}</span>
      <div class="t11-conn-main"><div class="t11-conn-name">${esc(card.name)}</div><div class="t11-conn-desc">${esc(card.description)}</div><div class="t11-conn-desc" style="color:var(--ph);font-size:11.5px">${esc(card.message || card.api_status || '')}</div></div>
      <div class="t11-conn-side">${side}</div>
    </article>`;
  }
  function bindConnectorEvents(root) {
    root.querySelectorAll('[data-t11-conn-add]').forEach((button) => { button.onclick = (event) => { event.stopPropagation(); showConnectorDetail(button.dataset.t11ConnAdd); }; });
    root.querySelectorAll('[data-t11-connector]').forEach((row) => { row.onclick = () => showConnectorDetail(row.dataset.t11Connector); });
    root.querySelectorAll('[data-t11-conn-switch]').forEach((button) => {
      button.onclick = async (event) => {
        event.stopPropagation();
        const id = button.dataset.t11ConnSwitch;
        const card = (state.directory.cards || []).find((item) => item.id === id);
        const name = card ? card.name : id;
        const turnOn = !button.classList.contains('on');
        const apply = (on) => { button.classList.toggle('on', on); button.setAttribute('aria-checked', String(on)); };
        apply(turnOn);
        button.disabled = true;
        toast(turnOn ? '正在启用「' + name + '」…' : '已停用「' + name + '」');
        try {
          await invoke('set_connector_policy', { scope: 'global', key: '', connectorId: id, tool: null, enabled: turnOn });
          if (turnOn && card && card.status !== 'connected') {
            try {
              const message = await invoke('connect_connector', { connectorId: id });
              state.directory = await invoke('connector_directory');
              renderEcoBody();
              toast(message || ('已连接「' + name + '」'));
            } catch (connectError) {
              state.directory = await invoke('connector_directory').catch(() => state.directory);
              renderEcoBody();
              toast('连接失败：' + String(connectError) + '。已打开配置页，请检查后重试');
              showConnectorDetail(id);
            }
          } else {
            state.directory = await invoke('connector_directory');
            renderEcoBody();
            toast(turnOn ? '已启用「' + name + '」' : '已停用「' + name + '」');
          }
        } catch (error) {
          apply(!turnOn);
          button.disabled = false;
          toast('操作失败：' + String(error));
        }
      };
    });
  }

  async function showConnectorDetail(id) {
    if (HIDDEN_CONNECTOR_IDS.has(id)) return;
    const card = (state.directory.cards || []).find((item) => item.id === id);
    if (!card) return;
    const unsupported = card.status === 'unavailable' || card.status === 'pending_integration';
    const connected = card.status === 'connected';
    const statusText = connectorLabel(card.status);
    fillConnectorModal(`      <div class="t11-modal-head"><span class="t11-conn-icon">${connectorIcon(id)}</span><span class="t11-conn-icon" style="margin-left:-14px;background:var(--hover)">${ICON.link}</span><div><h2>连接${esc(card.name)}</h2><div class="t11-modal-meta">${esc(statusText)} · ${esc(card.description)}</div></div></div>
      <p class="t11-modal-desc">${esc(card.guide || '')}\n\n${esc(card.message || card.api_status || '')}</p>
      <div class="t11-cap"><h3>连接后可以</h3><ul><li>只调用真实授权并已发现的工具</li><li>写操作与破坏性操作逐次确认</li><li>凭据只进系统凭据库，不进日志与 Git</li></ul></div>
      <div class="t11-modal-actions">
        ${unsupported ? '<button class="t11-btn btn btn-secondary" disabled>暂不可连接</button>' : connected ? '<button class="t11-btn danger btn btn-danger-soft" id="t11ConnDisconnect">断开连接</button>' : `<button class="t11-btn primary btn btn-primary" id="t11ConnConnect">连接</button>`}
        ${id === 'github' && !connected ? '<button class="t11-btn primary btn btn-primary" id="t11GithubOAuth">GitHub 官方授权登录</button>' : ''}
        ${!unsupported ? '<button class="t11-btn btn btn-secondary" id="t11ConnConfig">配置</button>' : ''}
        <button class="t11-btn btn btn-secondary" id="t11ModalClose">关闭</button>
      </div>`);
    $('#t11ModalClose').onclick = () => closeOverlay(connectorModal);
    const connect = $('#t11ConnConnect');
    if (connect) connect.onclick = async () => {
      connect.disabled = true; connect.textContent = '连接中…';
      try {
        const message = await invoke('connect_connector', { connectorId: id });
        state.directory = await invoke('connector_directory');
        toast(message || ('已连接「' + card.name + '」'));
        closeOverlay(connectorModal); renderEcoBody();
      } catch (error) {
        await invoke('connector_directory').then((v) => { state.directory = v; }).catch(() => {});
        toast('连接失败：' + String(error) + '。请点「配置」检查设置后重试');
        renderEcoBody();
      } finally { connect.disabled = false; connect.textContent = '连接'; }
    };
    const disconnect = $('#t11ConnDisconnect');
    if (disconnect) disconnect.onclick = async () => { try { await invoke('disconnect_connector', { connectorId: id }); state.directory = await invoke('connector_directory'); closeOverlay(connectorModal); renderEcoBody(); toast('已断开「' + card.name + '」'); } catch (error) { toast(String(error)); } };
    const cfgBtn = $('#t11ConnConfig');
    if (cfgBtn) cfgBtn.onclick = () => editConnector(card);
    const gh = $('#t11GithubOAuth');
    if (gh) gh.onclick = async () => {
      gh.disabled = true; gh.textContent = '正在打开 GitHub 授权页…';
      try {
        const start = await invoke('github_oauth_start');
        toast('请在浏览器输入授权码 ' + start.user_code + ' 完成 GitHub 授权');
        const msg = await invoke('github_oauth_poll', { deviceCode: start.device_code, interval: start.interval, expiresIn: start.expires_in });
        state.directory = await invoke('connector_directory');
        toast(msg || 'GitHub 已连接');
        closeOverlay(connectorModal); renderEcoBody();
      } catch (error) {
        toast('GitHub 授权未完成：' + String(error) + '。可重试，或点「配置」改用公开只读模式。');
        gh.disabled = false; gh.textContent = 'GitHub 官方授权登录';
      }
    };
  }

  function editConnector(card) {
    const isEdit = Boolean(card);
    const fire = card && card.id === 'firecrawl';
    const gh = card && card.id === 'github';
    const builtinTransport = card && card.config ? card.config.transport : (gh ? 'github' : (card && card.id === 'git' ? 'git' : 'http'));
    const modal = $('#t11ConnectorModal .t11-modal');
    modal.innerHTML = `<button class="t11-modal-close" aria-label="关闭">${ICON.close}</button><h2>${isEdit ? '配置' : '添加自定义连接器'}</h2>
      <div class="t11-cap"><h3>连接配置</h3><p class="t11-muted">密钥只保存在系统凭据库，不会明文保存。</p>
      <label class="t11-muted">名称<input id="t11ConnName" style="width:100%;height:34px;border:1px solid var(--border);border-radius:8px;padding:0 10px" value="${esc(card ? card.name : '自定义连接器')}"></label>
      <label class="t11-muted">服务地址（HTTPS 或本机 HTTP）<input id="t11ConnUrl" style="width:100%;height:34px;border:1px solid var(--border);border-radius:8px;padding:0 10px" value="${esc(fire ? 'https://api.firecrawl.dev' : '')}" placeholder="https://..."></label>
      ${fire || gh || !isEdit ? '<label class="t11-muted">' + (gh ? '只读 Token（可选，推荐用官方授权登录；存系统凭据库，留空保留）' : '密钥 API Key（存系统凭据库；留空保留）') + '<input id="t11ConnSecret" type="password" style="width:100%;height:34px;border:1px solid var(--border);border-radius:8px;padding:0 10px"></label>' : ''}
      ${gh ? '<label class="t11-muted" style="display:flex;gap:8px;align-items:center"><input id="t11ConnPublic" type="checkbox" ' + (card.config && card.config.public_only ? 'checked' : '') + '>公开只读模式（不登录，只访问公共仓库）</label>' : ''}
      <div class="t11-modal-actions"><button class="t11-btn btn btn-secondary" id="t11ModalClose">取消</button><button class="t11-btn primary btn btn-primary" id="t11ConnSave">保存并测试</button></div></div>`;
    $('.t11-modal-close', modal).onclick = () => closeOverlay(connectorModal);
    $('#t11ModalClose', modal).onclick = () => closeOverlay(connectorModal);
    $('#t11ConnSave', modal).onclick = async () => {
      const name = $('#t11ConnName', modal).value.trim();
      const url = $('#t11ConnUrl', modal).value.trim();
      const secret = $('#t11ConnSecret', modal) ? $('#t11ConnSecret', modal).value : '';
      const id = card ? card.id : ('custom-' + Date.now().toString(36));
      try {
        let authRef = card && card.config ? card.config.auth_ref : null;
        if (secret) authRef = await invoke('save_connector_secret', { connectorId: id, secret });
        await invoke('save_connector', { config: { id, name, transport: builtinTransport, command: (card && card.config && card.config.command) || '', args: (card && card.config && card.config.args) || [], url: gh ? '' : url, env_refs: (card && card.config && card.config.env_refs) || {}, auth_ref: authRef, root: (card && card.config && card.config.root) || '', public_only: gh ? !!($('#t11ConnPublic', modal) && $('#t11ConnPublic', modal).checked) : false, timeout_ms: 15000 } });
        state.directory = await invoke('connector_directory');
        closeOverlay(connectorModal);
        toast('配置已保存；请测试连接验证真实状态');
        renderEcoBody();
      } catch (error) { toast('保存失败：' + String(error)); }
    };
    connectorModal.classList.add('open');
  }

  function renderComposerTools() {
    $$('.composer').forEach((composer) => {
      const bar = composer.querySelector('.composer-bar');
      if (!bar) return;
      const plusWrap = bar.querySelector('.plus-wrap');
      if (!plusWrap) return;
      let chip = bar.querySelector('.t11-expert-chip');
      if (!chip) {
        chip = document.createElement('button');
        chip.type = 'button'; chip.className = 't11-expert-chip'; chip.id = 't11ExpertChip';
        chip.innerHTML = '<span class="ava"></span><span class="nm"></span><span class="xx">' + ICON.x + '</span>';
        plusWrap.insertAdjacentElement('afterend', chip);
        chip.onclick = async () => { state.selection.expertId = 'general'; state.selection.skillIds = []; state.selection.connectorIds = []; await persistSelection(); renderComposerTools(); renderEcoBody(); toast('已清除专家与默认技能/连接器'); };
      }
      let group = bar.querySelector('.t11-conn-group');
      if (!group) {
        group = document.createElement('button');
        group.type = 'button'; group.className = 't11-conn-group'; group.id = 't11ConnGroup';
        group.setAttribute('aria-label', '已选连接器');
        chip.insertAdjacentElement('afterend', group);
        group.onclick = (event) => { event.stopPropagation(); openConnectorMenu(group); };
      }
      let skillChip = composer.querySelector('.t11-skill-chip');
      if (!skillChip) {
        skillChip = document.createElement('button');
        skillChip.type = 'button'; skillChip.className = 't11-skill-chip'; skillChip.id = 't11SkillChip';
        skillChip.innerHTML = '<span class="ico">' + ICON.wand + '<span class="xx">' + ICON.close + '</span></span><span class="nm"></span>';
        composer.appendChild(skillChip);
        skillChip.onclick = async (event) => { event.stopPropagation(); if (!state.selection.skillIds.length) return; state.selection.skillIds = state.selection.skillIds.slice(1); await persistSelection(); renderComposerTools(); renderEcoBody(); };
      }
      const expert = (state.app?.experts || []).find((item) => item.id === state.selection.expertId);
      if (expert && state.selection.expertId !== 'general') {
        chip.style.display = 'inline-flex';
        chip.querySelector('.ava').textContent = expert.emoji || '🧭';
        chip.querySelector('.nm').textContent = expert.name;
        chip.title = expert.name + ' · 点击清除';
      } else { chip.style.display = 'none'; }
      const selectedConnectors = state.selection.connectorIds
        .filter((id) => !HIDDEN_CONNECTOR_IDS.has(id))
        .map((id) => (state.app?.connectors || []).find((item) => item.id === id))
        .filter(Boolean);
      if (selectedConnectors.length) {
        group.style.display = 'inline-flex';
        group.innerHTML = selectedConnectors.slice(0, 5).map((item) => `<span class="t11-conn-mini">${connectorIcon(item.id)}</span>`).join('');
        group.removeAttribute('title');
        group.setAttribute('aria-label', '已选连接器：' + selectedConnectors.map((item) => item.name).join('、'));
      } else { group.style.display = 'none'; }
      const firstSkill = state.selection.skillIds.length ? (state.skillView?.skills || []).concat((state.skillView?.installed || []).map((item) => item.skill)).find((skill) => skill.id === state.selection.skillIds[0]) : null;
      if (firstSkill) {
        skillChip.classList.add('on');
        skillChip.querySelector('.nm').textContent = firstSkill.name;
        const input = composer.querySelector('textarea');
        if (input) input.style.paddingTop = '38px';
      } else {
        skillChip.classList.remove('on');
        const input = composer.querySelector('textarea');
        if (input) input.style.paddingTop = '';
      }
      refreshPlusMenu(composer);
    });
  }

  function refreshPlusMenu(composer) {
    const menu = composer.querySelector('.plus-menu');
    if (!menu) return;
    const groups = [
      { id: 'file', label: '添加文件', icon: ICON.doc, items: [{ name: '从电脑上传' }, { name: '从资料库选择' }, { name: '粘贴图片' }, { name: '添加文件夹' }] },
      { id: 'expert', label: '专家', icon: ICON.robot, items: (state.app?.experts || []).slice(0, 50).map((expert) => ({ name: expert.name, id: expert.id, desc: expert.description, kind: 'expert' })) },
      { id: 'skill', label: '技能', icon: ICON.wand, items: (state.skillView?.skills || []).map((skill) => ({ name: skill.name, id: skill.id, desc: skill.description, kind: 'skill' })) },
      { id: 'connector', label: '连接器', icon: ICON.link, items: visibleConnectorCards(state.directory?.cards).map((card) => ({ name: card.name, id: card.id, desc: card.description, status: card.status, kind: 'connector' })) }
    ];
    menu.innerHTML = '';
    for (const group of groups) {
      const item = document.createElement('div');
      item.className = 'plus-item'; item.tabIndex = 0; item.setAttribute('role', 'menuitem');
      item.innerHTML = group.icon + '<span>' + esc(group.label) + '</span><span class="plus-arrow">' + ICON.arrow + '</span>';
      const sub = document.createElement('div');
      sub.className = 'plus-sub' + (group.id !== 'file' ? ' align-bottom' : '');
      const search = document.createElement('label');
      search.className = 'plus-sub-search';
      search.innerHTML = ICON.search + '<input type="text" placeholder="搜索' + esc(group.label) + '" aria-label="搜索' + esc(group.label) + '" autocomplete="off">';
      const list = document.createElement('div'); list.className = 'plus-sub-list';
      const searchInput = search.querySelector('input');
      const renderItems = () => {
        const query = searchInput.value.trim().toLowerCase();
        list.replaceChildren();
        for (const entry of group.items) {
          if (query && !(entry.name + ' ' + (entry.desc || '')).toLowerCase().includes(query)) continue;
          const button = document.createElement('button');
          button.type = 'button'; button.className = 'plus-sub-item';
          button.setAttribute('role', 'menuitemcheckbox'); button.setAttribute('aria-checked', 'false');
          if (group.id === 'connector') {
            const status = connectorLabel(entry.status);
            button.innerHTML = `<span class="conn-ico">${connectorIcon(entry.id)}</span><span class="conn-name">${esc(entry.name)}</span><span class="conn-status">${entry.status === 'connected' ? '已连接' : entry.status === 'unavailable' ? '暂未支持' : entry.status === 'pending_integration' ? '待接入' : esc(status)}</span>`;
          } else {
            button.innerHTML = `<span class="ps-text"><span class="ps-name">${esc(entry.name)}</span><span class="ps-desc">${esc(entry.desc || '')}</span></span><span class="ps-check">${ICON.check}</span>`;
          }
          button.onclick = async (event) => {
            event.stopPropagation();
            if (group.id === 'file') {
              const fileInput = composer.querySelector('input[type=file]');
              if (entry.name === '从电脑上传') fileInput?.click();
              else if (entry.name === '添加文件夹') composer.querySelector('input[webkitdirectory]')?.click();
              else toast(entry.name === '粘贴图片' ? '请在输入框按 Ctrl+V 粘贴图片' : '请使用资料库面板选择并引用资料');
              return;
            }
            if (group.id === 'expert') { await selectExpert(entry.id); closePlusMenus(); }
            else if (group.id === 'skill') { const set = new Set(state.selection.skillIds); set.has(entry.id) ? set.delete(entry.id) : set.add(entry.id); state.selection.skillIds = Array.from(set); await persistSelection(); renderComposerTools(); renderEcoBody(); }
            else if (group.id === 'connector') { if (entry.status === 'unavailable' || entry.status === 'pending_integration') toast(entry.name + ' 暂未支持/待接入'); else { const set = new Set(state.selection.connectorIds); set.has(entry.id) ? set.delete(entry.id) : set.add(entry.id); state.selection.connectorIds = Array.from(set); await persistSelection(); renderComposerTools(); renderEcoBody(); } }
          };
          list.appendChild(button);
        }
        if (!list.children.length) { const empty = document.createElement('div'); empty.className = 'plus-sub-empty'; empty.textContent = '没有匹配项'; list.appendChild(empty); }
      };
      searchInput.oninput = renderItems;
      searchInput.onclick = (event) => event.stopPropagation();
      searchInput.onkeydown = (event) => { if (event.key === 'Enter') { event.preventDefault(); list.querySelector('.plus-sub-item')?.click(); } };
      sub.appendChild(search); sub.appendChild(list);
      item.appendChild(sub);
      item.addEventListener('click', (event) => {
        if (event.target.closest('.plus-sub')) return;
        event.stopPropagation();
        const was = item.classList.contains('sub-open');
        menu.querySelectorAll('.plus-item').forEach((el) => el.classList.remove('sub-open'));
        if (!was) { item.classList.add('sub-open'); searchInput.focus(); }
      });
      item.addEventListener('mouseenter', () => { menu.querySelectorAll('.plus-item').forEach((el) => el.classList.remove('sub-open')); item.classList.add('sub-open'); renderItems(); });
      renderItems();
      menu.appendChild(item);
    }
    // Keep the prototype keyboard/close handlers alive; the old per-item handlers are gone.
    if (!menu.dataset.t11Bound) {
      menu.dataset.t11Bound = '1';
      menu.addEventListener('click', (event) => event.stopPropagation());
      menu.addEventListener('mouseleave', () => { menu.querySelectorAll('.plus-item.sub-open').forEach((el) => el.classList.remove('sub-open')); });
    }
  }
  function closePlusMenus() { $$('.plus-menu.open').forEach((menu) => menu.classList.remove('open')); }

  async function selectExpert(id) {
    try {
      const eco = await invoke('select_expert', { expertId: id });
      state.app.ecosystem = eco;
      state.selection.expertId = id;
      state.selection.skillIds = Array.from(eco.selection.skill_ids || []);
      state.selection.connectorIds = Array.from(eco.selection.connector_ids || []);
      window.__yanbanSelection = state.selection;
      renderComposerTools(); renderEcoBody();
      toast('已选择专家并应用默认技能/连接器');
    } catch (error) { toast(String(error)); }
  }

  async function persistSelection() {
    try {
      const eco = await invoke('set_ecosystem_selection', { expertId: state.selection.expertId, skillIds: state.selection.skillIds, connectorIds: state.selection.connectorIds });
      state.app.ecosystem = eco;
      state.selection.expertId = eco.selection.expert_id;
      state.selection.skillIds = Array.from(eco.selection.skill_ids || []);
      state.selection.connectorIds = Array.from(eco.selection.connector_ids || []);
      window.__yanbanSelection = state.selection;
    } catch (error) { toast(String(error)); }
  }

  async function openConnectorMenu(anchor) {
    const button = anchor && anchor.getBoundingClientRect ? anchor : document.querySelector('.composer .t11-conn-group');
    const cards = visibleConnectorCards(state.directory && state.directory.cards);
    menu.innerHTML = '<div class="t11-tooltip-head">连接器</div><div class="t11-tooltip-list">' + cards.map((card) => {
      const selected = state.selection.connectorIds.includes(card.id);
      const connected = card.status === 'connected';
      const disabled = card.status === 'unavailable' || card.status === 'pending_integration';
      return `<div class="t11-tooltip-row" data-t11-menu-conn="${esc(card.id)}"><span class="mini">${connectorIcon(card.id)}</span><span class="nm">${esc(card.name)}</span>${disabled ? `<span class="linkst">${card.status === 'pending_integration' ? '待接入' : '暂未支持'}</span>` : connected ? `<button class="t11-switch ${selected ? 'on' : ''}" data-t11-menu-switch="${esc(card.id)}" role="switch" aria-checked="${selected}" aria-label="${esc(card.name)}"></button>` : `<span class="linkst">${ICON.link}连接</span>`}</div>`;
    }).join('') + '</div>';
    const rect = button ? button.getBoundingClientRect() : { left: 8, top: 340 };
    menu.style.left = Math.max(8, Math.min(window.innerWidth - 300, rect.left)) + 'px';
    menu.style.top = Math.max(8, rect.top - 328) + 'px';
    menu.classList.add('open');
    menu.querySelectorAll('[data-t11-menu-conn]').forEach((row) => {
      row.onclick = async (event2) => {
        event2.stopPropagation();
        const id = row.dataset.t11MenuConn;
        const card = cards.find((item) => item.id === id);
        if (!card) return;
        if (card.status === 'unavailable' || card.status === 'pending_integration') { toast(card.name + ' 暂未支持/待接入'); return; }
        if (card.status !== 'connected') {
          const label = row.querySelector('.linkst');
          if (label) label.textContent = '连接中…';
          row.style.pointerEvents = 'none';
          try {
            const message = await invoke('connect_connector', { connectorId: id });
            state.directory = await invoke('connector_directory');
            toast(message || ('已连接「' + card.name + '」'));
            renderComposerTools();
            renderEcoBody();
            openConnectorMenu(document.querySelector('.composer .t11-conn-group'));
          } catch (error) {
            state.directory = await invoke('connector_directory').catch(() => state.directory);
            toast('连接失败：' + String(error));
            renderComposerTools();
            renderEcoBody();
            openConnectorMenu(document.querySelector('.composer .t11-conn-group'));
          }
          return;
        }
        const set = new Set(state.selection.connectorIds); const on = !set.has(id); on ? set.add(id) : set.delete(id); state.selection.connectorIds = Array.from(set);
        toast(on ? '已启用「' + card.name + '」' : '已停用「' + card.name + '」');
        await persistSelection(); renderComposerTools(); renderEcoBody(); openConnectorMenu(document.querySelector('.composer .t11-conn-group'));
      };
    });
    menu.querySelectorAll('[data-t11-menu-switch]').forEach((switchEl) => {
      switchEl.onclick = async (event2) => { event2.stopPropagation(); await rowToggle(switchEl.dataset.t11MenuSwitch); };
    });
  }
  async function rowToggle(id) {
    const card = (state.directory?.cards || []).find((item) => item.id === id) || (state.app?.connectors || []).find((item) => item.id === id);
    const set = new Set(state.selection.connectorIds); const on = !set.has(id); on ? set.add(id) : set.delete(id);
    state.selection.connectorIds = Array.from(set);
    menu.querySelectorAll('[data-t11-menu-switch]').forEach((switchEl) => { if (switchEl.dataset.t11MenuSwitch === id) { switchEl.classList.toggle('on', set.has(id)); switchEl.setAttribute('aria-checked', String(set.has(id))); } });
    toast(on ? '已启用「' + (card?.name || id) + '」' : '已停用「' + (card?.name || id) + '」');
    await persistSelection(); renderComposerTools(); renderEcoBody();
  }

  function pluginEntries() {
    const plugins = (state.pluginView && state.pluginView.plugins) || [];
    const view = state.skillView;
    const installed = (view && view.installed) || [];
    const entries = [];
    for (const plugin of plugins) {
      entries.push({ kind: 'plugin', id: plugin.id, name: plugin.name, description: plugin.description || '本地插件', meta: 'v' + plugin.version + ' · ' + plugin.skill_ids.length + ' 个技能 · ' + (plugin.category || '插件'), installed_at_ms: plugin.installed_at_ms, record: plugin });
    }
    for (const item of installed) {
      if (item.source && item.source.kind === 'skills.sh') entries.push({ kind: 'skill', id: item.skill.id, name: item.skill.name, description: item.skill.description, meta: 'skills.sh · v' + item.skill.version, installed_at_ms: item.installed_at_ms, item });
    }
    return entries;
  }

  function renderPluginBody() {
    if (!state.pluginView && !state.pluginAll) {
      $('#t11PluginBody', pluginPage).innerHTML = '<div class="t11-empty">插件注册表读取失败，请重试</div>';
      return;
    }
    const query = state.pluginQuery.trim().toLowerCase();
    const filter = state.pluginFilter;
    const entries = pluginEntries().filter((entry) => {
      if (query && ![entry.name, entry.description, entry.meta].join(' ').toLowerCase().includes(query)) return false;
      if (filter === 'skill' && entry.kind !== 'skill') return false;
      if (filter === 'connector') return false;
      return true;
    });
    const installs = (state.pluginView && state.pluginView.plugins) || [];
    const installed = (state.skillView && state.skillView.installed) || [];
    const body = $('#t11PluginBody', pluginPage);
    if (state.pluginAll) {
      $('#t11PluginBack', pluginPage).style.display = '';
      $('#t11PluginTitle', pluginPage).textContent = '所有插件';
      body.innerHTML = `<div class="t11-muted" style="margin-top:14px">所有条目来自本地插件注册表与已安装技能；没有真实指标的条目不显示编造数字。</div><div class="t11-grid2">${entries.length ? entries.map(pluginRow).join('') : '<div class="t11-empty">没有匹配的插件</div>'}</div>`;
      bindPluginEvents(body);
      pluginPage.querySelectorAll('[data-t11-plugin-filter]').forEach((button) => { const active = button.dataset.t11PluginFilter === state.pluginFilter; button.classList.toggle('active', active); button.setAttribute('aria-selected', String(active)); });
      return;
    }
    $('#t11PluginBack', pluginPage).style.display = 'none';
    $('#t11PluginTitle', pluginPage).textContent = '插件';
    pluginPage.querySelectorAll('[data-t11-plugin-filter]').forEach((button) => { const active = button.dataset.t11PluginFilter === state.pluginFilter; button.classList.toggle('active', active); button.setAttribute('aria-selected', String(active)); });
    const yours = entries;
    const latest = entries.slice().sort((a, b) => (b.installed_at_ms || 0) - (a.installed_at_ms || 0)).slice(0, 6);
    const packSkills = (state.skillView && state.skillView.skills) || [];
    const suiteNames = ['Superpowers', 'Ponytail', 'ECC 精选', '科研'];
    const suites = suiteNames.map((name) => ({ name, count: packSkills.filter((skill) => skill.category === name || (name === '科研' && ['phreeqc', 'origin-scientific-plot', 'arcgis-pro', 'cad-drafting'].includes(skill.id))).length })).filter((row) => row.count);
    body.innerHTML = `
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>您的插件</h2></div>${yours.length ? `<div class="t11-grid2">${filteredByQuery(yours, query).map(pluginRow).join('')}</div>` : '<div class="t11-empty">还没有安装插件。点击右上「添加」上传插件。</div>'}</div>
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>最常用</h2></div><div class="t11-muted">没有真实使用量来源时不编造：这里显示已安装插件的真实安装时间与技能数量。</div><div class="t11-grid2">${yours.length ? yours.slice(0, 4).map(pluginRow).join('') : '<div class="t11-empty">暂无</div>'}</div></div>
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>热门工作流</h2></div><div class="t11-grid2">${suites.length ? suites.map((suite) => `<div class="t11-skill-row"><span class="t11-skill-icon">${ICON.wand}</span><div class="t11-skill-main"><div class="t11-skill-name">${esc(suite.name)} 工作流</div><div class="t11-skill-desc">内置技能包，真实可启停；Superpowers 管流程、Ponytail 管克制，ECC 安全审查/持续学习/研究优先已内置常驻自动生效（设置 → 智能体可关）。</div><div class="t11-skill-meta">${suite.count} 个内置技能</div></div></div>`).join('') : '<div class="t11-empty">暂无</div>'}</div></div>
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>热度上升</h2></div><div class="t11-muted">没有真实热度接口，不使用假数据；可在「技能市场」按 skills.sh 真实安装量排序查看。</div></div>
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>最新添加</h2>${latest.length ? '<button class="t11-show-all" id="t11PluginShowAll">显示全部 →</button>' : ''}</div><div class="t11-grid2">${latest.length ? latest.map(pluginRow).join('') : '<div class="t11-empty">暂无</div>'}</div></div>
      <div class="t11-plug-section"><div class="t11-plug-sec-head"><h2>类别</h2></div><div class="t11-cats">${[['专家', 'expert'], ['技能', 'skill'], ['连接器', 'connector'], ['技能市场', 'market']].map(([label, tab]) => `<button class="t11-cat" data-t11-plugin-cat="${tab}">${ICON.plus}<span>${label}</span></button>`).join('')}</div></div>`;
    bindPluginEvents(body);
    const showAll = $('#t11PluginShowAll', body);
    if (showAll) showAll.onclick = () => { state.pluginAll = true; renderPluginBody(); };
    body.querySelectorAll('[data-t11-plugin-cat]').forEach((button) => { button.onclick = () => { if (button.dataset.t11PluginCat === 'market') { openEco('skill'); state.skillMode = 'market'; renderEcoBody(); } else openEco(button.dataset.t11PluginCat); }; });
  }
  function filteredByQuery(entries, query) { return query ? entries.filter((entry) => [entry.name, entry.description, entry.meta].join(' ').toLowerCase().includes(query)) : entries; }
  function pluginRow(entry) {
    const remove = entry.kind === 'plugin' ? `<button class="t11-btn danger btn btn-danger-soft" data-t11-plugin-remove="${esc(entry.id)}">移除</button>` : '';
    return `<article class="t11-plugin-row"><span class="t11-plugin-icon">${entry.kind === 'plugin' ? ICON.plug : ICON.doc}</span><div class="t11-plugin-main"><div class="t11-plugin-name">${esc(entry.name)}</div><div class="t11-plugin-desc">${esc(entry.description)}</div><div class="t11-plugin-meta">${esc(entry.meta)}</div></div><div class="t11-row-actions">${remove}<button class="t11-btn btn btn-secondary" data-t11-plugin-open="${esc(entry.id)}" data-t11-plugin-kind="${entry.kind}">查看</button></div></article>`;
  }
  function bindPluginEvents(root) {
    root.querySelectorAll('[data-t11-plugin-remove]').forEach((button) => {
      button.onclick = async () => {
        try { state.pluginView = await invoke('plugin_remove', { pluginId: button.dataset.t11PluginRemove }); await loadApp(); renderPluginBody(); toast('插件已移除，技能与工具同步消失'); }
        catch (error) { toast('移除失败：' + String(error)); }
      };
    });
    root.querySelectorAll('[data-t11-plugin-open]').forEach((button) => {
      button.onclick = () => {
        if (button.dataset.t11PluginKind === 'plugin') toast('插件条目：' + button.dataset.t11PluginOpen + '（技能已真实安装）');
        else openEco('skill');
      };
    });
  }

  function boot() {
    loadApp().catch((error) => toast('专家/技能/连接器页初始化失败：' + String(error)));
  }
  if (window.__TAURI__.event) {
    window.__TAURI__.event.listen('ecosystem-updated', () => loadApp().catch(() => {})).catch(() => {});
    window.__TAURI__.event.listen('connector-updated', () => loadApp().catch(() => {})).catch(() => {});
  }
  setTimeout(boot, 400);
  window.__t11 = { state, loadApp, renderEcoBody, renderPluginBody, renderComposerTools };
})();
