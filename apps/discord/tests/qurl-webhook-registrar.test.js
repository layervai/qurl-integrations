
const { ensureWebhookSubscription, buildSsmPersistSecret, _internals } = require('../src/qurl-webhook-registrar');

const ORIGINAL_FETCH = global.fetch;

function mockFetchResponses(handlers) {
  global.fetch = jest.fn(async (url, opts) => {
    const path = url.replace(/^https?:\/\/[^/]+/, '');
    const method = opts.method || 'GET';
    const pathnameOnly = path.split('?')[0];
    const handler = handlers[`${method} ${path}`] || handlers[`${method} ${pathnameOnly}`];
    if (!handler) {
      throw new Error(`Unmocked fetch: ${method} ${path}`);
    }
    const { status = 200, body, throwError } = handler(opts);
    if (throwError) throw throwError;
    return {
      ok: status >= 200 && status < 300,
      status,
      text: async () => (typeof body === 'string' ? body : JSON.stringify(body)),
    };
  });
}

afterEach(() => {
  global.fetch = ORIGINAL_FETCH;
});

const BASE_OPTS = {
  apiEndpoint: 'https://api.test.example',
  apiKey: 'lv_test_key',
  bridgeUrl: 'https://bot.test.example/webhooks/qurl',
  description: 'test description',
};

describe('ensureWebhookSubscription — cold bootstrap (no existing sub + no real initialSecret) → creates', () => {
  // The first-deploy-of-a-fresh-environment path. `initialSecret` is
  // unset, empty, or terraform's seed sentinel. With no matching
  // subscription, none of those values need an unrecognized-format
  // warning and the registrar creates a fresh subscription.
  it.each([
    ['initialSecret undefined', undefined],
    ['initialSecret empty string', ''],
    ['terraform seed sentinel', 'PLACEHOLDER'],
  ])('creates a fresh subscription when no existing matches the bridge URL — %s', async (_label, initialSecret) => {
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const infoSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: {
          webhook_id: 'wh_cold_bootstrap',
          secret: 'whsec_fresh_bootstrap_secret',
          url: BASE_OPTS.bridgeUrl,
          events: ['qurl.accessed', 'qurl.expired'],
        } } }),
      });
      const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret });
      expect(result.action).toBe('created');
      expect(result.webhookId).toBe('wh_cold_bootstrap');
      expect(result.secret).toBe('whsec_fresh_bootstrap_secret');
      expect(warnSpy).not.toHaveBeenCalledWith(expect.stringContaining('initial secret has unrecognized format'));
      // The seed being present on a cold bootstrap is the run an operator is
      // staring at; it must leave a record even though no rotation happens.
      const seedLogged = infoSpy.mock.calls
        .some(([message]) => message.includes('infra seed sentinel and no subscription exists'));
      expect(seedLogged).toBe(initialSecret === 'PLACEHOLDER');
    } finally {
      warnSpy.mockRestore();
      infoSpy.mockRestore();
    }
  });
});

describe('ensureWebhookSubscription — no existing subscription → creates fresh', () => {
  it('POSTs /v1/webhooks with the right body and returns the server-generated secret', async () => {
    let createBody = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [], meta: {} } }),
      'POST /v1/webhooks': (opts) => {
        createBody = JSON.parse(opts.body);
        return { status: 201, body: { data: {
          webhook_id: 'wh_test_new',
          secret: 'whsec_fresh_secret_server_generated',
          url: BASE_OPTS.bridgeUrl,
          events: ['qurl.accessed', 'qurl.expired'],
        } } };
      },
    });
    const result = await ensureWebhookSubscription(BASE_OPTS);
    expect(createBody).toEqual({
      url: BASE_OPTS.bridgeUrl,
      events: ['qurl.accessed', 'qurl.expired'],
      description: BASE_OPTS.description,
    });
    expect(result).toEqual({
      secret: 'whsec_fresh_secret_server_generated',
      webhookId: 'wh_test_new',
      action: 'created',
    });
  });
});

describe('ensureWebhookSubscription — existing sub, bootstrap (no real initialSecret) → rotates', () => {
  it.each([
    ['undefined', undefined, null, null],
    ['an empty string', '', null, null],
    ['a whitespace-only string', '   ', 'warn', '<22'],
    ['the terraform seed sentinel', 'PLACEHOLDER', 'info', '<22'],
  ])('rotates when initialSecret is %s', async (_label, initialSecret, expectedLogLevel, expectedLengthBucket) => {
    // terraform seeds /qurl-bot-discord/QURL_WEBHOOK_SECRET with a sentinel
    // so the parameter exists before the first registrar run. A sub that
    // predates the parameter must not reuse the sentinel or any other value
    // outside qurl-service's contract. The designed sentinel path logs at
    // info; other non-empty unexpected values warn without disclosing their
    // contents; unset/empty is normal bootstrap and emits neither.
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const infoSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      let rotatedFor = null;
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [{
          webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
        }] } }),
        'POST /v1/webhooks/wh_existing/secret': () => {
          rotatedFor = 'wh_existing';
          return { body: { data: { webhook_id: 'wh_existing', secret: 'whsec_post_bootstrap_server_generated' } } };
        },
      });

      const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret });

      expect(rotatedFor).toBe('wh_existing');
      expect(result).toEqual({
        secret: 'whsec_post_bootstrap_server_generated',
        webhookId: 'wh_existing',
        action: 'rotated',
      });
      if (expectedLogLevel) {
        const expectedMessage = expectedLogLevel === 'info'
          ? 'infra seed sentinel — rotating as designed'
          : 'initial secret is blank — rotating instead of reusing';
        const spy = expectedLogLevel === 'info' ? infoSpy : warnSpy;
        const logLine = spy.mock.calls
          .map(([message]) => message)
          .find(message => message.includes(expectedMessage));
        expect(logLine).toBeDefined();
        expect(logLine).toContain(`"seedSentinel":${initialSecret === 'PLACEHOLDER'}`);
        expect(logLine).toContain(`"valueLengthBucket":"${expectedLengthBucket}"`);
        if (initialSecret.includes('do-not-log')) expect(logLine).not.toContain('do-not-log');
        if (expectedLogLevel === 'info') {
          expect(warnSpy).not.toHaveBeenCalledWith(expect.stringContaining('initial secret has unrecognized format'));
        }
      } else {
        expect(warnSpy).not.toHaveBeenCalledWith(expect.stringContaining('initial secret has unrecognized format'));
        expect(infoSpy).not.toHaveBeenCalledWith(expect.stringContaining('infra seed sentinel — rotating as designed'));
      }
    } finally {
      warnSpy.mockRestore();
      infoSpy.mockRestore();
    }
  });

  it('patches events to the target set if the existing list is missing any target event', async () => {
    let patchedEvents = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing',
        url: BASE_OPTS.bridgeUrl,
        events: ['qurl.created'], // drift — missing qurl.accessed
      }] } }),
      'PATCH /v1/webhooks/wh_existing': (opts) => {
        patchedEvents = JSON.parse(opts.body).events;
        return { body: { data: { webhook_id: 'wh_existing' } } };
      },
      'POST /v1/webhooks/wh_existing/secret': () => ({
        body: { data: { webhook_id: 'wh_existing', secret: 'whsec_post_patch_server_generated' } },
      }),
    });
    const result = await ensureWebhookSubscription(BASE_OPTS);
    expect(patchedEvents).toEqual(['qurl.accessed', 'qurl.expired']);
    expect(result.secret).toBe('whsec_post_patch_server_generated');
  });
});

describe('ensureWebhookSubscription — existing sub + real initialSecret → REUSE (multi-replica safety)', () => {
  it('skips POST /secret entirely and returns the initialSecret unchanged', async () => {
    // The load-bearing multi-replica safety property. Pre-fix, each
    // HTTP replica rotated → server-side last-write-wins → (N-1)
    // replicas held stale secrets → ALB-routed events 401'd on
    // ~(N-1)/N of replicas until a follow-up restart.
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      let secretEndpointHit = false;
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [{
          webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
        }] } }),
        'POST /v1/webhooks/wh_existing/secret': () => {
          secretEndpointHit = true;
          return { body: { data: {} } };
        },
      });
      const result = await ensureWebhookSubscription({
        ...BASE_OPTS,
        initialSecret: 'whsec_1234567890abcdef',
      });
      expect(secretEndpointHit).toBe(false); // critical: no rotation
      expect(result).toEqual({
        secret: 'whsec_1234567890abcdef',
        webhookId: 'wh_existing',
        action: 'reused',
      });
      expect(warnSpy).not.toHaveBeenCalledWith(expect.stringContaining('initial secret has unrecognized format'));
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('still PATCHes events on drift even in the reuse path (PATCH is idempotent)', async () => {
    let patched = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.created'],
      }] } }),
      'PATCH /v1/webhooks/wh_existing': () => { patched = true; return { body: { data: {} } }; },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patched).toBe(true);
  });

  it('returns reused successfully even when the events PATCH fails (transient 5xx must not flip the boot log)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.created'], // drift
      }] } }),
      'PATCH /v1/webhooks/wh_existing': () => ({ status: 500, body: { error: 'transient' } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.secret).toBe('whsec_known_server_generated');
    expect(result.action).toBe('reused');
    expect(result.webhookId).toBe('wh_existing');
  });

  it('does NOT PATCH when events already match the target set (no-drift positive case)', async () => {
    let patched = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
      }] } }),
      'PATCH /v1/webhooks/wh_existing': () => { patched = true; return { body: { data: {} } }; },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patched).toBe(false);
  });
});

