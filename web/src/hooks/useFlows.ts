import { useEffect, useState } from 'react';
import type { Snapshot } from '../types';

/** Статус потока SSE. */
export type StreamStatus = 'connecting' | 'live' | 'reconnecting';

/** FlowEventSource — минимальный интерфейс EventSource: подменяется в тестах. */
export interface FlowEventSource {
  onmessage: ((ev: MessageEvent<string>) => void) | null;
  onerror: ((ev: Event) => void) | null;
  onopen: ((ev: Event) => void) | null;
  close(): void;
}

export type SourceFactory = (url: string) => FlowEventSource;

// фабрика по умолчанию — модульная константа: стабильная ссылка для зависимостей эффекта
const defaultSourceFactory: SourceFactory = (url) => new EventSource(url);

export interface FlowsState {
  snapshot: Snapshot | null;
  status: StreamStatus;
}

/** useFlows — снимок потоков из SSE /api/stream + статус связи.
 * EventSource переподключается сам; при onerror показываем «Нет связи».
 * Обязательная очистка (close) в cleanup эффекта. */
export function useFlows(token: string, createSource: SourceFactory = defaultSourceFactory): FlowsState {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null);
  const [status, setStatus] = useState<StreamStatus>('connecting');

  useEffect(() => {
    if (token === '') {
      setStatus('connecting');
      return;
    }
    const source = createSource(`/api/stream?token=${encodeURIComponent(token)}`);
    source.onopen = () => setStatus('live');
    source.onmessage = (ev) => {
      try {
        setSnapshot(JSON.parse(ev.data) as Snapshot);
        setStatus('live');
      } catch {
        // битый кадр пропускаем: следующий придёт через секунду
      }
    };
    source.onerror = () => setStatus('reconnecting');
    return () => source.close();
  }, [token, createSource]);

  return { snapshot, status };
}
