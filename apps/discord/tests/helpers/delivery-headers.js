const crypto = require('node:crypto');

// Mirrors qurl-service/internal/domain/webhook.go, including the v1 header.
module.exports = function deliveryHeaders(raw, secret = 'test-qurl-secret', time = Math.floor(Date.now() / 1000)) {
  const sign = prefix => crypto.createHmac('sha256', secret).update(prefix).update(raw).digest('hex');
  return {
    'QURL-Signature': sign(''),
    'QURL-Timestamp': String(time),
    'QURL-Signature-V2': sign(`v2.${time}.`),
  };
};
