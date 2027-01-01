'use strict';
// Binary-safe multipart/form-data parser + lightweight MIME parser for SES inbound callbacks.
// No third-party dependency, so the function can be deployed with minimal node_modules.

function parseBoundary(contentType) {
  const m = /boundary\s*=\s*(?:"([^"]+)"|([^;,\s]+))/i.exec(String(contentType || ''));
  return m ? (m[1] || m[2]) : '';
}

function indexOfBuffer(haystack, needle, from) {
  if (!needle || needle.length === 0) return -1;
  return haystack.indexOf(needle, from || 0);
}

function parseMultipart(contentType, rawBody) {
  const boundary = parseBoundary(contentType);
  if (!boundary) throw new Error('multipart 缺少 boundary');
  const raw = Buffer.isBuffer(rawBody) ? rawBody : Buffer.from(rawBody || '', 'utf8');
  const delim = Buffer.from('--' + boundary, 'utf8');
  const fields = {};
  const files = {};
  let pos = raw.indexOf(delim);
  if (pos < 0) return { fields, files };
  let guard = 0;
  while (pos >= 0 && guard++ < 200) {
    let start = pos + delim.length;
    // Closing delimiter "--boundary--"
    if (raw.slice(start, start + 2).toString('latin1') === '--') break;
    // Skip CRLF or LF after delimiter
    if (raw.slice(start, start + 2).toString('latin1') === '\r\n') start += 2;
    else if (raw[start] === 0x0a) start += 1;
    let next = indexOfBuffer(raw, delim, start);
    if (next < 0) next = raw.length;
    // Part content ends before the CRLF preceding next delimiter
    let end = next;
    while (end > start && (raw[end - 1] === 0x0a || raw[end - 1] === 0x0d)) end -= 1;
    const part = raw.slice(start, end);
    pos = next;
    if (part.length === 0) continue;
    let sepIdx = part.indexOf('\r\n\r\n');
    let sepLen = 4;
    if (sepIdx < 0) { sepIdx = part.indexOf('\n\n'); sepLen = 2; }
    const headerBuf = sepIdx >= 0 ? part.slice(0, sepIdx) : part;
    const bodyBuf = sepIdx >= 0 ? part.slice(sepIdx + sepLen) : Buffer.alloc(0);
    const headers = {};
    headerBuf.toString('utf8').split(/\r?\n/).forEach((line) => {
      const idx = line.indexOf(':');
      if (idx > 0) headers[line.slice(0, idx).trim().toLowerCase()] = line.slice(idx + 1).trim();
    });
    const cd = headers['content-disposition'] || '';
    const nameM = /name\s*=\s*"([^"]*)"/i.exec(cd) || /name\s*=\s*([^;]+)/i.exec(cd);
    if (!nameM) continue;
    const name = nameM[1].trim();
    const fileM = /filename\s*=\s*"([^"]*)"/i.exec(cd) || /filename\s*=\s*([^;]+)/i.exec(cd);
    if (fileM) {
      const filename = decodeURIComponent(fileM[1].trim().replace(/^"(.*)"$/, '$1')).replace(/[^\w.\-\u4e00-\u9fa5 ]/g, '_').slice(0, 120) || 'attachment.bin';
      if (!files[name]) files[name] = [];
      files[name].push({ filename, contentType: headers['content-type'] || 'application/octet-stream', buffer: bodyBuf });
    } else {
      fields[name] = bodyBuf.toString('utf8');
    }
  }
  return { fields, files };
}

function decodeEncodedWord(s) {
  return String(s || '').replace(/=\?([^?]+)\?([bqBQ])\?([^?]+)\?=/g, (_, charset, enc, payload) => {
    try {
      if (enc.toUpperCase() === 'B') return Buffer.from(payload, 'base64').toString('utf8');
      const q = payload.replace(/_/g, ' ').replace(/=([0-9A-Fa-f]{2})/g, (m, h) => String.fromCharCode(parseInt(h, 16)));
      return Buffer.from(q, 'latin1').toString(/^gb/i.test(charset) ? 'utf8' : 'utf8');
    } catch (e) { return payload; }
  });
}

