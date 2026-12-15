import type { FlowEventSource, SourceFactory } from '../hooks/useFlows';
import type { Snapshot } from '../types';

/** FakeEventSource — подмена EventSource в тестах: кадры эмитим руками. */
export class FakeEventSource implements FlowEventSource {
  static instances: FakeEventSource[] = [];

  url: string;
  closed = false;
  onmessage: ((ev: MessageEvent<string>) => void) | null = null;
  onerror: ((ev: Event) => void) | null = null;
  onopen: ((ev: Event) => void) | null = null;

  constructor(url: string) {
    this.url = url;
    FakeEventSource.instances.push(this);
  }

  close(): void {
    this.closed = true;
  }

  /** emit — входящий кадр SSE с JSON-снимком. */
  emit(snapshot: Snapshot): void {
    this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(snapshot) }));
  }

  /** fail — ошибка соединения (сервер недоступен). */
  fail(): void {
    this.onerror?.(new Event('error'));
  }

  static factory(): SourceFactory {
    return (url) => new FakeEventSource(url);
  }

  static reset(): void {
    FakeEventSource.instances = [];
  }
}
