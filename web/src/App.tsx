import { useEffect, useRef, useState } from 'react';
import type { ServiceStatus } from './hooks/useServiceHealth';
import { useFlows } from './hooks/useFlows';
import { useServiceHealth } from './hooks/useServiceHealth';
import { ConnectionsTable } from './components/ConnectionsTable';
import { CoverageNote } from './components/CoverageNote';
import { MonitorControls } from './components/MonitorControls';
import { Sidebar } from './components/Sidebar';
import { applyFilters, defaultFilters, type FilterState } from './lib/filter';
import type { Snapshot } from './types';

/** Токен из URL (кладёт туда `macproxy ui`); живёт только в памяти. */
function readTokenFromLocation(): string {
  return new URLSearchParams(window.location.search).get('token') ?? '';
}

export function App() {
  const [token] = useState(readTokenFromLocation);
  const health = useServiceHealth();

  // адресную строку очищаем после чтения: токен не должен светиться в истории
  useEffect(() => {
    if (token !== '') window.history.replaceState(null, '', window.location.pathname);
  }, [token]);

  if (token === '') {
    return (
      <div className="app">
        <Sidebar status={health} />
        <main className="content">
          <div className="empty-state">
            <p>Не передан токен доступа.</p>
            <p className="empty-hint">
              Откройте страницу через <code>macproxy ui</code>.
            </p>
          </div>
        </main>
      </div>
    );
  }
  return <MonitorScreen token={token} health={health} />;
}

/** Frozen — замороженный на паузе кадр: снимок и «сейчас» для длительностей. */
interface Frozen {
  snapshot: Snapshot | null;
  nowMs: number;
}

/** MonitorScreen — экран «Мониторинг»: SSE-снимок + один таймер секунды,
 * пауза (данные продолжают приходить, показ заморожен целиком), фильтры. */
function MonitorScreen({ token, health }: { token: string; health: ServiceStatus }) {
  const { snapshot, status } = useFlows(token);
  const [now, setNow] = useState(() => Date.now());
  const [paused, setPaused] = useState(false);
  const [frozen, setFrozen] = useState<Frozen | null>(null);
  const [filters, setFilters] = useState<FilterState>(defaultFilters);

  // paused через ref: таймер не пересоздаётся, но тикает только не в паузе
  const pausedRef = useRef(paused);
  pausedRef.current = paused;

  // один таймер на всё приложение: длительности в строках тикают раз в секунду
  useEffect(() => {
    const timer = window.setInterval(() => {
      if (!pausedRef.current) setNow(Date.now());
    }, 1000);
    return () => window.clearInterval(timer);
  }, []);

  const togglePause = () => {
    if (paused) {
      setFrozen(null);
      setPaused(false);
    } else {
      setFrozen({ snapshot, nowMs: now });
      setPaused(true);
    }
  };

  // на паузе показываем замороженный кадр; после снятия — актуальный
  const shownSnapshot = paused && frozen ? frozen.snapshot : snapshot;
  const shownNow = paused && frozen ? frozen.nowMs : now;
  const shownFlows = applyFilters(shownSnapshot?.active ?? [], filters);

  return (
    <div className="app">
      <Sidebar status={health} />
      <main className="content">
        <header className="page-header">
          <div className="page-title">
            <div>
              <h1>Мониторинг</h1>
              <p className="subtitle">Активные сетевые соединения в реальном времени</p>
            </div>
            <MonitorControls paused={paused} onTogglePause={togglePause} filters={filters} onFiltersChange={setFilters} />
          </div>
        </header>
        {shownSnapshot?.coverage === 'proxy-only' && <CoverageNote />}
        <ConnectionsTable
          snapshot={shownSnapshot}
          flows={shownFlows}
          status={status}
          nowMs={shownNow}
          token={token}
          filters={filters}
          onFiltersChange={setFilters}
          coverage={shownSnapshot?.coverage}
        />
      </main>
    </div>
  );
}
