import { createEffect, createSignal, For, onCleanup, Show, type JSX } from 'solid-js';
import {
  ArrowDown,
  ArrowDownToLine,
  ArrowLeft,
  ArrowUp,
  Check,
  ChevronRight,
  Columns3,
  Folder,
  FolderOpen,
  History,
  LayoutGrid,
  List,
  MoreHorizontal,
  RefreshCw,
  Search,
  Star,
  X,
} from 'lucide-solid';
import { json, mediaURL, size, type Entry, type FileTypeBadge } from './api';
import type { Preferences } from './Panels';

function ZimaFolderIcon(props: { name: string; large?: boolean }) {
  const lower = props.name.toLowerCase();
  const kind =
    lower === 'downloads' || lower === 'download'
      ? 'downloads'
      : lower === 'gallery' || lower === 'photos' || lower === 'pictures'
        ? 'gallery'
        : lower === 'media' || lower === 'movies' || lower === 'videos' || lower === 'music'
          ? 'media'
          : lower === 'backups' || lower === 'backup'
            ? 'backup'
            : lower === 'documents' || lower === 'docs'
              ? 'documents'
              : 'default';
  const dim = props.large ? 64 : 24;
  return (
    <svg
      class="zima-folder"
      width={dim}
      height={dim}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M2 14C2 12.3431 3.20883 11 4.7 11H53.3C54.7912 11 56 12.3431 56 14V53C56 54.6569 54.7912 56 53.3 56H4.7C3.20883 56 2 54.6569 2 53V14Z"
        fill="#F38F1B"
      />
      <path
        d="M2 11C2 9.34315 3.34315 8 5 8H14.5917C16.0963 8 17.5013 8.75196 18.3359 10.0038L21.6641 14.9962C22.4987 16.248 23.9037 17 25.4083 17H59C60.6569 17 62 18.3431 62 20V53C62 54.6569 60.6569 56 59 56H5C3.34315 56 2 54.6569 2 53V11Z"
        fill="#FFAA00"
      />
      <Show when={kind === 'downloads'}>
        <path
          d="M34.4615 26.0801C34.4615 24.9313 33.5833 24 32.5 24C31.4167 24 30.5385 24.9313 30.5385 26.0801V40.4725L27.3486 37.0898C26.5825 36.2775 25.3405 36.2775 24.5745 37.0898C23.8085 37.9021 23.8085 39.2192 24.5745 40.0315L30.1883 45.9846C31.465 47.3385 33.535 47.3385 34.8117 45.9846L40.4255 40.0315C41.1915 39.2192 41.1915 37.9021 40.4255 37.0898C39.6594 36.2775 38.4175 36.2775 37.6514 37.0898L34.4615 40.4725V26.0801Z"
          fill="#F38F1B"
        />
      </Show>
      <Show when={kind === 'gallery'}>
        <path
          d="M41.7326 29.4286C43.2271 29.4286 44.4386 28.2133 44.4386 26.7143C44.4386 25.2152 43.2271 24 41.7326 24C40.2381 24 39.0266 25.2152 39.0266 26.7143C39.0266 28.2133 40.2381 29.4286 41.7326 29.4286Z"
          fill="#F38F1B"
        />
        <path
          d="M36.1379 43H14.8556C13.7085 43 13.0818 41.658 13.8162 40.774L24.0416 28.4658C24.7989 27.5543 26.1946 27.5543 26.9519 28.4658L36.1782 39.5714L40.6502 33.5905C41.1914 32.8667 42.2738 32.8667 42.815 33.5905L48.2269 40.8286C48.8959 41.7232 48.2595 43 47.1446 43H36.3207C36.2899 43 36.2595 42.999 36.2295 42.9971C36.1993 42.999 36.1688 43 36.1379 43Z"
          fill="#F38F1B"
        />
      </Show>
      <Show when={kind === 'media'}>
        <path
          d="M40.7307 32.7079C42.4231 33.7805 42.4231 36.2195 40.7307 37.2921L29.2585 44.5628C27.4191 45.7285 25 44.4265 25 42.2707L25 27.7293C25 25.5735 27.4191 24.2715 29.2585 25.4372L40.7307 32.7079Z"
          fill="#F38F1B"
        />
      </Show>
      <Show when={kind === 'backup'}>
        <path
          d="M28.1465 34.8534C28.4615 34.5385 28.2384 33.9999 27.7929 33.9999H24.6515L24.653 33.9864C24.8489 33.0273 25.2322 32.1164 25.781 31.3058C26.5977 30.1025 27.7432 29.1595 29.081 28.5892C29.534 28.3972 30.0065 28.2502 30.488 28.1527C31.4868 27.9502 32.5162 27.9502 33.515 28.1527C34.4582 28.346 35.3504 28.7188 36.145 29.2462C36.8347 29.7039 37.7776 29.7205 38.3638 29.136C38.9505 28.5509 38.9566 27.5907 38.2936 27.0937C37.6145 26.5845 36.875 26.158 36.0905 25.8246C35.455 25.5556 34.7942 25.3506 34.118 25.2126C32.7228 24.9291 31.2847 24.9291 29.8895 25.2126C29.2128 25.3511 28.5515 25.5566 27.9155 25.8261C26.0413 26.6213 24.4369 27.9413 23.2955 29.6273C22.5273 30.7641 21.9901 32.0408 21.7145 33.3849C21.6725 33.5874 21.65 33.7944 21.62 33.9999H18.2071C17.7616 33.9999 17.5385 34.5385 17.8535 34.8534L21.5858 38.5858C22.3668 39.3669 23.6332 39.3669 24.4142 38.5858L28.1465 34.8534ZM35.8535 36.1464C35.5385 36.4614 35.7616 37 36.2071 37H39.3485L39.347 37.012C38.9551 38.9347 37.8218 40.6257 36.1925 41.7191C35.3822 42.2684 34.4712 42.6518 33.512 42.8472C32.5137 43.0497 31.4848 43.0497 30.4865 42.8472C29.5275 42.6513 28.6165 42.268 27.806 41.7191C27.1467 41.2732 26.2401 41.26 25.6773 41.8228L25.6363 41.8638C25.0502 42.45 25.0449 43.4104 25.7084 43.9073C26.3878 44.4162 27.1277 44.8423 27.9125 45.1752C28.5485 45.4452 29.213 45.6508 29.885 45.7873C31.2797 46.0709 32.7173 46.0709 34.112 45.7873C36.8008 45.2292 39.1659 43.6443 40.7045 41.3696C41.4719 40.2337 42.0086 38.9579 42.284 37.615C42.3245 37.4125 42.3485 37.2055 42.3785 37H45.7929C46.2384 37 46.4615 36.4614 46.1465 36.1464L42.4142 32.4141C41.6332 31.633 40.3668 31.633 39.5858 32.4141L35.8535 36.1464Z"
          fill="#F38F1B"
        />
      </Show>
      <Show when={kind === 'documents'}>
        <path
          d="M17.4286 25.5C16.0873 25.5 15 26.5989 15 27.9545C15 29.3102 16.0873 30.4091 17.4286 30.4091H27.1429C28.4841 30.4091 29.5714 29.3102 29.5714 27.9545C29.5714 26.5989 28.4841 25.5 27.1429 25.5H17.4286Z"
          fill="#F38F1B"
        />
        <path
          d="M17.4286 38.5909C16.0873 38.5909 15 39.6898 15 41.0455C15 42.4011 16.0873 43.5 17.4286 43.5H46.5714C47.9127 43.5 49 42.4011 49 41.0455C49 39.6898 47.9127 38.5909 46.5714 38.5909H17.4286Z"
          fill="#F38F1B"
        />
      </Show>
    </svg>
  );
}

