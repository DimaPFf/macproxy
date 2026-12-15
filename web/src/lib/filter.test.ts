import { describe, expect, it } from 'vitest';
import { applyFilters, filtersActive, type FilterState } from './filter';
import type { Flow } from '../types';

function flow(over: Partial<Flow>): Flow {
  return {
    id: 'x',
    pid: 0,
    app: '',
    domain: '',
    address: '',
    route: 'tunnel',
    bytesUp: 0,
    bytesDown: 0,
    startedAt: '2026-12-14T23:00:00Z',
    ...over,
  };
}

const flows: Flow[] = [
  flow({ id: '1', app: 'Google Chrome', domain: 'www.youtube.com', address: '142.250.186.78:443', route: 'tunnel' }),
  flow({ id: '2', app: 'curl', domain: '', address: '93.184.216.34:443', route: 'direct' }),
  flow({ id: '3', app: '', domain: 'api.telegram.org', address: '149.154.167.220:443', route: 'direct' }),
];

const noFilters: FilterState = { query: '', route: 'all' };

describe('applyFilters', () => {
  it('пустой запрос и all — все строки в исходном порядке', () => {
    expect(applyFilters(flows, noFilters).map((f) => f.id)).toEqual(['1', '2', '3']);
  });

  it('пробелы в запросе обрезаются, регистр не важен', () => {
    expect(applyFilters(flows, { query: '  GoOgLe  ', route: 'all' }).map((f) => f.id)).toEqual(['1']);
    expect(applyFilters(flows, { query: 'YOUTUBE', route: 'all' }).map((f) => f.id)).toEqual(['1']);
    expect(applyFilters(flows, { query: 'CURL', route: 'all' }).map((f) => f.id)).toEqual(['2']);
  });

  it('ищет и по адресу', () => {
    expect(applyFilters(flows, { query: '149.154', route: 'all' }).map((f) => f.id)).toEqual(['3']);
  });

  it('неизвестное приложение (пустая строка) не совпадает ни с чем, кроме своего адреса/домена', () => {
    expect(applyFilters(flows, { query: 'неизвестно', route: 'all' })).toEqual([]);
    expect(applyFilters(flows, { query: 'chrome', route: 'all' }).map((f) => f.id)).toEqual(['1']);
  });

  it('фильтр маршрута: tunnel / direct', () => {
    expect(applyFilters(flows, { query: '', route: 'tunnel' }).map((f) => f.id)).toEqual(['1']);
    expect(applyFilters(flows, { query: '', route: 'direct' }).map((f) => f.id)).toEqual(['2', '3']);
  });

  it('поиск и маршрут комбинируются', () => {
    expect(applyFilters(flows, { query: 'curl', route: 'tunnel' })).toEqual([]);
    expect(applyFilters(flows, { query: 'telegram', route: 'direct' }).map((f) => f.id)).toEqual(['3']);
  });

  it('ничего не подходит — пустой список', () => {
    expect(applyFilters(flows, { query: 'absent', route: 'all' })).toEqual([]);
  });
});

describe('filtersActive', () => {
  it('false для пустых/пробельных значений, true при любом активном фильтре', () => {
    expect(filtersActive(noFilters)).toBe(false);
    expect(filtersActive({ query: '   ', route: 'all' })).toBe(false);
    expect(filtersActive({ query: '', route: 'direct' })).toBe(true);
    expect(filtersActive({ query: 'x', route: 'all' })).toBe(true);
  });
});
