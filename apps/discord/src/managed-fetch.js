const { Agent } = require('managed-undici');

// The deployment supplies its own API and connector names. Do not
// extend this policy to the customer's upload or download origin.
function managed(host) {
  if (['api.layerv.ai', 'getqurllink.layerv.ai', 's3.connector.layerv.ai', 'preview.layerv.ai'].includes(host)) return true;
  return [process.env.QURL_ENDPOINT, process.env.CONNECTOR_URL].some(value => {
    if (!value || !URL.canParse(value)) return false;
    const target = new URL(value);
    return target.protocol === 'https:' && target.hostname === host;
  });
}
const dispatcher = new Agent({ connect: { minVersion: 'TLSv1.3', ecdhCurve: 'X25519MLKEM768' } });

async function managedFetch(input, init) {
  const url = new URL(typeof input === 'string' || input instanceof URL ? input : input.url);
  if (!managed(url.hostname.replace(/\.$/, ''))) return globalThis.fetch(input, init);
  if (url.protocol !== 'https:') throw new Error('Managed API requires HTTPS');
  return globalThis.fetch(input, { ...init, dispatcher });
}
module.exports = { managedFetch };
