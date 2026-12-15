import { useEffect, useRef } from 'react';
import { createPortal } from 'react-dom';
import { formatBytes, elapsedSeconds, formatDuration } from '../lib/format';
import type { Flow } from '../types';
import { RouteBadge } from './RouteBadge';

const dateTimeFormat = new Intl.DateTimeFormat('ru-RU', { dateStyle: 'medium', timeStyle: 'medium' });

/** formatStartedAt — время старта потока для панели деталей. */
export function formatStartedAt(iso: string): string {
  const t = Date.parse(iso);
  return Number.isNaN(t) ? '—' : dateTimeFormat.format(t);
}

interface FlowDetailsProps {
  flow: Flow;
  nowMs: number;
  onClose: () => void;
}

/** FlowDetails — компактная панель деталей потока (модалка): PID, маршрут,
 * время старта, байты, длительность. Закрытие: Esc, крестик, клик по фону. */
export function FlowDetails({ flow, nowMs, onClose }: FlowDetailsProps) {
  const dialogRef = useRef<HTMLDivElement>(null);

  useEffect(() => {
    dialogRef.current?.focus();
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose();
    };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose]);

  return createPortal(
    <div className="modal-backdrop" onClick={onClose}>
      <div
        ref={dialogRef}
        className="modal"
        role="dialog"
        aria-modal="true"
        aria-label="Детали потока"
        tabIndex={-1}
        onClick={(e) => e.stopPropagation()}
      >
        <div className="modal-header">
          <h3>Детали потока</h3>
          <button type="button" className="icon-btn" aria-label="Закрыть детали" onClick={onClose}>
            <svg width="14" height="14" viewBox="0 0 14 14" aria-hidden="true">
              <path d="M2 2l10 10M12 2L2 12" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" />
            </svg>
          </button>
        </div>
        <dl className="details">
          <dt>Приложение</dt>
          <dd>{flow.app === '' ? 'Неизвестно' : flow.app}</dd>
          <dt>PID</dt>
          <dd>{flow.pid === 0 ? '—' : String(flow.pid)}</dd>
          <dt>Домен</dt>
          <dd>{flow.domain === '' ? '—' : flow.domain}</dd>
          <dt>Адрес</dt>
          <dd>{flow.address}</dd>
          <dt>Маршрут</dt>
          <dd>
            <RouteBadge route={flow.route} />
          </dd>
          <dt>Время старта</dt>
          <dd>{formatStartedAt(flow.startedAt)}</dd>
          <dt>Трафик (↑ / ↓)</dt>
          <dd>
            ↑ {formatBytes(flow.bytesUp)} / ↓ {formatBytes(flow.bytesDown)}
          </dd>
          <dt>Длительность</dt>
          <dd>{formatDuration(elapsedSeconds(flow.startedAt, nowMs))}</dd>
        </dl>
      </div>
    </div>,
    document.body,
  );
}
