import { act, renderHook } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { useFlows } from './useFlows';
import { FakeEventSource } from '../test/fakes';
import type { Snapshot } from '../types';

const snap: Snapshot = {
  mode: 'tun',
  coverage: 'all',
  generatedAt: '2026-12-14T23:01:02Z',
  active: [
    {
      id: '1',
      pid: 1234,
      app: 'Google Chrome',
      domain: 'www.youtube.com',
      address: '142.250.186.78:443',
      route: 'tunnel',
      bytesUp: 100,
      bytesDown: 200,
      startedAt: '2026-12-14T22:55:35Z',
    },
  ],
  recent: [],
};

describe('useFlows', () => {
  it('подключается с токеном в query, парсит снимок, статусы live/reconnecting', () => {
    FakeEventSource.reset();
    const { result } = renderHook(() => useFlows('tok', FakeEventSource.factory()));

    expect(result.current.status).toBe('connecting');
    const source = FakeEventSource.instances[0];
    expect(source.url).toBe('/api/stream?token=tok');

    act(() => source.emit(snap));
    expect(result.current.status).toBe('live');
    expect(result.current.snapshot?.active[0]?.app).toBe('Google Chrome');

    act(() => source.fail());
    expect(result.current.status).toBe('reconnecting');
    // последние данные при потере связи сохранены
    expect(result.current.snapshot?.active).toHaveLength(1);
  });

  it('битый кадр не ломает поток', () => {
    FakeEventSource.reset();
    const { result } = renderHook(() => useFlows('tok', FakeEventSource.factory()));
    const source = FakeEventSource.instances[0];

    act(() => source.onmessage?.(new MessageEvent('message', { data: 'не-JSON' })));
    expect(result.current.snapshot).toBeNull();
    expect(result.current.status).toBe('connecting');

    act(() => source.emit(snap));
    expect(result.current.status).toBe('live');
  });

  it('без токена соединение не открывается', () => {
    FakeEventSource.reset();
    const { result } = renderHook(() => useFlows('', FakeEventSource.factory()));
    expect(FakeEventSource.instances).toHaveLength(0);
    expect(result.current.status).toBe('connecting');
  });

  it('cleanup закрывает EventSource', () => {
    FakeEventSource.reset();
    const { unmount } = renderHook(() => useFlows('tok', FakeEventSource.factory()));
    const source = FakeEventSource.instances[0];
    unmount();
    expect(source.closed).toBe(true);
  });
});
