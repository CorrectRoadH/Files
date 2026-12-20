import { createEffect, createSignal, For, onCleanup, Show, type JSX } from 'solid-js';
import {
  ArrowDown,
  ArrowDownToLine,
  ArrowLeft,
  ArrowUp,
  Check,
  ChevronRight,
  Columns3,
  File,
  FileArchive,
  FileCode2,
  FileText,
  Film,
  Folder,
  FolderOpen,
  History,
  Image as Picture,
  LayoutGrid,
  List,
  MoreHorizontal,
  Music,
  RefreshCw,
  Search,
  SlidersHorizontal,
  Star,
  X,
} from 'lucide-solid';
import { json, mediaURL, size, type Entry } from './api';
import type { Preferences } from './Panels';

function FolderGlyph(props: { large?: boolean }) {
  return (
    <svg
      class="folder-glyph"
      viewBox="0 0 40 34"
      fill="none"
      aria-hidden="true"
      width={props.large ? 54 : 26}
      height={props.large ? 46 : 22}
    >
      <path
        d="M3 7.5A4.5 4.5 0 0 1 7.5 3h7.36a3.5 3.5 0 0 1 2.58 1.13l1.72 1.87H32.5A4.5 4.5 0 0 1 37 10.5v16A4.5 4.5 0 0 1 32.5 31h-25A4.5 4.5 0 0 1 3 26.5v-19Z"
        fill="currentColor"
        fill-opacity="0.34"
      />
      <path
        d="M3 12.2A3.2 3.2 0 0 1 6.2 9h27.6a3.2 3.2 0 0 1 3.2 3.2v14.3a4.5 4.5 0 0 1-4.5 4.5h-25A4.5 4.5 0 0 1 3 26.5V12.2Z"
        fill="currentColor"
        fill-opacity="0.72"
      />
      <path
        d="M6.2 9.5h27.6c1.49 0 2.7 1.21 2.7 2.7v.5H3.5v-.5c0-1.49 1.21-2.7 2.7-2.7Z"
        fill="#ffffff"
        fill-opacity="0.22"
      />
    </svg>
  );
}

export function EntryIcon(props: {
  entry: Entry;
  path: string[];
  thumbnails: boolean;
  large?: boolean;
}) {
  const [failed, setFailed] = createSignal(false);
  const name = props.entry.name;
  const icon = props.entry.directory
    ? Folder
    : /\.(jpe?g|webp|gif|avif|png|bmp|dng|cr[23]|nef|arw|orf|rw2|raf|pef|srw)$/i.test(name)
      ? Picture
      : /\.(mp4|mkv|mov|webm|avi|m4v|ogv|wmv|mpe?g)$/i.test(name)
        ? Film
        : /\.(flac|mp3|wav|ogg|oga|opus|aac|m4a|wma|mka)$/i.test(name)
          ? Music
          : /\.(zip|tar|tgz|tar\.gz|7z|rar)$/i.test(name)
            ? FileArchive
            : /\.(go|ts|tsx|js|css|html|rs|py|sh|json)$/i.test(name)
              ? FileCode2
              : /\.(md|pdf|epub|txt|docx?|pptx?|xlsx?)$/i.test(name)
                ? FileText
                : File;
  const Icon = icon;
  const cover = () =>
    !props.entry.directory && (icon === Picture || icon === Film || /\.(pdf|epub)$/i.test(name));
  return (
    <div
      class="entry-icon"
      classList={{
        folder: icon === Folder,
        document: icon === FileText,
        photo: icon === Picture,
        violet: icon === Film || icon === Music,
        code: icon === FileCode2,
        zipped: icon === FileArchive,
        plain: icon === File,
      }}
    >
      <Show
        when={props.thumbnails && cover() && !failed()}
        fallback={icon === Folder ? <FolderGlyph large={props.large} /> : <Icon />}
      >
        <img
          loading="lazy"
          alt=""
          src={mediaURL('thumbnail', [...props.path, name])}
          onError={() => setFailed(true)}
        />
      </Show>
    </div>
  );
}

