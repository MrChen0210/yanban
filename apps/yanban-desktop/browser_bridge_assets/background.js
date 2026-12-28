/* 研伴浏览器桥：连接 127.0.0.1 本地桥，周期发送心跳与当前标签页标题。 */
importScripts('config.js');

let socket = null;
let heartbeat = null;

function detectBrowser() {
  const ua = (navigator.userAgent || '').toLowerCase();
  if (ua.includes('edg')) return 'edge';
  if (ua.includes('qqbrowser')) return 'qq';
  return 'chrome';
}

async function activeTabTitle() {
  try {
    const tabs = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
    return (tabs && tabs[0] && tabs[0].title) || '';
  } catch (error) {
    return '';
  }
}

function send(payload) {
  if (socket && socket.readyState === WebSocket.OPEN) {
    socket.send(JSON.stringify(payload));
  }
}

function startHeartbeat() {
  if (heartbeat) clearInterval(heartbeat);
  heartbeat = setInterval(async () => {
    send({
      type: 'heartbeat',
      browser: detectBrowser(),
      version: chrome.runtime.getManifest().version,
      tab_title: await activeTabTitle()
    });
  }, 3000);
}

async function connect() {
  const config = self.YANBAN_BRIDGE;
  if (!config || !config.port || !config.token) return;
  try {
    socket = new WebSocket('ws://127.0.0.1:' + config.port + '/bridge?token=' + encodeURIComponent(config.token));
  } catch (error) {
    setTimeout(connect, 2000);
    return;
  }
  socket.onopen = async () => {
    send({
      type: 'hello',
      browser: detectBrowser(),
      version: chrome.runtime.getManifest().version,
      tab_title: await activeTabTitle()
    });
    startHeartbeat();
  };
  socket.onclose = () => {
    if (heartbeat) {
      clearInterval(heartbeat);
      heartbeat = null;
    }
    setTimeout(connect, 2000);
  };
  socket.onerror = () => {
    try { socket.close(); } catch (error) { /* already closed */ }
  };
}

chrome.runtime.onStartup.addListener(connect);
chrome.runtime.onInstalled.addListener(connect);
chrome.action.onClicked.addListener(connect);
connect();
