/* 附件（Go/Wails）：真读文件文本（txt/md/csv/json/log
 * 本地解码，docx 走后端 /migration/chat-docx 解析），发送时由
 * index 内联发送链以 attachments:[{name,text}] 交给后端（上限与后端一致：
 * 最多 4 个、单文件 6000 字节、总计 16000 字节）。不支持的类型如实
 * 标失败 chip，不假装已添加。 */
(() => {
  'use strict';
  const refs = []; // {name, text, failed}
  let pending = 0;
  const waiters = [];
  window.__yanbanAttachRefs = refs;

  function renderChips() {
    document.querySelectorAll('.chip-row').forEach((row) => {
      row.querySelectorAll('[data-att-chip]').forEach((el) => el.remove());
      refs.forEach((ref, i) => {
        const chip = document.createElement('span');
        chip.className = 'chip' + (ref.failed ? ' chip-failed' : '');
        chip.dataset.attChip = String(i);
        chip.dataset.label = ref.name;
        const label = document.createElement('span');
        label.className = 'chip-label';
        label.textContent = ref.failed ? ref.name + '（解析失败）' : ref.name;
        const x = document.createElement('button');
        x.className = 'chip-x';
        x.title = '移除';
        x.setAttribute('aria-label', '移除「' + ref.name + '」');
        x.textContent = '×';
        x.onclick = () => { refs.splice(i, 1); renderChips(); };
        chip.append(label, x);
        row.appendChild(chip);
      });
      row.classList.toggle('on', row.children.length > 0);
    });
  }

  const IMAGE_EXTS = ['png', 'jpg', 'jpeg', 'gif', 'webp', 'bmp'];
  async function readImage(file) {
    // 图片真落盘本机并以路径引用发送；当前模型通道不直接看图，
    // chip 与提示如实说明，不假装模型已看到图片内容。
    const buf = new Uint8Array(await file.arrayBuffer());
    let bin = '';
    for (let i = 0; i < buf.length; i += 0x8000) bin += String.fromCharCode.apply(null, buf.subarray(i, i + 0x8000));
    const reply = await fetch('/migration/attachment-add', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ name: file.name || '图片.png', base64: btoa(bin) }),
    });
    const data = await reply.json().catch(() => ({}));
    if (!reply.ok || data.ok === false) throw new Error(data.error || '图片保存失败');
    return { image: true, text: '【图片附件《' + data.name + '》，本机路径：' + data.path + '。当前模型通道不直接看图，需要看图请让助理用电脑操控打开该文件】' };
  }
  async function readFile(file) {
    const name = file.name || '附件';
    const ext = (name.split('.').pop() || '').toLowerCase();
    if (IMAGE_EXTS.includes(ext)) return readImage(file);
    if (!['txt', 'md', 'csv', 'json', 'log', 'docx'].includes(ext)) {
      throw new Error('不支持的附件类型（支持 txt/md/csv/json/log/docx 与常见图片）');
    }
    let text;
    if (ext === 'docx') {
      const reply = await fetch('/migration/chat-docx', {
        method: 'POST', headers: { 'Content-Type': 'application/octet-stream' },
        body: await file.arrayBuffer(),
      });
      if (!reply.ok) throw new Error('Word 文档解析失败');
      text = (await reply.json()).text || '';
    } else {
      text = new TextDecoder('utf-8', { fatal: true }).decode(await file.arrayBuffer());
    }
    if (!text.trim()) throw new Error('附件内容为空');
    if (new TextEncoder().encode(text).length > 6000) {
      throw new Error('附件超过 6000 字节上限，请拆分或节选后再添加');
    }
    return text;
  }

  // 双击关联文件启动时后端读回的 {name, text} 直接进附件 chip。
  window.__yanbanAddAttachment = function (att) {
    if (!att || !att.name || !att.text) return false;
    if (refs.filter((r) => !r.failed).length >= 4) {
      if (typeof toast === 'function') toast('附件最多 4 个，先移除一些再添加');
      return false;
    }
    refs.push({ name: att.name, text: att.text, failed: false });
    renderChips();
    return true;
  };

  window.__yanbanAttachAddFiles = async function (files) {
    let added = 0;
    for (const file of Array.from(files || [])) {
      if (refs.filter((r) => !r.failed).length >= 4) {
        if (typeof toast === 'function') toast('附件最多 4 个，先移除一些再添加');
        break;
      }
      const ref = { name: file.name || '附件', text: '', failed: false };
      refs.push(ref);
      pending++;
      renderChips();
      try {
        ref.text = await readFile(file);
        const total = refs.filter((r) => !r.failed)
          .reduce((n, r) => n + new TextEncoder().encode(r.text).length, 0);
        if (total > 16000) throw new Error('附件总大小超过 16000 字节上限');
        added++;
      } catch (e) {
        ref.failed = true;
        ref.text = '';
        if (typeof toast === 'function') toast('附件「' + ref.name + '」添加失败：' + (e.message || e));
      } finally {
        pending--;
        renderChips();
        if (!pending) waiters.splice(0).forEach((fn) => fn());
      }
    }
    return added;
  };
  window.__yanbanAttachPending = () => pending;
  window.__yanbanAttachWaitIdle = () => pending
    ? new Promise((resolve) => waiters.push(resolve))
    : Promise.resolve();
  window.__yanbanAttachFailed = () => refs.filter((r) => r.failed).map((r) => r.name);
  window.__yanbanAttachCompose = (text) => ({ text, refs: refs.filter((r) => !r.failed) });
  window.__yanbanAttachCommit = (used) => {
    (used || []).forEach((ref) => {
      const i = refs.indexOf(ref);
      if (i >= 0) refs.splice(i, 1);
    });
    renderChips();
  };
  window.__yanbanAttachList = () => refs.filter((r) => !r.failed)
    .map((r) => ({ name: r.name, text: r.text }));

  // 启动文件/文件关联引用：后端已提取文本，直接入附件队列。
  window.__yanbanAddAttachment = function (result) {
    if (!result || !result.name || !result.text) return false;
    if (refs.filter((r) => !r.failed).length >= 4) {
      if (typeof toast === 'function') toast('附件最多 4 个，先移除一些再添加');
      return false;
    }
    const text = String(result.text);
    if (new TextEncoder().encode(text).length > 6000) {
      if (typeof toast === 'function') toast('附件「' + result.name + '」超过 6000 字节上限，请拆分或节选后再添加');
      return false;
    }
    refs.push({ name: result.name, text, failed: false });
    renderChips();
    return true;
  };

  // 粘贴文件同样真添加（图片落盘本机以路径引用，见 readImage）。
  document.addEventListener('paste', (e) => {
    const files = Array.from((e.clipboardData && e.clipboardData.files) || []);
    if (!files.length) return;
    window.__yanbanAttachAddFiles(files);
  });
})();