describe('ensureWebhookSubscription — URL canonicalization', () => {
  it('matches an existing sub even when URLs differ by trailing slash', async () => {
    let rotated = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing',
        url: 'https://bot.test.example/webhooks/qurl/', // trailing slash
        events: ['qurl.accessed', 'qurl.expired'],
      }] } }),
      'POST /v1/webhooks/wh_existing/secret': () => {
        rotated = true;
        return { body: { data: { webhook_id: 'wh_existing', secret: 'whsec_x_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS,
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
    });
    expect(rotated).toBe(true);
    expect(result.action).toBe('rotated'); // matched the existing sub, not 'created'
  });
});

describe('ensureWebhookSubscription — pagination', () => {
  it('walks cursor pages until the matching sub is found', async () => {
    mockFetchResponses({
      'GET /v1/webhooks?limit=100': () => ({ body: {
        data: [{ webhook_id: 'wh_other', url: 'https://other.example/foo', events: ['qurl.accessed', 'qurl.expired'] }],
        meta: { next_cursor: 'page2', has_more: true },
      } }),
      'GET /v1/webhooks?cursor=page2&limit=100': () => ({ body: {
        data: [{ webhook_id: 'wh_match', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] }],
        meta: { next_cursor: '', has_more: false },
      } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.webhookId).toBe('wh_match');
    expect(result.action).toBe('reused');
  });

  it('returns [] (→ creates fresh) when cursor walk exhausts without any match', async () => {
    let createCalled = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: {
        data: [{ webhook_id: 'wh_other', url: 'https://other.example/foo', events: ['qurl.accessed', 'qurl.expired'] }],
        meta: { next_cursor: '', has_more: false },
      } }),
      'POST /v1/webhooks': () => {
        createCalled = true;
        return { status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription(BASE_OPTS);
    expect(createCalled).toBe(true);
    expect(result.action).toBe('created');
  });
});

describe('ensureWebhookSubscription — set-based reconcileEvents (latent bug fix)', () => {
  it('PATCHes when accessed is present but expired is missing (the original latent-bug shape)', async () => {
    let patchedEvents = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed'],
      }] } }),
      'PATCH /v1/webhooks/wh_existing': (opts) => {
        patchedEvents = JSON.parse(opts.body).events;
        return { body: { data: { webhook_id: 'wh_existing' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patchedEvents).toEqual(['qurl.accessed', 'qurl.expired']);
  });

  it('PATCHes when expired is present but accessed is missing (symmetric case)', async () => {
    let patchedEvents = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.expired'],
      }] } }),
      'PATCH /v1/webhooks/wh_existing': (opts) => {
        patchedEvents = JSON.parse(opts.body).events;
        return { body: { data: { webhook_id: 'wh_existing' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patchedEvents).toEqual(['qurl.accessed', 'qurl.expired']);
  });

  it('PATCHes when an extra non-target event is present (set equality, not subset)', async () => {
    let patchedEvents = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl,
        events: ['qurl.accessed', 'qurl.expired', 'qurl.stale_event'],
      }] } }),
      'PATCH /v1/webhooks/wh_existing': (opts) => {
        patchedEvents = JSON.parse(opts.body).events;
        return { body: { data: { webhook_id: 'wh_existing' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patchedEvents).toEqual(['qurl.accessed', 'qurl.expired']);
  });

  it('does NOT PATCH when target events are present in different order (order-independent)', async () => {
    let patched = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl,
        events: ['qurl.expired', 'qurl.accessed'], // reversed
      }] } }),
      'PATCH /v1/webhooks/wh_existing': () => { patched = true; return { body: { data: {} } }; },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patched).toBe(false);
  });

  it('PATCHes when events field is a string instead of an array (treats non-array as missing)', async () => {
    let patchedEvents = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl,
        events: 'qurl.accessed,qurl.expired',
      }] } }),
      'PATCH /v1/webhooks/wh_existing': (opts) => {
        patchedEvents = JSON.parse(opts.body).events;
        return { body: { data: { webhook_id: 'wh_existing' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patchedEvents).toEqual(['qurl.accessed', 'qurl.expired']);
  });
});

describe('ensureWebhookSubscription — secret redaction in error messages', () => {
  it('redacts secret from response body when surfacing an error', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({
        status: 500,
        body: { error: 'Internal Server Error', data: { secret: 'whsec_leaked', other: 'fine' } },
      }),
    });
    let caught;
    try {
      await ensureWebhookSubscription(BASE_OPTS);
    } catch (err) { caught = err; }
    expect(caught).toBeDefined();
    expect(caught.message).not.toContain('whsec_leaked');
    expect(caught.message).toContain('[REDACTED]');
  });
});

describe('ensureWebhookSubscription — error paths', () => {
  it('throws when qurl-service returns 401 (bad API key)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ status: 401, body: { error: 'Unauthorized' } }),
    });
    await expect(ensureWebhookSubscription(BASE_OPTS)).rejects.toThrow(/401/);
  });

  it('throws if create response has no secret (contract drift)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_new',
      } } }),
    });
    await expect(ensureWebhookSubscription(BASE_OPTS))
      .rejects.toThrow(/createSubscription.*response secret is missing.*expected whsec_.*at least 16/);
  });

  it('throws if create response has no data envelope (contract drift)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { /* no data */ } }),
    });
    await expect(ensureWebhookSubscription(BASE_OPTS)).rejects.toThrow(/contract drift/);
  });

  it('persists a non-empty create secret after warning on server format drift', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_new', secret: 'legacy-secret',
      } } }),
    });
    const persistSecret = jest.fn(async () => {});

    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      await expect(ensureWebhookSubscription({ ...BASE_OPTS, persistSecret }))
        .resolves.toMatchObject({ action: 'created', secret: 'legacy-secret' });
      expect(persistSecret).toHaveBeenCalledWith('legacy-secret');
      expect(warnSpy).toHaveBeenCalledWith(expect.stringContaining(
        'createSubscription response secret has an unexpected server format',
      ));
      expect(JSON.stringify(warnSpy.mock.calls)).not.toContain('legacy-secret');
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('reports the observed type when create returns a non-string secret', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_new', secret: 42,
      } } }),
    });

    await expect(ensureWebhookSubscription(BASE_OPTS))
      .rejects.toThrow(/createSubscription.*wrong type number.*expected a string matching whsec_/);
  });

  it('rejects the public infrastructure seed if create returns it', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_new', secret: 'PLACEHOLDER',
      } } }),
    });
    const persistSecret = jest.fn(async () => {});

    await expect(ensureWebhookSubscription({ ...BASE_OPTS, persistSecret }))
      .rejects.toThrow(/createSubscription.*public infrastructure seed sentinel/);
    expect(persistSecret).not.toHaveBeenCalled();
  });

  it('throws if rotate response has no secret (contract drift)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
      }] } }),
      'POST /v1/webhooks/wh_existing/secret': () => ({ body: { data: { webhook_id: 'wh_existing' /* no secret */ } } }),
    });
    await expect(ensureWebhookSubscription(BASE_OPTS))
      .rejects.toThrow(/rotateSecret.*response secret is missing.*expected whsec_.*at least 16/);
  });

  it('persists a non-empty rotated secret before warning on server format drift', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
      }] } }),
      'POST /v1/webhooks/wh_existing/secret': () => ({
        body: { data: { webhook_id: 'wh_existing', secret: 'whsec_' } },
      }),
    });
    const persistSecret = jest.fn(async () => {});

    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      await expect(ensureWebhookSubscription({ ...BASE_OPTS, persistSecret }))
        .resolves.toMatchObject({ action: 'rotated', secret: 'whsec_' });
      expect(persistSecret).toHaveBeenCalledWith('whsec_');
      expect(warnSpy).toHaveBeenCalledWith(expect.stringContaining(
        'rotateSecret response secret has an unexpected server format',
      ));
      expect(JSON.stringify(warnSpy.mock.calls)).not.toContain('"whsec_"');
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('throws on missing required option', async () => {
    await expect(ensureWebhookSubscription({ apiEndpoint: 'x' })).rejects.toThrow(/required/);
  });
});

