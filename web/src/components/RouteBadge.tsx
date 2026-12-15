import type { Route } from '../types';

const routeLabels: Record<Route, string> = {
  direct: 'DIRECT',
  tunnel: 'TUNNEL',
};

/** RouteBadge — пилюля маршрута: TUNNEL синий, DIRECT зелёный. */
export function RouteBadge({ route }: { route: Route }) {
  const known = route === 'direct' || route === 'tunnel';
  return (
    <span className={`badge ${known ? `badge-${route}` : ''}`.trim()}>
      {known ? routeLabels[route] : '—'}
    </span>
  );
}
