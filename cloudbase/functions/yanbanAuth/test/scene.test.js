'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createTestService, ok } = require('./helpers');

test('微信 scene 状态机：待确认 → 已确认 → 已用，过期清晰报错', async () => {
  const { service } = createTestService();
  const scene = await ok(service, 'wechat_scene_create', {});
  assert.equal(scene.qr_scene.length, 24);
  assert.ok(scene.qr_image.startsWith('data:image/png;base64,'));
  assert.ok(scene.expires_at_ms > Date.now());
  const pending = await ok(service, 'wechat_poll', { qr_scene: scene.qr_scene, poll_token: scene.poll_token });
  assert.equal(pending.status, 'pending');
  const confirmed = await ok(service, 'wechat_confirm', { qr_scene: scene.qr_scene, login_code: 'scene-code-1' }, { OPENID: 'openid-scene-code-1' });
  assert.equal(confirmed.status, 'confirmed');
  const poll = await ok(service, 'wechat_poll', { qr_scene: scene.qr_scene, poll_token: scene.poll_token });
  assert.equal(poll.status, 'confirmed');
  assert.ok(poll.session.access_token);
  const reused = await service.handle({ action: 'wechat_poll', qr_scene: scene.qr_scene, poll_token: scene.poll_token }, {});
  assert.equal(reused.ok, false);
  assert.equal(reused.error.code, 'SCENE_USED');
});

test('错误 poll_token 与过期 scene 被拒绝', async () => {
  const { service, store } = createTestService();
  const scene = await ok(service, 'wechat_scene_create', {});
  const bad = await service.handle({ action: 'wechat_poll', qr_scene: scene.qr_scene, poll_token: 'bad-token' }, {});
  assert.equal(bad.ok, false);
  assert.equal(bad.error.code, 'SCENE_EXPIRED');
  const row = Array.from(store.scenes.values())[0];
  row.expires_at_ms = Date.now() - 1;
  const expired = await service.handle({ action: 'wechat_poll', qr_scene: scene.qr_scene, poll_token: scene.poll_token }, {});
  assert.equal(expired.ok, false);
  assert.equal(expired.error.code, 'SCENE_EXPIRED');
  assert.equal(row.status, 'expired');
});
