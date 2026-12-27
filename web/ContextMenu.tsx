import { onMount, Show, type JSX } from 'solid-js';
import {
  Archive,
  ArrowDownToLine,
  ClipboardCopy,
  ClipboardPaste,
  Copy,
  ExternalLink,
  FileEdit,
  FilePlus2,
  Folder,
  FolderPlus,
  History,
  Info,
  Lock,
  Move,
  Pencil,
  Plug,
  RefreshCw,
  Scissors,
  Shield,
  Star,
  Trash2,
  Upload,
} from 'lucide-solid';
import type { App, Connection, Entry, Right } from './api';
import { canEditAsText, isText } from './documents/Editor';
import { getEffectiveAppBinding, Kbd } from './hotkeys';
import { SubmenuBranch, type MenuTreeNode } from './Submenu';

export type MenuState = { items: Entry[]; x: number; y: number; parent?: string[] };

export type MenuDialogKind =
  | 'new'
  | 'mkdir'
  | 'upload'
  | 'info'
  | 'import'
  | 'move'
  | 'rename'
  | 'history'
  | 'trash'
  | 'vault-mount'
  | 'vault-create'
  | 'vault-delete';

export type MenuContext = {
  local: () => boolean;
  writable: () => boolean;
  vaultEnabled?: () => boolean;
  writableRemote?: () => boolean;
  hasRemoteTargets?: () => boolean;
  removable: () => boolean;
  restricted: () => boolean;
  separate: () => boolean;
  hasClipboard: () => boolean;
  path: () => string[];
  pathOf: (e: Entry) => string[];
  isFavorite: (dir: string[]) => boolean;
  closeMenu: () => void;
  openDialog: (kind: MenuDialogKind, items?: Entry[]) => void;
  openFolder: (dir: string[]) => void;
  trashFolder: (entry: Entry, dir: string[]) => void;
  openEntry: (entry: Entry) => void;
  openEntryDefault?: (entry: Entry) => void;
  editEntry?: (entry: Entry) => void;
  mountedVaultFor?: (entry: Entry) => Connection | undefined;
  unmountVaultLocation?: (location: Connection) => void;
  previewersFor?: (entry: Entry) => App[];
  openWithPlugin?: (app: App, entry: Entry) => void;
  paste: () => void;
  reload: () => void;
  zip: (items: Entry[]) => void;
  downloadMany: (items: Entry[]) => void;
  copyItems: (items: Entry[], move: boolean) => void;
  copyPaths: (items: Entry[]) => void;
  star: (dir: string[]) => void;
  renderExtensions: (
    slot: 'background' | 'menu' | 'selection' | ('selection' | 'toolbar')[],
    items: Entry[],
    nested?: boolean,
  ) => JSX.Element;
};

const can = (entry: Entry, right: Right) => !!entry.rights?.includes(right);