type Menu = { x: number; y: number; items: Entry[] };
type Column = { dir: string[]; entries: Entry[] };
export function Browser(props: {
  rows: Entry[];
  all: Entry[];
  path: string[];
  local: boolean;
  rootLabel: string;
  selected: Entry[];
  prefs: Preferences;
  busy: boolean;
  query: string;
  favorite: boolean;
  actions?: JSX.Element;
  toolbar?: JSX.Element;
  save: (v: Partial<Preferences>) => void;
  filter: (q: string) => void;
  select: (e: Entry, event?: MouseEvent) => void;
  selectAll: () => void;
  clear: () => void;
  go: (path: string[]) => void;
  open: (e: Entry) => void;
  context: (m: Menu) => void;
  download: (e: Entry) => void;
  history: (e: Entry) => void;
  star: () => void;
  search: () => void;
  drag: (e: DragEvent, item: Entry) => void;
  drop: (e: DragEvent, dest: string[]) => void;
}) {
  const [columns, setColumns] = createSignal<Column[]>([]);
  const [dragOver, setDragOver] = createSignal('');
  const selected = (entry: Entry) => props.selected.some((s) => s.name === entry.name);
  const download = (entry: Entry) =>
    !entry.directory &&
    (props.local ? entry.rights?.includes('download') : entry.size <= 32 * 1024 * 1024);
  createEffect(() => {
    if (props.prefs.view !== 'columns' || !props.local || !props.path.length) {
      setColumns([]);
      return;
    }
    const active = props.path;
    const ctrl = new AbortController();
    const parents = Array.from({ length: Math.min(2, active.length) }, (_, i) =>
      active.slice(0, i - Math.min(2, active.length)),
    );
    setColumns([]);
    void Promise.all(
      parents.map(async (dir) => ({
        dir,
        entries: (await json<Entry[]>('providers/local/list', { path: dir }, ctrl.signal)).filter(
          (e) => e.directory,
        ),
      })),
    )
      .then((list) => {
        if (!ctrl.signal.aborted) setColumns(list);
      })
      .catch(() => {});
    onCleanup(() => ctrl.abort());
  });
  function menu(e: MouseEvent, item?: Entry) {
    e.stopPropagation();
    e.preventDefault();
    const items = item ? (selected(item) ? props.selected : [item]) : [];
    props.context({ x: e.clientX, y: e.clientY, items });
  }
  function sort(key: Preferences['sort']) {
    props.save({
      sort: key,
      descending: key === props.prefs.sort ? !props.prefs.descending : false,
    });
  }
  function Sort(props2: { label: string; type: Preferences['sort'] }) {
    return (
      <button
        class="sort"
        classList={{ active: props.prefs.sort === props2.type }}
        onClick={() => sort(props2.type)}
      >
        {props2.label}
        <Show when={props.prefs.sort === props2.type}>
          {props.prefs.descending ? <ArrowDown /> : <ArrowUp />}
        </Show>
      </button>
    );
  }
  const formatDate = (ms?: number) =>
    ms
      ? new Date(ms).toLocaleDateString('zh-CN', {
          year: 'numeric',
          month: 'short',
          day: 'numeric',
        })
      : '';
  function row(e: Entry) {
    const visible = () => selected(e);
    const isGrid = () => props.prefs.view === 'grid';
    return (
      <div
        class="file-row"
        data-entry={e.name}
        classList={{ chosen: visible(), dropping: dragOver() === e.name }}
        draggable={props.local}
        onDragStart={(ev) => props.drag(ev, e)}
        onDragOver={(ev) => {
          if (e.directory && props.local) {
            ev.preventDefault();
            ev.stopPropagation();
            setDragOver(e.name);
          }
        }}
        onDragLeave={() => setDragOver('')}
        onDrop={(ev) => {
          if (e.directory && props.local) {
            setDragOver('');
            props.drop(ev, [...props.path, e.name]);
          }
        }}
        onContextMenu={(ev) => menu(ev, e)}
        onClick={(ev) => {
          ev.stopPropagation();
          props.select(e, ev);
        }}
        onDblClick={(ev) => {
          if (!(ev.target as Element).closest('button')) props.open(e);
        }}
      >
        <button
          class="check"
          role="checkbox"
          aria-label={'选择 ' + e.name}
          aria-checked={visible()}
          onClick={(ev) => {
            ev.stopPropagation();
            props.select(e, ev);
          }}
        >
          <i>
            <Show when={visible()}>
              <Check />
            </Show>
          </i>
        </button>
        <button
          class="file-name"
          title={e.name}
          onClick={(ev) => {
            ev.stopPropagation();
            if (ev.shiftKey || ev.ctrlKey || ev.metaKey) props.select(e, ev);
            else props.open(e);
          }}
        >
          <EntryIcon
            entry={e}
            path={props.path}
            thumbnails={props.local && !!e.rights?.includes('download')}
            large={isGrid()}
          />
          <span>{e.name}</span>
        </button>
        <div class="file-size">
          <Show when={props.local && e.versions && !props.prefs.hideVersions}>
            <button
              title={'历史版本 ' + e.versions}
              onClick={(ev) => {
                ev.stopPropagation();
                props.history(e);
              }}
            >
              <History />
              {e.versions}
            </button>
          </Show>
          <small>{e.directory ? (isGrid() ? formatDate(e.modified) : '—') : size(e.size)}</small>
        </div>
        <small class="file-date">{formatDate(e.modified) || '—'}</small>
        <div class="row-actions">
          <Show when={download(e)}>
            <button
              class="quick"
              title="下载"
              aria-label={'下载 ' + e.name}
              onClick={(ev) => {
                ev.stopPropagation();
                props.download(e);
              }}
            >
              <ArrowDownToLine />
            </button>
          </Show>
          <button aria-label={'操作 ' + e.name} title="更多操作" onClick={(ev) => menu(ev, e)}>
            <MoreHorizontal />
          </button>
        </div>
      </div>
    );
  }
  return (
    <div class="browser" aria-busy={props.busy}>
      <div class="browser-nav">
        <button
          class="square"
          title="上一级"
          disabled={!props.path.length || props.busy}
          onClick={() => props.go(props.path.slice(0, -1))}
        >
          <ArrowLeft />
        </button>
        <nav class="breadcrumbs" aria-label="当前位置">
          <For each={[props.rootLabel, ...props.path]}>
            {(part, i) => (
              <>
                <Show when={i()}>
                  <ChevronRight />
                </Show>
                <button title={part} onClick={() => props.go(props.path.slice(0, i()))}>
                  {part}
                </button>
              </>
            )}
          </For>
        </nav>
        <Show when={props.local && props.path.length}>
          <button
            title={props.favorite ? '取消收藏' : '收藏此文件夹'}
            classList={{ starred: props.favorite }}
            onClick={props.star}
          >
            <Star />
          </button>
        </Show>
        <button title="刷新" onClick={() => props.go(props.path)}>
          <RefreshCw classList={{ spin: props.busy }} />
        </button>
        <label class="search">
          <Search />
          <input
            type="search"
            placeholder="筛选文件"
            aria-label="筛选文件"
            value={props.query}
            onInput={(e) => props.filter(e.currentTarget.value)}
          />
        </label>
        <Show when={props.local}>
          <button class="advanced" onClick={props.search} title="深度搜索 (Ctrl+K)">
            <SlidersHorizontal />
            深度搜索
          </button>
        </Show>
        <div class="view-switch">
          <For each={['list', 'grid', 'columns'] as const}>
            {(view) => (
              <button
                classList={{ active: props.prefs.view === view }}
                title={{ list: '列表视图', grid: '网格视图', columns: '分栏视图' }[view]}
                onClick={() => props.save({ view })}
              >
                {view === 'list' ? <List /> : view === 'grid' ? <LayoutGrid /> : <Columns3 />}
              </button>
            )}
          </For>
        </div>
      </div>
      <Show when={props.selected.length} fallback={props.toolbar}>
        <div class="selection">
          <button title="清除选择" onClick={props.clear}>
            <X />
          </button>
          <strong>已选 {props.selected.length} 项</strong>
          {props.actions}
        </div>
      </Show>
      <div
        class={'file-area mode-' + props.prefs.view}
        classList={{ 'has-selection': props.selected.length > 0 }}
        onDragOver={(e) => {
          if (props.local) e.preventDefault();
        }}
        onDrop={(e) => props.drop(e, props.path)}
        onClick={(e) => {
          if (!(e.target as Element).closest('button,.file-row')) props.clear();
        }}
        onContextMenu={(e) => menu(e)}
      >
        <For each={columns()}>
          {(col) => (
            <div class="path-column">
              <div class="file-label">{col.dir.at(-1) || props.rootLabel}</div>
              <For each={col.entries.filter((e) => props.prefs.hidden || !e.name.startsWith('.'))}>
                {(entry) => (
                  <button
                    classList={{ active: props.path[col.dir.length] === entry.name }}
                    onClick={() => props.go([...col.dir, entry.name])}
                  >
                    <Folder class="folder" />
                    <span>{entry.name}</span>
                    <ChevronRight />
                  </button>
                )}
              </For>
            </div>
          )}
        </For>
        <div class="file-table">
          <Show
            when={props.prefs.view !== 'grid'}
            fallback={
              <div class="grid-bar">
                <button
                  class="check"
                  title="全选"
                  aria-label="全选"
                  role="checkbox"
                  aria-checked={props.rows.length > 0 && props.rows.length === props.selected.length}
                  onClick={props.selectAll}
                >
                  <i>
                    <Show when={props.rows.length && props.selected.length === props.rows.length}>
                      <Check />
                    </Show>
                  </i>
                </button>
                <div class="grid-sorts">
                  <Sort type="name" label="名称" />
                  <Sort type="size" label="大小" />
                  <Sort type="modified" label="修改日期" />
                </div>
                <span class="grid-count">{props.rows.length} 项</span>
              </div>
            }
          >
            <div class="file-head">
              <button
                class="check"
                title="全选"
                aria-label="全选"
                role="checkbox"
                aria-checked={props.rows.length > 0 && props.rows.length === props.selected.length}
                onClick={props.selectAll}
              >
                <i>
                  <Show when={props.rows.length && props.selected.length === props.rows.length}>
                    <Check />
                  </Show>
                </i>
              </button>
              <Sort type="name" label="名称" />
              <Sort type="size" label="大小" />
              <Sort type="modified" label="修改日期" />
              <span>{props.rows.length} 项</span>
            </div>
          </Show>
          <div class="file-body">
            <For
              each={props.rows}
              fallback={
                <div class="empty">
                  <FolderOpen />
                  <strong>
                    {props.busy ? '正在读取…' : props.query ? '没有匹配的文件' : '文件夹为空'}
                  </strong>
                  <Show when={!props.busy && !props.query && props.local}>
                    <p>
                      {props.all.length
                        ? '可在偏好设置中显示隐藏项目'
                        : '把文件拖到此处，或使用上方的上传按钮'}
                    </p>
                  </Show>
                </div>
              }
            >
              {row}
            </For>
          </div>
        </div>
      </div>
    </div>
  );
}
