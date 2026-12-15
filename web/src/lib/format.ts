// Форматирование величин для таблицы (как в CLI: formatBytesRu / formatDurationTable).

const byteUnits = ['КБ', 'МБ', 'ГБ'] as const;
const numberFormat = new Intl.NumberFormat('ru-RU', { maximumFractionDigits: 1 });

/** formatBytes — байты по основанию 1024, ru-RU (запятая), максимум 1 знак:
 * 0 → «0 Б», 1023 → «1023 Б», 1024 → «1 КБ», 1,5 МБ; свыше — ГБ. */
export function formatBytes(n: number): string {
  if (!Number.isFinite(n) || n <= 0) return '0 Б';
  if (n < 1024) return `${n} Б`;
  let value = n;
  let i = -1;
  while (value >= 1024 && i < byteUnits.length - 1) {
    value /= 1024;
    i += 1;
  }
  return `${numberFormat.format(value)} ${byteUnits[i]}`;
}

/** formatDuration — «HH:MM:SS», часы не обрезаем: 100 ч 20 мин → «100:20:00». */
export function formatDuration(totalSeconds: number): string {
  const s = Number.isFinite(totalSeconds) && totalSeconds > 0 ? Math.floor(totalSeconds) : 0;
  const hours = Math.floor(s / 3600);
  const minutes = Math.floor((s % 3600) / 60);
  const seconds = s % 60;
  return `${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}:${String(seconds).padStart(2, '0')}`;
}

/** elapsedSeconds — сколько секунд прошло от startedAt (ISO) до nowMs. */
export function elapsedSeconds(startedAtIso: string, nowMs: number): number {
  const start = Date.parse(startedAtIso);
  if (Number.isNaN(start)) return 0;
  return Math.max(0, (nowMs - start) / 1000);
}
