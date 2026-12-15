import type { FilterState, RouteFilter } from '../lib/filter';

const routeOptions: Array<{ value: RouteFilter; label: string }> = [
  { value: 'all', label: 'Все соединения' },
  { value: 'tunnel', label: 'TUNNEL' },
  { value: 'direct', label: 'DIRECT' },
];

interface MonitorControlsProps {
  paused: boolean;
  onTogglePause: () => void;
  filters: FilterState;
  onFiltersChange: (filters: FilterState) => void;
}

/** MonitorControls — панель управления шапки: пауза/продолжить, фильтр
 * маршрута, поиск. Иконки inline-SVG, подписи визуально скрыты, где нужно. */
export function MonitorControls({ paused, onTogglePause, filters, onFiltersChange }: MonitorControlsProps) {
  return (
    <div className="controls">
      <button
        type="button"
        className={`btn${paused ? ' btn-active' : ''}`}
        aria-pressed={paused}
        onClick={onTogglePause}
      >
        {paused ? (
          <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
            <path d="M3.5 1.8v10.4L12 7z" fill="currentColor" />
          </svg>
        ) : (
          <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
            <path d="M4 2h2.4v10H4zM7.6 2H10v10H7.6z" fill="currentColor" />
          </svg>
        )}
        <span>{paused ? 'Продолжить' : 'Пауза'}</span>
      </button>

      <div className="select-wrap">
        <svg className="select-chevron" width="12" height="12" viewBox="0 0 12 12" aria-hidden="true">
          <path d="M2.5 4.5 6 8l3.5-3.5" stroke="currentColor" strokeWidth="1.6" fill="none" strokeLinecap="round" />
        </svg>
        <label className="sr-only" htmlFor="route-filter">
          Фильтр маршрута
        </label>
        <select
          id="route-filter"
          className="select"
          value={filters.route}
          onChange={(e) => onFiltersChange({ ...filters, route: e.target.value as RouteFilter })}
        >
          {routeOptions.map((o) => (
            <option key={o.value} value={o.value}>
              {o.label}
            </option>
          ))}
        </select>
      </div>

      <div className="search">
        <svg className="search-icon" width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
          <circle cx="6" cy="6" r="4.2" stroke="currentColor" strokeWidth="1.6" fill="none" />
          <path d="M9.2 9.2 12.6 12.6" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" />
        </svg>
        <label className="sr-only" htmlFor="flow-search">
          Поиск соединений
        </label>
        <input
          id="flow-search"
          className="search-input"
          type="search"
          placeholder="Поиск (приложение, домен, адрес)..."
          value={filters.query}
          onChange={(e) => onFiltersChange({ ...filters, query: e.target.value })}
        />
      </div>
    </div>
  );
}
