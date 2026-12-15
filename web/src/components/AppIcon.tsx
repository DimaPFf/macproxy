import { useEffect, useState } from 'react';
import { AppAvatar } from './AppAvatar';

/** iconSrc — добавляет токен к iconUrl (backend отдаёт его без токена). */
export function iconSrc(iconUrl: string, token: string): string {
  const sep = iconUrl.includes('?') ? '&' : '?';
  return `${iconUrl}${sep}token=${encodeURIComponent(token)}`;
}

interface AppIconProps {
  iconUrl?: string;
  token: string;
  name: string;
}

/** AppIcon — PNG-иконка приложения из /api/icon; при отсутствии ссылки или
 * ошибке загрузки — буквенный аватар. img не пересоздаётся при перерисовках
 * строки, поэтому аватар не «мигает» на месте загрузившейся иконки. */
export function AppIcon({ iconUrl, token, name }: AppIconProps) {
  const [failed, setFailed] = useState(false);
  const src = iconUrl !== undefined && iconUrl !== '' ? iconSrc(iconUrl, token) : null;

  // новая ссылка — сбрасываем предыдущую ошибку (иконка могла появиться)
  useEffect(() => {
    setFailed(false);
  }, [src]);

  if (src === null || failed) {
    return <AppAvatar name={name} />;
  }
  return (
    <img
      className="avatar app-icon"
      src={src}
      alt="" /* декоративная: имя приложения рядом текстом */
      width={28}
      height={28}
      onError={() => setFailed(true)}
    />
  );
}
