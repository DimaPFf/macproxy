import { useEffect, useRef, useState } from 'react';
import type { KeyboardEvent as ReactKeyboardEvent } from 'react';
import { createPortal } from 'react-dom';
import type { Flow } from '../types';
import { FlowDetails } from './FlowDetails';

const menuWidth = 208;

/** copyText — navigator.clipboard с обработкой ошибки; успех решает вызывающий. */
export async function copyText(text: string): Promise<boolean> {
  try {
    await navigator.clipboard.writeText(text);
    return true;
  } catch {
    return false;
  }
}

/** RowMenu — меню «⋯» в строке таблицы: детали потока, копирование домена
 * и адреса. Меню рендерится порталом с fixed-позиционированием, чтобы не
 * обрезалось контейнером таблицы (у последней строки тоже доступно).
 * Клавиатура: Esc закрывает, стрелки ходят по пунктам, фокус возвращается
 * на кнопку. Копирование: «Скопировано» ~1.5 с, таймер снимается при unmount. */
export function RowMenu({ flow, nowMs }: { flow: Flow; nowMs: number }) {
  const [open, setOpen] = useState(false);
  const [details, setDetails] = useState(false);
  const [copied, setCopied] = useState<string | null>(null);
  const buttonRef = useRef<HTMLButtonElement>(null);
  const menuRef = useRef<HTMLDivElement>(null);
  const copyTimer = useRef<number | null>(null);
  const [pos, setPos] = useState({ top: 0, left: 0 });

  // таймер отклика «Скопировано» — не переживает unmount
  useEffect(() => {
    return () => {
      if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
    };
  }, []);

  // открытому меню: закрытие по Esc и по клику/тапу вне меню и кнопки
  useEffect(() => {
    if (!open) return;
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        setOpen(false);
        buttonRef.current?.focus();
      }
    };
    const onPointer = (e: MouseEvent) => {
      const target = e.target as Node;
      if (menuRef.current?.contains(target)) return;
      if (buttonRef.current?.contains(target)) return;
      setOpen(false);
    };
    document.addEventListener('keydown', onKey);
    document.addEventListener('mousedown', onPointer);
    return () => {
      document.removeEventListener('keydown', onKey);
      document.removeEventListener('mousedown', onPointer);
    };
  }, [open]);

  const toggle = () => {
    if (open) {
      setOpen(false);
      return;
    }
    const r = buttonRef.current?.getBoundingClientRect();
    if (r) {
      // правый край меню по правому краю кнопки; не вылезаем за окно
      const left = Math.max(8, Math.min(r.right - menuWidth, window.innerWidth - menuWidth - 8));
      const top = Math.min(r.bottom + 4, window.innerHeight - 150);
      setPos({ top, left });
    }
    setOpen(true);
  };

  const copy = async (text: string, what: string) => {
    setOpen(false);
    if (await copyText(text)) {
      setCopied(what);
      if (copyTimer.current !== null) window.clearTimeout(copyTimer.current);
      copyTimer.current = window.setTimeout(() => setCopied(null), 1500);
    }
  };

  const onMenuKeyDown = (e: ReactKeyboardEvent) => {
    if (e.key !== 'ArrowDown' && e.key !== 'ArrowUp') return;
    e.preventDefault();
    const items = Array.from(menuRef.current?.querySelectorAll<HTMLButtonElement>('button:not([disabled])') ?? []);
    if (items.length === 0) return;
    const i = items.indexOf(document.activeElement as HTMLButtonElement);
    const next = e.key === 'ArrowDown' ? (i + 1) % items.length : (i - 1 + items.length) % items.length;
    items[next]?.focus();
  };

  return (
    <>
      <button
        ref={buttonRef}
        type="button"
        className="icon-btn menu-button"
        aria-label={`Действия для ${flow.app === '' ? 'неизвестного приложения' : flow.app}`}
        aria-haspopup="menu"
        aria-expanded={open}
        onClick={toggle}
      >
        <svg width="16" height="16" viewBox="0 0 16 16" aria-hidden="true">
          <circle cx="3" cy="8" r="1.4" fill="currentColor" />
          <circle cx="8" cy="8" r="1.4" fill="currentColor" />
          <circle cx="13" cy="8" r="1.4" fill="currentColor" />
        </svg>
      </button>
      {open &&
        createPortal(
          <div
            ref={menuRef}
            className="row-menu"
            role="menu"
            aria-label="Действия с соединением"
            style={{ top: pos.top, left: pos.left, width: menuWidth }}
            onKeyDown={onMenuKeyDown}
          >
            <button type="button" role="menuitem" className="row-menu-item" onClick={() => { setOpen(false); setDetails(true); }}>
              Детали потока
            </button>
            <button
              type="button"
              role="menuitem"
              className="row-menu-item"
              disabled={flow.domain === ''}
              onClick={() => void copy(flow.domain, 'домен')}
            >
              Копировать домен
            </button>
            <button
              type="button"
              role="menuitem"
              className="row-menu-item"
              onClick={() => void copy(flow.address, 'адрес')}
            >
              Копировать адрес
            </button>
          </div>,
          document.body,
        )}
      {copied !== null && (
        <span className="copy-feedback" role="status">
          Скопировано
        </span>
      )}
      {details && <FlowDetails flow={flow} nowMs={nowMs} onClose={() => setDetails(false)} />}
    </>
  );
}
