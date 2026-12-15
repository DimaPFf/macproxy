import { describe, expect, it } from 'vitest';
import { elapsedSeconds, formatBytes, formatDuration } from './format';

describe('formatBytes', () => {
  it.each([
    [0, '0 Б'],
    [1, '1 Б'],
    [511, '511 Б'],
    [1023, '1023 Б'],
    [1024, '1 КБ'],
    [1240, '1,2 КБ'],
    [1_572_864, '1,5 МБ'],
    [12_400_000, '11,8 МБ'],
    [21_580_000, '20,6 МБ'],
    [1_073_741_824, '1 ГБ'],
    [1_000_000_000_000, '931,3 ГБ'],
  ] as const)('%d → %s', (n, want) => {
    expect(formatBytes(n)).toBe(want);
  });

  it('отрицательные и нечисла — как 0', () => {
    expect(formatBytes(-5)).toBe('0 Б');
    expect(formatBytes(Number.NaN)).toBe('0 Б');
  });
});

describe('formatDuration', () => {
  it.each([
    [0, '00:00:00'],
    [5, '00:00:05'],
    [65, '00:01:05'],
    [3661, '01:01:01'],
    [361_200, '100:20:00'], // часы > 99 не обрезаем
    [-10, '00:00:00'],
  ] as const)('%d с → %s', (s, want) => {
    expect(formatDuration(s)).toBe(want);
  });
});

describe('elapsedSeconds', () => {
  it('разница между startedAt и now', () => {
    const now = 1_000_000_000_000;
    expect(elapsedSeconds(new Date(now - 5000).toISOString(), now)).toBe(5);
  });

  it('битое время и будущее время — 0', () => {
    expect(elapsedSeconds('не-время', 1000)).toBe(0);
    const now = 1_000_000_000_000;
    expect(elapsedSeconds(new Date(now + 60_000).toISOString(), now)).toBe(0);
  });
});
