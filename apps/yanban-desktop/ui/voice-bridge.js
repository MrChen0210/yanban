// 语音输入（听写）+ 语音通话桥（Go/Wails 版）。
//
// 旧链路为什么全死：task18-bridge.js 依赖 Tauri 的 voice_* 命令与
// yanban://voice/stt 事件，Wails 里没有 __TAURI__，它开头就 return；
// 主输入框麦克风只弹「语音功能（占位）」，通话按钮点了没反应，协作听写
// 被 wails-room-bridge 写死不可用。本桥改走 Go 后端 /migration/voice
// （Windows 系统语音 SAPI 离线识别/合成，见 wails_voice_call.go），
// STT 事件用 stt-poll 轮询取。大肥鱼/VoxCPM2 音色未打包，设置里明标
// 「即将推出」且不可选，不假装可用。
(() => {
  'use strict';
  if (new URLSearchParams(location.search).get('runtime') !== 'wails') return;
  const $ = (s, r) => (r || document).querySelector(s);
  const $$ = (s, r) => Array.from((r || document).querySelectorAll(s));
  const toast = (m) => { if (typeof window.toast === 'function') window.toast(String(m)); };
  const esc = (s) => String(s == null ? '' : s).replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

  async function voicePost(body) {
    const reply = await fetch('/migration/voice', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}), cache: 'no-store',
    });
    const data = await reply.json().catch(() => ({}));
    if (!reply.ok) throw new Error(data.error || ('语音服务未响应（HTTP ' + reply.status + '）'));
    if (data && data.ok === false) throw new Error(data.error || '语音操作失败');
    return data;
  }
  const callStatus = async () => (await voicePost({ action: 'call-status' })).call;

  /* ================= 听写（主输入框 / 协作输入框共用一台引擎） ================= */
  let dictation = null; // {onPartial,onResult,onError,timer,stopped}

  async function startDictation(handlers) {
    if (dictation) throw new Error('已经在听写了，先点麦克风停止');
    const status = await callStatus().catch(() => null);
    if (status && !status.recognition_available) {
      throw new Error(status.recognition_note || '当前没有可用的中文语音识别，可打字发送');
    }
    await voicePost({ action: 'stt-start' });
    const session = { handlers, stopped: false, timer: 0 };
    dictation = session;
    const poll = async () => {
      if (session.stopped) return;
      try {
        const data = await voicePost({ action: 'stt-poll' });
        for (const ev of data.events || []) {
          if (session.stopped) return;
          if (ev.status === 'partial' && ev.text) handlers.onPartial && handlers.onPartial(ev.text);
          else if (ev.status === 'result' && ev.text) handlers.onResult && handlers.onResult(ev.text, ev.confidence || 0);
          else if (ev.status === 'error') { stopDictation(); handlers.onError && handlers.onError(ev.reason || '语音识别不可用'); return; }
        }
        if (!data.listening && !session.stopped) {
          // 引擎自行结束（超时/设备拔出）：如实收尾，不假装还在听。
          stopDictation();
          handlers.onError && handlers.onError('语音识别已结束，需要时再点麦克风');
          return;
        }
      } catch (e) { /* 单次轮询失败不中断听写 */ }
      session.timer = setTimeout(poll, 250);
    };
    session.timer = setTimeout(poll, 200);
    return session;
  }
  function stopDictation() {
    if (!dictation) return;
    dictation.stopped = true;
    clearTimeout(dictation.timer);
    dictation = null;
    voicePost({ action: 'stt-stop' }).catch(() => {});
  }

  // 主输入框麦克风：听写进当前输入框，识别一段落一段，可改可发。
  let composerDictation = null; // {ta, btn, base}
  async function toggleComposerDictation(ta, btn) {
    if (call.open) { toast('语音对话开着，先结束语音对话再听写'); return; }
    if (composerDictation) {
      const done = composerDictation;
      composerDictation = null;
      stopDictation();
      done.btn.classList.remove('recording');
      done.btn.setAttribute('aria-pressed', 'false');
      done.btn.title = '语音输入';
      done.ta.focus();
      return;
    }
    const state = { ta, btn, base: ta.value };
    try {
      await startDictation({
        onPartial: (text) => { ta.value = state.base + text; ta.dispatchEvent(new Event('input', { bubbles: true })); },
        onResult: (text) => {
          state.base = state.base + text;
          ta.value = state.base;
          ta.dispatchEvent(new Event('input', { bubbles: true }));
        },
        onError: (reason) => {
          if (composerDictation === state) composerDictation = null;
          btn.classList.remove('recording');
          btn.setAttribute('aria-pressed', 'false');
          btn.title = '语音输入';
          toast(reason);
        },
      });
    } catch (e) { toast(String(e && e.message || e)); return; }
    composerDictation = state;
    btn.classList.add('recording');
    btn.setAttribute('aria-pressed', 'true');
    btn.title = '正在听写，点击停止';
    ta.focus();
    toast('正在听写，说完点麦克风停止');
  }

  /* ================= 语音通话浮层 ================= */
  const call = {
    open: false, state: 'idle', status: null, muted: false, audio: null,
    speakToken: 0, turnToken: 0, pttToken: 0, conversationId: '', model: '',
  };
  const overlay = $('#voiceOverlay');
  const vStatus = $('#voiceStatus'), vLine = $('#voiceLine'), vUser = $('#voiceUser'), vHint = $('#voiceHint');
  const vBars = overlay ? $$('.voice-orb i', overlay) : [];
  let raf = 0;

  function setState(state, status, hint) {
    call.state = state;
    if (overlay) overlay.dataset.state = state;
    if (status !== undefined && vStatus) vStatus.textContent = status;
    if (hint !== undefined && vHint) vHint.textContent = hint;
  }
  function orbTick(time) {
    if (!call.open) return;
    vBars.forEach((bar, i) => {
      const center = 1 - Math.abs(i - 4) / 5.2;
      let v;
      if (call.state === 'speaking') v = .22 + .78 * center * Math.abs(Math.sin(time / 190 + i * .85));
      else if (call.state === 'listening') v = .30 + .70 * center * (0.10 + 0.08 * Math.sin(time / 520 + i * 1.3));
      else if (call.state === 'thinking') v = .30 + .38 * center * (0.5 + 0.5 * Math.sin(time / 340 - i * .7));
      else v = .30 + .16 * center * (0.5 + 0.5 * Math.sin(time / 700 + i));
      bar.style.transform = 'scaleY(' + Math.max(.08, Math.min(1, v)).toFixed(3) + ')';
    });
    raf = requestAnimationFrame(orbTick);
  }

  function fillSettings() {
    const st = call.status;
    if (!st) return;
    $$('#vsMode button').forEach((b) => b.classList.toggle('on', b.dataset.v === st.mode));
    $$('#vsRate button').forEach((b) => b.classList.toggle('on', Number(b.dataset.v) === Number(st.rate)));
    const select = $('#vsVoice');
    if (select) {
      select.innerHTML = (st.presets || []).map((p) =>
        '<option value="' + esc(p.id) + '"' + (p.id === st.voice_id ? ' selected' : '') +
        (p.available ? '' : ' disabled') + '>' + esc(p.label) + (p.available ? '' : '（即将推出）') + '</option>').join('');
    }
    const stt = $('#vsSttEngine');
    if (stt) stt.textContent = st.recognition_engine + (st.recognition_note ? ' · ' + st.recognition_note : '');
    const note = $('#vsEngineNote');
    if (note) note.textContent = st.tts_engine_note || '';
    const modelState = $('#vsModelState');
    if (modelState) modelState.textContent = '即将推出 · 当前用系统语音';
    const meta = $('#vsModelMeta');
    if (meta) meta.textContent = '大肥鱼克隆音色约 9GB、许可不许随包分发，CPU 生成一句话约 15 分钟；VoxCPM2 尚未打包。通话与听写走 Windows 系统语音（离线），无需下载。';
    const bar = $('#vsModelBar'); if (bar) bar.style.width = '0%';
    const dl = $('#vsModelDownload'); if (dl) { dl.disabled = true; dl.textContent = '即将推出'; }
    const cancel = $('#vsModelCancel'); if (cancel) cancel.disabled = true;
    const del = $('#vsModelDelete'); if (del) del.disabled = true;
    const top = $('#vtModelLabel');
    if (top) top.textContent = '研伴 · 系统语音' + (st.voice_id ? ' · ' + st.voice_id : '');
    const pill = $('#voiceModelPill');
    if (pill) pill.textContent = (window.state && window.state.model) || '当前模型';
  }

  function playAudio(result) {
    return new Promise((resolve) => {
      try {
        const audio = new Audio('data:' + result.mime + ';base64,' + result.base64);
        call.audio = audio;
        let settled = false;
        const finish = () => { if (!settled) { settled = true; resolve(); } };
        audio.onended = finish;
        audio.onerror = finish;
        audio.play().catch(finish);
        setTimeout(finish, Math.max(2500, (result.size || 0) / 32));
      } catch (e) { resolve(); }
    });
  }
  function stopAudio() {
    if (call.audio) { try { call.audio.pause(); } catch (e) { /* ignore */ } call.audio = null; }
  }
  const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
  function speakable(text) {
    return String(text || '')
      .replace(/```[\s\S]*?```/g, '（代码已省略）')
      .replace(/[#>*`_~|]/g, '')
      .replace(/\[(.*?)\]\(.*?\)/g, '$1')
      .replace(/\s+/g, ' ').trim().slice(0, 900);
  }

  async function speak(text) {
    if (!call.open || !text) return;
    stopDictation(); // 先停识别，避免把自己的声音听进去
    const token = ++call.speakToken;
    setState('speaking', '研伴正在说话', '点按任意处打断');
    if (vLine) vLine.textContent = text;
    try {
      const result = await voicePost({ action: 'tts', text: speakable(text) || '回复内容已显示在对话里。' });
      if (token !== call.speakToken || !call.open) return;
      await playAudio(result);
    } catch (e) {
      if (token !== call.speakToken || !call.open) return;
      if (vHint) vHint.textContent = '语音合成失败：' + String(e && e.message || e);
      await sleep(Math.min(6000, 900 + text.length * 60));
    }
    if (!call.open || token !== call.speakToken) return;
    startListening();
  }

  async function startListening() {
    if (!call.open || call.muted) return;
    const st = call.status;
    if (st && st.mode === 'ptt') { setState('idle', '按住麦克风说话', '松开后我来回答'); return; }
    if (!st || !st.recognition_available) {
      setState('idle', '当前没有可用的中文语音识别', (st && st.recognition_note) || '可在下方打字继续');
      const fb = $('#voiceFallback'); if (fb) fb.classList.add('on');
      return;
    }
    setState('listening', '我在听', '直接说话就行，说完我来回答');
    try {
      await startDictation({
        onPartial: (text) => { if (vLine) vLine.textContent = '听到：' + text; },
        onResult: (text, confidence) => {
          stopDictation();
          if (confidence > 0 && confidence < 0.25) {
            setState('idle', '没听清', '刚才那句识别把握太低，请再说一遍');
            setTimeout(startListening, 600);
            return;
          }
          handleTurn(text);
        },
        onError: (reason) => {
          if (!call.open) return;
          setState('idle', '语音识别不可用', reason || '可在下方打字继续');
          const fb = $('#voiceFallback'); if (fb) fb.classList.add('on');
        },
      });
    } catch (e) {
      setState('idle', '语音识别启动失败', String(e && e.message || e));
      const fb = $('#voiceFallback'); if (fb) fb.classList.add('on');
    }
  }

  async function chatReply(text) {
    const post = async (body) => {
      const reply = await fetch('/migration/chat', {
        method: 'POST', headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body), cache: 'no-store',
      });
      const data = await reply.json().catch(() => ({}));
      if (!reply.ok) throw new Error(data.error || ('对话服务未响应（HTTP ' + reply.status + '）'));
      return data;
    };
    if (!call.model) {
      const models = await post({ action: 'models' }).catch(() => []);
      call.model = (models || []).includes('compatible') ? 'compatible' : 'fixture';
    }
    if (!call.conversationId) {
      const conv = await post({ action: 'create' });
      call.conversationId = conv.id;
    }
    const conv = await post({ action: 'send', id: call.conversationId, model: call.model, text });
    const msgs = conv.messages || [];
    const last = msgs.slice().reverse().find((m) => m.role === 'assistant');
    if (!last) throw new Error('没有拿到回复');
    return last.content;
  }

  async function handleTurn(text) {
    if (!call.open) return;
    const token = ++call.turnToken;
    text = String(text || '').trim();
    if (!text) { startListening(); return; }
    if (vUser) { vUser.textContent = text; vUser.classList.add('on'); }
    if (vLine) vLine.textContent = '';
    setState('thinking', '思考中', '');
    try {
      const reply = await chatReply(text);
      if (!call.open || token !== call.turnToken) return;
      if (vUser) vUser.classList.remove('on');
      speak(reply);
    } catch (e) {
      if (!call.open || token !== call.turnToken) return;
      if (vUser) vUser.classList.remove('on');
      speak('抱歉，刚才没有发出去：' + String(e && e.message || e));
    }
  }

  async function openCall() {
    if (call.open) return;
    if (composerDictation) { toast('听写开着，先点麦克风停止再通话'); return; }
    call.open = true;
    call.muted = false;
    if (overlay) { overlay.hidden = false; requestAnimationFrame(() => overlay.classList.add('open')); }
    if (vUser) { vUser.textContent = ''; vUser.classList.remove('on'); }
    if (vLine) vLine.textContent = '';
    const fb = $('#voiceFallback'); if (fb) fb.classList.remove('on');
    const mic = $('#voiceMic'); if (mic) mic.classList.remove('muted');
    cancelAnimationFrame(raf); raf = requestAnimationFrame(orbTick);
    setState('idle', '正在连接…', '');
    try { call.status = await callStatus(); } catch (e) { call.status = null; }
    fillSettings();
    if (!call.open) return;
    if (call.status && !call.status.tts_available) {
      setState('idle', '语音合成不可用', call.status.tts_engine_note || '可在下方打字继续');
      if (fb) fb.classList.add('on');
      startListening();
      return;
    }
    speak('我在。想聊什么，直接说就行。');
  }
  function closeCall() {
    if (!call.open) return;
    call.open = false;
    call.turnToken += 1;
    call.speakToken += 1;
    stopDictation();
    stopAudio();
    cancelAnimationFrame(raf);
    const panel = $('#voiceSettings'); if (panel) panel.classList.remove('open');
    if (overlay) { overlay.classList.remove('open'); setTimeout(() => { overlay.hidden = true; }, 280); }
    setState('idle', '', '');
  }
  function interrupt() {
    if (call.state !== 'speaking') return false;
    call.speakToken += 1;
    call.turnToken += 1;
    stopAudio();
    setState('idle', '我在听', '点按已打断');
    startListening();
    return true;
  }

  /* ================= 浮层控件 ================= */
  if (overlay) {
    overlay.addEventListener('click', (event) => {
      if (event.target.closest('#voiceSettings') || event.target.closest('.voice-top') ||
          event.target.closest('.voice-bottom') || event.target.closest('.voice-fallback')) return;
      interrupt();
    });
  }
  const stage = $('#voiceStage');
  if (stage) stage.addEventListener('pointerdown', (event) => { event.preventDefault(); interrupt(); }, true);
  const exitBtn = $('#voiceExit');
  if (exitBtn) exitBtn.onclick = (e) => { e.stopPropagation(); closeCall(); };
  const micBtn = $('#voiceMic');
  if (micBtn) {
    micBtn.onclick = (e) => {
      e.stopPropagation();
      if (call.status && call.status.mode === 'ptt') return; // 按住模式走 pointer 事件
      call.muted = !call.muted;
      micBtn.classList.toggle('muted', call.muted);
      if (call.muted) { stopDictation(); setState('idle', '已静音', '点麦克风恢复'); }
      else startListening();
    };
    micBtn.onpointerdown = (e) => {
      if (!call.status || call.status.mode !== 'ptt') return;
      e.preventDefault(); e.stopPropagation();
      call.muted = false;
      startListeningPTT();
    };
    micBtn.onpointerup = (e) => {
      if (!call.status || call.status.mode !== 'ptt') return;
      e.preventDefault(); e.stopPropagation();
      // 松开后等引擎把整句识别完（onResult 自动发送），超时没结果再停，
      // 不能立刻杀引擎丢掉尾句。
      setState('thinking', '正在识别…', '');
      const waitToken = ++call.pttToken;
      setTimeout(() => {
        if (waitToken === call.pttToken && call.state === 'thinking') {
          stopDictation();
          setState('idle', '按住麦克风说话', '没听到完整句子，请再按住说一遍');
        }
      }, 3500);
    };
  }
  async function startListeningPTT() {
    if (!call.open) return;
    if (!call.status || !call.status.recognition_available) {
      setState('idle', '当前没有可用的中文语音识别', (call.status && call.status.recognition_note) || '可在下方打字继续');
      const fb = $('#voiceFallback'); if (fb) fb.classList.add('on');
      return;
    }
    setState('listening', '正在听', '松开后我来回答');
    try {
      await startDictation({
        onPartial: (text) => { if (vLine) vLine.textContent = '听到：' + text; },
        onResult: (text, confidence) => {
          call.pttToken += 1;
          stopDictation();
          if (confidence > 0 && confidence < 0.25) { setState('idle', '没听清', '请按住麦克风再说一遍'); return; }
          handleTurn(text);
        },
        onError: (reason) => { if (call.open) setState('idle', '语音识别不可用', reason || '可在下方打字继续'); },
      });
    } catch (e) {
      setState('idle', '语音识别启动失败', String(e && e.message || e));
    }
  }
  const plusBtn = $('#voicePlus');
  if (plusBtn) plusBtn.onclick = (e) => {
    e.stopPropagation();
    closeCall();
    const input = $('#homeComposerWrap input[type=file]:not([webkitdirectory]), #dockComposerWrap input[type=file]:not([webkitdirectory])');
    if (input) input.click();
  };
  const pill = $('#voiceModelPill');
  if (pill) pill.onclick = (e) => { e.stopPropagation(); toast('当前模型：' + pill.textContent + '（可在输入框下方切换）'); };
  const gear = $('#voiceGear');
  if (gear) gear.onclick = (e) => {
    e.stopPropagation();
    const panel = $('#voiceSettings');
    if (!panel) return;
    const open = panel.classList.toggle('open');
    gear.setAttribute('aria-expanded', open ? 'true' : 'false');
  };
  const settings = $('#voiceSettings');
  if (settings) {
    settings.addEventListener('click', async (event) => {
      const modeBtn = event.target.closest('#vsMode button');
      const rateBtn = event.target.closest('#vsRate button');
      try {
        if (modeBtn) {
          await voicePost({ action: 'set', mode: modeBtn.dataset.v });
          call.status = await callStatus(); fillSettings(); toast('说话方式已保存');
        } else if (rateBtn) {
          await voicePost({ action: 'set', rate: Number(rateBtn.dataset.v) });
          call.status = await callStatus(); fillSettings(); toast('语速已保存');
        } else if (event.target.closest('#vsPreview')) {
          const result = await voicePost({ action: 'preview' });
          if (call.state !== 'speaking') await playAudio(result);
        }
      } catch (e) { toast(String(e && e.message || e)); }
    });
    settings.addEventListener('change', async (event) => {
      if (event.target.id !== 'vsVoice') return;
      try {
        await voicePost({ action: 'set', voice_id: event.target.value });
        call.status = await callStatus(); fillSettings(); toast('音色已保存（重启后保持）');
      } catch (e) { toast(String(e && e.message || e)); fillSettings(); }
    });
  }
  const micSettings = $('#voiceMicSettings');
  if (micSettings) micSettings.onclick = () => {
    voicePost({ action: 'open-mic-settings' }).catch((e) => toast(String(e && e.message || e)));
  };
  const fallback = $('#voiceFallback');
  if (fallback) fallback.onsubmit = (event) => {
    event.preventDefault();
    const input = $('#voiceFallbackInput');
    const text = input ? input.value.trim() : '';
    if (!text) return;
    input.value = '';
    handleTurn(text);
  };
  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape' && call.open) { event.preventDefault(); closeCall(); }
  }, true);
  document.addEventListener('click', (event) => {
    if (!event.target.closest('#voiceSettings') && !event.target.closest('#voiceGear')) {
      const panel = $('#voiceSettings'); if (panel) panel.classList.remove('open');
    }
  }, true);

  window.__yanbanVoice = {
    openCall, closeCall,
    isCallOpen: () => call.open,
    toggleComposerDictation,
    // 协作输入框听写：handlers 同 startDictation，返回停止函数。
    async dictate(handlers) {
      if (call.open) throw new Error('语音对话开着，先结束语音对话再听写');
      await startDictation(handlers);
      return stopDictation;
    },
    stopDictation,
    status: callStatus,
  };
  document.documentElement.dataset.yanbanVoice = 'ready';
})();
