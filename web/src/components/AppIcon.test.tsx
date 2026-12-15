import { act } from 'react';
import { render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { AppIcon, iconSrc } from './AppIcon';

describe('iconSrc', () => {
  it('токен добавляется после ? или &', () => {
    expect(iconSrc('/api/icon?pid=5', 'tok')).toBe('/api/icon?pid=5&token=tok');
    expect(iconSrc('/api/icon?pid=5&x=1', 'tok')).toBe('/api/icon?pid=5&x=1&token=tok');
  });
});

describe('AppIcon', () => {
  /** queryImg — img с пустым alt не имеет роли "img", ищем по DOM. */
  const queryImg = (): HTMLImageElement | null => document.querySelector('img.app-icon');

  it('с iconUrl — <img> с токеном в src', () => {
    render(<AppIcon iconUrl="/api/icon?pid=5" token="tok" name="Telegram" />);
    const img = queryImg();
    expect(img).not.toBeNull();
    expect(img!.getAttribute('src')).toBe('/api/icon?pid=5&token=tok');
    expect(img!.getAttribute('alt')).toBe(''); // декоративная, имя рядом текстом
  });

  it('без iconUrl — буквенный аватар, img нет', () => {
    render(<AppIcon token="tok" name="Telegram" />);
    expect(queryImg()).toBeNull();
    expect(screen.getByText('T')).toBeInTheDocument();
  });

  it('ошибка загрузки — fallback на аватар, повторно не мигает', () => {
    const { rerender } = render(<AppIcon iconUrl="/api/icon?pid=5" token="tok" name="Telegram" />);
    const img = queryImg();
    expect(img).not.toBeNull();
    // fireEvent.error внутри RTL конфликтует с размонтированием img — шлём событие напрямую
    act(() => {
      img!.dispatchEvent(new Event('error'));
    });
    expect(queryImg()).toBeNull();
    expect(screen.getByText('T')).toBeInTheDocument();

    // перерисовка без изменения src — аватар остаётся (без мигания), img не возвращается
    rerender(<AppIcon iconUrl="/api/icon?pid=5" token="tok" name="Telegram" />);
    expect(screen.getByText('T')).toBeInTheDocument();
    expect(queryImg()).toBeNull();
  });
});
