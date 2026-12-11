const { handleAutocomplete, logger } = require('./helpers/qurl-send-fixtures');

test('cached Maps autocomplete returns no choices', async () => {
  const interaction = { isAutocomplete: () => true, respond: jest.fn().mockResolvedValue(undefined) };
  await handleAutocomplete(interaction);
  expect(interaction.respond).toHaveBeenCalledWith([]);
});

test.each([[new Error('Unknown interaction'), 'Unknown interaction'], [null, undefined], [undefined, undefined], ['expired', undefined]])('expired cached autocomplete is contained (%p)', async (failure, message) => {
  const interaction = { isAutocomplete: () => true, respond: jest.fn().mockRejectedValue(failure) };
  await expect(handleAutocomplete(interaction)).resolves.toBeUndefined();
  expect(logger.debug).toHaveBeenCalledWith('Autocomplete acknowledgement failed', { error: message });
});
