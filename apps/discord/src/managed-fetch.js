const { Agent } = require('managed-undici');

const managed = new Set([
  'api.layerv.ai', 'api.layerv.xyz', 'getqurllink.layerv.ai', 'getqurllink.layerv.xyz',
  'preview.layerv.ai', 'preview.layerv.xyz',
]);
const dispatcher = new Agent({ connect: { minVersion: 'TLSv1.3', ecdhCurve: 'X25519MLKEM768' } });

async function managedFetch(input, init) {
  const url = new URL(typeof input === 'string' || input instanceof URL ? input : input.url);
  if (!managed.has(url.hostname.replace(/\.$/, ''))) return globalThis.fetch(input, init);
  if (url.protocol !== 'https:') throw new Error('Managed API requires HTTPS');
  return globalThis.fetch(input, { ...init, dispatcher });
}
module.exports = { managedFetch };
