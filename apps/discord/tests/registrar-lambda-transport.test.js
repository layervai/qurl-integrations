const { EventEmitter } = require('node:events');
const { Readable } = require('node:stream');
const https = require('node:https');
const { callQurlService } = require('../src/qurl-webhook-registrar');

jest.mock('../src/managed-fetch', () => { throw new Error('Unavailable in Lambda'); });

afterEach(() => jest.restoreAllMocks());

test.each([200, 302, 503])('Lambda registrar uses native hybrid HTTPS, status %i', async statusCode => {
  jest.replaceProperty(process, 'env', { ...process.env, AWS_LAMBDA_FUNCTION_NAME: 'test' });
  const request = jest.spyOn(https, 'request').mockImplementation((url, opts, respond) => {
    const req = new EventEmitter();
    req.end = () => respond(Object.assign(Readable.from([Buffer.from('{"items":[]}')]), { statusCode }));
    return req;
  });
  const call = callQurlService({ apiEndpoint: 'https://api.example', method: 'GET', path: '/test', apiKey: 'fixture' });
  if (statusCode === 200) await expect(call).resolves.toEqual({ items: [] });
  else await expect(call).rejects.toMatchObject({ status: statusCode });
  expect(request).toHaveBeenCalledTimes(1);
  expect(request.mock.calls[0][1]).toMatchObject({
    minVersion: 'TLSv1.3', ecdhCurve: 'X25519MLKEM768', agent: false,
  });
});
