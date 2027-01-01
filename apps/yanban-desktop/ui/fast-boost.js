/* Codex Fast 加速（正式版）：
 * 1) 支持 Fast 的 Codex 模型行（Codex CLI / Magpie 里的 Codex 模型）右侧插入小闪电按钮；
 * 2) 悬停/聚焦显示黑底圆角提示「X 倍速度 / 用量更多（· 已开启）」；
 * 3) 开启后只给原「思考强度」滑杆加 is-fast-on / is-fast-track（流速加快 + 右端深紫渐变），不新增弹层行；
 * 4) 开关按 provider|modelId 存 localStorage，切换模型自动恢复；发送时由 sendMessage 读取 isActiveForCurrentModel()。
 */
(function () {
  'use strict';
  if (window.FastBoost) return;

  var LS_KEY = 'yb-codex-fast-v1';
  var BOLT_PATH = 'M11.9125 21.4125C11.5292 21.8625 11.0292 22.0958 10.4125 22.1125C9.79586 22.1291 9.29586 21.9208 8.91252 21.4875C8.53752 21.0541 8.45836 20.4541 8.67503 19.6875L9.68752 16H4.57502C4.00836 16 3.56669 15.8375 3.25002 15.5125C2.93336 15.1791 2.77502 14.7791 2.77502 14.3125C2.77502 13.8375 2.92919 13.4125 3.23752 13.0375L12.1375 2.47497C12.5209 2.02497 13.0209 1.79164 13.6375 1.77497C14.2542 1.75831 14.75 1.96664 15.125 2.39997C15.5084 2.83331 15.5917 3.43331 15.375 4.19997L14.3125 7.99998H19.425C19.9917 7.99998 20.4334 8.16664 20.75 8.49997C21.075 8.83331 21.2375 9.23748 21.2375 9.71247C21.2375 10.1791 21.0792 10.5958 20.7625 10.9625L11.9125 21.4125Z';
  var BOLT_HTML = '<svg width="15" height="15" viewBox="0 0 24 24" aria-hidden="true" focusable="false"><path d="' + BOLT_PATH + '" fill="currentColor"/></svg>';

  var fastMap = new Map();
  try {
    var saved = JSON.parse(localStorage.getItem(LS_KEY) || '{}');
    if (saved && typeof saved === 'object') Object.keys(saved).forEach(function (k) { if (saved[k] === true) fastMap.set(k, true); });
  } catch (e) {}

  var curTipBtn = null;
  var syncScheduled = false;
  var observers = [];

  function persistFast() {
    var obj = {};
    fastMap.forEach(function (v, k) { if (v) obj[k] = true; });
    try { localStorage.setItem(LS_KEY, JSON.stringify(obj)); } catch (e) {}
  }
  function isFastStored(key) { return fastMap.get(key) === true; }
  function setFastStored(key, on) {
    if (!key) return;
    if (on) fastMap.set(key, true); else fastMap.delete(key);
    persistFast();
  }
  function isStreamingNow() { return window.__yanbanStreaming === true; }
  function showFastToast(msg) {
    try { if (typeof window.toast === 'function') window.toast(msg); } catch (e) {}
  }

  /* ---------- 能力判定（Codex CLI / Magpie 里的 Codex 模型） ---------- */
  function rawModelOf(it) {
    var ms = it && it.provider && it.provider.models;
    if (!Array.isArray(ms)) return {};
    for (var i = 0; i < ms.length; i++) {
      var m = ms[i] || {};
      if (String(m.name) === String(it.model) || (it.modelId != null && String(m.id) === String(it.modelId))) return m;
    }
    return {};
  }

  function fastCapability(it) {
    var key = it && it.provider ? String(it.provider.key) + '|' + String(it.modelId || it.model) : '';
    var fallback = { supported: false, mult: 1.5, multText: '1.5', key: key, raw: null };
    if (!it || !it.provider) return fallback;
    var mObj = rawModelOf(it);
    var pk = String(it.provider.key || '').toLowerCase();
    var isCodex = false;
    if (pk === 'codex' || pk === 'codex-cli') {
      isCodex = true;
    } else if (pk === 'magpie' || pk.indexOf('magpie:') === 0) {
      var ob = String(mObj.owned_by || '').toLowerCase();
      var mp = String(mObj.provider || '').toLowerCase();
      var idStr = String(mObj.id || it.modelId || '');
      if (ob === 'codex' || ob === 'chatgpt' || mp === 'codex' || mp === 'chatgpt' || idStr.indexOf('codex/') === 0) isCodex = true;
    }
    if (!isCodex) return fallback;

    var tiers = Array.isArray(mObj.service_tiers) ? mObj.service_tiers : null;
    var hit = null;
    if (tiers) {
      for (var i = 0; i < tiers.length; i++) {
        var t = tiers[i] || {};
        if (t.id === 'fast' || t.id === 'priority' || String(t.name || '').toLowerCase() === 'fast') { hit = t; break; }
      }
    }
    var mult = 1.5;
    if (hit) {
      var dm = /([\d.]+)\s*x\s*speed/i.exec(String(hit.description || ''));
      if (dm) { var n = parseFloat(dm[1]); if (!isNaN(n) && n > 0) mult = n; }
    } else if (tiers && tiers.length > 0) {
      return fallback; // 明确给出了 tiers 但没有 Fast 档 → 不支持
    }
    return { supported: true, mult: mult, multText: String(Number(mult)), key: key, raw: mObj };
  }

  function findProviderByKey(k) {
    if (typeof T3_PROVIDERS === 'undefined') return null;
    return T3_PROVIDERS.filter(function (p) { return p.key === k; })[0] || null;
  }
  function currentItLike() {
    if (typeof state === 'undefined') return null;
    var p = findProviderByKey(state.provider);
    if (!p && typeof isMagpieKey === 'function' && isMagpieKey(state.provider)) {
      p = T3_PROVIDERS.filter(function (x) { return isMagpieKey(x.key); })[0] || null;
    }
    if (!p) return null;
    return { provider: p, model: state.model, modelId: state.modelId || state.model, efforts: [] };
  }
  function isCurrentFastOn() {
    var it = currentItLike();
    if (!it) return false;
    var cap = fastCapability(it);
    return !!(cap.supported && isFastStored(cap.key));
  }

  function itemForRowEl(row, mrow) {
    if (!row || !mrow) return null;
    var idx = parseInt(mrow.getAttribute('data-idx'), 10);
    if (row.visible && row.visible[idx]) return row.visible[idx];
    var nameEl = mrow.querySelector('.mrow-name');
    var nm = nameEl ? nameEl.textContent : '';
    if (row.visible) {
      for (var i = 0; i < row.visible.length; i++) if (row.visible[i].model === nm) return row.visible[i];
    }
    return null;
  }

  /* ---------- 黑底 tooltip（document.body 单例） ---------- */
  function restoreRowTitle(btn) {
    if (!btn) return;
    if (btn._savedRowTitle != null) {
      var r = btn.closest('.mrow');
      if (r && r.isConnected) r.setAttribute('title', btn._savedRowTitle);
      btn._savedRowTitle = null;
    }
  }
  function detachRowTitle(btn, mrow) {
    if (!btn || !mrow) return;
    if (btn._savedRowTitle == null) {
      var t = mrow.getAttribute('title');
      if (t != null) btn._savedRowTitle = t;
    }
    mrow.removeAttribute('title');
  }
  function hideBoltTip() {
    if (curTipBtn) restoreRowTitle(curTipBtn);
    curTipBtn = null;
    var old = document.getElementById('fastBoltTip');
    if (old && old.parentNode) old.parentNode.removeChild(old);
  }
  function positionBoltTip(btn) {
    var tip = document.getElementById('fastBoltTip');
    if (!tip || !btn || !btn.isConnected) return;
    tip.style.left = '0px';
    tip.style.top = '0px';
    var r = btn.getBoundingClientRect(), tr = tip.getBoundingClientRect();
    var w = tr.width || tip.offsetWidth, h = tr.height || tip.offsetHeight;
    var left = r.left + r.width / 2 - w / 2;
    left = Math.max(8, Math.min(window.innerWidth - w - 8, left));
    var top = r.top - h - 8;
    if (top < 8) top = Math.min(window.innerHeight - h - 8, r.bottom + 8);
    if (top < 8) top = 8;
    tip.style.left = Math.round(left * 100) / 100 + 'px';
    tip.style.top = Math.round(top * 100) / 100 + 'px';
  }
  function showBoltTip(btn, it) {
    if (!btn || !btn.isConnected) return;
    var cap = fastCapability(it);
    if (!cap.supported) { hideBoltTip(); return; }
    if (curTipBtn && curTipBtn !== btn) restoreRowTitle(curTipBtn);
    curTipBtn = btn;
    var mrow = btn.closest('.mrow');
    if (mrow) detachRowTitle(btn, mrow);
    var tip = document.getElementById('fastBoltTip');
    if (!tip) {
      tip = document.createElement('div');
      tip.id = 'fastBoltTip';
      tip.setAttribute('role', 'tooltip');
      tip.innerHTML = '<div class="fast-bolt-tip-l1"></div><div class="fast-bolt-tip-l2"></div>';
      document.body.appendChild(tip);
    }
    var on = btn.getAttribute('aria-pressed') === 'true';
    tip.querySelector('.fast-bolt-tip-l1').textContent = cap.multText + ' 倍速度';
    tip.querySelector('.fast-bolt-tip-l2').textContent = on ? '用量更多 · 已开启' : '用量更多';
    positionBoltTip(btn);
  }
  function refreshOpenTip() {
    if (!curTipBtn) return;
    if (!curTipBtn.isConnected || !document.getElementById('fastBoltTip')) { hideBoltTip(); return; }
    var on = curTipBtn.getAttribute('aria-pressed') === 'true';
    var l2 = document.querySelector('#fastBoltTip .fast-bolt-tip-l2');
    if (l2) l2.textContent = on ? '用量更多 · 已开启' : '用量更多';
    positionBoltTip(curTipBtn);
  }

  /* ---------- 点击 / 悬停 / 键盘 ---------- */
  function findBoltForModel(modelName) {
    var rows = (typeof controlRows !== 'undefined' ? controlRows : []).slice().sort(function (a, b) {
      return (b.mpop.classList.contains('open') ? 1 : 0) - (a.mpop.classList.contains('open') ? 1 : 0);
    });
    for (var r = 0; r < rows.length; r++) {
      if (!rows[r].mlist) continue;
      var mrows = rows[r].mlist.querySelectorAll('.mrow');
      for (var i = 0; i < mrows.length; i++) {
        var it = itemForRowEl(rows[r], mrows[i]);
        if (it && it.model === modelName) return mrows[i].querySelector('.mrow-fast-btn');
      }
    }
    return null;
  }

  function toggleBolt(btn) {
    var mrow = btn.closest('.mrow');
    if (!mrow) return;
    var row = btn._rowRef;
    var it = itemForRowEl(row, mrow);
    if (!it) return;
    var cap = fastCapability(it);
    if (!cap.supported) return;
    var wasOn = isFastStored(cap.key);
    var tipWasVisible = !!(curTipBtn && document.getElementById('fastBoltTip'));
    var nextOn = !wasOn;
    var st = row && row.mlist ? row.mlist.scrollTop : 0;
    var isSelRow = mrow.classList.contains('sel') ||
      (((state.provider === it.provider.key) || (state.provider === 'magpie' && typeof isMagpieKey === 'function' && isMagpieKey(it.provider.key))) && state.model === it.model);

    if (isSelRow) {
      setFastStored(cap.key, nextOn);
      btn.setAttribute('aria-pressed', nextOn ? 'true' : 'false');
      btn.classList.toggle('is-on', nextOn);
      btn.setAttribute('aria-label', (nextOn ? '关闭 ' : '开启 ') + it.model + ' Fast 加速');
      syncFastUI();
      if (row && row.mlist) row.mlist.scrollTop = st;
    } else {
      // 点未选中 Codex 行的闪电：先记开启，再走原生 selectModel 选中（原生不关弹层）
      setFastStored(cap.key, true);
      if (typeof window.selectModel === 'function') window.selectModel(row, it);
      if (row && row.mlist) row.mlist.scrollTop = st;
      syncFastUI();
    }
    if (nextOn && isStreamingNow()) showFastToast('快速模式将于下一条消息生效');
    if (tipWasVisible) {
      if (!isSelRow) {
        var nb = findBoltForModel(it.model);
        if (nb) showBoltTip(nb, itemForRowEl(row, nb.closest('.mrow')));
        else refreshOpenTip();
      } else {
        refreshOpenTip();
      }
    } else {
      hideBoltTip();
    }
  }

  function bindBolt(btn, row, mrow) {
    btn._rowRef = row;
    btn.addEventListener('click', function (e) {
      e.preventDefault(); e.stopPropagation();
      toggleBolt(btn);
    });
    btn.addEventListener('mouseenter', function () {
      var it = itemForRowEl(row, mrow);
      if (it) showBoltTip(btn, it);
    });
    btn.addEventListener('mouseleave', function () {
      if (curTipBtn === btn) hideBoltTip(); else restoreRowTitle(btn);
    });
    btn.addEventListener('focus', function () {
      var it = itemForRowEl(row, mrow);
      if (it) showBoltTip(btn, it);
    });
    btn.addEventListener('blur', function () {
      if (curTipBtn === btn) hideBoltTip(); else restoreRowTitle(btn);
    });
  }

  function injectBoltsIntoRow(row) {
    if (!row || !row.mlist) return;
    var mrows = row.mlist.querySelectorAll('.mrow');
    for (var i = 0; i < mrows.length; i++) {
      (function (mrow) {
        var it = itemForRowEl(row, mrow);
        var cap = it ? fastCapability(it) : { supported: false };
        var btn = mrow.querySelector('.mrow-fast-btn');
        if (!cap.supported) {
          if (btn) { if (curTipBtn === btn) hideBoltTip(); restoreRowTitle(btn); if (btn.parentNode) btn.parentNode.removeChild(btn); }
          return;
        }
        var on = isFastStored(cap.key);
        if (!btn) {
          btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'mrow-fast-btn';
          btn.removeAttribute('title');
          btn.innerHTML = BOLT_HTML;
          var check = mrow.querySelector('.mrow-check');
          var star = mrow.querySelector('.mrow-star');
          if (star && star.parentNode === mrow) mrow.insertBefore(btn, star.nextSibling);
          else if (check && check.parentNode === mrow) mrow.insertBefore(btn, check);
          else mrow.appendChild(btn);
          bindBolt(btn, row, mrow);
        }
        if (btn.getAttribute('aria-pressed') !== (on ? 'true' : 'false')) btn.setAttribute('aria-pressed', on ? 'true' : 'false');
        if (btn.classList.contains('is-on') !== on) btn.classList.toggle('is-on', on);
        var wantLabel = (on ? '关闭 ' : '开启 ') + (it.model || '') + ' Fast 加速';
        if (btn.getAttribute('aria-label') !== wantLabel) btn.setAttribute('aria-label', wantLabel);
        var wantTab = mrow.classList.contains('sel') ? 0 : -1;
        if (btn.tabIndex !== wantTab) btn.tabIndex = wantTab;
        if (btn.hasAttribute('title')) btn.removeAttribute('title');
      })(mrows[i]);
    }
  }

  function syncFastUI() {
    if (typeof controlRows === 'undefined') return;
    var anyOpen = false;
    controlRows.forEach(function (row) {
      if (row.mpop && row.mpop.classList.contains('open')) anyOpen = true;
      injectBoltsIntoRow(row);
    });
    var effOn = isCurrentFastOn();
    controlRows.forEach(function (row) {
      var isOpen = row.mpop && row.mpop.classList.contains('open');
      var fill = row.effortFill || (row.mpop && row.mpop.querySelector('.effort-fill'));
      var track = row.effortTrack || (row.mpop && row.mpop.querySelector('.effort-track'));
      if (fill) {
        var want = !!(effOn && isOpen);
        if (fill.classList.contains('is-fast-on') !== want) fill.classList.toggle('is-fast-on', want);
        if (track && track.classList.contains('is-fast-track') !== want) track.classList.toggle('is-fast-track', want);
      }
    });
    if (!anyOpen && curTipBtn) hideBoltTip();
    if (curTipBtn && !curTipBtn.isConnected) hideBoltTip();
  }
  function scheduleSync() {
    if (syncScheduled) return;
    syncScheduled = true;
    setTimeout(function () { syncScheduled = false; syncFastUI(); }, 0);
  }

  /* ---------- 挂接原生函数（只包一层同步，不改原行为） ---------- */
  function hookGlobals() {
    if (typeof window.renderModelList === 'function' && !window.renderModelList.__fastBoost) {
      var origRML = window.renderModelList;
      var wRML = function (row) {
        var r = origRML.apply(this, arguments);
        injectBoltsIntoRow(row);
        syncFastUI();
        return r;
      };
      wRML.__fastBoost = true;
      window.renderModelList = wRML;
    }
    if (typeof window.openModelPop === 'function' && !window.openModelPop.__fastBoost) {
      var origOMP = window.openModelPop;
      var wOMP = function (row) {
        var r = origOMP.apply(this, arguments);
        syncFastUI();
        return r;
      };
      wOMP.__fastBoost = true;
      window.openModelPop = wOMP;
    }
    if (typeof window.closeModelPop === 'function' && !window.closeModelPop.__fastBoost) {
      var origCMP = window.closeModelPop;
      var wCMP = function (row, instant) {
        var r = origCMP.apply(this, arguments);
        if (row && row.mpop && !row.mpop.classList.contains('open')) {
          if (curTipBtn && row.mpop.contains(curTipBtn)) hideBoltTip();
        }
        syncFastUI();
        return r;
      };
      wCMP.__fastBoost = true;
      window.closeModelPop = wCMP;
    }
    if (typeof window.selectModel === 'function' && !window.selectModel.__fastBoost) {
      var origSM = window.selectModel;
      var wSM = function (row, it, opts) {
        var r = origSM.apply(this, arguments);
        syncFastUI();
        return r;
      };
      wSM.__fastBoost = true;
      window.selectModel = wSM;
    }
  }

  function attachObservers() {
    if (typeof MutationObserver === 'undefined' || typeof controlRows === 'undefined') return;
    controlRows.forEach(function (row) {
      if (!row.mpop || row.mpop.__fastObserved) return;
      row.mpop.__fastObserved = true;
      var mo = new MutationObserver(function () { scheduleSync(); });
      mo.observe(row.mpop, { attributes: true, attributeFilter: ['class'], childList: true, subtree: true });
      observers.push(mo);
    });
  }

  /* ---------- 键盘 Esc / 列表滚动：先清 tooltip ---------- */
  document.addEventListener('keydown', function (e) {
    if (e.key !== 'Escape') return;
    if (document.getElementById('fastBoltTip')) {
      e.preventDefault(); e.stopPropagation();
      if (e.stopImmediatePropagation) e.stopImmediatePropagation();
      hideBoltTip();
    }
  }, true);
  document.addEventListener('scroll', function (e) {
    var t = e.target;
    if (t && t.classList && t.classList.contains('mlist') && curTipBtn) hideBoltTip();
  }, true);
  window.addEventListener('resize', function () { if (curTipBtn) positionBoltTip(curTipBtn); });

  /* ---------- 对外辅助 API ---------- */
  function capabilityByKey(providerKey, modelId) {
    var p = findProviderByKey(providerKey);
    if (!p) return { supported: false, key: String(providerKey) + '|' + String(modelId) };
    return fastCapability({ provider: p, model: modelId, modelId: modelId });
  }
  window.FastBoost = {
    isActiveForCurrentModel: isCurrentFastOn,
    isFastFor: function (providerKey, modelId) {
      var cap = capabilityByKey(providerKey, modelId);
      return !!(cap.supported && isFastStored(cap.key));
    },
    capabilityFor: fastCapability,
    capabilityByKey: capabilityByKey,
    sync: syncFastUI,
    hideTip: hideBoltTip,
    isStreamingNow: isStreamingNow,
    toggleFastFor: function (providerKey, modelId, on) {
      var cap = capabilityByKey(providerKey, modelId);
      if (!cap.supported) return false;
      setFastStored(cap.key, on !== false);
      syncFastUI();
      return true;
    },
    _clearAll: function () { fastMap.clear(); persistFast(); hideBoltTip(); syncFastUI(); }
  };

  function init() {
    hookGlobals();
    attachObservers();
    syncFastUI();
    if (typeof window.__refreshModelCatalog === 'function' && !window.__refreshModelCatalog.__fastBoost) {
      var origRef = window.__refreshModelCatalog;
      var wRef = async function () {
        var res = await origRef.apply(this, arguments);
        hookGlobals();
        attachObservers();
        syncFastUI();
        return res;
      };
      wRef.__fastBoost = true;
      window.__refreshModelCatalog = wRef;
    }
  }
  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
  window.addEventListener('load', function () { attachObservers(); syncFastUI(); });
  setTimeout(function () { attachObservers(); syncFastUI(); }, 800);
  setTimeout(function () { attachObservers(); syncFastUI(); }, 2000);
})();
