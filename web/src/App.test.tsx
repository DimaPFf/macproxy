import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { act } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from './App';
import { FakeEventSource } from './test/fakes';
import type { Snapshot } from './types';

function stubHealth(ok: boolean): void {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => ({ ok, json: async () => ({ ok }) })),
  );
}

const snap: Snapshot = {
  mode: 'tun',
  coverage: 'all',
  generatedAt: '2026-12-14T23:01:02Z',
  active: [
    {
      id: '1',
      pid: 1234,
      app: 'curl',
      domain: 'example.com',
      address: '93.184.216.34:443',
      route: 'tunnel',
      bytesUp: 10,
      bytesDown: 20,
      startedAt: '2026-12-14T23:00:00Z',
    },
  ],
  recent: [],
}

beforeEach(() => {
  FakeEventSource.reset();
  // в jsdom нет EventSource — ставим фейк глобальным (App использует фабрику по умолчанию)
  vi.stubGlobal('EventSource', FakeEventSource);
});

afterEach(() => {
  vi.unstubAllGlobals();
  // очищаем адресную строку между тестами
  window.history.replaceState(null, '', '/');
});

describe('App', () => {
  it('без токена — подсказка открыть через macproxy ui, SSE не открывается', async () => {
    stubHealth(true);
    render(<App />);
    expect(await screen.findByText('Не передан токен доступа.')).toBeInTheDocument();
    expect(screen.getByText(/macproxy ui/)).toBeInTheDocument();
    expect(FakeEventSource.instances).toHaveLength(0);
  });

  it('с токеном: EventSource с /api/stream?token=…, адресная строка очищена', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    expect(FakeEventSource.instances[0]?.url).toBe('/api/stream?token=abc123');
    expect(window.location.search).toBe('');
    expect(screen.getByRole('heading', { name: 'Мониторинг' })).toBeInTheDocument();
  });

  it('кадр SSE рендерится в таблицу', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    FakeEventSource.instances[0]!.emit(snap);
    expect(await screen.findByText('example.com')).toBeInTheDocument();
    expect(screen.getByText('curl')).toBeInTheDocument();
  });

  it('unmount закрывает SSE-соединение', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    const { unmount } = render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    unmount();
    expect(FakeEventSource.instances[0]?.closed).toBe(true);
  });
});

describe('App: поиск и фильтр', () => {
  it('фильтр маршрута и поиск комбинируются, счётчик «X из N», сброс из «Ничего не найдено»', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    const src = FakeEventSource.instances[0]!;
    src.emit({
      mode: 'tun',
      coverage: 'all',
      generatedAt: '2026-12-14T23:01:02Z',
      active: [
        { id: '1', pid: 0, app: 'Google Chrome', domain: 'www.youtube.com', address: '142.250.186.78:443', route: 'tunnel', bytesUp: 1, bytesDown: 2, startedAt: '2026-12-14T23:00:00Z' },
        { id: '2', pid: 0, app: 'curl', domain: '', address: '93.184.216.34:443', route: 'direct', bytesUp: 0, bytesDown: 0, startedAt: '2026-12-14T23:00:01Z' },
      ],
      recent: [],
    });
    expect(await screen.findByText('www.youtube.com')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Активные соединения (2)' })).toBeInTheDocument();

    // фильтр DIRECT: остаётся одна строка, счётчик «1 из 2»
    fireEvent.change(screen.getByRole('combobox', { name: 'Фильтр маршрута' }), { target: { value: 'direct' } });
    expect(screen.queryByText('www.youtube.com')).not.toBeInTheDocument();
    expect(screen.getByText('93.184.216.34:443')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Активные соединения (1 из 2)' })).toBeInTheDocument();

    // поиск, не совпадающий с оставшимися строками: «Ничего не найдено»
    fireEvent.change(screen.getByRole('searchbox', { name: 'Поиск соединений' }), { target: { value: 'chrome' } });
    expect(screen.getByText('Ничего не найдено')).toBeInTheDocument();
    expect(screen.queryByText('Активных соединений нет')).not.toBeInTheDocument();

    // сброс фильтров возвращает обе строки
    fireEvent.click(screen.getByRole('button', { name: 'Сбросить фильтры' }));
    expect(screen.getByText('www.youtube.com')).toBeInTheDocument();
    expect(screen.getByText('93.184.216.34:443')).toBeInTheDocument();
    expect(screen.getByRole('heading', { name: 'Активные соединения (2)' })).toBeInTheDocument();
  });

  it('иконка в строке: img с токеном, onError → буквенный аватар', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    FakeEventSource.instances[0]!.emit({
      mode: 'tun',
      coverage: 'all',
      generatedAt: '2026-12-14T23:01:02Z',
      active: [
        { id: '1', pid: 42, app: 'Telegram', domain: 'api.telegram.org', address: '1.2.3.4:443', route: 'direct', bytesUp: 0, bytesDown: 0, startedAt: '2026-12-14T23:00:00Z', iconUrl: '/api/icon?pid=42' },
        { id: '2', pid: 0, app: 'curl', domain: '', address: '2.3.4.5:443', route: 'tunnel', bytesUp: 0, bytesDown: 0, startedAt: '2026-12-14T23:00:00Z' },
      ],
      recent: [],
    });
    const img = (await waitFor(() => {
      const el = document.querySelector('img.app-icon');
      expect(el).not.toBeNull();
      return el as HTMLImageElement;
    })) as HTMLImageElement;
    expect(img.getAttribute('src')).toBe('/api/icon?pid=42&token=abc123');
    // у потока без iconUrl — сразу аватар
    expect(screen.getByText('C')).toBeInTheDocument();
    fireEvent.error(img);
    expect(document.querySelector('img.app-icon')).toBeNull();
    expect(screen.getByText('T')).toBeInTheDocument();
  });
});

