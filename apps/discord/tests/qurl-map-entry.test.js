const { commands, makeInteraction, mockSupersedeOrCreate, mockMintLinks } = require('./helpers/qurl-send-fixtures');

test('cached Maps submission gets a retirement reply without a flow or mint', async () => {
  const interaction = makeInteraction({ options: { _sub: 'map' } });
  interaction.options.getSubcommand = () => 'map';
  await commands.commands[0].execute(interaction);
  expect(interaction.reply).toHaveBeenCalledWith(expect.objectContaining({ content: expect.stringContaining('retired') }));
  expect(mockSupersedeOrCreate).not.toHaveBeenCalled();
  expect(mockMintLinks).not.toHaveBeenCalled();
});
