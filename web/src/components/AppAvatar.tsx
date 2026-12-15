const palette = ['#3b82f6', '#22c55e', '#a855f7', '#f59e0b', '#ec4899', '#14b8a6', '#f97316', '#6366f1'];

/** Детерминированный цвет по имени (простой хэш — стабильность важнее криптографии). */
function colorFor(name: string): string {
  let h = 0;
  for (let i = 0; i < name.length; i += 1) {
    h = (h * 31 + name.charCodeAt(i)) >>> 0;
  }
  return palette[h % palette.length];
}

/** AppAvatar — буквенный аватар приложения; без имени — нейтральный «?». */
export function AppAvatar({ name }: { name: string }) {
  const unknown = name === '';
  const letter = unknown ? '?' : name.trim().charAt(0).toUpperCase();
  return (
    <span className="avatar" style={{ backgroundColor: unknown ? '#2a3242' : colorFor(name) }} aria-hidden="true">
      {letter}
    </span>
  );
}
