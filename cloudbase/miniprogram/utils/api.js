const ENDPOINT = 'https://horizontal-louse-d8e6fdbf5c6bd9d-1317231487.ap-shanghai.app.tcloudbase.com/yanbanAuth';
const SESSION_KEY = 'yanban_session';

function makeError(code, message) {
  const error = new Error(message || '请求失败');
  error.code = code || 'UNKNOWN';
  return error;
}

function getSession() {
  try {
    return wx.getStorageSync(SESSION_KEY) || null;
  } catch (error) {
    return null;
  }
}

function saveSession(session) {
  if (!session || !session.access_token) return null;
  const stored = {
    access_token: session.access_token,
    refresh_token: session.refresh_token || '',
    expires_at_ms: session.expires_at_ms || 0,
    user: session.user || {}
  };
  try { wx.setStorageSync(SESSION_KEY, stored); } catch (error) {}
  return stored;
}

function updateUser(user) {
  const session = getSession();
  if (!session) return;
  session.user = user || {};
  try { wx.setStorageSync(SESSION_KEY, session); } catch (error) {}
}

function clearSession() {
  try { wx.removeStorageSync(SESSION_KEY); } catch (error) {}
}

function callRaw(action, data, token) {
  return new Promise((resolve, reject) => {
    const body = Object.assign({ action }, data || {});
    if (token) body.access_token = token;
    const header = { 'content-type': 'application/json' };
    if (token) header.Authorization = 'Bearer ' + token;
    wx.request({
      url: ENDPOINT,
      method: 'POST',
      data: body,
      header,
      timeout: 15000,
      success(res) {
        if (res.statusCode === 404) {
          reject(makeError('NOT_DEPLOYED', '服务暂时不可用，请稍后重试'));
          return;
        }
        const payload = res.data;
        if (payload && payload.ok) {
          resolve(payload.data || {});
          return;
        }
        const error = (payload && payload.error) || {};
        reject(makeError(error.code || ('HTTP_' + res.statusCode), error.message || '请求失败，请稍后重试'));
      },
      fail() {
        reject(makeError('NETWORK', '无法连接服务，请检查网络后重试'));
      }
    });
  });
}

function ensureToken(forceRefresh) {
  const session = getSession();
  if (!session || !session.access_token) {
    return Promise.reject(makeError('SESSION_EXPIRED', '请先登录'));
  }
  if (!forceRefresh && Number(session.expires_at_ms || 0) > Date.now() + 60000) {
    return Promise.resolve(session.access_token);
  }
  if (!session.refresh_token) {
    return Promise.reject(makeError('SESSION_EXPIRED', '登录已过期，请重新登录'));
  }
  return callRaw('refresh', { refresh_token: session.refresh_token }, null)
    .then((data) => {
      saveSession(data);
      return data.access_token;
    })
    .catch(() => {
      clearSession();
      throw makeError('SESSION_EXPIRED', '登录已过期，请重新登录');
    });
}

function goLogin() {
  wx.reLaunch({ url: '/pages/login/login' });
}

function callAuth(action, data) {
  let attempt = (token) => callRaw(action, data, token);
  return ensureToken(false)
    .then(attempt)
    .catch((error) => {
      if (error && (error.code === 'SESSION_EXPIRED' || error.code === 'INVALID_TOKEN')) {
        return ensureToken(true).then(attempt);
      }
      throw error;
    })
    .catch((error) => {
      if (error && (error.code === 'SESSION_EXPIRED' || error.code === 'INVALID_TOKEN')) {
        clearSession();
        goLogin();
      }
      throw error;
    });
}

function callPublic(action, data) {
  return callRaw(action, data, null);
}

function isLoggedIn() {
  const session = getSession();
  return Boolean(session && session.access_token);
}

module.exports = {
  ENDPOINT,
  getSession,
  saveSession,
  updateUser,
  clearSession,
  callPublic,
  callAuth,
  ensureToken,
  isLoggedIn,
  goLogin,
  makeError
};
