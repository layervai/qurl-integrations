const { verifyMLDSA65 } = require('../src/issuer');

test('loads the ESM verifier on the supported runtime and rejects an invalid signature', async () => {
  const signature = new Uint8Array(3309);
  const key = new Uint8Array(1952);
  await expect(verifyMLDSA65(signature, new Uint8Array([1]), key)).resolves.toBe(false);
});