describe('ensureWebhookSubscription — best-effort secret persistence', () => {
  it('invokes persistSecret callback with the server-generated secret', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_persisted', secret: 'whsec_to_persist_server_generated',
      } } }),
    });
    const persistSecret = jest.fn(async () => {});
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS,
      persistSecret,
    });
    expect(persistSecret).toHaveBeenCalledWith('whsec_to_persist_server_generated');
    expect(result.secret).toBe('whsec_to_persist_server_generated');
  });

  it('returns the secret EVEN IF persistSecret throws (best-effort)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_denied', secret: 'whsec_in_memory_only_server_generated',
      } } }),
    });
    const accessDenied = new Error('User is not authorized to perform: ssm:PutParameter');
    accessDenied.name = 'AccessDeniedException';
    const persistSecret = jest.fn(async () => { throw accessDenied; });
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS,
      persistSecret,
    });
    expect(result.secret).toBe('whsec_in_memory_only_server_generated');
    expect(persistSecret).toHaveBeenCalled();
  });

  it('skips persistence entirely when persistSecret is not provided', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_no_persist', secret: 'whsec_in_memory_only_server_generated',
      } } }),
    });
    const result = await ensureWebhookSubscription(BASE_OPTS);
    expect(result.secret).toBe('whsec_in_memory_only_server_generated');
  });

  it('logs at WARN when persistSecret throws AccessDeniedException (expected IAM-missing path)', async () => {
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: {
          webhook_id: 'wh', secret: 'whsec_x_server_generated',
        } } }),
      });
      const accessDenied = new Error('User is not authorized to perform: ssm:PutParameter');
      accessDenied.name = 'AccessDeniedException';
      await ensureWebhookSubscription({
        ...BASE_OPTS,
        persistSecret: async () => { throw accessDenied; },
      });
      expect(warnSpy).toHaveBeenCalledWith(expect.stringContaining('qURL webhook secret persistence failed'));
      expect(errorSpy).not.toHaveBeenCalledWith(expect.stringContaining('qURL webhook secret persistence failed'));
    } finally {
      warnSpy.mockRestore();
      errorSpy.mockRestore();
    }
  });

  it('logs at ERROR when persistSecret throws anything OTHER than AccessDeniedException (unexpected — alarm-worthy)', async () => {
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: {
          webhook_id: 'wh', secret: 'whsec_x_server_generated',
        } } }),
      });
      const throttle = new Error('Rate exceeded');
      throttle.name = 'ThrottlingException';
      await ensureWebhookSubscription({
        ...BASE_OPTS,
        persistSecret: async () => { throw throttle; },
      });
      expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('qURL webhook secret persistence failed'));
      expect(warnSpy).not.toHaveBeenCalledWith(expect.stringContaining('qURL webhook secret persistence failed'));
    } finally {
      warnSpy.mockRestore();
      errorSpy.mockRestore();
    }
  });
});

describe('ensureWebhookSubscription — description length defense', () => {
  it('clips description to 200 chars at the wire boundary regardless of caller input', async () => {
    let sentDescription = null;
    const longDescription = 'x'.repeat(500);
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': (opts) => {
        sentDescription = JSON.parse(opts.body).description;
        return { status: 201, body: { data: { webhook_id: 'wh_clipped', secret: 'whsec_x_server_generated' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, description: longDescription });
    expect(sentDescription).toHaveLength(200);
    expect(sentDescription).toBe('x'.repeat(200));
  });

  it('treats non-string description as empty', async () => {
    let sentDescription = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': (opts) => {
        sentDescription = JSON.parse(opts.body).description;
        return { status: 201, body: { data: { webhook_id: 'wh', secret: 'whsec_x_server_generated' } } };
      },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, description: undefined });
    expect(sentDescription).toBe('');
  });
});

describe('ensureWebhookSubscription — wire-contract pins', () => {
  it('uses Bearer auth + JSON content-type', async () => {
    let getOpts = null;
    let postOpts = null;
    mockFetchResponses({
      'GET /v1/webhooks': (opts) => {
        getOpts = opts;
        return { body: { data: [] } };
      },
      'POST /v1/webhooks': (opts) => {
        postOpts = opts;
        return { status: 201, body: { data: { webhook_id: 'wh', secret: 'whsec_x_server_generated' } } };
      },
    });
    await ensureWebhookSubscription(BASE_OPTS);
    expect(getOpts.headers.Authorization).toBe(`Bearer ${BASE_OPTS.apiKey}`);
    expect(postOpts.headers.Authorization).toBe(`Bearer ${BASE_OPTS.apiKey}`);
    expect(postOpts.headers['Content-Type']).toBe('application/json');
  });

  it('events list is the exact ["qurl.accessed"] string (regression guard)', async () => {
    let body = null;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': (opts) => {
        body = JSON.parse(opts.body);
        return { status: 201, body: { data: { webhook_id: 'wh', secret: 'whsec_x_server_generated' } } };
      },
    });
    await ensureWebhookSubscription(BASE_OPTS);
    expect(body.events).toEqual(['qurl.accessed', 'qurl.expired']);
  });
});

describe('ensureWebhookSubscription — duplicate-subscription recovery', () => {
  it('deletes duplicates and keeps oldest-by-created_at survivor (force-rotates the survivor)', async () => {
    const deletedIds = [];
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T12:00:00Z' },
        { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T10:00:00Z' }, // older — survivor
        { webhook_id: 'wh_c', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T14:00:00Z' },
      ] } }),
      'DELETE /v1/webhooks/wh_b': () => { deletedIds.push('wh_b'); return { status: 204, body: '' }; },
      'DELETE /v1/webhooks/wh_c': () => { deletedIds.push('wh_c'); return { status: 204, body: '' }; },
      'POST /v1/webhooks/wh_a/secret': () => ({ body: { data: { webhook_id: 'wh_a', secret: 'whsec_rot_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.webhookId).toBe('wh_a');
    expect(result.action).toBe('rotated'); // dedupe always force-rotates
    expect(deletedIds.sort()).toEqual(['wh_b', 'wh_c']);
  });

  it('falls back to lexicographic webhook_id when created_at is absent (no replica-identity coupling)', async () => {
    const deletedIds = [];
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_zzz', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_aaa', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] }, // lex-first — survivor
      ] } }),
      'DELETE /v1/webhooks/wh_zzz': () => { deletedIds.push('wh_zzz'); return { status: 204, body: '' }; },
      'POST /v1/webhooks/wh_aaa/secret': () => ({ body: { data: { webhook_id: 'wh_aaa', secret: 'whsec_rot_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.webhookId).toBe('wh_aaa');
    expect(deletedIds).toEqual(['wh_zzz']);
  });

  it('treats DELETE 404 as success (concurrent dedupe race)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
      ] } }),
      'DELETE /v1/webhooks/wh_b': () => ({ status: 404, body: { error: 'not found' } }),
      'POST /v1/webhooks/wh_a/secret': () => ({ body: { data: { webhook_id: 'wh_a', secret: 'whsec_rot_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.webhookId).toBe('wh_a');
    expect(result.action).toBe('rotated');
  });

  // The format-drift log states the decision taken, not just the classification:
  // a usable-but-unrecognized stored key is reused on a clean match but rotated
  // after dedupe, and the message must say which.
  it.each([
    ['reuses', [], 'reusing stored key', 'reused'],
    ['rotates after dedupe', [{ webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T11:00:00Z' }], 'rotating after dedupe', 'rotated'],
  ])('logs the outcome for an unrecognized-format stored secret — %s', async (_label, extraSubs, expectedMessage, expectedAction) => {
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T10:00:00Z' },
          ...extraSubs,
        ] } }),
        'DELETE /v1/webhooks/wh_b': () => ({ status: 204, body: '' }),
        'POST /v1/webhooks/wh_a/secret': () => ({ body: { data: { webhook_id: 'wh_a', secret: 'whsec_post_dedupe_server_generated' } } }),
      });
      const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'legacy-format-do-not-log' });
      expect(result.action).toBe(expectedAction);
      const logLine = warnSpy.mock.calls.map(([m]) => m).find(m => m.includes('unrecognized format'));
      expect(logLine).toContain(expectedMessage);
      expect(logLine).toContain(`"action":"${expectedAction}"`);
      expect(logLine).not.toContain('do-not-log');
    } finally {
      warnSpy.mockRestore();
    }
  });

  it('force-rotates the survivor even when initialSecret is real (closes SSM↔survivor mismatch)', async () => {
    let rotated = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T10:00:00Z' }, // survivor
        { webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'], created_at: '2026-05-19T11:00:00Z' },
      ] } }),
      'DELETE /v1/webhooks/wh_b': () => ({ status: 204, body: '' }),
      'POST /v1/webhooks/wh_a/secret': () => {
        rotated = true;
        return { body: { data: { webhook_id: 'wh_a', secret: 'whsec_post_dedupe_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS,
      initialSecret: 'whsec_was_in_ssm_but_for_wh_b',
    });
    expect(rotated).toBe(true);
    expect(result.webhookId).toBe('wh_a');
    expect(result.action).toBe('rotated'); // NOT 'reused' — dedupe forces rotate
    expect(result.secret).toBe('whsec_post_dedupe_server_generated');
    expect(result.secret).not.toBe('whsec_was_in_ssm_but_for_wh_b');
  });

  it('propagates non-404 DELETE errors so a real failure surfaces', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
      ] } }),
      'DELETE /v1/webhooks/wh_b': () => ({ status: 500, body: { error: 'oops' } }),
    });
    await expect(ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' })).rejects.toThrow(/500/);
  });

  it('rotation does NOT fire when a non-404 DELETE rejects (Promise.all sequencing)', async () => {
    let rotateHit = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_a', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_b', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'] },
      ] } }),
      'DELETE /v1/webhooks/wh_b': () => ({ status: 500, body: { error: 'oops' } }),
      'POST /v1/webhooks/wh_a/secret': () => {
        rotateHit = true;
        return { body: { data: { webhook_id: 'wh_a', secret: 'whsec_should_not_happen' } } };
      },
    });
    await expect(ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' })).rejects.toThrow(/500/);
    expect(rotateHit).toBe(false);
  });
});

