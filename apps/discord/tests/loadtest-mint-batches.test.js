
const { planMintBatches, MINT_BATCH_SIZE } = require('../scripts/loadtest-standalone');

describe('planMintBatches — request size', () => {
  test('defaults to MINT_BATCH_SIZE when no request size is passed', () => {
    expect(planMintBatches(25)).toEqual(planMintBatches(25, MINT_BATCH_SIZE));
  });
});

describe('planMintBatches — the regression this guards', () => {
  test('the default --count 100 round plans 10 batches against one resource', () => {
    const plan = planMintBatches(100);
    expect(plan).toHaveLength(10);
    expect(plan.reduce((s, b) => s + b.size, 0)).toBe(100);
  });

  test('no batch ever exceeds the request bound', () => {
    for (const count of [1, 9, 10, 11, 99, 100, 101, 1000]) {
      const plan = planMintBatches(count);
      expect(plan.every((b) => b.size >= 1 && b.size <= MINT_BATCH_SIZE)).toBe(true);
      expect(plan.reduce((s, b) => s + b.size, 0)).toBe(count);
    }
  });
});

describe('planMintBatches — boundaries', () => {
  test.each([
    [1, [{ size: 1 }]],
    [9, [{ size: 9 }]],
    [10, [{ size: 10 }]],
    [11, [{ size: 10 }, { size: 1 }]],
    [20, [{ size: 10 }, { size: 10 }]],
  ])('count %i plans %j', (count, expected) => {
    expect(planMintBatches(count)).toEqual(expected);
  });

  test.each([0, -1, -10])('count %i plans nothing', (count) => {
    expect(planMintBatches(count)).toEqual([]);
  });
});

