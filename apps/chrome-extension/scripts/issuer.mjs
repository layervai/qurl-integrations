import { hasIssuerPins, verifyManagedIssuance } from '@layervai/qurl';
import { ml_dsa65 } from '@noble/post-quantum/ml-dsa.js';

globalThis.QurlIssuer = Object.freeze({
  managed: hasIssuerPins,
  verify(endpoint, row, id) {
    return verifyManagedIssuance(endpoint, row, ml_dsa65.verify, id);
  },
});
