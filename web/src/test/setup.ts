import '@testing-library/jest-dom/vitest';
import { cleanup } from '@testing-library/react';
import { afterEach } from 'vitest';

// с globals: false авто-очистки RTL нет — подключаем вручную
afterEach(() => {
  cleanup();
});
