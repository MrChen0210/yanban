'use strict';
// SMTP mailer. Without SMTP_* configuration email requests fail explicitly;
// the function never pretends a verification mail was delivered.
function createMailer(env) {
  const host = env.SMTP_HOST;
  const port = Number(env.SMTP_PORT || 465);
  const user = env.SMTP_USER;
  const pass = env.SMTP_PASSWORD;
  const from = env.SMTP_FROM || user;
  const secure = String(env.SMTP_SECURE || 'true') !== 'false';
  if (!host || !user || !pass || !from) {
    return {
      configured: false,
      async send() { throw new Error('SMTP 未配置（SMTP_HOST/SMTP_USER/SMTP_PASSWORD/SMTP_FROM）'); }
    };
  }
  const nodemailer = require('nodemailer');
  const transporter = nodemailer.createTransport({ host, port, secure, auth: { user, pass } });
  return {
    configured: true,
    async send({ to, subject, text, html }) {
      await transporter.sendMail({ from, to, subject, text, html });
    }
  };
}

module.exports = { createMailer };
