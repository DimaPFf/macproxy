import type { StreamStatus } from '../hooks/useFlows';
import { filtersActive, type FilterState } from '../lib/filter';
import type { Flow, Snapshot } from '../types';
import { PROXY_ONLY_HINT } from './CoverageNote';
import { ConnectionRow } from './ConnectionRow';

const liveText: Record<StreamStatus, string> = {
  connecting: 'Подключение…',
  live: 'Обновляется в реальном времени',
  reconnecting: 'Нет связи с движком',
};

interface ConnectionsTableProps {
  /** полный снимок — источник общего числа активных соединений */
  snapshot: Snapshot | null;
  /** отфильтрованные строки; по умолчанию — все активные из снимка */
  flows?: Flow[];
  status: StreamStatus;
  /** общее «сейчас» приложения — тикает раз в секунду */
  nowMs: number;
  /** токен для /api/icon */
  token?: string;
  /** фильтры шапки (поиск + маршрут) — влияют на счётчик «X из N» */
  filters?: FilterState;
  /** смена фильтров (кнопка «Сбросить фильтры» в «Ничего не найдено») */
  onFiltersChange?: (filters: FilterState) => void;
  /** coverage движка ("all" | "proxy-only") — подсказка в пустом состоянии */
  coverage?: string;
}

/** ConnectionsTable — таблица активных соединений с индикатором связи.
 * Пока данных нет — загрузка/переподключение; при потере связи данные
 * остаются приглушёнными. */
export function ConnectionsTable({
  snapshot,
  flows,
  status,
  nowMs,
  token = '',
  filters = { query: '', route: 'all' },
  onFiltersChange,
  coverage,
}: ConnectionsTableProps) {
  const total = snapshot?.active ?? [];
  const shown = flows ?? total;
  const loaded = snapshot !== null;
  const active = filtersActive(filters);

  let body;
  if (!loaded) {
    body = (
      <div className="empty-state">
        {status === 'reconnecting' ? 'Нет связи с движком' : 'Подключение к движку…'}
      </div>
    );
  } else if (total.length === 0) {
    body = (
      <div className="empty-state">
        <p>Активных соединений нет</p>
        {coverage === 'proxy-only' && <p className="empty-hint">{PROXY_ONLY_HINT}</p>}
      </div>
    );
  } else if (shown.length === 0) {
    // потоки есть, но фильтры ничего не отобрали — не путать с «Активных нет»
    body = (
      <div className="empty-state">
        <p>Ничего не найдено</p>
        <p className="empty-hint">Попробуйте изменить поиск или фильтр маршрута.</p>
        {onFiltersChange && (
          <button type="button" className="btn btn-secondary" onClick={() => onFiltersChange({ query: '', route: 'all' })}>
            Сбросить фильтры
          </button>
        )}
      </div>
    );
  } else {
    body = (
      <div className="table-scroll">
        <table className="flows">
          <thead>
            <tr>
              <th scope="col">Приложение</th>
              <th scope="col">Домен</th>
              <th scope="col">Адрес</th>
              <th scope="col">Маршрут</th>
              <th scope="col">Трафик (↑ / ↓)</th>
              <th scope="col">Длительность</th>
              <th scope="col">
                <span className="sr-only">Действия</span>
              </th>
            </tr>
          </thead>
          <tbody className={status === 'reconnecting' ? 'stale' : undefined}>
            {shown.map((flow) => (
              <ConnectionRow key={flow.id} flow={flow} nowMs={nowMs} token={token} />
            ))}
          </tbody>
        </table>
      </div>
    );
  }

  const count = active ? `(${shown.length} из ${total.length})` : `(${total.length})`;

  return (
    <section className="panel" aria-label="Активные соединения">
      <div className="panel-header">
        <h2>Активные соединения {count}</h2>
        <span className={`live-indicator ${status}`} role="status">
          <span className="dot" aria-hidden="true" />
          {liveText[status]}
        </span>
      </div>
      {body}
    </section>
  );
}
