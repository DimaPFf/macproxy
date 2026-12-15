/**
 * Пояснение PAC-режима (coverage: "proxy-only") — спека docs/monitor-spec.md,
 * разд. 7: в этом режиме видны только запросы через локальный HTTP-прокси.
 */

/** Полный текст баннера под шапкой. */
export const PROXY_ONLY_NOTE =
  'PAC-режим: показаны только запросы через локальный HTTP-прокси (CLI-инструменты). Браузерный трафик виден только в VPN-режиме.';

/** Короткая подсказка в пустом состоянии таблицы. */
export const PROXY_ONLY_HINT =
  'PAC-режим: через HTTP-прокси идут только CLI-инструменты; браузерный трафик виден в VPN-режиме.';

/** CoverageNote — ненавязчивый инфо-баннер под шапкой для PAC-режима. */
export function CoverageNote() {
  return (
    <div className="coverage-note" role="note">
      <svg
        className="coverage-note-icon"
        width="16"
        height="16"
        viewBox="0 0 16 16"
        fill="none"
        aria-hidden="true"
        focusable="false"
      >
        <circle cx="8" cy="8" r="7" stroke="currentColor" strokeWidth="1.5" />
        <path d="M8 7.5V11.5" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" />
        <circle cx="8" cy="4.9" r="0.95" fill="currentColor" />
      </svg>
      <p>{PROXY_ONLY_NOTE}</p>
    </div>
  );
}
