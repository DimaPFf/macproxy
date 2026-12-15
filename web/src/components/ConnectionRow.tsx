import { elapsedSeconds, formatBytes, formatDuration } from '../lib/format';
import type { Flow } from '../types';
import { AppIcon } from './AppIcon';
import { RowMenu } from './RowMenu';
import { RouteBadge } from './RouteBadge';

interface ConnectionRowProps {
  flow: Flow;
  /** общее «сейчас» приложения — тикает раз в секунду */
  nowMs: number;
  /** токен для /api/icon (пустой — только буквенный аватар) */
  token?: string;
}

/** ConnectionRow — строка активного соединения: иконка/аватар, данные,
 * меню «⋯». Длительность тикает от startedAt относительно nowMs. */
export function ConnectionRow({ flow, nowMs, token = '' }: ConnectionRowProps) {
  return (
    <tr>
      <td>
        <span className="app-cell">
          <AppIcon iconUrl={flow.iconUrl} token={token} name={flow.app} />
          <span className="app-name">{flow.app === '' ? 'Неизвестно' : flow.app}</span>
        </span>
      </td>
      <td>{flow.domain === '' ? '—' : flow.domain}</td>
      <td className="num">{flow.address}</td>
      <td>
        <RouteBadge route={flow.route} />
      </td>
      <td className="num">
        ↑ {formatBytes(flow.bytesUp)} / ↓ {formatBytes(flow.bytesDown)}
      </td>
      <td className="num">{formatDuration(elapsedSeconds(flow.startedAt, nowMs))}</td>
      <td className="menu-cell">
        <RowMenu flow={flow} nowMs={nowMs} />
      </td>
    </tr>
  );
}
