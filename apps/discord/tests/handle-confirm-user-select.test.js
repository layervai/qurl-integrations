const {
  SENDER_ID,
  SEND_FLOW_TTL_SECONDS,
  SEND_STAGE_AWAITING_CONFIRM,
  handleConfirmUserSelect,
  isPrewarmCall,
  logger,
  makeInteraction,
  makeUser,
  mockTransitionFlow,
} = require('./helpers/qurl-send-fixtures');

describe('handleConfirmUserSelect', () => {
  const u1 = '100000000000000001';

  function makeSelectInteraction({
    users = [makeUser(u1)],
    roles = [],
    canMentionEveryone = false,
    guildMemberCache = null,
    ...rest
  } = {}) {
    const int = makeInteraction(rest);
    int.users = new Map(users.map((u) => [u.id, u]));
    int.roles = new Map(roles);
    int.memberPermissions = {
      has: jest.fn(() => canMentionEveryone),
    };
    if (guildMemberCache && int.guild) {
      int.guild.members.cache = guildMemberCache;
    }
    return int;
  }

  const initialPayload = {
    resourceType: 'file',
    resourceLabel: 'x.png',
    recipientIds: [],
    expiresIn: '24h',
    selfDestructSeconds: null,
    personalMessage: null,
  };

  test('valid pick → transitionFlow with new recipientIds + update', async () => {
    const beforeSecs = Math.floor(Date.now() / 1000);
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      stage_to: SEND_STAGE_AWAITING_CONFIRM,
      payload: expect.objectContaining({ recipients: [expect.objectContaining({ id: u1 })] }),
      terminal: false,
      set_expires_at: expect.any(Number),
    }));
    const callArgs = mockTransitionFlow.mock.calls[0][2];
    const SKEW = 5;
    expect(callArgs.set_expires_at).toBeGreaterThanOrEqual(beforeSecs + SEND_FLOW_TTL_SECONDS - SKEW);
    expect(callArgs.set_expires_at).toBeLessThanOrEqual(Math.floor(Date.now() / 1000) + SEND_FLOW_TTL_SECONDS + SKEW);
    expect(logger.audit).toHaveBeenCalledWith('send_confirm_picked', {
      flow_id: 'fid', user_id: SENDER_ID, recipient_count: 1,
    });
    expect(int.editReply).toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Sending file/);
  });

  test('repicking a canonical card preserves the recipient list format', async () => {
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: { ...initialPayload, recipients: [] }, version: 1 } });
    const updated = mockTransitionFlow.mock.calls[0][2].payload;
    expect(updated.recipients).toEqual([{ id: u1, alias: expect.any(String) }]);
    expect(updated).not.toHaveProperty('recipientIds');
    expect(updated).not.toHaveProperty('recipientAliases');
    expect(int.editReply).toHaveBeenCalled();
  });

  test('empty pick → deferUpdate, no transition, no editReply', async () => {
    const int = makeSelectInteraction({ users: [] });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(int.deferUpdate).toHaveBeenCalled();
    expect(logger.audit).not.toHaveBeenCalledWith('send_confirm_picked', expect.anything());
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply).not.toHaveBeenCalled();
  });

  test('deferUpdate fires before transitionFlow await — protects Discord 3s ack budget on slow DDB', async () => {
    let deferAckedBeforeTransition = false;
    const int = makeSelectInteraction();
    mockTransitionFlow.mockImplementationOnce(async () => {
      deferAckedBeforeTransition = int.deferUpdate.mock.calls.length > 0;
      return { result: 'ok', version: 2 };
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(deferAckedBeforeTransition).toBe(true);
  });

  test('duplicate whose deferUpdate is rejected cannot mutate flow state', async () => {
    const duplicate = makeSelectInteraction();
    duplicate.deferUpdate.mockRejectedValueOnce(new Error('Unknown interaction'));

    await handleConfirmUserSelect(duplicate, {
      flow_id: 'fid', row: { payload: initialPayload, version: 1 },
    });

    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(duplicate.editReply).not.toHaveBeenCalled();
    expect(duplicate.followUp).not.toHaveBeenCalled();
  });

  test('client-side already-replied error continues when this object owns the acknowledgement', async () => {
    const int = makeSelectInteraction();
    int.deferred = true;
    const err = new Error('The reply to this interaction has already been sent or deferred.');
    err.code = 'InteractionAlreadyReplied';
    int.deferUpdate.mockRejectedValueOnce(err);

    await handleConfirmUserSelect(int, {
      flow_id: 'fid', row: { payload: initialPayload, version: 1 },
    });

    expect(mockTransitionFlow).toHaveBeenCalledTimes(1);
    expect(int.editReply).toHaveBeenCalled();
    expect(logger.debug).toHaveBeenCalledWith(
      expect.stringContaining('already acknowledged by this handler'),
      expect.objectContaining({ flow_id: 'fid' }),
    );
  });

  test('client-side already-replied error stops when this object does not own the acknowledgement', async () => {
    const duplicate = makeSelectInteraction();
    const err = new Error('The reply to this interaction has already been sent or deferred.');
    err.code = 'InteractionAlreadyReplied';
    duplicate.deferUpdate.mockRejectedValueOnce(err);

    await handleConfirmUserSelect(duplicate, {
      flow_id: 'fid', row: { payload: initialPayload, version: 1 },
    });

    expect(duplicate.deferred).toBe(false);
    expect(duplicate.replied).toBe(false);
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(duplicate.editReply).not.toHaveBeenCalled();
  });

  test('two delivered copies produce one successful pick and no superseded card', async () => {
    const accepted = makeSelectInteraction();
    const duplicate = makeSelectInteraction();
    let rejectDuplicateAck;
    duplicate.deferUpdate.mockImplementationOnce(() => new Promise((_, reject) => {
      rejectDuplicateAck = reject;
    }));
    let transitionEntered;
    const transitionStarted = new Promise((resolve) => { transitionEntered = resolve; });
    let finishTransition;
    mockTransitionFlow.mockImplementationOnce(() => new Promise((resolve) => {
      finishTransition = resolve;
      transitionEntered();
    }));

    const deliveries = Promise.all([
      handleConfirmUserSelect(accepted, {
        flow_id: 'fid', row: { payload: initialPayload, version: 1 },
      }),
      handleConfirmUserSelect(duplicate, {
        flow_id: 'fid', row: { payload: initialPayload, version: 1 },
      }),
    ]);
    await transitionStarted;
    rejectDuplicateAck(new Error('Unknown interaction'));
    finishTransition({ result: 'ok', version: 2 });
    await deliveries;

    expect(mockTransitionFlow).toHaveBeenCalledTimes(1);
    expect(accepted.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/Sending file/),
    }));
    const allEdits = [accepted, duplicate]
      .flatMap((int) => int.editReply.mock.calls.map(([payload]) => payload.content));
    expect(allEdits).not.toEqual(expect.arrayContaining([
      expect.stringMatching(/superseded/i),
    ]));
  });

  test('pick combining a bot AND sender → sender survives, bot is dropped, flow advances', async () => {
    const bot1 = '100000000000000099';
    const int = makeSelectInteraction({
      users: [makeUser(bot1, { bot: true }), makeUser(SENDER_ID)],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const payload = mockTransitionFlow.mock.calls[0][2].payload;
    expect(payload.recipients.map(recipient => recipient.id)).toEqual([SENDER_ID]);
    expect(payload.selfIncluded).toBe(true);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/bot/);
    expect(updated.content).toMatch(/Send includes you/);
    expect(updated.content).toMatch(/Sending file/);
  });

  test('all bots picked → re-prompt warning prepended to full confirm card (resource header preserved)', async () => {
    const int = makeSelectInteraction({
      users: [makeUser(u1, { bot: true })],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/bots/);
    expect(updated.content).toMatch(/Sending file/);
    expect(updated.content).toMatch(/Requested expiry/);
  });

  test('defense-in-depth: cap-exceeded pick rejected even though picker setMaxValues makes it unreachable today', async () => {
    const users = Array.from({ length: 26 }, (_, i) => makeUser(`1000000000000000${String(i).padStart(2, '0')}`));
    const int = makeSelectInteraction({ users });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Pick at most/);
    expect(updated.content).toMatch(/Sending file/);
  });

  test('partial-bot pick → transitionFlow with non-bot users + warning surfaces on card', async () => {
    const u2 = '100000000000000002';
    const u3 = '100000000000000003';
    const bot1 = '100000000000000099';
    const int = makeSelectInteraction({
      users: [
        makeUser(u1),
        makeUser(u2),
        makeUser(u3),
        makeUser(bot1, { bot: true }),
      ],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({ recipients: [u1, u2, u3].map(id => expect.objectContaining({ id })) }),
    }));
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/bot/);
    expect(updated.content).toMatch(/Sending file/);
  });

  test('transitionFlow conflict → superseded message', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(logger.audit).not.toHaveBeenCalledWith('send_confirm_picked', expect.anything());
    expect(int.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/superseded/),
    }));
  });

  test('transitionFlow not_found → expired message', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'not_found' });
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(int.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/expired/),
    }));
  });

  test('transitionFlow throw → targeted ephemeral retry, NOT generic "superseded" copy', async () => {
    mockTransitionFlow.mockRejectedValueOnce(new Error('ddb gone'));
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(logger.audit).not.toHaveBeenCalledWith('send_confirm_picked', expect.anything());
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/Could not save your pick/i),
      flags: 64,
    }));
    expect(int.editReply).not.toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/superseded/i),
    }));
    expect(logger.error).toHaveBeenCalledWith(
      expect.stringMatching(/transitionFlow threw/),
      expect.objectContaining({ flow_id: 'fid' }),
    );
  });

  test('mentionable picker: role pick → role members expanded, flow advances with merged recipientIds', async () => {
    const u2 = '100000000000000002';
    const u3 = '100000000000000003';
    const role = ['role-eng', {
      id: 'role-eng',
      mentionable: true,
      members: new Map([
        [u2, { user: makeUser(u2) }],
        [u3, { user: makeUser(u3) }],
      ]),
    }];
    const int = makeSelectInteraction({
      users: [makeUser(u1)],
      roles: [role],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({
        recipients: expect.arrayContaining([u1, u2, u3].map(id => expect.objectContaining({ id }))),
      }),
    }));
    expect(mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id).length).toBe(3);
  });

  test('mentionable picker: @everyone role WITHOUT MENTION_EVERYONE → all-invalid branch surfaces gated warning', async () => {
    const int = makeSelectInteraction({
      users: [],
      roles: [],
      canMentionEveryone: false,
    });
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/@everyone/);
    expect(updated.content).toMatch(/Mention Everyone/);
    expect(updated.content).toMatch(/Sending file/);
  });

  test('mentionable picker: @everyone role WITH MENTION_EVERYONE → expands via guild.members.cache, flow advances', async () => {
    const u2 = '100000000000000002';
    const u3 = '100000000000000003';
    const bot1 = '100000000000000099';
    const cache = new Map([
      [u2, { user: makeUser(u2) }],
      [u3, { user: makeUser(u3) }],
      [bot1, { user: makeUser(bot1, { bot: true }) }],
    ]);
    const int = makeSelectInteraction({
      users: [],
      roles: [],
      canMentionEveryone: true,
      guildMemberCache: cache,
    });
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const recipientIds = mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id);
    expect(recipientIds.sort()).toEqual([u2, u3].sort());
    expect(recipientIds).not.toContain(bot1);
  });

  test.each([false, true])('mentionable picker: bot-only selection has accurate rejection copy (everyone=%s)', async (everyone) => {
    const bot1 = makeUser('100000000000000091', { bot: true });
    const bot2 = makeUser('100000000000000092', { bot: true });
    const botRole = ['role-bots', {
      id: 'role-bots',
      mentionable: true,
      members: new Map([[bot1.id, { user: bot1 }], [bot2.id, { user: bot2 }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: everyone ? [] : [botRole],
      canMentionEveryone: everyone,
      guildMemberCache: everyone ? botRole[1].members : null,
    });
    if (everyone) int.roles = new Map([[int.guild.id, { id: int.guild.id }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toContain(everyone ? '`@everyone` has no non-bot members' : 'Bot accounts from this selection were excluded');
    expect(updated.content).toMatch(/Sending file/);
  });

  test('mentionable picker: sender via role pick → flow advances, selfIncluded flips on (#322 parity)', async () => {
    const senderUser = makeUser(SENDER_ID);
    const senderRole = ['role-sender', {
      id: 'role-sender',
      mentionable: true,
      members: new Map([[SENDER_ID, { user: senderUser }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: [senderRole],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const payload = mockTransitionFlow.mock.calls[0][2].payload;
    expect(payload.recipients.map(recipient => recipient.id)).toEqual([SENDER_ID]);
    expect(payload.selfIncluded).toBe(true);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Send includes you/);
  });

  test('mentionable picker: sender via @everyone-cache expansion → selfIncluded flips on (parity with named-role path)', async () => {
    const senderMember = { user: makeUser(SENDER_ID) };
    const cache = new Map([[SENDER_ID, senderMember]]);
    const int = makeSelectInteraction({
      users: [],
      roles: [],
      canMentionEveryone: true,
      guildMemberCache: cache,
    });
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const payload = mockTransitionFlow.mock.calls[0][2].payload;
    expect(payload.recipients.map(recipient => recipient.id)).toEqual([SENDER_ID]);
    expect(payload.selfIncluded).toBe(true);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Send includes you/);
  });

  test('mentionable picker: missing interaction.memberPermissions → canMentionEveryone defaults false, @everyone denied', async () => {
    const int = makeSelectInteraction({
      users: [],
      roles: [],
      canMentionEveryone: false,
    });
    int.memberPermissions = undefined;
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/@everyone/);
    expect(updated.content).toMatch(/Mention Everyone/);
  });

  test.each([[false, false], [true, false], [false, true], [true, true]])('bounded selection: partial valid=%s, everyone=%s', async (partialValid, everyone) => {
    const members = new Map(Array.from({ length: 101 }, (_, i) => {
      const bot = makeUser(String(200000000000000000n + BigInt(i)), { bot: true });
      return [bot.id, { user: bot }];
    }));
    const int = makeSelectInteraction({
      users: partialValid ? [makeUser(u1)] : [],
      roles: everyone ? [] : [['large-role', { id: 'large-role', mentionable: true, members }]],
      canMentionEveryone: everyone,
      guildMemberCache: everyone ? members : null,
    });
    if (everyone) int.roles = new Map([[int.guild.id, { id: int.guild.id }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    if (partialValid) expect(mockTransitionFlow).toHaveBeenCalled();
    else expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls.at(-1)[0];
    expect(updated.content).toContain('This selection could not be fully checked — pick individual users or smaller roles');
    expect(updated.content).not.toContain('have no non-bot members');
    if (partialValid) expect(updated.content).toContain('At least 100 bot(s)');
  });

  test('partially cached role with a human advances and keeps the membership warning', async () => {
    const member = { user: makeUser(u1) };
    const cache = new Map([[u1, member]]);
    const int = makeSelectInteraction({ users: [], guildMemberCache: cache,
      roles: [['role-partial', { id: 'role-partial', mentionable: true, members: cache }]],
    });
    int.guild.memberCount = 10;
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({ recipients: [expect.objectContaining({ id: u1 })], warningsBlock: expect.stringContaining('Select individual users instead') }),
    }));
    expect(int.editReply.mock.calls.at(-1)[0].content).toContain('Select individual users instead');
  });

  test('partially cached role with only a bot does not claim that all role members are bots', async () => {
    const bot = makeUser('100000000000000099', { bot: true });
    const cache = new Map([[bot.id, { user: bot }]]);
    const int = makeSelectInteraction({ users: [], guildMemberCache: cache,
      roles: [['role-partial', { id: 'role-partial', mentionable: true, members: cache }]],
    });
    int.guild.memberCount = 10;
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const content = int.editReply.mock.calls.at(-1)[0].content;
    expect(content).toContain('Bot accounts from this selection were excluded');
    expect(content).toContain('Select individual users instead');
    expect(content).not.toMatch(/no non-bot members/i);
  });

  test.each([undefined, new Map()])('unavailable named role gives individual-user guidance instead of an empty no-op (%s)', async members => {
    const int = makeSelectInteraction({ users: [], roles: [['role-cold', { id: 'role-cold', mentionable: true, members }]] });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply.mock.calls.at(-1)[0].content).toContain('Could not confirm all members of the picked roles. Select individual users instead');
    expect(int.editReply.mock.calls.at(-1)[0].content).not.toContain('Try again in a few seconds');
  });

  test('valid user plus unavailable named role advances with a visible warning', async () => {
    const int = makeSelectInteraction({ roles: [['role-cold', { id: 'role-cold', mentionable: true }]] });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({ recipients: [expect.objectContaining({ id: u1 })], warningsBlock: expect.stringContaining('Could not confirm all members of the picked roles. Select individual users instead') }),
    }));
    expect(int.editReply.mock.calls.at(-1)[0].content).toContain('Could not confirm all members of the picked roles. Select individual users instead');
  });

  test('bot-only everyone pick identifies everyone in its rejection', async () => {
    const bot = makeUser('700000000000000001', { bot: true });
    const int = makeSelectInteraction({ users: [], canMentionEveryone: true,
      guildMemberCache: new Map([[bot.id, { user: bot }]]) });
    int.roles = new Map([[int.guild.id, { id: int.guild.id }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply.mock.calls.at(-1)[0].content).toContain('`@everyone` has no non-bot members');
  });

  test.each(['everyone', 'named', 'mixed'])('filtered bot warning identifies %s picks', async (source) => {
    const user = makeUser('100000000000000001');
    const bot = makeUser('700000000000000001', { bot: true });
    const members = new Map([[user.id, { user }], [bot.id, { user: bot }]]);
    const int = makeSelectInteraction({ users: [], canMentionEveryone: true, guildMemberCache: members });
    const named = ['named-role', { id: 'named-role', mentionable: true, members }];
    const everyone = [int.guild.id, { id: int.guild.id }];
    int.roles = new Map(source === 'everyone' ? [everyone] : source === 'named' ? [named] : [named, everyone]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    const warning = mockTransitionFlow.mock.calls[0][2].payload.warningsBlock;
    expect(warning).toContain(source === 'everyone'
      ? '1 bot(s) skipped from `@everyone` — bots cannot receive qURL links.'
      : '1 bot(s) filtered from this selection — skipped.');
    expect(int.editReply.mock.calls.at(-1)[0].content).toContain(warning.trim());
  });

  test.each([false, true])('bounded role scan gives a visible limit warning (valid user=%s)', async (withUser) => {
    const user = makeUser('100000000000000001');
    const bots = Array.from({ length: 101 }, (_, i) => {
      const bot = makeUser(`700000000000000${String(i).padStart(3, '0')}`, { bot: true });
      return [bot.id, { user: bot }];
    });
    const int = makeSelectInteraction({
      users: withUser ? [user] : [],
      roles: [['large-role', { id: 'large-role', mentionable: true, members: new Map([...bots, [user.id, { user }]]) }]],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    const reply = int.editReply.mock.calls.at(-1)[0];
    expect(reply.content).toContain('This selection could not be fully checked — pick individual users or smaller roles');
    expect(reply.content).not.toContain('have no non-bot members');
    if (withUser) {
      expect(mockTransitionFlow.mock.calls[0][2].payload.warningsBlock).toContain('could not be fully checked');
    } else {
      expect(mockTransitionFlow).not.toHaveBeenCalled();
    }
  });

  test.each([false, true])('unavailable named role gives a visible retry warning (valid user=%s)', async (withUser) => {
    const user = makeUser('100000000000000001');
    const int = makeSelectInteraction({
      users: withUser ? [user] : [],
      roles: [['role-unavailable', { id: 'role-unavailable', mentionable: true }]],
      canMentionEveryone: false,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    const reply = int.editReply.mock.calls.at(-1)[0];
    expect(reply.content).toContain("Could not confirm all members of the picked roles. Select individual users instead.");
    if (withUser) {
      const payload = mockTransitionFlow.mock.calls[0][2].payload;
      expect(payload.recipients.map(recipient => recipient.id)).toEqual([user.id]);
      expect(payload.warningsBlock).toContain('Could not confirm all members');
    } else {
      expect(mockTransitionFlow).not.toHaveBeenCalled();
    }
  });


  test('mentionable picker: partial-valid pick with cold-cache @everyone → flow advances AND everyoneCacheCold warning surfaces', async () => {
    const u1 = makeUser('100000000000000001');
    const int = makeSelectInteraction({
      users: [u1],
      roles: [],
      canMentionEveryone: true,
    });
    int.guild.members = {};
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    expect(mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id)).toEqual([u1.id]);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Member cache not yet ready/);
    expect(updated.content).toMatch(/expanded to 0 members/);
  });

  test('mentionable picker: guild without members.cache (cold cache after restart) → surfaces "Member cache not yet ready" reason', async () => {
    const int = makeSelectInteraction({
      users: [],
      roles: [],
      canMentionEveryone: true,
    });
    int.guild.members = {};
    const everyoneId = int.guild.id;
    int.roles = new Map([[everyoneId, { id: everyoneId, members: new Map() }]]);
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Member cache not yet ready/);
    expect(updated.content).toMatch(/Sending file/);
  });

  test.each(['role', 'everyone', 'both'])('mentionable picker: mixed human/bot selection shows accurate copy (%s)', async (selection) => {
    const u1 = makeUser('100000000000000001');
    const bot1 = makeUser('100000000000000091', { bot: true });
    const mixedRole = ['role-mixed', {
      id: 'role-mixed',
      mentionable: true,
      members: new Map([[u1.id, { user: u1 }], [bot1.id, { user: bot1 }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: selection === 'everyone' ? [] : [mixedRole],
      canMentionEveryone: selection !== 'role',
      guildMemberCache: selection !== 'role' ? mixedRole[1].members : null,
    });
    if (selection !== 'role') int.roles.set(int.guild.id, { id: int.guild.id });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    expect(mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id)).toEqual([u1.id]);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toContain(selection === 'everyone'
      ? '1 bot(s) skipped from `@everyone` — bots cannot receive qURL links.'
      : '1 bot(s) filtered from this selection — skipped.');
    expect(updated.content).toMatch(/Sending file/);
  });

  test('mentionable picker: bot user + bot-only-role pick → BOTH reasons surface (independent signals)', async () => {
    const directBot = makeUser('100000000000000099', { bot: true });
    const roleBot = makeUser('100000000000000091', { bot: true });
    const botRole = ['role-bots', {
      id: 'role-bots',
      mentionable: true,
      members: new Map([[roleBot.id, { user: roleBot }]]),
    }];
    const int = makeSelectInteraction({
      users: [directBot],
      roles: [botRole],
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Cannot send to bots/);
    expect(updated.content).toContain('Bot accounts from this selection were excluded');
  });

  test('mentionable picker: multi-signal pick (bot user + denied non-mentionable role) → banner reasons follow renderRecipientWarnings ordering', async () => {
    const directBot = makeUser('100000000000000099', { bot: true });
    const u1 = makeUser('100000000000000001');
    const deniedRole = ['role-admin', {
      id: 'role-admin',
      name: 'admin',
      mentionable: false,
      members: new Map([[u1.id, { user: u1 }]]),
    }];
    const int = makeSelectInteraction({
      users: [directBot],
      roles: [deniedRole],
      canMentionEveryone: false,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    const botIdx = updated.content.indexOf('Cannot send to bots');
    const roleIdx = updated.content.indexOf('Non-mentionable role');
    expect(botIdx).toBeGreaterThanOrEqual(0);
    expect(roleIdx).toBeGreaterThanOrEqual(0);
    expect(botIdx).toBeLessThan(roleIdx);
  });

  test('re-pick preserves personalMessageRaw + personalMessage through the spread', async () => {
    const payloadWithNote = {
      ...initialPayload,
      personalMessage: '\\*\\*hi\\*\\*',
      personalMessageRaw: '**hi**',
    };
    const int = makeSelectInteraction();
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: payloadWithNote, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({
        personalMessage: '\\*\\*hi\\*\\*',
        personalMessageRaw: '**hi**',
      }),
    }));
  });

  test('mentionable picker: non-mentionable role WITHOUT MENTION_EVERYONE → all-invalid banner with role-specific reason', async () => {
    const u1 = makeUser('100000000000000001');
    const adminRole = ['role-admin', {
      id: 'role-admin',
      name: 'admin',
      mentionable: false,
      members: new Map([[u1.id, { user: u1 }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: [adminRole],
      canMentionEveryone: false,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Non-mentionable role requires/i);
    expect(updated.content).toMatch(/Mention Everyone/);
    expect(updated.content).toMatch(/have the role marked as mentionable/i);
    expect(updated.content).toMatch(/Sending file/);
  });

  test('mentionable picker: multiple non-mentionable roles → banner uses plural noun + verb ("roles require")', async () => {
    const u1 = makeUser('100000000000000001');
    const u2 = makeUser('100000000000000002');
    const roleA = ['role-a', {
      id: 'role-a', name: 'admin-a', mentionable: false,
      members: new Map([[u1.id, { user: u1 }]]),
    }];
    const roleB = ['role-b', {
      id: 'role-b', name: 'admin-b', mentionable: false,
      members: new Map([[u2.id, { user: u2 }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: [roleA, roleB],
      canMentionEveryone: false,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/Non-mentionable roles require/i);
  });

  test('mentionable picker: non-mentionable role + valid user pick → partial-valid, warnings block lists role NAME', async () => {
    const u1 = makeUser('100000000000000001');
    const u2 = makeUser('100000000000000002');
    const adminRole = ['role-admin', {
      id: 'role-admin',
      name: 'admin-team',
      mentionable: false,
      members: new Map([[u2.id, { user: u2 }]]),
    }];
    const int = makeSelectInteraction({
      users: [u1],
      roles: [adminRole],
      canMentionEveryone: false,
    });
    int.guild.roles.cache.set('role-admin', { id: 'role-admin', name: 'admin-team', mentionable: false });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    expect(mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id)).toEqual([u1.id]);
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/@admin-team/);
    expect(updated.content).toMatch(/Mention Everyone/);
    expect(updated.content).toMatch(/role\.mentionable: true/);
  });

  test.each([false, true])('denied cold role skips confirm prewarm (everyone=%s)', async (everyone) => {
    const int = makeSelectInteraction({ users: [], roles: [], canMentionEveryone: false });
    const role = { id: everyone ? int.guild.id : 'role-denied', mentionable: false, members: new Map() };
    int.roles.set(role.id, role);
    int.guild.members = { cache: new Map(), list: jest.fn() };
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(int.guild.members.list).not.toHaveBeenCalled();
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply.mock.calls.at(-1)[0].content).toMatch(/permission|Mention Everyone/i);
  });

  test('mentionable picker: denied role with deleted-from-cache name → fallback "unknown-role" renders', async () => {
    const u1 = makeUser('100000000000000001');
    const denied = ['role-ghost', {
      id: 'role-ghost',
      name: 'ghost',
      mentionable: false,
      members: new Map(),
    }];
    const int = makeSelectInteraction({
      users: [u1],
      roles: [denied],
      canMentionEveryone: false,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const updated = int.editReply.mock.calls[int.editReply.mock.calls.length - 1][0];
    expect(updated.content).toMatch(/@unknown-role/);
  });

  test('mentionable picker: non-mentionable role + canMentionEveryone → expands normally (no deny)', async () => {
    const u1 = makeUser('100000000000000001');
    const role = ['role-admin', {
      id: 'role-admin',
      name: 'admin',
      mentionable: false,
      members: new Map([[u1.id, { user: u1 }]]),
    }];
    const int = makeSelectInteraction({
      users: [],
      roles: [role],
      canMentionEveryone: true,
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    expect(mockTransitionFlow.mock.calls[0][2].payload.recipients.map(recipient => recipient.id)).toEqual([u1.id]);
  });

  test('role pick → members.list() pre-warm fires', async () => {
    const role = { id: 'roleA', name: 'team', mentionable: true, members: new Map([[u1, { user: makeUser(u1) }]]) };
    const int = makeSelectInteraction({ users: [], roles: [['roleA', role]] });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(int.guild.members.list.mock.calls.find(isPrewarmCall)).toBeTruthy();
  });

  test('users-only pick → members.list() pre-warm does NOT fire', async () => {
    const int = makeSelectInteraction({ users: [makeUser(u1)], roles: [] });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(int.guild.members.list.mock.calls.filter(isPrewarmCall)).toEqual([]);
  });

  test('role pick + members.list() rejection is swallowed — flow continues', async () => {
    const role = { id: 'roleB', name: 'team', mentionable: true, members: new Map([[u1, { user: makeUser(u1) }]]) };
    const int = makeSelectInteraction({ users: [], roles: [['roleB', role]] });
    int.guild.members.list = jest.fn(async () => {
      const err = new Error('rate limited'); err.code = 429; throw err;
    });
    await handleConfirmUserSelect(int, { flow_id: 'fid', row: { payload: initialPayload, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalled();
    const logger = require('../src/logger');
    const warnCall = logger.warn.mock.calls.find(
      ([msg]) => typeof msg === 'string' && msg.includes('members pre-warm failed'),
    );
    expect(warnCall).toBeTruthy();
  });
});