describe('ensureWebhookSubscription — multi-subscription scan', () => {
  it('matches the correct sub when several non-matching ones share the page', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_other_1', url: 'https://elsewhere.example/hook1', events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_match',   url: BASE_OPTS.bridgeUrl,              events: ['qurl.accessed', 'qurl.expired'] },
        { webhook_id: 'wh_other_2', url: 'https://elsewhere.example/hook2', events: ['qurl.accessed', 'qurl.expired'] },
      ] } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(result.webhookId).toBe('wh_match');
    expect(result.action).toBe('reused');
  });
});

describe('ensureWebhookSubscription — rotation survives PATCH failure', () => {
  it('returns the rotated secret even when the events PATCH fails', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.created'], // drift
      }] } }),
      'POST /v1/webhooks/wh_existing/secret': () => ({
        body: { data: { webhook_id: 'wh_existing', secret: 'whsec_rotated_ok_server_generated' } },
      }),
      'PATCH /v1/webhooks/wh_existing': () => ({ status: 500, body: { error: 'transient' } }),
    });
    const result = await ensureWebhookSubscription(BASE_OPTS);
    expect(result.secret).toBe('whsec_rotated_ok_server_generated');
    expect(result.action).toBe('rotated');
  });
});

describe('ensureWebhookSubscription — events drift edge cases', () => {
  it('triggers PATCH when existing.events is undefined (regression guard for Array.isArray(undefined))', async () => {
    let patched = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, // no events field at all
      }] } }),
      'PATCH /v1/webhooks/wh_existing': () => { patched = true; return { body: { data: {} } }; },
    });
    await ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(patched).toBe(true);
  });
});

describe('ensureWebhookSubscription — pagination cap', () => {
  it('throws when the 50-page cap is hit (refuses to fall through to create-fresh)', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200,
      text: async () => JSON.stringify({
        data: [{ webhook_id: 'wh_other', url: 'https://other.example', events: [] }],
        meta: { next_cursor: 'never-ends', has_more: true },
      }),
    }));
    await expect(ensureWebhookSubscription(BASE_OPTS)).rejects.toThrow(/pagination cap/i);
  });
});

describe('ensureWebhookSubscription — fetch timeout', () => {
  it('surfaces AbortError when qurl-service hangs past the 10s deadline', async () => {
    const abortErr = new Error('The operation was aborted');
    abortErr.name = 'AbortError';
    global.fetch = jest.fn(async () => { throw abortErr; });
    await expect(ensureWebhookSubscription(BASE_OPTS)).rejects.toThrow(/aborted/i);
  });
  it('attaches `op` to pre-response fetch errors so oncall greps catch network failures too', async () => {
    const abortErr = new Error('The operation was aborted');
    abortErr.name = 'AbortError';
    global.fetch = jest.fn(async () => { throw abortErr; });
    let caught;
    try {
      await ensureWebhookSubscription(BASE_OPTS);
    } catch (err) { caught = err; }
    expect(caught).toBeDefined();
    expect(caught.op).toBe('GET /v1/webhooks?limit=100');
  });
});

describe('redactSecret — recursive scrubbing', () => {
  const { redactSecret } = _internals;
  it('scrubs nested secret fields at any depth', () => {
    const out = redactSecret({ data: { webhook: { secret: 'whsec_leaked', other: 'fine' } } });
    expect(out.data.webhook.secret).toBe('[REDACTED]');
    expect(out.data.webhook.other).toBe('fine');
  });
  it('scrubs secret-shaped key variants (webhook_secret, signing_secret, client_secret)', () => {
    const out = redactSecret({
      webhook_secret: 'whsec_a',
      signing_secret: 'whsec_b',
      client_secret: 'whsec_c',
      regular_field: 'fine',
    });
    expect(out.webhook_secret).toBe('[REDACTED]');
    expect(out.signing_secret).toBe('[REDACTED]');
    expect(out.client_secret).toBe('[REDACTED]');
    expect(out.regular_field).toBe('fine');
  });
  it('scrubs secrets inside arrays of objects', () => {
    const out = redactSecret({ data: [{ secret: 'whsec_one' }, { secret: 'whsec_two' }] });
    expect(out.data[0].secret).toBe('[REDACTED]');
    expect(out.data[1].secret).toBe('[REDACTED]');
  });
  it('leaves non-secret leaf values intact', () => {
    const out = redactSecret({ a: 1, b: 'x', c: null, d: false });
    expect(out).toEqual({ a: 1, b: 'x', c: null, d: false });
  });
  it('fail-closes at depth cap with [TRUNCATED] (deeply-wrapped secret cannot survive)', () => {
    let nested = { secret: 'whsec_deeply_nested' };
    for (let i = 0; i < 10; i++) nested = { wrap: nested };
    const out = redactSecret(nested);
    const json = JSON.stringify(out);
    expect(json).not.toContain('whsec_deeply_nested');
    expect(json).toContain('[TRUNCATED]');
  });
});

describe('buildSsmPersistSecret — abortSignal placement (regression guard for cr round-8)', () => {
  it('passes abortSignal on send\'s SECOND arg, not on the Command constructor (constructor would silently drop it)', async () => {
    let sendCalls = [];
    const fakeSsmClient = { send: jest.fn(async (cmd, opts) => { sendCalls.push({ cmd, opts }); }) };
    class FakePutParameterCommand {
      constructor(input) { this.input = input; }
    }
    const persist = buildSsmPersistSecret({
      ssmClient: fakeSsmClient,
      paramName: '/test/QURL_WEBHOOK_SECRET',
      PutParameterCommand: FakePutParameterCommand,
    });
    await persist('whsec_new_value');
    expect(sendCalls).toHaveLength(1);
    expect(sendCalls[0].cmd.input).toEqual({
      Name: '/test/QURL_WEBHOOK_SECRET',
      Type: 'SecureString',
      Value: 'whsec_new_value',
      Overwrite: true,
    });
    expect(sendCalls[0].opts).toEqual({ abortSignal: expect.any(AbortSignal) });
    expect(sendCalls[0].opts.abortSignal.aborted).toBe(false);
  });
});

describe('pickSurvivor — deterministic across replicas', () => {
  const { pickSurvivor } = _internals;
  it('returns null on empty input', () => {
    expect(pickSurvivor([])).toBeNull();
  });
  it('returns the single match when only one', () => {
    expect(pickSurvivor([{ webhook_id: 'x' }])).toEqual({ webhook_id: 'x' });
  });
  it('picks oldest created_at when both present', () => {
    const winner = pickSurvivor([
      { webhook_id: 'wh_z', created_at: '2026-05-19T12:00:00Z' },
      { webhook_id: 'wh_a', created_at: '2026-05-19T10:00:00Z' },
    ]);
    expect(winner.webhook_id).toBe('wh_a');
  });
  it('falls back to lex webhook_id when created_at is missing', () => {
    const winner = pickSurvivor([
      { webhook_id: 'wh_zzz' },
      { webhook_id: 'wh_aaa' },
    ]);
    expect(winner.webhook_id).toBe('wh_aaa');
  });
  it('prefers the row with a timestamp over the row without (mixed case)', () => {
    const winner1 = pickSurvivor([
      { webhook_id: 'wh_zzz', created_at: '2026-05-19T10:00:00Z' },
      { webhook_id: 'wh_aaa' /* no timestamp */ },
    ]);
    expect(winner1.webhook_id).toBe('wh_zzz');
    const winner2 = pickSurvivor([
      { webhook_id: 'wh_aaa' /* no timestamp */ },
      { webhook_id: 'wh_zzz', created_at: '2026-05-19T10:00:00Z' },
    ]);
    expect(winner2.webhook_id).toBe('wh_zzz');
  });
});

describe('ensureWebhookSubscription — return-shape pin (Lambda persists then bot reads from SSM)', () => {
  it('the secret the registrar returns matches the value the persistSecret callback receives', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_seam', secret: 'whsec_new_active_server_generated',
      } } }),
    });
    const persisted = [];
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS,
      persistSecret: async (s) => { persisted.push(s); },
    });
    expect(result.secret).toBe('whsec_new_active_server_generated');
    expect(persisted).toEqual(['whsec_new_active_server_generated']);
  });
});