export function MenuActions(props: { items: Entry[]; compact?: boolean; ctx: MenuContext }) {
  const many = () => props.items.length > 1;
  const one = () => props.items[0];
  const any = () => props.items.length > 0;
  const all = (right: Right) =>
    props.ctx.local()
      ? props.items.every((e) => can(e, right))
      : !!props.ctx.writableRemote?.();
  const downloadOK = () =>
    props.ctx.local() ? all('download') : props.items.every((e) => !e.directory);
  const copyOK = () =>
    props.ctx.local()
      ? all('download') && (props.ctx.writable() || !!props.ctx.hasRemoteTargets?.())
      : !props.ctx.restricted();
  const zipped = () =>
    props.ctx.local() &&
    (props.items.some((x) => x.directory) || (many() && !props.ctx.separate()));
  const previewers = () =>
    !many() && !props.compact && one() && !one().directory
      ? (props.ctx.previewersFor?.(one()) ?? [])
      : [];
  const editableText = () =>
    !many() &&
    one() &&
    !one().directory &&
    (props.ctx.local() ? can(one(), 'download') : true) &&
    canEditAsText(one().name, one().size);
  const vaultCandidate = () =>
    !many() &&
    !props.compact &&
    props.ctx.local() &&
    !!props.ctx.vaultEnabled?.() &&
    one() &&
    !one().directory &&
    (/\.(hc|tc|vc)$/i.test(one().name) || one().size >= 256 * 1024);
  const mountedVault = () => (vaultCandidate() ? props.ctx.mountedVaultFor?.(one()) : undefined);

  return (
    <>
      <Show
        when={any()}
        fallback={
          <>
            <Show when={props.ctx.writable()}>
              <button onClick={() => props.ctx.openDialog('new')}>
                <FilePlus2 />
                <span class="menu-item-label">新建文件</span>
                <Show when={!props.compact}>
                  <Kbd hotkey={getEffectiveAppBinding('files.newFile')} class="menu-kbd" />
                </Show>
              </button>
              <button onClick={() => props.ctx.openDialog('mkdir')}>
                <FolderPlus />
                <span class="menu-item-label">新建文件夹</span>
                <Show when={!props.compact}>
                  <Kbd hotkey={getEffectiveAppBinding('files.mkdir')} class="menu-kbd" />
                </Show>
              </button>
              <Show when={props.ctx.local() && props.ctx.vaultEnabled?.()}>
                <button onClick={() => props.ctx.openDialog('vault-create')}>
                  <Shield />
                  <span class="menu-item-label">新建加密卷</span>
                </button>
                <button onClick={() => props.ctx.openDialog('vault-mount')}>
                  <Shield />
                  <span class="menu-item-label">挂载加密卷…</span>
                </button>
              </Show>
              <button onClick={() => props.ctx.openDialog('upload')}>
                <Upload />
                <span class="menu-item-label">上传</span>
                <Show when={!props.compact}>
                  <Kbd hotkey={getEffectiveAppBinding('files.upload')} class="menu-kbd" />
                </Show>
              </button>
              <Show when={props.ctx.hasClipboard()}>
                <button
                  onClick={() => {
                    props.ctx.closeMenu();
                    props.ctx.paste();
                  }}
                >
                  <ClipboardPaste />
                  <span class="menu-item-label">粘贴</span>
                  <Show when={!props.compact}>
                    <Kbd hotkey={getEffectiveAppBinding('files.paste')} class="menu-kbd" />
                  </Show>
                </button>
              </Show>
            </Show>
            <button
              onClick={() => {
                props.ctx.closeMenu();
                props.ctx.reload();
              }}
            >
              <RefreshCw />
              <span class="menu-item-label">刷新</span>
              <Show when={!props.compact}>
                <Kbd hotkey={getEffectiveAppBinding('files.refresh')} class="menu-kbd" />
              </Show>
            </button>
            <button
              onClick={() => {
                props.ctx.closeMenu();
                props.ctx.copyPaths([]);
              }}
            >
              <ClipboardCopy />
              <span class="menu-item-label">复制当前路径</span>
              <Show when={!props.compact}>
                <Kbd hotkey={getEffectiveAppBinding('files.copyPath')} class="menu-kbd" />
              </Show>
            </button>
            <button onClick={() => props.ctx.openDialog('info')}>
              <Info />
              当前位置详情
            </button>
            {props.ctx.renderExtensions('background', [], !props.compact)}
          </>
        }
      >
        <Show when={!many() && !props.compact}>
          <button onClick={() => props.ctx.openEntry(one())}>
            <Folder />
            <span class="menu-item-label">打开</span>
            <Kbd hotkey={getEffectiveAppBinding('files.open')} class="menu-kbd" />
          </button>
          <Show when={editableText() && props.ctx.editEntry}>
            <button onClick={() => props.ctx.editEntry?.(one())}>
              <FileEdit />
              <span class="menu-item-label">{isText(one().name) ? '编辑' : '以文本编辑'}</span>
            </button>
          </Show>
          <Show when={vaultCandidate()}>
            <Show
              when={mountedVault()}
              fallback={
                <button onClick={() => props.ctx.openDialog('vault-mount', [one()])}>
                  <Shield />
                  <span class="menu-item-label">挂载为加密卷…</span>
                </button>
              }
            >
              {(loc) => (
                <button
                  onClick={() => {
                    props.ctx.closeMenu();
                    props.ctx.unmountVaultLocation?.(loc());
                  }}
                >
                  <Lock />
                  <span class="menu-item-label">锁定并卸载加密卷</span>
                </button>
              )}
            </Show>
          </Show>
          <Show when={previewers().length >= 1}>
            <SubmenuBranch
              depth={0}
              node={{
                kind: 'submenu',
                key: 'open-with',
                label: '打开方式',
                icon: <ExternalLink />,
                children: [
                  ...previewers().map(
                    (app): MenuTreeNode => ({
                      kind: 'item',
                      key: 'open-with:' + app.id,
                      label: app.name,
                      icon: <Plug />,
                      onClick: () => props.ctx.openWithPlugin?.(app, one()),
                    }),
                  ),
                  ...(props.ctx.openEntryDefault
                    ? [
                        {
                          kind: 'item' as const,
                          key: 'open-with:default',
                          label: '系统默认',
                          icon: <ExternalLink />,
                          onClick: () => props.ctx.openEntryDefault?.(one()),
                        },
                      ]
                    : []),
                ],
              }}
            />
          </Show>
        </Show>
        <Show when={downloadOK() && (!zipped() || !props.ctx.restricted())}>
          <button
            onClick={() => {
              props.ctx.closeMenu();
              if (zipped()) props.ctx.zip(props.items);
              else props.ctx.downloadMany(props.items);
            }}
          >
            <ArrowDownToLine />
            {zipped() ? '下载 ZIP' : '下载'}
          </button>
        </Show>
        <Show
          when={
            many() &&
            props.ctx.local() &&
            downloadOK() &&
            !props.ctx.restricted() &&
            !props.items.some((x) => x.directory)
          }
        >
          <button
            onClick={() => {
              props.ctx.closeMenu();
              if (zipped()) props.ctx.downloadMany(props.items);
              else props.ctx.zip(props.items);
            }}
          >
            <Archive />
            {zipped() ? '分别下载' : '下载 ZIP'}
          </button>
        </Show>
        <Show when={copyOK()}>
          <button onClick={() => props.ctx.openDialog('import', props.items)}>
            <Copy />
            复制到…
          </button>
        </Show>
        <Show
          when={
            props.ctx.local()
              ? all('delete') && props.ctx.writable() && downloadOK()
              : !!props.ctx.writableRemote?.()
          }
        >
          <button onClick={() => props.ctx.openDialog('move', props.items)}>
            <Move />
            移动到…
          </button>
          <Show when={!many() && !props.compact}>
            <button onClick={() => props.ctx.openDialog('rename', props.items)}>
              <Pencil />
              <span class="menu-item-label">重命名</span>
              <Kbd hotkey={getEffectiveAppBinding('files.rename')} class="menu-kbd" />
            </button>
          </Show>
        </Show>
        <button
          onClick={() => {
            props.ctx.closeMenu();
            props.ctx.copyPaths(props.items);
          }}
        >
          <ClipboardCopy />
          <span class="menu-item-label">复制路径</span>
          <Show when={!props.compact}>
            <Kbd hotkey={getEffectiveAppBinding('files.copyPath')} class="menu-kbd" />
          </Show>
        </button>
        <Show when={!props.compact && copyOK()}>
          <button onClick={() => props.ctx.copyItems(props.items, false)}>
            <Copy />
            <span class="menu-item-label">复制</span>
            <Kbd hotkey={getEffectiveAppBinding('files.copy')} class="menu-kbd" />
          </button>
          <Show
            when={
              props.ctx.local()
                ? all('delete') && props.ctx.writable()
                : !!props.ctx.writableRemote?.()
            }
          >
            <button onClick={() => props.ctx.copyItems(props.items, true)}>
              <Scissors />
              <span class="menu-item-label">剪切</span>
              <Kbd hotkey={getEffectiveAppBinding('files.cut')} class="menu-kbd" />
            </button>
          </Show>
        </Show>
        <Show when={!many()}>
          <Show when={props.ctx.local() && one().directory}>
            <button
              onClick={() => {
                props.ctx.star(props.ctx.pathOf(one()));
                props.ctx.closeMenu();
              }}
            >
              <Star />
              {props.ctx.isFavorite(props.ctx.pathOf(one())) ? '取消收藏' : '收藏'}
            </button>
          </Show>
          <button onClick={() => props.ctx.openDialog('info', props.items)}>
            <Info />
            详细信息
          </button>
          <Show when={props.ctx.local() && !one().directory && downloadOK() && isText(one().name)}>
            <button onClick={() => props.ctx.openDialog('history', props.items)}>
              <History />
              历史版本
            </button>
          </Show>
        </Show>
        <Show when={!props.ctx.local() || downloadOK()}>
          {props.ctx.renderExtensions(
            props.compact ? ['selection', 'toolbar'] : many() ? 'selection' : 'menu',
            props.items,
            !props.compact,
          )}
        </Show>
        <Show when={!!props.ctx.writableRemote?.()}>
          <button
            class="subtle-danger"
            onClick={() => props.ctx.openDialog('vault-delete', props.items)}
          >
            <Trash2 />
            删除
          </button>
        </Show>
        <Show when={all('delete') && props.ctx.removable()}>
          <button class="subtle-danger" onClick={() => props.ctx.openDialog('trash', props.items)}>
            <Trash2 />
            <span class="menu-item-label">移入回收站</span>
            <Show when={!props.compact}>
              <Kbd hotkey={getEffectiveAppBinding('files.delete')} class="menu-kbd" />
            </Show>
          </button>
        </Show>
      </Show>
    </>
  );
}

