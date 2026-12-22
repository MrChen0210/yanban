'use strict';
const { createService } = require('../lib/service');
const hasher = require('../lib/hasher');

function createMemoryStore() {
  const users = new Map();
  const sessions = new Map();
  const scenes = new Map();
  const emails = new Map();
  const memories = new Map();
  const shares = new Map();
  let userSeq = 0;
  return {
    users, sessions, scenes, emails, memories, shares,
    async findUserByAccount(account) {
      for (const user of users.values()) if (user.account && user.account === account) return user;
      return null;
    },
    async findUserByOpenid(openid) {
      for (const user of users.values()) if (user.openid && user.openid === openid) return user;
      return null;
    },
    async getUser(id) { return users.get(id) || null; },
    async createUser(data) {
      const id = 'user-' + (++userSeq);
      const user = { _id: id, ...data };
      users.set(id, user);
      return user;
    },
    async updateUser(id, patch) {
      const user = users.get(id);
      if (!user) return null;
      Object.assign(user, patch);
      return user;
    },
    async saveScene(doc) { scenes.set(doc._id, { ...doc }); },
    async getScene(scene) { return scenes.get(scene) || null; },
    async updateScene(scene, patch) { Object.assign(scenes.get(scene), patch); },
    async createSession(doc) { sessions.set(doc.access_hash, { ...doc }); },
    async getSessionByAccessHash(hash) { return sessions.get(hash) || null; },
    async getSessionByRefreshHash(hash) {
      for (const session of sessions.values()) if (session.refresh_hash === hash) return session;
      return null;
    },
    async deleteSession(refreshHash) {
      for (const [key, session] of sessions) if (session.refresh_hash === refreshHash) sessions.delete(key);
    },
    async createEmailToken(doc) { emails.set(doc._id, { ...doc }); },
    async getEmailToken(hash) { return emails.get(hash) || null; },
    async updateEmailToken(hash, patch) { Object.assign(emails.get(hash), patch); },
    async deleteEmailToken(hash) { emails.delete(hash); },
    async pullMemories(userId, since) {
      return Array.from(memories.values()).filter((item) => item.userId === userId && item.revision > since);
    },
    async getMemory(userId, syncId) {
      for (const item of memories.values()) if (item.userId === userId && item.sync_id === syncId) return item;
      return null;
    },
    async upsertMemory(userId, item, revision) {
      memories.set(userId + '_' + item.sync_id, { ...item, userId, revision });
    },
    async saveArtifactShare(doc) { shares.set(doc.token, { ...doc }); },
    async getArtifactShare(token) { return shares.get(token) || null; },
    async revokeArtifactShare(userId, artifactId) {
      for (const share of shares.values()) if (share.user_id === userId && share.artifact_id === artifactId) share.enabled = false;
    },
    async uploadAvatar(userId, extension, buffer) { return 'cloud://avatar/' + userId + '.' + extension + '/' + buffer.length; },
    async downloadAvatar() { return Buffer.from('fake-avatar-bytes'); },
    async createMiniProgramCode(scene) { return Buffer.from('mini-code-' + scene); }
  };
}

function createFakeMailer() {
  return {
    configured: true,
    sent: [],
    async send(message) { this.sent.push(message); }
  };
}

function createTestService() {
  const store = createMemoryStore();
  const mailer = createFakeMailer();
  const service = createService({ store, hasher, mailer, publicBaseUrl: 'https://example.test' });
  return { store, mailer, service };
}

async function ok(service, action, payload, context) {
  const result = await service.handle({ action, ...(payload || {}) }, context || {});
  if (!result.ok) throw new Error('expected ok, got ' + JSON.stringify(result));
  return result.data;
}

module.exports = { createMemoryStore, createFakeMailer, createTestService, ok };