describe('ensureWebhookSubscription — ownerId return field (per-guild receiver routing)', () => {
  it('forwards owner_id from a POST /v1/webhooks created response', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_new', secret: 'whsec_x_server_generated', owner_id: 'auth0|created',
      } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS });
    expect(result.action).toBe('created');
    expect(result.ownerId).toBe('auth0|created');
  });

  it('forwards owner_id from the existing-sub rotate path', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_existing',
        url: BASE_OPTS.bridgeUrl,
        events: ['qurl.accessed', 'qurl.expired'],
        owner_id: 'auth0|existing',
      }] } }),
      'POST /v1/webhooks/wh_existing/secret': () => ({ status: 200, body: { data: {
        webhook_id: 'wh_existing', secret: 'whsec_rotated_server_generated',
      } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS });
    expect(result.action).toBe('rotated');
    expect(result.ownerId).toBe('auth0|existing');
  });

  it('forwards owner_id from the reuse path (initialSecret + existing sub)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [{
        webhook_id: 'wh_reused',
        url: BASE_OPTS.bridgeUrl,
        events: ['qurl.accessed', 'qurl.expired'],
        owner_id: 'auth0|reused',
      }] } }),
    });
    const result = await ensureWebhookSubscription({
      ...BASE_OPTS, initialSecret: 'whsec_already_known_server_generated',
    });
    expect(result.action).toBe('reused');
    expect(result.ownerId).toBe('auth0|reused');
  });

  it('leaks undefined when a future contract drift drops owner_id (caller must guard)', async () => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [] } }),
      'POST /v1/webhooks': () => ({ status: 201, body: { data: {
        webhook_id: 'wh_no_owner', secret: 'whsec_y_server_generated', // no owner_id
      } } }),
    });
    const result = await ensureWebhookSubscription({ ...BASE_OPTS });
    expect(result.ownerId).toBeUndefined();
    expect(result.secret).toBe('whsec_y_server_generated');
    expect(result.webhookId).toBe('wh_no_owner');
  });
});

