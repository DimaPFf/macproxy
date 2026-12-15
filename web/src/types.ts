// Типы снимка /api/flows и /api/stream (спека: docs/monitor-spec.md, разд. 5).

export type Route = 'direct' | 'tunnel';

export interface Flow {
  id: string;
  pid: number;
  app: string;
  /** "/api/icon?pid=N" — есть только если приложение из бандла (шаг 3) */
  iconUrl?: string;
  domain: string;
  address: string;
  route: Route;
  bytesUp: number;
  bytesDown: number;
  /** ISO-время старта потока */
  startedAt: string;
}

export interface Snapshot {
  mode: string;
  coverage: string;
  generatedAt: string;
  active: Flow[];
  recent: Flow[];
}
