import { usesInlineAdminCommands } from '../helpers/discord-command-layout';

test('only the exact preserved pre-split production image uses inline admin commands', () => {
  expect(usesInlineAdminCommands('sha256:f6b2b25eca46b5be7501980cab5461e60a6c236682ff1b26ed9dbdf6ea3d5437')).toBe(true);
  expect(usesInlineAdminCommands('sha256:' + '0'.repeat(64))).toBe(false);
  expect(usesInlineAdminCommands('sha256:f6b2b25eca46b5be7501980cab5461e60a6c236682ff1b26ed9dbdf6ea3d5438')).toBe(false);
});

test.each([undefined, '', 'main', 'sha256:abc', 'sha256:' + 'A'.repeat(64)])(
  'rejects missing or invalid deployed-image proof: %s', digest => {
    expect(() => usesInlineAdminCommands(digest)).toThrow('measured running bot image');
  },
);
