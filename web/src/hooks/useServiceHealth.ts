import { useEffect, useState } from 'react';

/** Статус сервиса движка (по /api/health, без токена). */
export type ServiceStatus = 'checking' | 'up' | 'down';

/** useServiceHealth — опрос /api/health не чаще раза в intervalMs.
 * Ошибки сети/парсинга → «недоступен», без исключений наружу. */
export function useServiceHealth(intervalMs = 5000): ServiceStatus {
  const [status, setStatus] = useState<ServiceStatus>('checking');

  useEffect(() => {
    let alive = true;
    const check = async () => {
      try {
        const resp = await fetch('/api/health', { cache: 'no-store' });
        const body = (await resp.json()) as { ok?: boolean };
        if (alive) setStatus(resp.ok && body.ok === true ? 'up' : 'down');
      } catch {
        if (alive) setStatus('down');
      }
    };
    void check();
    const timer = window.setInterval(() => void check(), intervalMs);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [intervalMs]);

  return status;
}