describe('ensureWebhookSubscription — URL-migration orphan cleanup (cross-host sweep)', () => {
  const NEW_URL = 'https://discord.connector.example.com/webhooks/qurl';
  const OLD_URL = 'https://discord.sandbox.example.com/webhooks/qurl';
  const BOT_DESC = 'Discord bot view counter (region=us-east-2, env=sandbox)';
  const BOT_OPTS = { ...BASE_OPTS, bridgeUrl: NEW_URL, description: BOT_DESC };

  function deadOrphan(overrides = {}) {
    return {
      webhook_id: 'wh_orphan',
      url: OLD_URL,
      description: `${BOT_DESC} [ORPHAN]`,
      events: ['qurl.accessed', 'qurl.expired'],
      failure_count: 1475,
      last_delivery_success: false,
      ...overrides,
    };
  }

  it.each([30, 1475, Number.MAX_SAFE_INTEGER])('requires an explicit retirement marker even after %s failed deliveries', async (failureCount) => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [deadOrphan({
        webhook_id: 'wh_live_peer',
        url: 'https://discord.eu-central-1.example/webhooks/qurl',
        description: 'Discord bot view counter (region=eu-central-1, env=sandbox)',
        failure_count: failureCount,
      })] } }),
      'DELETE /v1/webhooks/wh_live_peer': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await expect(ensureWebhookSubscription(BOT_OPTS)).resolves.toMatchObject({ action: 'created' });
    expect(deleted).toBe(false);
  });

  it('logs retained unmarked counts once per count without deleting peers', async () => {
    _internals._resetUrlMigrationOrphanDeleteSuppressionCache();
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    let reads = 0;
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => {
          reads += 1;
          const rows = [deadOrphan({ description: BOT_DESC })];
          if (reads > 2) rows.push(deadOrphan({ webhook_id: 'wh_typo', description: `${BOT_DESC} [ORPHAN] ` }));
          rows.push(deadOrphan({ webhook_id: 'wh_other', description: 'Other service [ORPHAN]' }));
          return { body: { data: rows } };
        },
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      const lines = logSpy.mock.calls.map(([line]) => line)
        .filter(line => line.includes('retained without retirement markers'));
      expect(lines).toHaveLength(2);
      expect(lines[0]).toContain('"unmarked_count":1');
      expect(lines[1]).toContain('"unmarked_count":2');
      expect(global.fetch.mock.calls.filter(([, options]) => options.method === 'DELETE')).toHaveLength(0);
    } finally {
      logSpy.mockRestore();
      _internals._resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('warns when a live same-URL subscription is still marked retired without mutating it', async () => {
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    const secret = 'whsec_1234567890abcdef';
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [deadOrphan({ url: NEW_URL })] } }),
      });
      await expect(ensureWebhookSubscription({ ...BOT_OPTS, initialSecret: secret }))
        .resolves.toMatchObject({ action: 'reused', webhookId: 'wh_orphan', secret });
      expect(warnSpy).toHaveBeenCalledWith(expect.stringContaining('Active webhook subscription is marked retired'));
      expect(JSON.stringify(warnSpy.mock.calls)).not.toContain(secret);
      expect(logSpy.mock.calls.some(([line]) => line.includes('retained without retirement markers'))).toBe(false);
      expect(global.fetch.mock.calls.every(([, options]) => options.method === 'GET')).toBe(true);
    } finally {
      warnSpy.mockRestore();
      logSpy.mockRestore();
    }
  });

  it.each([undefined, null, 42, {}, []])('preserves same-URL reuse with a non-string description: %s', async (description) => {
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [deadOrphan({ url: NEW_URL, description })] } }),
    });
    await expect(ensureWebhookSubscription({ ...BOT_OPTS, initialSecret: 'whsec_1234567890abcdef' }))
      .resolves.toMatchObject({ action: 'reused', webhookId: 'wh_orphan' });
    expect(global.fetch.mock.calls.every(([, options]) => options.method === 'GET')).toBe(true);
  });

  it('deletes a cross-host orphan with matching description + dead liveness before creating fresh at the new URL', async () => {
    let orphanDeleted = false;
    let createCalled = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [deadOrphan()] } }),
      'DELETE /v1/webhooks/wh_orphan': () => { orphanDeleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => {
        createCalled = true;
        return { status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(orphanDeleted).toBe(true);
    expect(createCalled).toBe(true);
    expect(result.action).toBe('created');
    expect(result.webhookId).toBe('wh_new');
  });

  it('does NOT delete a cross-host sub with a DIFFERENT description (sibling-service safety)', async () => {
    let connectorDeleted = false;
    let createCalled = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_connector',
          url: 'https://s3-connector.sandbox.example.com/webhooks/qurl', // different host, same path
          description: 'qurl-s3-connector resource.closed subscription',
          events: ['qurl.accessed'],
          failure_count: 0,
          last_delivery_success: true,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_connector': () => { connectorDeleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => {
        createCalled = true;
        return { status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(connectorDeleted).toBe(false); // critical: connector sub untouched
    expect(createCalled).toBe(true);
    expect(result.action).toBe('created');
  });

  it('sweeps a stale cross-host orphan even when the reuse path runs at the new URL (retry-on-next-boot)', async () => {
    let orphanDeleted = false;
    let secretEndpointHit = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_current',
          url: NEW_URL,
          description: BOT_DESC,
          events: ['qurl.accessed', 'qurl.expired'],
          owner_id: 'auth0|bot',
        },
        deadOrphan({ webhook_id: 'wh_stale_orphan' }),
      ] } }),
      'DELETE /v1/webhooks/wh_stale_orphan': () => { orphanDeleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks/wh_current/secret': () => {
        secretEndpointHit = true;
        return { body: { data: { webhook_id: 'wh_current', secret: 'whsec_rot_server_generated' } } };
      },
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(orphanDeleted).toBe(true); // sweep ran despite existing sub at new URL
    expect(secretEndpointHit).toBe(true); // normal rotate path also ran
    expect(result.webhookId).toBe('wh_current');
  });

  it('does NOT delete a HEALTHY cross-host sub (liveness gate protects siblings whose last delivery succeeded)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_other_region',
          url: 'https://discord.eu-central-1.example.com/webhooks/qurl', // different host, same path, same description prefix
          description: 'Discord bot view counter (region=eu-central-1, env=sandbox) [ORPHAN]',

          events: ['qurl.accessed', 'qurl.expired'],
          failure_count: 0,
          last_delivery_success: true, // healthy
        },
      ] } }),
      'DELETE /v1/webhooks/wh_other_region': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false); // critical: healthy active-active sibling untouched
    expect(result.action).toBe('created');
  });

  it.each([
    ['null', null],
    ['undefined', undefined],
    ['missing entirely (field omitted)', '__MISSING__'],
  ])('does NOT delete a cross-host sub with last_delivery_success=%s (presumed-alive)', async (_label, livenessValue) => {
    let deleted = false;
    const sub = {
      webhook_id: 'wh_no_deliveries_yet',
      url: 'https://otherhost.example/webhooks/qurl',
      description: `${BOT_DESC} [ORPHAN]`,
      events: ['qurl.accessed'],
      failure_count: 0,
    };
    if (livenessValue !== '__MISSING__') sub.last_delivery_success = livenessValue;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [sub] } }),
      'DELETE /v1/webhooks/wh_no_deliveries_yet': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('does NOT delete a description that matches the prefix without the " (" boundary (no over-match)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_overmatch',
          url: OLD_URL,
          description: 'Discord bot view counterX (env=sandbox)',
          events: ['qurl.accessed'],
          failure_count: 100,
          last_delivery_success: false,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_overmatch': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('continues with create when a DELETE fails (5xx) so the bot still registers; next boot retries the orphan', async () => {
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    let createCalled = false;
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_orphan_5xx' }),
        ] } }),
        'DELETE /v1/webhooks/wh_orphan_5xx': () => ({ status: 503, body: { error: 'transient' } }),
        'POST /v1/webhooks': () => {
          createCalled = true;
          return { status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } };
        },
      });
      const result = await ensureWebhookSubscription(BOT_OPTS);
      expect(createCalled).toBe(true);
      expect(result.action).toBe('created');
      expect(result.webhookId).toBe('wh_new');
      expect(errorSpy).toHaveBeenCalledWith(expect.stringContaining('URL-migration orphan delete failed'));
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('retries a previously-failed orphan DELETE on the FOLLOWING boot (sweep is not gated on create-fresh)', async () => {
    let orphanDeletedOnBoot2 = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_new', url: NEW_URL, description: BOT_DESC, events: ['qurl.accessed', 'qurl.expired'], owner_id: 'auth0|bot' },
        deadOrphan({ webhook_id: 'wh_orphan_retry' }),
      ] } }),
      'DELETE /v1/webhooks/wh_orphan_retry': () => { orphanDeletedOnBoot2 = true; return { status: 204, body: '' }; },
    });
    const result = await ensureWebhookSubscription({ ...BOT_OPTS, initialSecret: 'whsec_known_server_generated' });
    expect(orphanDeletedOnBoot2).toBe(true);
    expect(result.action).toBe('reused');
  });

  it('treats DELETE 404 as success AND distinguishes the log line (concurrent cleanup by another invocation)', async () => {
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_already_gone' }),
        ] } }),
        'DELETE /v1/webhooks/wh_already_gone': () => ({ status: 404, body: { error: 'not found' } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      const result = await ensureWebhookSubscription(BOT_OPTS);
      expect(result.action).toBe('created');
      expect(result.webhookId).toBe('wh_new');
      const lines = logSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string');
      const absentLine = lines.find(l => l.includes('URL-migration orphan already absent'));
      const deletedLine = lines.find(l => l.includes('URL-migration orphan deleted'));
      expect(absentLine).toBeDefined();
      expect(deletedLine).toBeUndefined(); // critical: no false attribution
    } finally {
      logSpy.mockRestore();
    }
  });

  it('logs a persistent 4xx DELETE failure at WARN exactly once per (webhook_id, status) per process', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    let deleteAttempts = 0;
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_persistent_403' }),
        ] } }),
        'DELETE /v1/webhooks/wh_persistent_403': () => {
          deleteAttempts += 1;
          return { status: 403, body: { error: 'forbidden' } };
        },
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      expect(deleteAttempts).toBe(2); // DELETE attempted both times
      const warnLines = warnSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed with persistent 4xx'));
      const errorLines = errorSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed'));
      expect(warnLines).toHaveLength(1); // WARN logged exactly once
      expect(errorLines).toHaveLength(0); // never logged at ERROR
    } finally {
      warnSpy.mockRestore();
      errorSpy.mockRestore();
      _resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('routes 429 DELETE failures to the transient/ERROR branch (rate-limit is NOT a persistent client error)', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_persistent_429' }),
        ] } }),
        'DELETE /v1/webhooks/wh_persistent_429': () => ({ status: 429, body: { error: 'rate-limited' } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      const errorLines = errorSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed (continuing'));
      const warnLines = warnSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed with persistent 4xx'));
      expect(errorLines).toHaveLength(2); // 429 → ERROR on each call (transient)
      expect(warnLines).toHaveLength(0); // never suppressed at WARN
    } finally {
      errorSpy.mockRestore();
      warnSpy.mockRestore();
      _resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('logs a 5xx DELETE failure at ERROR on every invocation (transient — repeating IS the signal)', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    const warnSpy = jest.spyOn(console, 'warn').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_persistent_503' }),
        ] } }),
        'DELETE /v1/webhooks/wh_persistent_503': () => ({ status: 503, body: { error: 'transient' } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      const errorLines = errorSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed (continuing'));
      const warnLines = warnSpy.mock.calls.map(c => c[0]).filter(l => typeof l === 'string' && l.includes('URL-migration orphan delete failed with persistent 4xx'));
      expect(errorLines).toHaveLength(2); // ERROR on EACH invocation
      expect(warnLines).toHaveLength(0); // never at WARN
    } finally {
      errorSpy.mockRestore();
      warnSpy.mockRestore();
      _resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('does NOT classify same-hostname different-port as cross-host (port-insensitive comparison)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_same_host_diff_port',
          url: 'https://discord.connector.example.com:8443/webhooks/qurl',
          description: `${BOT_DESC} [ORPHAN]`,

          events: ['qurl.accessed'],
          failure_count: 9999,
          last_delivery_success: false,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_same_host_diff_port': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('does NOT touch same-host subs at a DIFFERENT path (path filter)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_other_path',
          url: 'https://example.test/webhooks/something-else',
          description: `${BOT_DESC} [ORPHAN]`, // same prefix
          events: ['qurl.accessed'],
          failure_count: 100,
          last_delivery_success: false,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_other_path': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
    expect(result.action).toBe('created');
  });

  it('logs each deletion at INFO with old_url + webhook_id + description + failure_count + last_delivery_success', async () => {
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_orphan_log', failure_count: 99 }),
        ] } }),
        'DELETE /v1/webhooks/wh_orphan_log': () => ({ status: 204, body: '' }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      const orphanLine = logSpy.mock.calls
        .map(c => c[0])
        .find(line => typeof line === 'string' && line.includes('URL-migration orphan deleted'));
      expect(orphanLine).toBeDefined();
      const jsonStart = orphanLine.indexOf('{');
      const meta = JSON.parse(orphanLine.slice(jsonStart));
      expect(meta).toMatchObject({
        old_url: OLD_URL,
        webhook_id: 'wh_orphan_log',
        description: `${BOT_DESC} [ORPHAN]`,
        failure_count: 99,
        last_delivery_success: false,
      });
    } finally {
      logSpy.mockRestore();
    }
  });

  it('paginates through orphan candidates (cursor walk on the sweep list, same as findExistingSubscriptions)', async () => {
    let deletedIds = [];
    mockFetchResponses({
      'GET /v1/webhooks?limit=100': () => ({ body: {
        data: [{ webhook_id: 'wh_unrelated', url: 'https://other.example/hook', description: 'other service', events: [] }],
        meta: { next_cursor: 'page2', has_more: true },
      } }),
      'GET /v1/webhooks?cursor=page2&limit=100': () => ({ body: {
        data: [deadOrphan({ webhook_id: 'wh_orphan_paged' })],
        meta: { next_cursor: '', has_more: false },
      } }),
      'DELETE /v1/webhooks/wh_orphan_paged': () => { deletedIds.push('wh_orphan_paged'); return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(deletedIds).toEqual(['wh_orphan_paged']);
    expect(result.action).toBe('created');
  });

  it('deletes MULTIPLE cross-host orphans (multi-rename history) before create', async () => {
    const deletedIds = [];
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        deadOrphan({ webhook_id: 'wh_orphan_a', url: 'https://oldhost-a.example/webhooks/qurl' }),
        deadOrphan({ webhook_id: 'wh_orphan_b', url: 'https://oldhost-b.example/webhooks/qurl' }),
      ] } }),
      'DELETE /v1/webhooks/wh_orphan_a': () => { deletedIds.push('wh_orphan_a'); return { status: 204, body: '' }; },
      'DELETE /v1/webhooks/wh_orphan_b': () => { deletedIds.push('wh_orphan_b'); return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    const result = await ensureWebhookSubscription(BOT_OPTS);
    expect(deletedIds.sort()).toEqual(['wh_orphan_a', 'wh_orphan_b']);
    expect(result.action).toBe('created');
  });

  it('a single DELETE 5xx does not prevent the OTHER orphan from being deleted in the same sweep', async () => {
    const errorSpy = jest.spyOn(console, 'error').mockImplementation(() => {});
    const deletedIds = [];
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_5xx', url: 'https://oldhost-a.example/webhooks/qurl' }),
          deadOrphan({ webhook_id: 'wh_ok',  url: 'https://oldhost-b.example/webhooks/qurl' }),
        ] } }),
        'DELETE /v1/webhooks/wh_5xx': () => ({ status: 503, body: { error: 'transient' } }),
        'DELETE /v1/webhooks/wh_ok':  () => { deletedIds.push('wh_ok');  return { status: 204, body: '' }; },
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      const result = await ensureWebhookSubscription(BOT_OPTS);
      expect(deletedIds).toEqual(['wh_ok']);
      expect(result.action).toBe('created');
    } finally {
      errorSpy.mockRestore();
    }
  });

  it('does NOT delete a cross-host sub with last_delivery_success=false but failure_count below the transient-failure floor', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_transient',
          url: 'https://discord.eu-central-1.example.com/webhooks/qurl',
          description: `${BOT_DESC} [ORPHAN]`,

          events: ['qurl.accessed', 'qurl.expired'],
          failure_count: 1, // below MIN_FAILURES (30)
          last_delivery_success: false,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_transient': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('does NOT delete when failure_count is negative (fails closed)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_negative',
          url: OLD_URL,
          description: `${BOT_DESC} [ORPHAN]`,
          events: ['qurl.accessed', 'qurl.expired'],
          last_delivery_success: false,
          failure_count: -1,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_negative': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('does NOT delete when failure_count is missing or non-numeric (fails closed on schema drift)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        {
          webhook_id: 'wh_no_count',
          url: OLD_URL,
          description: `${BOT_DESC} [ORPHAN]`,
          events: ['qurl.accessed', 'qurl.expired'],
          last_delivery_success: false,
        },
      ] } }),
      'DELETE /v1/webhooks/wh_no_count': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(deleted).toBe(false);
  });

  it('logs the liveness-gated near-miss count for CloudWatch observability', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          {
            webhook_id: 'wh_healthy',
            url: 'https://discord.eu-central-1.example.com/webhooks/qurl',
            description: `${BOT_DESC} [ORPHAN]`,

            events: ['qurl.accessed'],
            failure_count: 0,
            last_delivery_success: true,
          },
          {
            webhook_id: 'wh_transient',
            url: 'https://discord.eu-west-1.example.com/webhooks/qurl',
            description: `${BOT_DESC} [ORPHAN]`,

            events: ['qurl.accessed'],
            failure_count: 1,
            last_delivery_success: false,
          },
        ] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      const nearMissLine = logSpy.mock.calls
        .map(c => c[0])
        .find(line => typeof line === 'string' && line.includes('liveness-gated near-misses'));
      expect(nearMissLine).toBeDefined();
      const meta = JSON.parse(nearMissLine.slice(nearMissLine.indexOf('{')));
      expect(meta).toMatchObject({
        near_miss_count: 2,
        orphan_delete_attempts: 0,
        url: NEW_URL,
      });
    } finally {
      logSpy.mockRestore();
    }
  });

  it('dedupes the near-miss log per process (steady-state perpetual near-miss does not spam every boot)', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          {
            webhook_id: 'wh_healthy',
            url: 'https://discord.eu-central-1.example.com/webhooks/qurl',
            description: `${BOT_DESC} [ORPHAN]`,

            events: ['qurl.accessed'],
            failure_count: 0,
            last_delivery_success: true,
          },
        ] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      await ensureWebhookSubscription(BOT_OPTS);
      const nearMissLines = logSpy.mock.calls
        .map(c => c[0])
        .filter(line => typeof line === 'string' && line.includes('liveness-gated near-misses'));
      expect(nearMissLines).toHaveLength(1); // suppressed on second invocation
    } finally {
      logSpy.mockRestore();
      _resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('re-fires the near-miss log when the count CHANGES (something new became sweep-eligible)', async () => {
    const { _resetUrlMigrationOrphanDeleteSuppressionCache } = _internals;
    _resetUrlMigrationOrphanDeleteSuppressionCache();
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    let listCallCount = 0;
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => {
          listCallCount += 1;
          const subs = [{
            webhook_id: 'wh_healthy_a',
            url: 'https://discord.eu-central-1.example.com/webhooks/qurl',
            description: `${BOT_DESC} [ORPHAN]`,

            events: ['qurl.accessed'],
            failure_count: 0,
            last_delivery_success: true,
          }];
          if (listCallCount >= 3) {
            subs.push({
              webhook_id: 'wh_healthy_b',
              url: 'https://discord.eu-west-1.example.com/webhooks/qurl',
              description: `${BOT_DESC} [ORPHAN]`,

              events: ['qurl.accessed'],
              failure_count: 0,
              last_delivery_success: true,
            });
          }
          return { body: { data: subs } };
        },
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS); // count=1, fires
      await ensureWebhookSubscription(BOT_OPTS); // count=1, suppressed
      await ensureWebhookSubscription(BOT_OPTS); // count=2, re-fires
      const nearMissLines = logSpy.mock.calls
        .map(c => c[0])
        .filter(line => typeof line === 'string' && line.includes('liveness-gated near-misses'));
      expect(nearMissLines).toHaveLength(2); // first + third
    } finally {
      logSpy.mockRestore();
      _resetUrlMigrationOrphanDeleteSuppressionCache();
    }
  });

  it('does NOT emit the near-miss log when there are zero candidates (steady state, no noise)', async () => {
    const logSpy = jest.spyOn(console, 'log').mockImplementation(() => {});
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          { webhook_id: 'wh_connector', url: 'https://s3-connector.example/webhooks/qurl', description: 'qurl-s3-connector ...', events: [], failure_count: 0, last_delivery_success: true },
        ] } }),
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      await ensureWebhookSubscription(BOT_OPTS);
      const nearMissLine = logSpy.mock.calls
        .map(c => c[0])
        .find(line => typeof line === 'string' && line.includes('liveness-gated near-misses'));
      expect(nearMissLine).toBeUndefined();
    } finally {
      logSpy.mockRestore();
    }
  });

  it('skips a row with a malformed URL gracefully (urlHost/urlPathname return null)', async () => {
    let createCalled = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_junk_url', url: 'not://a valid url with spaces', description: `${BOT_DESC} [ORPHAN]`, events: [], failure_count: 999, last_delivery_success: false },
      ] } }),
      'POST /v1/webhooks': () => { createCalled = true; return { status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }; },
    });
    await ensureWebhookSubscription(BOT_OPTS);
    expect(createCalled).toBe(true);
  });

  it('skips the sweep entirely when urlMigrationSweepEnabled=false (hard guard for active-active rollout)', async () => {
    let deleted = false;
    let nearMissLogged = false;
    const logSpy = jest.spyOn(console, 'log').mockImplementation((line) => {
      if (typeof line === 'string' && (line.includes('liveness-gated near-misses')
          || line.includes('retained without retirement markers'))) {
        nearMissLogged = true;
      }
    });
    try {
      mockFetchResponses({
        'GET /v1/webhooks': () => ({ body: { data: [
          deadOrphan({ webhook_id: 'wh_would_orphan' }),
          deadOrphan({ webhook_id: 'wh_unmarked', description: BOT_DESC }),
          { webhook_id: 'wh_would_near_miss', url: OLD_URL, description: `${BOT_DESC} [ORPHAN]`, events: ['qurl.accessed'], failure_count: 0, last_delivery_success: true },
        ] } }),
        'DELETE /v1/webhooks/wh_would_orphan': () => { deleted = true; return { status: 204, body: '' }; },
        'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
      });
      const result = await ensureWebhookSubscription({ ...BOT_OPTS, urlMigrationSweepEnabled: false });
      expect(deleted).toBe(false); // hard-guard wins
      expect(nearMissLogged).toBe(false); // no observability noise when disabled
      expect(result.action).toBe('created');
    } finally {
      logSpy.mockRestore();
    }
  });

  it('runs the sweep normally when urlMigrationSweepEnabled defaults to true (no opt set)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [deadOrphan()] } }),
      'DELETE /v1/webhooks/wh_orphan': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription(BOT_OPTS); // no urlMigrationSweepEnabled key
    expect(deleted).toBe(true);
  });

  it('skips the sweep when description is empty (cannot derive a safe prefix)', async () => {
    let deleted = false;
    mockFetchResponses({
      'GET /v1/webhooks': () => ({ body: { data: [
        { webhook_id: 'wh_anything', url: OLD_URL, description: 'literally anything', events: [], failure_count: 1, last_delivery_success: false },
      ] } }),
      'DELETE /v1/webhooks/wh_anything': () => { deleted = true; return { status: 204, body: '' }; },
      'POST /v1/webhooks': () => ({ status: 201, body: { data: { webhook_id: 'wh_new', secret: 'whsec_new_server_generated' } } }),
    });
    await ensureWebhookSubscription({ ...BOT_OPTS, description: '' });
    expect(deleted).toBe(false);
  });
});

