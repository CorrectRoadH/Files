import { createSignal, onCleanup, onMount, Show, type JSX } from 'solid-js';
import { Dynamic } from 'solid-js/web';
import {
  BookOpen,
  Boxes,
  Cloud,
  Database,
  FileCheck2,
  FolderOpen,
  Puzzle,
  Shield,
  X,
} from 'lucide-solid';
import type { Manifest } from './api';
import { resolveIconComponent } from './icons';

export function Modal(props: {
  title: string;
  children: JSX.Element;
  onClose: () => void;
  class?: string;
}) {
  let el!: HTMLDialogElement;
  onMount(() => el.showModal());
  onCleanup(() => el.close());
  return (
    <dialog
      class={'surface ' + (props.class || '')}
      aria-label={props.title}
      ref={el}
      on:cancel={(e) => {
        e.preventDefault();
        props.onClose();
      }}
      on:keydown={(e) => e.stopPropagation()}
      onClick={(e) => {
        if (e.target === el) {
          const r = el.getBoundingClientRect();
          if (
            e.clientX < r.left ||
            e.clientX > r.right ||
            e.clientY < r.top ||
            e.clientY > r.bottom
          )
            props.onClose();
        }
      }}
    >
      <div class="modal-heading">
        <h3>{props.title}</h3>
        <button type="button" aria-label="关闭" onClick={() => props.onClose()}>
          <X />
        </button>
      </div>
      {props.children}
    </dialog>
  );
}

export function AppIcon(props: { app: Manifest }) {
  const p = () => props.app.permissions || [];
  const fallback = () =>
    props.app.provider
      ? p().includes('storage.vault')
        ? Shield
        : Cloud
      : props.app.preview?.length
        ? BookOpen
        : props.app.page
          ? Boxes
          : p().includes('vault')
            ? Shield
            : p().includes('files.read')
              ? FileCheck2
              : p().includes('files.metadata')
                ? FolderOpen
                : p().includes('collections')
                  ? Database
                  : Puzzle;
  return (
    <div class="app-icon" data-hue={props.app.id.charCodeAt(0) % 5}>
      <Dynamic component={resolveIconComponent(props.app.icon, fallback())} />
    </div>
  );
}

export function CopyButton(props: { value: string; label?: string }) {
  const [feedback, set] = createSignal('');
  let timer: number | undefined;
  onCleanup(() => clearTimeout(timer));
  async function copy() {
    try {
      await navigator.clipboard.writeText(props.value);
      set('已复制');
    } catch {
      set('请手动复制');
    }
    clearTimeout(timer);
    timer = window.setTimeout(() => set(''), 1800);
  }
  return (
    <>
      <button type="button" onClick={copy}>
        {feedback() || props.label || '复制'}
      </button>
      <Show when={feedback() === '请手动复制'}>
        <textarea readonly value={props.value} onFocus={(e) => e.currentTarget.select()} />
      </Show>
    </>
  );
}