function decodeQuotedPrintable(str, charset) {
  const clean = String(str || '').replace(/=\r?\n/g, '');
  const buf = Buffer.from(clean.replace(/=([0-9A-Fa-f]{2})/g, (m, h) => String.fromCharCode(parseInt(h, 16))), 'latin1');
  try { return new TextDecoder(charset || 'utf-8').decode(buf); } catch (e) { return buf.toString('utf8'); }
}

function decodeBodyText(buf, headers) {
  const cte = String(headers['content-transfer-encoding'] || '').toLowerCase();
  const ctp = String(headers['content-type'] || '');
  const cm = /charset\s*=\s*"?([^";]+)"?/i.exec(ctp);
  const charset = cm ? cm[1].trim().toLowerCase() : 'utf-8';
  const decodeWithCharset = (b) => { try { return new TextDecoder(charset).decode(b); } catch (e) { return b.toString('utf8'); } };
  if (cte === 'base64') {
    try { return decodeWithCharset(Buffer.from(buf.toString('ascii').replace(/\s+/g, ''), 'base64')); } catch (e) { return ''; }
  }
  if (cte === 'quoted-printable') return decodeQuotedPrintable(buf.toString('utf8'), charset);
  return decodeWithCharset(buf);
}

function splitHeaderBody(buf) {
  let idx = buf.indexOf('\r\n\r\n');
  if (idx >= 0) return { head: buf.slice(0, idx), body: buf.slice(idx + 4) };
  idx = buf.indexOf('\n\n');
  if (idx >= 0) return { head: buf.slice(0, idx), body: buf.slice(idx + 2) };
  return { head: buf, body: Buffer.alloc(0) };
}

function parseHeaderLines(buf) {
  const text = buf.toString('utf8').replace(/\r?\n[ \t]+/g, ' ');
  const out = {};
  text.split(/\r?\n/).forEach((line) => {
    const i = line.indexOf(':');
    if (i > 0) out[line.slice(0, i).trim().toLowerCase()] = decodeEncodedWord(line.slice(i + 1).trim());
  });
  return out;
}

// Walk simple MIME tree (single part or multipart/*) to extract text and html.
function walkMime(raw, depth, acc) {
  if (depth > 6) return;
  const { head, body } = splitHeaderBody(raw);
  const headers = parseHeaderLines(head);
  const ctp = String(headers['content-type'] || 'text/plain').toLowerCase();
  if (ctp.indexOf('multipart/') === 0) {
    const boundary = parseBoundary(headers['content-type']);
    if (!boundary) return;
    const parts = body.toString('latin1').split('--' + boundary).slice(1, -1);
    for (let chunk of parts) {
      chunk = chunk.replace(/^\r?\n/, '').replace(/\r?\n$/, '');
      walkMime(Buffer.from(chunk, 'latin1'), depth + 1, acc);
    }
    return;
  }
  if (/attachment|filename\s*=/i.test(ctp) || /filename\s*=/i.test(String(headers['content-disposition'] || ''))) return;
  if (ctp.indexOf('text/html') === 0) acc.html = (acc.html || '') + decodeBodyText(body, headers);
  else if (ctp.indexOf('text/plain') === 0 || !ctp) acc.text = (acc.text || '') + decodeBodyText(body, headers);
}

function parseRawEml(rawBody) {
  const raw = Buffer.isBuffer(rawBody) ? rawBody : Buffer.from(rawBody || '', 'utf8');
  const { head } = splitHeaderBody(raw);
  const headers = parseHeaderLines(head);
  const acc = { from: headers.from || '', to: headers.to || '', subject: headers.subject || '', text: '', html: '' };
  walkMime(raw, 0, acc);
  return acc;
}

module.exports = { parseMultipart, parseRawEml, decodeEncodedWord };