describe('isTruthyEnvFlag — env-var normalization (kill-switch semantics)', () => {
  const { isTruthyEnvFlag } = require('../src/qurl-webhook-registrar');
  it.each([
    ['1', true],
    ['true', true],
    ['TRUE', true],
    ['True', true],
    ['yes', true],
    ['YES', true],
    ['on', true],
    [' on ', true], // whitespace tolerated
  ])('treats %s as truthy', (value, expected) => {
    expect(isTruthyEnvFlag(value)).toBe(expected);
  });
  it.each([
    ['0', false],
    ['false', false],
    ['FALSE', false],
    ['no', false],
    ['off', false],
    ['', false],
    ['arbitrary-string', false],
    [undefined, false],
    [null, false],
    [42, false], // non-string
  ])('treats %s as falsy (no any-non-empty-string footgun)', (value, expected) => {
    expect(isTruthyEnvFlag(value)).toBe(expected);
  });
});

describe('buildUrlMigrationOrphanFilter — predicate factory edge cases', () => {
  const { buildUrlMigrationOrphanFilter, ORPHAN_FILTER_RESULTS, URL_MIGRATION_ORPHAN_MIN_FAILURES } = _internals;

  it.each([
    undefined, null, 42, 'X (env=prod)', 'X (env=prod) [orphan]',
    'X (env=prod) [ORPHAN] trailing', 'X (env=prod [ORPHAN])',
  ])('rejects an absent or inexact retirement suffix: %s', (description) => {
    const filter = buildUrlMigrationOrphanFilter({ bridgeUrl: 'https://bot.example/webhooks/qurl', descriptionPrefix: 'X' });
    expect(filter({ url: 'https://peer.example/webhooks/qurl', description,
      last_delivery_success: false, failure_count: Number.MAX_SAFE_INTEGER })).toBe(
      typeof description === 'string' ? ORPHAN_FILTER_RESULTS.NEAR_MISS_RETIREMENT : ORPHAN_FILTER_RESULTS.NO_MATCH,
    );
  });

  it.each([
    ['X [ORPHAN]', ORPHAN_FILTER_RESULTS.MATCH],
    ['Xylophone [ORPHAN]', ORPHAN_FILTER_RESULTS.NO_MATCH],
  ])('retains the exact prefix boundary with a retirement suffix: %s', (description, expected) => {
    const filter = buildUrlMigrationOrphanFilter({ bridgeUrl: 'https://bot.example/webhooks/qurl', descriptionPrefix: 'X' });
    expect(filter({ url: 'https://peer.example/webhooks/qurl', description,
      last_delivery_success: false, failure_count: 1475 })).toBe(expected);
  });

  it('returns null when descriptionPrefix is empty (sweep disabled)', () => {
    expect(buildUrlMigrationOrphanFilter({ bridgeUrl: 'https://bot.example/webhooks/qurl', descriptionPrefix: '' })).toBeNull();
  });

  it('returns null when bridgeUrl is unparseable (sweep disabled, no false-positive deletes possible)', () => {
    expect(buildUrlMigrationOrphanFilter({ bridgeUrl: 'not://a real url', descriptionPrefix: 'X' })).toBeNull();
  });

  it('classifies a healthy cross-host candidate as NEAR_MISS_LIVENESS (not MATCH)', () => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://other.test.example/webhooks/qurl',
      description: 'X (env=prod) [ORPHAN]',
      failure_count: 0,
      last_delivery_success: true,
    })).toBe(ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS);
  });

  it('classifies a transient-failure cross-host candidate as NEAR_MISS_LIVENESS (failure_count under threshold)', () => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://other.test.example/webhooks/qurl',
      description: 'X (env=prod) [ORPHAN]',
      failure_count: URL_MIGRATION_ORPHAN_MIN_FAILURES - 1, // just under
      last_delivery_success: false,
    })).toBe(ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS);
  });

  it('classifies a confirmed orphan (cross-host + matching desc + dead + many failures) as MATCH', () => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://other.test.example/webhooks/qurl',
      description: 'X (env=prod) [ORPHAN]',
      failure_count: URL_MIGRATION_ORPHAN_MIN_FAILURES,
      last_delivery_success: false,
    })).toBe(ORPHAN_FILTER_RESULTS.MATCH);
  });

  it('classifies a same-host candidate as NO_MATCH regardless of liveness', () => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://bot.test.example/webhooks/qurl',
      description: 'X (env=prod) [ORPHAN]',
      failure_count: 9999,
      last_delivery_success: false,
    })).toBe(ORPHAN_FILTER_RESULTS.NO_MATCH);
  });

  it.each([
    ['NaN', NaN],
    ['Infinity', Infinity],
    ['-Infinity', -Infinity],
  ])('classifies a candidate with non-finite failure_count (%s) as NEAR_MISS_LIVENESS (fail-closed against latent fail-open)', (_label, failureCount) => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://other.test.example/webhooks/qurl',
      description: 'X (env=prod) [ORPHAN]',
      failure_count: failureCount,
      last_delivery_success: false,
    })).toBe(ORPHAN_FILTER_RESULTS.NEAR_MISS_LIVENESS);
  });

  it('classifies a sibling-service candidate (non-matching description prefix) as NO_MATCH', () => {
    const f = buildUrlMigrationOrphanFilter({
      bridgeUrl: 'https://bot.test.example/webhooks/qurl',
      descriptionPrefix: 'X',
    });
    expect(f({
      url: 'https://other.test.example/webhooks/qurl',
      description: 'qurl-s3-connector resource.closed subscription',
      failure_count: 9999,
      last_delivery_success: false,
    })).toBe(ORPHAN_FILTER_RESULTS.NO_MATCH);
  });
});

