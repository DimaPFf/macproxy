import { render, screen, within } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { ConnectionsTable } from './ConnectionsTable';
import type { Snapshot } from '../types';

const nowMs = 1_000_000_000_000;

function makeSnapshot(active: Snapshot['active']): Snapshot {
  return { mode: 'tun', coverage: 'all', generatedAt: new Date(nowMs).toISOString(), active, recent: [] };
}

const rows: Snapshot['active'] = [
  {
    id: '1',
    pid: 1234,
    app: 'Google Chrome',
    domain: 'www.youtube.com',
    address: '142.250.186.78:443',
    route: 'tunnel',
    bytesUp: 1_240_000,
    bytesDown: 21_580_000,
    startedAt: new Date(nowMs - 5_000).toISOString(),
  },
  {
    id: '2',
    pid: 0,
    app: '',
    domain: '',
    address: '1.2.3.4:443',
    route: 'direct',
    bytesUp: 0,
    bytesDown: 1024,
    startedAt: new Date(nowMs - 65_000).toISOString(),
  },
];

function rowOf(index: number): HTMLElement {
  const rows = screen.getAllByRole('row');
  return rows[index + 1]!; // +1: строка заголовка
}

describe('ConnectionsTable', () => {
  it('рендерит строки: приложение, домен, адрес, маршрут, трафик, длительность', () => {
    render(<ConnectionsTable snapshot={makeSnapshot(rows)} status="live" nowMs={nowMs} />);

    expect(screen.getByRole('heading', { name: 'Активные соединения (2)' })).toBeInTheDocument();
    expect(screen.getByText('Обновляется в реальном времени')).toBeInTheDocument();

    const first = rowOf(0);
    expect(within(first).getByText('Google Chrome')).toBeInTheDocument();
    expect(within(first).getByText('www.youtube.com')).toBeInTheDocument();
    expect(within(first).getByText('142.250.186.78:443')).toBeInTheDocument();
    expect(within(first).getByText('TUNNEL')).toBeInTheDocument();
    expect(within(first).getByText('↑ 1,2 МБ / ↓ 20,6 МБ')).toBeInTheDocument();
    expect(within(first).getByText('00:00:05')).toBeInTheDocument();

    const second = rowOf(1);
    expect(within(second).getByText('Неизвестно')).toBeInTheDocument();
    expect(within(second).getByText('—')).toBeInTheDocument();
    expect(within(second).getByText('DIRECT')).toBeInTheDocument();
    expect(within(second).getByText('00:01:05')).toBeInTheDocument();
  });

  it('пустой снимок — «Активных соединений нет»', () => {
    render(<ConnectionsTable snapshot={makeSnapshot([])} status="live" nowMs={nowMs} />);
    expect(screen.getByText('Активных соединений нет')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Активные соединения (0)' })).toBeInTheDocument();
  });

  it('данные ещё не пришли — состояние загрузки', () => {
    render(<ConnectionsTable snapshot={null} status="connecting" nowMs={nowMs} />);
    expect(screen.getByText('Подключение к движку…')).toBeInTheDocument();
    expect(screen.queryByRole('table')).not.toBeInTheDocument();
  });

  it('потеря связи: индикатор «Нет связи с движком», последние данные приглушены', () => {
    render(<ConnectionsTable snapshot={makeSnapshot(rows)} status="reconnecting" nowMs={nowMs} />);
    expect(screen.getByText('Нет связи с движком')).toBeInTheDocument();
    expect(document.querySelector('tbody.stale')).not.toBeNull();
    expect(screen.getByText('Google Chrome')).toBeInTheDocument(); // данные остались
  });
});