export function ContextMenu(props: { m: MenuState; ctx: MenuContext }) {
  let el!: HTMLDivElement;
  onMount(() => {
    const width = el.offsetWidth;
    const height = el.offsetHeight;
    el.style.left = Math.max(8, Math.min(window.innerWidth - width - 10, props.m.x)) + 'px';
    el.style.top = Math.max(8, Math.min(window.innerHeight - height - 10, props.m.y)) + 'px';
    el.querySelector('button')?.focus({ preventScroll: true });
  });
  return (
    <div
      class="context-menu"
      role="menu"
      ref={el}
      onContextMenu={(e) => e.preventDefault()}
      onKeyDown={(e) => {
        if (!['ArrowDown', 'ArrowUp'].includes(e.key)) return;
        e.preventDefault();
        const buttons = Array.from(
          el.querySelectorAll('button:not(:disabled)'),
        ) as HTMLButtonElement[];
        const i = buttons.indexOf(document.activeElement as HTMLButtonElement);
        buttons[(i + (e.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length]?.focus();
      }}
    >
      <Show when={props.m.parent} fallback={<MenuActions items={props.m.items} ctx={props.ctx} />}>
        {(parent) => {
          const entry = props.m.items[0];
          const dir = [...parent(), entry.name];
          return (
            <>
              <button onClick={() => props.ctx.openFolder(dir)}>
                <Folder />打开
              </button>
              <button
                onClick={() => {
                  props.ctx.star(dir);
                  props.ctx.closeMenu();
                }}
              >
                <Star />{props.ctx.isFavorite(dir) ? '取消收藏' : '收藏'}
              </button>
              <Show when={props.ctx.removable() && can(entry, 'delete')}>
                <button class="subtle-danger" onClick={() => props.ctx.trashFolder(entry, dir)}>
                  <Trash2 />移入回收站
                </button>
              </Show>
            </>
          );
        }}
      </Show>
    </div>
  );
}