describe('App: PAC-режим (coverage proxy-only)', () => {
  const base = {
    mode: 'http-proxy',
    coverage: 'proxy-only',
    generatedAt: '2026-12-14T23:01:02Z',
    recent: [],
  };

  it('баннер пояснения показывается при coverage proxy-only', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    FakeEventSource.instances[0]!.emit({
      ...base,
      active: [
        { id: '1', pid: 0, app: 'curl', domain: 'example.com', address: '93.184.216.34:443', route: 'tunnel', bytesUp: 1, bytesDown: 2, startedAt: '2026-12-14T23:00:00Z' },
      ],
    });
    const note = await screen.findByRole('note');
    expect(note).toHaveTextContent('PAC-режим');
    expect(note).toHaveTextContent('локальный HTTP-прокси');
    expect(note).toHaveTextContent('VPN-режиме');
  });

  it('баннер отсутствует при coverage all', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    FakeEventSource.instances[0]!.emit(snap); // coverage: 'all'
    expect(await screen.findByText('example.com')).toBeInTheDocument();
    expect(screen.queryByRole('note')).not.toBeInTheDocument();
  });

  it('пустое состояние в proxy-only содержит пояснение', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    FakeEventSource.instances[0]!.emit({ ...base, active: [] });
    expect(await screen.findByText('Активных соединений нет')).toBeInTheDocument();
    // короткая подсказка именно в пустом состоянии (баннер говорит «виден только в»)
    expect(screen.getByText(/браузерный трафик виден в VPN-режиме/)).toBeInTheDocument();
  });

  it('пустое состояние при coverage all — без пояснения', async () => {
    stubHealth(true);
    window.history.replaceState(null, '', '/?token=abc123');
    render(<App />);
    await waitFor(() => expect(FakeEventSource.instances).toHaveLength(1));
    FakeEventSource.instances[0]!.emit({ mode: 'tun', coverage: 'all', generatedAt: base.generatedAt, active: [], recent: [] });
    expect(await screen.findByText('Активных соединений нет')).toBeInTheDocument();
    expect(screen.queryByText(/CLI-инструменты/)).not.toBeInTheDocument();
  });
});

describe('App: пауза', () => {
  const t0 = Date.parse('2026-12-14T23:00:00Z');

  const frame = (domain: string, startedAt: string): Snapshot => ({
    mode: 'tun',
    coverage: 'all',
    generatedAt: new Date(t0).toISOString(),
    active: [
      { id: '1', pid: 0, app: 'curl', domain, address: '1.2.3.4:443', route: 'tunnel', bytesUp: 0, bytesDown: 0, startedAt },
    ],
    recent: [],
  });

  it('пауза замораживает снимок и длительность, продолжить показывает актуальный', async () => {
    vi.useFakeTimers();
    vi.setSystemTime(t0 + 5000);
    try {
      stubHealth(true);
      window.history.replaceState(null, '', '/?token=abc123');
      render(<App />);
      const src = FakeEventSource.instances[0]!;
      act(() => src.emit(frame('before.com', new Date(t0).toISOString())));
      expect(screen.getByText('before.com')).toBeInTheDocument();
      expect(screen.getByText('00:00:05')).toBeInTheDocument();

      act(() => {
        vi.advanceTimersByTime(2000); // теперь 00:00:07
      });
      expect(screen.getByText('00:00:07')).toBeInTheDocument();

      fireEvent.click(screen.getByRole('button', { name: 'Пауза' }));
      act(() => {
        vi.advanceTimersByTime(60_000); // время идёт, показ — нет
        src.emit(frame('after.com', new Date(t0 - 600_000).toISOString())); // новые данные приняты
      });
      expect(screen.queryByText('after.com')).not.toBeInTheDocument();
      expect(screen.getByText('before.com')).toBeInTheDocument();
      expect(screen.getByText('00:00:07')).toBeInTheDocument(); // длительность замерла
      const pauseBtn = screen.getByRole('button', { name: 'Продолжить' });
      expect(pauseBtn).toHaveAttribute('aria-pressed', 'true');

      fireEvent.click(pauseBtn);
      expect(screen.getByText('after.com')).toBeInTheDocument();
      expect(screen.getByRole('button', { name: 'Пауза' })).toHaveAttribute('aria-pressed', 'false');
    } finally {
      vi.useRealTimers();
    }
  });
});
