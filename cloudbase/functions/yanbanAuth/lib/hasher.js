'use strict';
// Argon2id password hashing. Only PHC-encoded hashes are stored; the clear
// password never leaves the request memory and is never logged.
const crypto = require('crypto');
const { argon2id, argon2Verify } = require('hash-wasm');

async function hashPassword(password) {
  const salt = crypto.randomBytes(16);
  return argon2id({
    password,
    salt,
    parallelism: 1,
    iterations: 3,
    memorySize: 19456,
    hashLength: 32,
    outputType: 'encoded'
  });
}

async function verifyPassword(password, encoded) {
  if (!encoded) return false;
  try {
    return await argon2Verify({ password, hash: encoded });
  } catch (error) {
    return false;
  }
}

module.exports = { hashPassword, verifyPassword };
