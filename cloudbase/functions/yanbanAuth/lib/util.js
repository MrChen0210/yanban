'use strict';
const crypto = require('crypto');

class CloudError extends Error {
  constructor(code, message, status = 400) {
    super(message || code);
    this.code = code;
    this.status = status;
  }
}

function sha256Hex(value) {
  return crypto.createHash('sha256').update(value).digest('hex');
}

function randomHex(bytes) {
  return crypto.randomBytes(bytes).toString('hex');
}

function maskEmail(email) {
  const value = String(email || '').trim();
  const at = value.indexOf('@');
  if (at <= 0) return '';
  const local = value.slice(0, at);
  const domain = value.slice(at + 1);
  const stars = '*'.repeat(Math.min(4, Math.max(1, local.length - 1)));
  return local[0] + stars + '@' + domain;
}

function maskPhone(phone) {
  const value = String(phone || '').replace(/\D/g, '');
  if (value.length < 7) return '';
  return value.slice(0, 3) + '****' + value.slice(-4);
}

function validateEmail(email) {
  const value = String(email || '').trim();
  if (value.length < 5 || value.length > 254 || value.includes('..')) throw new CloudError('INVALID_EMAIL', '邮箱格式不正确');
  const match = /^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(value);
  if (!match) throw new CloudError('INVALID_EMAIL', '邮箱格式不正确');
  return value.toLowerCase();
}

function validateAccount(account) {
  const value = String(account || '').trim();
  if (value.length < 4 || value.length > 64 || /[\u0000-\u001f\u007f]/.test(value)) {
    throw new CloudError('INVALID_ACCOUNT', '账号须为 4–64 个可见字符');
  }
  return value;
}

function validatePassword(password) {
  const value = String(password || '');
  if (value.length < 8 || value.length > 256) throw new CloudError('INVALID_PASSWORD', '密码至少 8 位');
  return value;
}

function nowMs() {
  return Date.now();
}

function requireString(value, name, maxLen) {
  const text = String(value == null ? '' : value);
  if (!text.trim() || text.length > maxLen || /[\u0000-\u001f]/.test(text)) {
    throw new CloudError('INVALID_FIELD', name + ' 无效');
  }
  return text;
}

module.exports = {
  CloudError, sha256Hex, randomHex, maskEmail, maskPhone,
  validateEmail, validateAccount, validatePassword, nowMs, requireString
};
