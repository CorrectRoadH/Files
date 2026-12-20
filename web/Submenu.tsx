import { createSignal, For, onCleanup, onMount, Show, type JSX } from 'solid-js';
import { Portal } from 'solid-js/web';
import { ChevronRight, Plug } from 'lucide-solid';
import { Kbd } from './hotkeys';

export type MenuLeafInput = {
  key: string;
  label: string;
  title?: string;
  hotkey?: string | null;
  submenu?: string[];
  icon?: JSX.Element;
  onClick: () => void;
};

export type MenuTreeNode =
  | {
      kind: 'item';
      key: string;
      label: string;
      title?: string;
      hotkey?: string | null;
      icon?: JSX.Element;
      onClick: () => void;
    }
  | {
      kind: 'submenu';
      key: string;
      label: string;
      icon?: JSX.Element;
      children: MenuTreeNode[];
    };

/**
 * Recursively builds an arbitrarily deep menu tree (no depth limit) from flat
 * actions declaring `submenu?: string[]`. Sibling submenus with the same label
 * at the same depth are merged in insertion order.
 */
export function buildMenuTree(items: MenuLeafInput[]): MenuTreeNode[] {
  const root: MenuTreeNode[] = [];
  for (const item of items) {
    const path = (item.submenu || []).map((s) => s.trim()).filter(Boolean);
    let list = root;
    let prefix = '';
    for (const seg of path) {
      prefix = prefix ? prefix + '\0' + seg : seg;
      let branch = list.find(
        (n): n is Extract<MenuTreeNode, { kind: 'submenu' }> =>
          n.kind === 'submenu' && n.label === seg,
      );
      if (!branch) {
        branch = { kind: 'submenu', key: 'sub:' + prefix, label: seg, children: [] };
        list.push(branch);
      }
      list = branch.children;
    }
    list.push({
      kind: 'item',
      key: item.key,
      label: item.label,
      title: item.title,
      hotkey: item.hotkey,
      icon: item.icon,
      onClick: item.onClick,
    });
  }
  return root;
}

function FloatingSubmenu(props: {
  anchor: HTMLElement;
  depth: number;
  nodes: MenuTreeNode[];
  onEnter: () => void;
  onLeave: () => void;
}) {
  let el!: HTMLDivElement;
  const [pos, setPos] = createSignal({ left: -9999, top: -9999 });

  function reposition() {
    if (!el || !props.anchor.isConnected) return;
    const rect = props.anchor.getBoundingClientRect();
    const w = el.offsetWidth || 200;
    const h = el.offsetHeight || 120;
    let left = rect.right - 2;
    if (left + w > window.innerWidth - 8) {
      left = Math.max(8, rect.left - w + 2);
    }
    const top = Math.max(8, Math.min(rect.top - 5, window.innerHeight - h - 8));
    setPos({ left, top });
  }

  onMount(() => {
    reposition();
    const raf = requestAnimationFrame(reposition);
    onCleanup(() => cancelAnimationFrame(raf));
  });

  return (
    <Portal>
      <div
        ref={el}
        class="context-menu context-submenu"
        role="menu"
        style={{
          left: pos().left + 'px',
          top: pos().top + 'px',
          'z-index': String(82 + props.depth),
        }}
        onMouseEnter={props.onEnter}
        onMouseLeave={props.onLeave}
      >
        <RecursiveMenuItems nodes={props.nodes} depth={props.depth + 1} />
      </div>
    </Portal>
  );
}

export function SubmenuBranch(props: {
  node: Extract<MenuTreeNode, { kind: 'submenu' }>;
  depth: number;
}) {
  let trigger!: HTMLButtonElement;
  const [open, setOpen] = createSignal(false);
  let closeTimer: number | undefined;

  const isCompactViewport = () => typeof window !== 'undefined' && window.innerWidth <= 720;

  function clearTimer() {
    if (closeTimer !== undefined) {
      window.clearTimeout(closeTimer);
      closeTimer = undefined;
    }
  }
  function scheduleClose() {
    clearTimer();
    closeTimer = window.setTimeout(() => setOpen(false), 160);
  }
  function openNow() {
    clearTimer();
    setOpen(true);
  }
  onCleanup(clearTimer);

  return (
    <div
      class="submenu-item"
      onMouseEnter={() => {
        if (!isCompactViewport()) openNow();
      }}
      onMouseLeave={() => {
        if (!isCompactViewport()) scheduleClose();
      }}
    >
      <button
        ref={trigger}
        type="button"
        class="submenu-trigger"
        classList={{ open: open() }}
        aria-haspopup="menu"
        aria-expanded={open()}
        onClick={(e) => {
          e.stopPropagation();
          clearTimer();
          setOpen((v) => !v);
        }}
        onKeyDown={(e) => {
          if (e.key === 'ArrowRight' || e.key === 'Enter' || e.key === ' ') {
            e.preventDefault();
            openNow();
          } else if (e.key === 'ArrowLeft') {
            e.preventDefault();
            setOpen(false);
          }
        }}
      >
        {props.node.icon ?? <Plug />}
        <span class="submenu-label">{props.node.label}</span>
        <ChevronRight class="submenu-chevron" />
      </button>
      <Show when={open() && !isCompactViewport()}>
        <FloatingSubmenu
          anchor={trigger}
          depth={props.depth}
          nodes={props.node.children}
          onEnter={openNow}
          onLeave={scheduleClose}
        />
      </Show>
      <Show when={open() && isCompactViewport()}>
        <div class="submenu-inline" role="menu">
          <RecursiveMenuItems nodes={props.node.children} depth={props.depth + 1} />
        </div>
      </Show>
    </div>
  );
}

export function RecursiveMenuItems(props: { nodes: MenuTreeNode[]; depth?: number }) {
  const depth = () => props.depth ?? 0;
  return (
    <For each={props.nodes}>
      {(node) =>
        node.kind === 'submenu' ? (
          <SubmenuBranch node={node} depth={depth()} />
        ) : (
          <button
            type="button"
            class="contribution"
            title={node.title}
            onClick={node.onClick}
          >
            {node.icon ?? <Plug />}
            <span class="menu-item-label">{node.label}</span>
            <Show when={node.hotkey}>
              <Kbd hotkey={node.hotkey} class="menu-kbd" />
            </Show>
          </button>
        )
      }
    </For>
  );
}
