import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { describe, expect, it, vi } from 'vitest';
import { RowMenu } from './RowMenu';
import type { Flow } from '../types';

const nowMs = Date.parse('2026-12-14T23:00:05Z');

function flow(over: Partial<Flow>): Flow {
  return {
    id: '1',
    pid: 1234,
    app: 'Google Chrome',
    domain: 'www.youtube.com',
    address: '142.250.186.78:443',
    route: 'tunnel',
    bytesUp: 1_240_000,
    bytesDown: 21_580_000,
    startedAt: '2026-12-14T22:59:00Z',
    ...over,
  };
}

/** mockClipboard — подмена буфера обмена. ВАЖНО: после userEvent.setup(),
 * который сам ставит свой clipboard-stub и затирает более раннюю подмену. */
function mockClipboard() {
  const writeText = vi.fn<(text: string) => Promise<void>>().mockResolvedValue(undefined);
  Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true });
  return writeText;
}

function menuButton(): HTMLElement {
  return screen.getByRole('button', { name: /Действия для/ });
}

describe('RowMenu', () => {
  it('меню открывается по клику и содержит все пункты', async () => {
    mockClipboard();
    const user = userEvent.setup();
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);

    expect(screen.queryByRole('menu')).not.toBeInTheDocument();
    await user.click(menuButton());
    const menu = screen.getByRole('menu');
    expect(within(menu).getByRole('menuitem', { name: 'Детали потока' })).toBeInTheDocument();
    expect(within(menu).getByRole('menuitem', { name: 'Копировать домен' })).toBeEnabled();
    expect(within(menu).getByRole('menuitem', { name: 'Копировать адрес' })).toBeEnabled();
  });

  it('пустой домен — «Копировать домен» disabled', async () => {
    mockClipboard();
    const user = userEvent.setup();
    render(<RowMenu flow={flow({ domain: '' })} nowMs={nowMs} />);
    await user.click(menuButton());
    const menu = screen.getByRole('menu');
    expect(within(menu).getByRole('menuitem', { name: 'Копировать домен' })).toBeDisabled();
    expect(within(menu).getByRole('menuitem', { name: 'Копировать адрес' })).toBeEnabled();
  });

  it('копирование домена: clipboard.writeText, отклик «Скопировано» ~1.5 с, меню закрыто', async () => {
    const user = userEvent.setup();
    const writeText = mockClipboard();
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Копировать домен' }));

    // copy() асинхронный: даём микрозадачам исполниться
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('www.youtube.com'));
    expect(screen.getByRole('status')).toHaveTextContent('Скопировано');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();

    // ~1.5 с — отклик исчезает (реальный таймер)
    await waitFor(
      () => expect(screen.queryByText('Скопировано')).not.toBeInTheDocument(),
      { timeout: 3000 },
    );
  });

  it('копирование адреса шлёт адрес', async () => {
    const user = userEvent.setup();
    const writeText = mockClipboard();
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Копировать адрес' }));
    await waitFor(() => expect(writeText).toHaveBeenCalledWith('142.250.186.78:443'));
  });

  it('ошибка clipboard — без ложного отклика', async () => {
    const user = userEvent.setup();
    Object.defineProperty(navigator, 'clipboard', {
      value: { writeText: vi.fn().mockRejectedValue(new Error('denied')) },
      configurable: true,
    });
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Копировать адрес' }));
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument());
    // ошибка отклонена — отклика нет; текст может появиться позже? нет: мы не показываем
    await new Promise((r) => setTimeout(r, 50));
    expect(screen.queryByText('Скопировано')).not.toBeInTheDocument();
  });

  it('Esc закрывает меню, клик вне тоже', async () => {
    mockClipboard();
    const user = userEvent.setup();
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    expect(screen.getByRole('menu')).toBeInTheDocument();

    await user.keyboard('{Escape}');
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();

    await user.click(menuButton());
    expect(screen.getByRole('menu')).toBeInTheDocument();
    fireEvent.mouseDown(document.body); // клик вне меню и кнопки
    await waitFor(() => expect(screen.queryByRole('menu')).not.toBeInTheDocument());
  });

  it('«Детали потока» открывает панель с PID/маршрутом/байтами; Esc закрывает', async () => {
    mockClipboard();
    const user = userEvent.setup();
    render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Детали потока' }));

    const dialog = screen.getByRole('dialog', { name: 'Детали потока' });
    expect(within(dialog).getByText('1234')).toBeInTheDocument();
    expect(within(dialog).getByText('TUNNEL')).toBeInTheDocument();
    expect(within(dialog).getByText('↑ 1,2 МБ / ↓ 20,6 МБ')).toBeInTheDocument();
    expect(within(dialog).getByText('00:01:05')).toBeInTheDocument();
    expect(screen.queryByRole('menu')).not.toBeInTheDocument();

    await user.keyboard('{Escape}');
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument();
  });

  it('таймер отклика «Скопировано» снимается при unmount (нет утечки)', async () => {
    const user = userEvent.setup();
    mockClipboard();
    const clearSpy = vi.spyOn(window, 'clearTimeout');
    const { unmount } = render(<RowMenu flow={flow({})} nowMs={nowMs} />);
    await user.click(menuButton());
    await user.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Копировать адрес' }));
    await waitFor(() => expect(screen.getByText('Скопировано')).toBeInTheDocument());
    const callsBefore = clearSpy.mock.calls.length;
    unmount();
    expect(clearSpy.mock.calls.length).toBeGreaterThan(callsBefore); // таймер снят
    clearSpy.mockRestore();
  });
});
