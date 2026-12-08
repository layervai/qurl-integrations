import { randomUUID } from 'node:crypto';
import { crc32 } from 'node:zlib';

const pixel = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=',
  'base64',
);

// Content-addressed uploads need distinct bytes so cleanup cannot revoke another run's fixture.
export function uniquePngFixture(): Uint8Array {
  const data = Buffer.from(`e2e\0${randomUUID()}`);
  const chunk = Buffer.alloc(data.length + 12);
  chunk.writeUInt32BE(data.length);
  chunk.write('tEXt', 4);
  data.copy(chunk, 8);
  chunk.writeUInt32BE(crc32(chunk.subarray(4, -4)), chunk.length - 4);
  return Buffer.concat([pixel.subarray(0, -12), chunk, pixel.subarray(-12)]);
}
