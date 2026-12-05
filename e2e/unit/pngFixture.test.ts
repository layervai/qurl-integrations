import { createHash } from 'node:crypto';
import { crc32 } from 'node:zlib';
import { uniquePngFixture } from '../helpers/pngFixture';

test('parallel file fixtures have distinct content addresses and valid PNG chunks', () => {
  const hashes = new Set<string>();
  for (let i = 0; i < 20; i++) {
    const png = Buffer.from(uniquePngFixture());
    hashes.add(createHash('md5').update(png).digest('hex'));
    expect(png.subarray(0, 8).toString('hex')).toBe('89504e470d0a1a0a');
    const types: string[] = [];
    let offset = 8;
    while (offset < png.length) {
      const length = png.readUInt32BE(offset);
      const type = png.toString('ascii', offset + 4, offset + 8);
      types.push(type);
      expect(crc32(png.subarray(offset + 4, offset + 8 + length)))
        .toBe(png.readUInt32BE(offset + 8 + length));
      if (type === 'IHDR') {
        expect(png.readUInt32BE(offset + 8)).toBe(1);
        expect(png.readUInt32BE(offset + 12)).toBe(1);
      }
      offset += length + 12;
    }
    expect(offset).toBe(png.length);
    expect(types).toEqual(['IHDR', 'IDAT', 'tEXt', 'IEND']);
  }
  expect(hashes.size).toBe(20);
});
