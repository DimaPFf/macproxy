// Фильтрация таблицы соединений (спека: docs/monitor-spec.md, разд. 7).
// Чистая функция без React — тестируется отдельно.

import type { Flow, Route } from '../types';

/** RouteFilter — выбранный маршрут в селекте фильтра (all = без фильтра). */
export type RouteFilter = 'all' | Route;

/** FilterState — состояние фильтров шапки: маршрут + поисковая строка. */
export interface FilterState {
  query: string;
  route: RouteFilter;
}

export const defaultFilters: FilterState = { query: '', route: 'all' };

/** filtersActive — включён ли хотя бы один фильтр (для счётчика «X из N»). */
export function filtersActive({ query, route }: FilterState): boolean {
  return query.trim() !== '' || route !== 'all';
}

/** applyFilters — маршрут + регистронезависимая подстрока по приложению,
 * домену и адресу. Запрос обрезается; пробелы не разбивают запрос на слова:
 * ищется подстрока целиком (как в CLI). Порядок строк сохраняется. */
export function applyFilters(flows: Flow[], { query, route }: FilterState): Flow[] {
  const q = query.trim().toLowerCase();
  return flows.filter((flow) => {
    if (route !== 'all' && flow.route !== route) return false;
    if (q === '') return true;
    const haystacks = [flow.app, flow.domain, flow.address];
    return haystacks.some((field) => field.toLowerCase().includes(q));
  });
}
