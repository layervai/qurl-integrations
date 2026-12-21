// Noble is ESM-only. Dynamic import also works under the Node 22 Jest VM.
// The module loader caches it across all issuances in this process.
async function verifyMLDSA65(signature, message, publicKey) {
  const { ml_dsa65 } = await import('@noble/post-quantum/ml-dsa.js');
  return ml_dsa65.verify(signature, message, publicKey);
}
module.exports = { verifyMLDSA65 };
