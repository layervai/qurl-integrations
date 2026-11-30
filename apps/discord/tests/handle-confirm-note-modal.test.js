const {
  handleConfirmNoteModal,
  makeInteraction,
  mockTransitionFlow, mockLoadFlow, SEND_STAGE_AWAITING_CONFIRM,
} = require('./helpers/qurl-send-fixtures');
const { PERSONAL_MESSAGE_INPUT_MAX } = require('../src/qurl-send-slash');

describe('handleConfirmNoteModal', () => {
  const basePayload = {
    resourceType: 'file',
    resourceLabel: 'x.png',
    recipientIds: ['100000000000000001'],
    expiresIn: '24h',
    selfDestructSeconds: null,
    personalMessage: null,
  };

  function makeModalInteraction({ inputValue = 'hello', ...rest } = {}) {
    const int = makeInteraction(rest);
    int.fields = { getTextInputValue: jest.fn(() => inputValue) };
    return int;
  }

  test('failed acknowledgement stops before note flow mutation', async () => {
    const int = makeModalInteraction({ inputValue: 'hello' });
    int.deferUpdate.mockRejectedValueOnce(new Error('Unknown interaction'));

    await handleConfirmNoteModal(int, {
      flow_id: 'fid', row: { payload: basePayload, version: 1 },
    });

    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply).not.toHaveBeenCalled();
  });

  test('happy path: defers, trims/sanitizes, persists, editReply re-renders', async () => {
    const int = makeModalInteraction({ inputValue: '  **bold** message  ' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.deferUpdate).toHaveBeenCalled();
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({
        personalMessage: expect.stringMatching(/\\\*\\\*bold\\\*\\\* message/),
        personalMessageRaw: '**bold** message',
      }),
    }));
    expect(int.editReply).toHaveBeenCalled();
    const lastEdit = int.editReply.mock.calls.slice(-1)[0][0];
    expect(lastEdit.content).toMatch(/\\\*\\\*bold\\\*\\\* message/);
  });

  test('round-trip no-op: re-submit unchanged input → skip transitionFlow + version bump, still re-render', async () => {
    const int = makeModalInteraction({ inputValue: '**bold**' });
    const existingPayload = {
      ...basePayload,
      personalMessage: '\\*\\*bold\\*\\*',
      personalMessageRaw: '**bold**',
    };
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: existingPayload, version: 1 } });
    expect(int.deferUpdate).toHaveBeenCalled();
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply).toHaveBeenCalled();
  });

  const payloadWithNote = { ...basePayload, personalMessage: 'old note', personalMessageRaw: 'old note' };

  test('empty input on a payload with an existing note → personalMessage: null (clear)', async () => {
    const int = makeModalInteraction({ inputValue: '' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: payloadWithNote, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({ personalMessage: null, personalMessageRaw: null }),
    }));
  });

  test('whitespace-only input on a payload with an existing note → personalMessage: null', async () => {
    const int = makeModalInteraction({ inputValue: '   \n  \t' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: payloadWithNote, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({ personalMessage: null, personalMessageRaw: null }),
    }));
  });

  test('ZWSP-only input on a payload with an existing note → both fields null in lockstep', async () => {
    const zwsp = String.fromCharCode(0x200B);
    const int = makeModalInteraction({ inputValue: zwsp.repeat(3) });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: payloadWithNote, version: 1 } });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 1, expect.objectContaining({
      payload: expect.objectContaining({
        personalMessage: null,
        personalMessageRaw: null,
      }),
    }));
  });

  test('empty submit on a payload with NO existing note → no-op skip (already cleared)', async () => {
    const int = makeModalInteraction({ inputValue: '' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.deferUpdate).toHaveBeenCalled();
    expect(mockTransitionFlow).not.toHaveBeenCalled();
    expect(int.editReply).toHaveBeenCalled();
  });

  test('conflict → superseded copy via editReply (post-deferUpdate)', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    const int = makeModalInteraction({ inputValue: 'hi' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/superseded/i),
      components: [],
    }));
  });

  test('not_found → expired copy via editReply', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'not_found' });
    const int = makeModalInteraction({ inputValue: 'hi' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.editReply).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/expired/i),
    }));
  });

  test.each(['conflict', 'not_found'])('%s privately recovers the typed note without changing the version fence', async (result) => {
    mockTransitionFlow.mockResolvedValueOnce({ result });
    const raw = '**my note**\n@everyone <@123> `literal`';
    const int = makeModalInteraction({ inputValue: raw });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 7 } });
    expect(mockTransitionFlow).toHaveBeenCalledTimes(1);
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 7, expect.anything());
    expect(int.editReply).toHaveBeenCalledWith(expect.objectContaining({ components: [] }));
    expect(int.followUp).toHaveBeenCalledTimes(1);
    expect(int.followUp).toHaveBeenCalledWith({
      content: `Your typed note (copy and paste it when you retry):\n\`\`\`\n${raw}\n\`\`\``,
      flags: 64,
      allowedMentions: { parse: [] },
    });
  });

  test.each(['conflict', 'not_found'])('%s preserves code fences exactly in a private text attachment', async (result) => {
    mockTransitionFlow.mockResolvedValueOnce({ result });
    const raw = '```js\nconst x = "@everyone";\n```\n[my link](https://example.com)';
    const int = makeModalInteraction({ inputValue: raw });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    const recovery = int.followUp.mock.calls[0][0];
    expect(recovery.flags).toBe(64);
    expect(recovery.allowedMentions).toEqual({ parse: [] });
    expect(recovery.content).not.toContain(raw);
    expect(recovery.files).toHaveLength(1);
    expect(recovery.files[0].name).toBe('note.txt');
    expect(recovery.files[0].buf.toString('utf8')).toBe(raw);
  });

  test('a maximum-length Unicode note stays within the Discord message limit', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    const raw = '🌍'.repeat(PERSONAL_MESSAGE_INPUT_MAX);
    const int = makeModalInteraction({ inputValue: raw });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    const recovery = int.followUp.mock.calls[0][0];
    expect(recovery.content).toContain(raw);
    expect(recovery.content.length).toBeLessThanOrEqual(2000);
  });

  test.each(['conflict', 'not_found'])('%s does not recover an empty or invisible note', async (result) => {
    for (const inputValue of ['', '  \n\t', '\u200b\u200b']) {
      mockTransitionFlow.mockResolvedValueOnce({ result });
      const int = makeModalInteraction({ inputValue });
      await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: payloadWithNote, version: 1 } });
      expect(int.editReply).toHaveBeenCalled();
      expect(int.followUp).not.toHaveBeenCalled();
    }
  });

  test('note recovery still runs when the superseded-card edit fails', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    const int = makeModalInteraction({ inputValue: 'keep this note' });
    int.editReply.mockRejectedValueOnce(new Error('Unknown message'));
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('keep this note'), flags: 64 }));
  });

  test('failed recovery follow-up does not escape the handler', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'not_found' });
    const int = makeModalInteraction({ inputValue: 'keep this note' });
    int.followUp.mockRejectedValueOnce(new Error('Discord unavailable'));
    await expect(handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } })).resolves.toBeUndefined();
  });

  test('a note conflict preserves the fresh card and original payload fence while recovering raw input', async () => {
    const payload = { ...basePayload, sendNonce: '0123456789abcdef' };
    const snapshot = JSON.stringify(payload);
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    mockLoadFlow.mockResolvedValueOnce({ stage: SEND_STAGE_AWAITING_CONFIRM, version: 8,
      payload: { ...payload, expiresIn: '30d' } });
    const int = makeModalInteraction({ inputValue: 'my conflicting private note' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload, payloadSnapshot: snapshot, version: 7 } });
    expect(mockTransitionFlow).toHaveBeenCalledTimes(1);
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 7, expect.objectContaining({ expectedPayload: snapshot }));
    const card = int.editReply.mock.calls.at(-1)[0];
    expect(card.components.length).toBeGreaterThan(0);
    expect(card.content).toContain('30d');
    expect(JSON.stringify(int.editReply.mock.calls)).not.toContain('my conflicting private note');
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringContaining('my conflicting private note'), flags: 64, allowedMentions: { parse: [] },
    }));
  });

  test('a failed conflict refresh still privately recovers the note without clearing the card', async () => {
    mockTransitionFlow.mockResolvedValueOnce({ result: 'conflict' });
    mockLoadFlow.mockRejectedValueOnce(new Error('temporary read error'));
    const int = makeModalInteraction({ inputValue: 'keep this private note' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 7 } });
    expect(int.editReply).not.toHaveBeenCalled();
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringContaining('keep this private note'), flags: 64, allowedMentions: { parse: [] },
    }));
  });

  test('getTextInputValue throws → ephemeral followUp ("could not read"), NO transitionFlow, existing note preserved', async () => {
    const int = makeModalInteraction({ inputValue: 'hi' });
    int.fields.getTextInputValue = jest.fn(() => {
      throw new Error('Unknown custom_id');
    });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.deferUpdate).toHaveBeenCalled();
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/Could not read your note input/i),
      flags: 64,
    }));
    expect(mockTransitionFlow).not.toHaveBeenCalled();
  });

  test('transitionFlow throw → ephemeral followUp (NOT update/reply post-defer)', async () => {
    mockTransitionFlow.mockRejectedValueOnce(new Error('DDB blip'));
    const int = makeModalInteraction({ inputValue: 'hi' });
    await handleConfirmNoteModal(int, { flow_id: 'fid', row: { payload: basePayload, version: 1 } });
    expect(int.followUp).toHaveBeenCalledWith(expect.objectContaining({
      content: expect.stringMatching(/Could not save your note/i),
      flags: 64,
    }));
    expect(int.reply).not.toHaveBeenCalled();
    expect(int.update).not.toHaveBeenCalled();
  });

  test('sibling-mutation merge: row carries an expiry change made during typing → persisted alongside the note', async () => {
    const int = makeModalInteraction({ inputValue: 'hello' });
    const rowAfterSiblingMenu = {
      ...basePayload,
      expiresIn: '7d',          // sibling-changed
      selfDestructSeconds: 30,  // sibling-changed
      version: 2,                // version bumped by the sibling
    };
    await handleConfirmNoteModal(int, {
      flow_id: 'fid',
      row: { payload: rowAfterSiblingMenu, version: 2 },
    });
    expect(mockTransitionFlow).toHaveBeenCalledWith('fid', 2, expect.objectContaining({
      payload: expect.objectContaining({
        personalMessage: expect.stringMatching(/hello/),
        personalMessageRaw: 'hello',
        expiresIn: '7d',
        selfDestructSeconds: 30,
      }),
    }));
  });
});
