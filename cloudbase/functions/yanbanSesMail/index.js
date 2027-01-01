'use strict';
// CloudBase entry for yanbanSesMail (MODE=api) and yanbanSesInbound (MODE=inbound).
// Returns real HTTP status codes (200/401/403/404/500) where gateway preserves them,
// and plain JSON bodies that CloudBase HTTP gateway also forwards intact.

const cloud = require('@cloudbase/node-sdk');
const { createSesMailService } = require('./lib/service');

let service = null;
function getService() {
  if (!service) {
    const app = cloud.init({ env: cloud.SYMBOL_CURRENT_ENV });
    service = createSesMailService({ db: app.database(), env: process.env });
  }
  return service;
}

exports.main = async (event) => {
  try {
    return await getService().handle(event || {});
  } catch (err) {
    console.error('yanbanSesMail fatal:', err && err.stack || err);
    return {
      statusCode: 500,
      headers: { 'content-type': 'application/json; charset=utf-8' },
      body: JSON.stringify({ ok: false, error: { code: 'INTERNAL', message: '云端处理异常' } })
    };
  }
};
