'use strict';
const test = require('node:test');
const assert = require('node:assert/strict');
const { createService } = require('../lib/service');
const { createMemoryStore, createFakeMailer, ok } = require('./helpers');
const hasher = require('../lib/hasher');

const BOX = '0123456789abcdef0123456789abcdef';
const CIPHER = Buffer.from('opaque-noise-ciphertext-frame').toString('base64');

function createRelayService(clock) {
  const store = createMemoryStore();
  const service = createService({
    store, hasher, mailer: createFakeMailer(),
    publicBaseUrl: 'https://example.test',
    now: () => clock.now
  });
  return { store, service };
}

test('中继信箱：密文存取、端隔离与确认删除', async () => {
  const clock = { now: 1_000_000 };
  const { service } = createRelayService(clock);
  await ok(service, 'relay_put', { box: BOX, from: 'c', sid: 'aabbccdd', seq: 1, data: CIPHER });
  const polled = await ok(service, 'relay_poll', { box: BOX, side: 'h' });
  assert.equal(polled.frames.length, 1);
  assert.equal(polled.frames[0].data, CIPHER);
  assert.equal(polled.frames[0].sid, 'aabbccdd');
  const hostSide = await ok(service, 'relay_poll', { box: BOX, side: 'c' });
  assert.equal(hostSide.frames.length, 0);
  const acked = await ok(service, 'relay_ack', { box: BOX, ids: [polled.frames[0].id] });
  assert.equal(acked.acked, 1);
  const after = await ok(service, 'relay_poll', { box: BOX, side: 'h' });
  assert.equal(after.frames.length, 0);
});

test('中继信箱：在线状态与 10 分钟过期', async () => {
  const clock = { now: 2_000_000 };
  const { service } = createRelayService(clock);
  const first = await ok(service, 'relay_claim', { box: BOX, side: 'h' });
  assert.equal(first.peer_online, false);
  const second = await ok(service, 'relay_ping', { box: BOX, side: 'c' });
  assert.equal(second.peer_online, true);
  await ok(service, 'relay_put', { box: BOX, from: 'c', sid: 'aabbccdd', seq: 1, data: CIPHER });
  clock.now += 10 * 60 * 1000 + 1;
  const expired = await ok(service, 'relay_poll', { box: BOX, side: 'h' });
  assert.equal(expired.frames.length, 0);
  const offline = await ok(service, 'relay_claim', { box: BOX, side: 'h' });
  assert.equal(offline.peer_online, false);
});

test('中继信箱：拒绝非法标识与载荷', async () => {
  const clock = { now: 3_000_000 };
  const { service } = createRelayService(clock);
  const badBox = await service.handle({ action: 'relay_put', box: 'not-a-box', from: 'c', data: CIPHER }, {});
  assert.equal(badBox.ok, false);
  assert.equal(badBox.error.code, 'RELAY_BOX_INVALID');
  const badSide = await service.handle({ action: 'relay_poll', box: BOX, side: 'x' }, {});
  assert.equal(badSide.ok, false);
  assert.equal(badSide.error.code, 'RELAY_SIDE_INVALID');
  const badData = await service.handle({ action: 'relay_put', box: BOX, from: 'c', data: 'not base64!' }, {});
  assert.equal(badData.ok, false);
  assert.equal(badData.error.code, 'RELAY_DATA_INVALID');
  // 兼容旧 hex sid，并允许远程 MCP 帧的 mcp+hex sid。
  await ok(service, 'relay_put', { box: BOX, from: 'c', sid: '0123abcd', seq: 1, data: CIPHER });
  await ok(service, 'relay_put', { box: BOX, from: 'c', sid: 'mcp0123456789abcdef', seq: 1, data: CIPHER });
  const badSid = await service.handle({ action: 'relay_put', box: BOX, from: 'c', sid: 'mcpNOTHEX', seq: 1, data: CIPHER }, {});
  assert.equal(badSid.ok, false);
  assert.equal(badSid.error.code, 'RELAY_SID_INVALID');
});
