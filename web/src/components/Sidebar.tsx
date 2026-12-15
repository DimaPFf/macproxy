import type { ServiceStatus } from '../hooks/useServiceHealth';

const serviceText: Record<ServiceStatus, string> = {
  checking: 'Проверка сервиса…',
  up: 'Сервис активен',
  down: 'Сервис недоступен',
};

/** Sidebar — бренд, единственный раздел «Мониторинг» и статус сервиса. */
export function Sidebar({ status }: { status: ServiceStatus }) {
  return (
    <aside className="sidebar">
      <div className="brand">
        <svg className="brand-logo" width="28" height="28" viewBox="0 0 24 24" aria-hidden="true">
          {/* щит */}
          <path
            d="M12 2.5 20 5.5v6.2c0 4.8-3.4 8.8-8 10.3-4.6-1.5-8-5.5-8-10.3V5.5l8-3z"
            fill="var(--accent)"
          />
          <path d="M12 6.5 16 8v3.6c0 2.8-1.7 5.2-4 6.1-2.3-.9-4-3.3-4-6.1V8l4-1.5z" fill="#0a0e16" opacity="0.55" />
        </svg>
        <span className="brand-name">macproxy</span>
      </div>
      <nav aria-label="Разделы">
        <a className="nav-item active" href="/" aria-current="page" aria-label="Мониторинг">
          <svg width="18" height="18" viewBox="0 0 24 24" aria-hidden="true">
            {/* график-столбики */}
            <path
              d="M4 20V10m6 10V4m6 16v-7m4 7H2"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              fill="none"
            />
          </svg>
          <span>Мониторинг</span>
        </a>
      </nav>
      <div className="sidebar-footer">
        <span className={`dot service-${status}`} aria-hidden="true" />
        <span role="status">{serviceText[status]}</span>
      </div>
    </aside>
  );
}