const BADGE_TONES: Record<FileTypeBadge['tone'], { bg: string; fold: string; text: string }> = {
  blue: { bg: '#007AE5', fold: '#D4E9FC', text: '#FFFFFF' },
  indigo: { bg: '#4F46E5', fold: '#E0E2FE', text: '#FFFFFF' },
  purple: { bg: '#7C3AED', fold: '#EDE4FE', text: '#FFFFFF' },
  orange: { bg: '#EA580C', fold: '#FDE4D4', text: '#FFFFFF' },
  amber: { bg: '#D97706', fold: '#FDECC8', text: '#FFFFFF' },
  green: { bg: '#16A34A', fold: '#D6F5E0', text: '#FFFFFF' },
  teal: { bg: '#0D9488', fold: '#CCF3EE', text: '#FFFFFF' },
  red: { bg: '#E5484D', fold: '#FCDADA', text: '#FFFFFF' },
  pink: { bg: '#DB2777', fold: '#FCE0EE', text: '#FFFFFF' },
  slate: { bg: '#64748B', fold: '#E2E8F0', text: '#FFFFFF' },
};

function ZimaFileIcon(props: {
  name: string;
  large?: boolean;
  fileTypes?: Map<string, FileTypeBadge>;
}) {
  const rawExt = () => (props.name.includes('.') ? props.name.split('.').pop()!.toLowerCase() : '');
  const badge = () => (rawExt() ? props.fileTypes?.get(rawExt()) : undefined);
  const tone = () => {
    const b = badge();
    return b ? (BADGE_TONES[b.tone] ?? BADGE_TONES.slate) : undefined;
  };
  const ext = () => (badge()?.label || rawExt() || 'FILE').slice(0, 4).toUpperCase();
  const color = () => {
    const t = tone();
    if (t) return t.bg;
    const r = rawExt();
    return /^(pdf)$/.test(r)
      ? '#E5484D'
      : /^(zip|tar|gz|tgz|7z|rar|bz2|xz)$/.test(r)
        ? '#E69116'
        : /^(jpe?g|png|webp|gif|avif|svg|bmp|heic|dng|cr2|arw)$/.test(r)
          ? '#16A34A'
          : /^(mp4|mkv|mov|webm|avi|m4v)$/.test(r)
            ? '#7C3AED'
            : /^(mp3|flac|wav|ogg|aac|m4a|opus)$/.test(r)
              ? '#EC4899'
              : /^(ts|tsx|js|jsx|go|rs|py|sh|json|yaml|yml|toml|html|css|nix)$/.test(r)
                ? '#007AE5'
                : /^(md|txt|doc|docx|epub|rtf)$/.test(r)
                  ? '#2563EB'
                  : /^(xls|xlsx|csv)$/.test(r)
                    ? '#15803D'
                    : '#64748B';
  };
  const fold = () => tone()?.fold ?? '#E6ECF2';
  const textColor = () => tone()?.text ?? '#FFFFFF';
  const dim = () => (props.large ? 64 : 24);
  return (
    <svg
      class="zima-file"
      width={dim()}
      height={dim()}
      viewBox="0 0 64 64"
      fill="none"
      aria-hidden="true"
    >
      <path
        d="M14 6C11.7909 6 10 7.79086 10 10V54C10 56.2091 11.7909 58 14 58H50C52.2091 58 54 56.2091 54 54V20L40 6H14Z"
        fill="#FFFFFF"
        stroke="#D8DFE6"
        stroke-width="2"
      />
      <path d="M40 6V16C40 18.2091 41.7909 20 44 20H54L40 6Z" fill={fold()} />
      <rect x="6" y="34" width="38" height="16" rx="4" fill={color()} />
      <text
        x="25"
        y="45.5"
        text-anchor="middle"
        fill={textColor()}
        font-size={ext().length >= 4 ? '9' : '10'}
        font-weight="700"
        font-family="system-ui, -apple-system, sans-serif"
      >
        {ext()}
      </text>
    </svg>
  );
}

