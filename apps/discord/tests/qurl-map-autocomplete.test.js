const { handleAutocomplete, logger } = require('./helpers/qurl-send-fixtures');

test('cached Maps autocomplete returns no choices', async () => {
  const interaction = { isAutocomplete: () => true, respond: jest.fn().mockResolvedValue(undefined) };
  await handleAutocomplete(interaction);
  expect(interaction.respond).toHaveBeenCalledWith([]);
});

test('expired cached autocomplete is contained', async () => {
  const interaction = { isAutocomplete: () => true, respond: jest.fn().mockRejectedValue(new Error('Unknown interaction')) };
  await expect(handleAutocomplete(interaction)).resolves.toBeUndefined();
  expect(logger.debug).toHaveBeenCalledWith('Retired Maps autocomplete acknowledgement failed', { error: 'Unknown interaction' });
});