describe('deriveDescriptionPrefix — internal helper (orphan-sweep safety net)', () => {
  const { deriveDescriptionPrefix } = _internals;
  it('returns the prefix up to the first " ("', () => {
    expect(deriveDescriptionPrefix('Discord bot view counter (region=us-east-2, env=sandbox)'))
      .toBe('Discord bot view counter');
    expect(deriveDescriptionPrefix('Discord bot view counter (guild=123, via=oauth)'))
      .toBe('Discord bot view counter');
  });
  it('returns the whole string when no " (" is present', () => {
    expect(deriveDescriptionPrefix('just a flat description')).toBe('just a flat description');
  });
  it('returns "" for empty / non-string inputs', () => {
    expect(deriveDescriptionPrefix('')).toBe('');
    expect(deriveDescriptionPrefix(undefined)).toBe('');
    expect(deriveDescriptionPrefix(null)).toBe('');
    expect(deriveDescriptionPrefix(42)).toBe('');
  });
});

describe('callQurlService — exported contract', () => {
  const { callQurlService } = require('../src/qurl-webhook-registrar');

  beforeEach(() => { global.fetch = jest.fn(); });
  afterAll(() => { global.fetch = ORIGINAL_FETCH; });

  it('is exported as a top-level function (not _internals)', () => {
    expect(typeof callQurlService).toBe('function');
  });

  it('returns the JSON-parsed body on 2xx', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => JSON.stringify({ data: [{ id: 'x' }] }),
    }));
    const out = await callQurlService({
      method: 'GET', path: '/v1/webhooks', apiEndpoint: 'https://q.example', apiKey: 'k',
    });
    expect(out).toEqual({ data: [{ id: 'x' }] });
  });

  it('forwards Authorization: Bearer <apiKey>', async () => {
    global.fetch = jest.fn(async () => ({
      ok: true, status: 200, text: async () => '{}',
    }));
    await callQurlService({
      method: 'GET', path: '/v1/webhooks', apiEndpoint: 'https://q.example', apiKey: 'secret-k',
    });
    const opts = global.fetch.mock.calls[0][1];
    expect(opts.headers.Authorization).toBe('Bearer secret-k');
  });

  it('throws on non-2xx with the QurlServiceError shape (op + status)', async () => {
    global.fetch = jest.fn(async () => ({
      ok: false, status: 503, text: async () => '',
    }));
    await expect(callQurlService({
      method: 'GET', path: '/v1/webhooks', apiEndpoint: 'https://q.example', apiKey: 'k',
    })).rejects.toThrow(/returned 503/);
  });
});

it('reuses a persisted format-drift response across registrar runs without rotating', async () => {
  const secret = 'new-format-do-not-log-secret';
  mockFetchResponses({
    'GET /v1/webhooks': () => ({ body: { data: [{
      webhook_id: 'wh_existing', url: BASE_OPTS.bridgeUrl, events: ['qurl.accessed', 'qurl.expired'],
    }] } }),
  });
  const warn = jest.spyOn(console, 'warn').mockImplementation(() => {});
  try {
    for (let run = 0; run < 2; run++) {
      // eslint-disable-next-line no-await-in-loop
      await expect(ensureWebhookSubscription({ ...BASE_OPTS, initialSecret: secret }))
        .resolves.toMatchObject({ action: 'reused', secret });
    }
    expect(JSON.stringify(warn.mock.calls)).not.toContain(secret);
  } finally {
    warn.mockRestore();
  }
});