export function EntryIcon(props: {
  entry: Entry;
  path: string[];
  thumbnails: boolean;
  large?: boolean;
  extraThumbExts?: Set<string>;
  fileTypes?: Map<string, FileTypeBadge>;
}) {
  const [loaded, setLoaded] = createSignal(false);
  const [failed, setFailed] = createSignal(false);
  const name = () => props.entry.name;
  const extLower = () => (name().includes('.') ? name().split('.').pop()!.toLowerCase() : '');
  const cover = () =>
    !props.entry.directory &&
    (/\.(jpe?g|webp|gif|avif|png|bmp|dng|cr[23]|nef|arw|orf|rw2|raf|pef|srw|mp4|mkv|mov|webm|avi|m4v|ts|m2ts|flv|3gp|pdf|epub)$/i.test(
      name(),
    ) ||
      !!props.extraThumbExts?.has(extLower()));
  const showThumb = () => props.thumbnails && cover() && !failed();
  return (
    <div
      class="entry-icon"
      classList={{ folder: props.entry.directory, thumb: showThumb() && loaded() }}
    >
      <Show when={!showThumb() || !loaded()}>
        {props.entry.directory ? (
          <ZimaFolderIcon name={name()} large={props.large} />
        ) : (
          <ZimaFileIcon name={name()} large={props.large} fileTypes={props.fileTypes} />
        )}
      </Show>
      <Show when={showThumb()}>
        <img
          loading="lazy"
          alt=""
          classList={{ ready: loaded() }}
          src={mediaURL('thumbnail', [...props.path, name()])}
          onLoad={() => setLoaded(true)}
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
  extraThumbExts?: Set<string>;
  fileTypes?: Map<string, FileTypeBadge>;
  leading?: JSX.Element;
  trailing?: JSX.Element;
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
  cancel?: () => void;
  drag: (e: DragEvent, item: Entry) => void;
  drop: (e: DragEvent, dest: string[]) => void;
}) {
  const [columns, setColumns] = createSignal<Column[]>([]);
  const [dragOver, setDragOver] = createSignal('');
  const selected = (entry: Entry) => props.selected.some((s) => s.name === entry.name);
  const download = (entry: Entry) =>
    !entry.directory && (props.local ? entry.rights?.includes('download') : true);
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
          month: '2-digit',
          day: '2-digit',
        })
      : '';
  const fileExt = (e: Entry) =>
    e.directory ? '/' : e.name.includes('.') ? e.name.split('.').pop()!.toLowerCase() : 'file';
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
            extraThumbExts={props.extraThumbExts}
            fileTypes={props.fileTypes}
          />
          <span>{e.name}</span>
        </button>
        <small class="file-type">{fileExt(e)}</small>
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
          <small>{e.directory ? (isGrid() ? formatDate(e.modified) : '/') : size(e.size)}</small>
        </div>
        <small class="file-date">{formatDate(e.modified) || '/'}</small>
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
      <div class="browser-nav" classList={{ selecting: props.selected.length > 0 }}>
        <Show
          when={props.selected.length > 0}
          fallback={
            <>
              {props.leading}
              <button
                class="square"
                title="上一级"
                disabled={!props.path.length || props.busy}
                onClick={() => props.go(props.path.slice(0, -1))}
              >
                <ArrowLeft />
              </button>
              <div class="dir-summary">
                <nav class="breadcrumbs top-breadcrumbs" aria-label="当前路径">
                  <For each={[props.rootLabel, ...props.path]}>
                    {(part, i) => (
                      <>
                        <Show when={i()}>
                          <span class="crumb-sep">/</span>
                        </Show>
                        <button
                          title={part}
                          disabled={props.busy}
                          onClick={() => props.go(props.path.slice(0, i()))}
                        >
                          {part}
                        </button>
                      </>
                    )}
                  </For>
                </nav>
                <span class="dir-count">{props.rows.length} 项</span>
              </div>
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
              <label class="search quick-filter" classList={{ active: props.query.length > 0 }}>
                <Search />
                <input
                  type="search"
                  placeholder="筛选文件"
                  aria-label="筛选文件"
                  autocomplete="off"
                  data-1p-ignore="true"
                  data-lpignore="true"
                  data-bwignore="true"
                  value={props.query}
                  onInput={(e) => props.filter(e.currentTarget.value)}
                />
                <Show when={props.query}>
                  <button
                    type="button"
                    class="filter-clear"
                    aria-label="清除筛选"
                    onClick={(e) => {
                      e.preventDefault();
                      props.filter('');
                    }}
                  >
                    <X />
                  </button>
                </Show>
              </label>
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
              {props.trailing}
            </>
          }
        >
          <div class="selection">
            <button title="清除选择" onClick={props.clear}>
              <X />
            </button>
            <button class="select-all-btn" onClick={props.selectAll}>
              {props.rows.length > 0 && props.rows.length === props.selected.length
                ? '取消全选'
                : '全选'}
            </button>
            <strong>已选 {props.selected.length} 项</strong>
            {props.actions}
          </div>
        </Show>
      </div>
      <Show when={!props.selected.length}>{props.toolbar}</Show>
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
          <Show when={props.prefs.view !== 'grid'}>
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
              <span class="head-type">类型</span>
              <Sort type="size" label="大小" />
              <Sort type="modified" label="修改日期" />
              <span>{props.rows.length} 项</span>
            </div>
          </Show>
          <div class="file-body">
            <Show
              when={!props.busy || props.rows.length > 0}
              fallback={
                <div class="empty browser-loading" role="status" aria-live="polite">
                  <RefreshCw class="spin" />
                  <strong>正在加载 {props.path.at(-1) || props.rootLabel}…</strong>
                  <Show when={props.cancel}>
                    <button type="button" class="secondary" onClick={props.cancel}>
                      取消
                    </button>
                  </Show>
                </div>
              }
            >
              <For
                each={props.rows}
                fallback={
                  <div class="empty">
                    <FolderOpen />
                    <strong>{props.query ? '没有匹配的文件' : '文件夹为空'}</strong>
                    <Show when={!props.query && props.local}>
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
            </Show>
          </div>
        </div>
      </div>
      <Show when={props.prefs.view === 'grid'}>
        <footer class="path-footer">
          <div class="footer-sorts">
            <Sort type="name" label="名称" />
            <Sort type="size" label="大小" />
            <Sort type="modified" label="日期" />
          </div>
        </footer>
      </Show>
    </div>
  );
}
