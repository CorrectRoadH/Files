import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import {
  CircleAlert,
  Clock,
  Columns3,
  CornerDownLeft,
  FilePlus2,
  FileText,
  Folder,
  FolderPlus,
  HardDrive,
  Info,
  Keyboard,
  Layers,
  LayoutGrid,
  List,
  ListChecks,
  Lock,
  Monitor,
  Moon,
  PanelLeft,
  PanelRight,
  Plug,
  RefreshCw,
  Search,
  Settings2,
  Sun,
  Tag,
  Trash2,
  Upload,
  User,
  X,
} from 'lucide-solid';
import {
  json,
  message,
  size,
  streamNDJSON,
  type Connection,
  type FileTypeBadge,
  type PluginSearchHit,
  type Provider,
  type SearchHit,
  type SearchStatus,
  type SearchStreamEvent,
} from './api';
import { EntryIcon } from './Browser';
import type { PaletteCommand } from './Contributions';
import { Kbd } from './hotkeys';

const HISTORY_KEY = 'files_search_history';
const MAX_HISTORY = 8;

const QUICK_FILTERS = [
  { token: 'ext:pdf', title: '按扩展名筛选（如 ext:pdf,docx）' },
  { token: 'type:dir', title: '仅匹配文件夹（type:dir / type:file）' },
  { token: 'size:>10m', title: '按文件大小筛选（如 size:>10m、size:<1m）' },
  { token: '*.md', title: '使用通配符匹配文件名' },
] as const;

export type VaultScopeRef = { provider: Provider; location: Connection };

type SearchScope =
  | { kind: 'local'; sub: 'all' | 'current' }
  | { kind: 'vault'; provider: Provider; location: Connection; sub: 'all' | 'current' };

type StreamProgress = {
  indexing: boolean;
  indexed: number;
  scanned: number;
};

type StreamMeta = {
  total: number;
  truncated: boolean;
  truncateReason?: string;
  indexing: boolean;
  indexed: number;
  scanned: number;
  elapsedMs: number;
};

type NavItem =
  | { kind: 'history'; term: string }
  | { kind: 'command'; cmd: PaletteCommand }
  | { kind: 'plugin'; hit: PluginSearchHit }
  | { kind: 'file'; hit: SearchHit };

function formatCount(n: number): string {
  if (n >= 10000) {
    return (n / 10000).toLocaleString('zh-CN', { maximumFractionDigits: 1 }) + ' 万';
  }
  return n.toLocaleString('zh-CN');
}

function formatElapsed(ms: number): string {
  if (ms < 1000) return `${ms} ms`;
  return `${(ms / 1000).toFixed(1)} s`;
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function extractHighlightTokens(rawQuery: string): string[] {
  const seen = new Set<string>();
  const tokens: string[] = [];
  for (const part of rawQuery.trim().split(/\s+/)) {
    if (!part) continue;
    if (/^(?:ext|type|size):/i.test(part)) continue;
    const cleaned = part.replace(/^["']|["']$/g, '');
    if (!cleaned) continue;
    for (const seg of cleaned.split('/')) {
      const trimmed = seg.trim();
      if (!trimmed || /[*?[]/.test(trimmed)) continue;
      const lower = trimmed.toLowerCase();
      if (seen.has(lower)) continue;
      seen.add(lower);
      tokens.push(trimmed);
      if (tokens.length >= 20) break;
    }
    if (tokens.length >= 20) break;
  }
  return tokens.sort((a, b) => b.length - a.length);
}

function splitHighlightParts(
  text: string,
  tokens: string[],
): { text: string; hit: boolean }[] {
  if (!text || !tokens.length) return [{ text, hit: false }];
  const pattern = tokens.map(escapeRegExp).join('|');
  if (!pattern) return [{ text, hit: false }];
  const re = new RegExp(pattern, 'gi');
  const out: { text: string; hit: boolean }[] = [];
  let last = 0;
  let m: RegExpExecArray | null;
  while ((m = re.exec(text)) !== null) {
    if (m[0].length === 0) {
      re.lastIndex++;
      continue;
    }
    if (m.index > last) {
      out.push({ text: text.slice(last, m.index), hit: false });
    }
    out.push({ text: m[0], hit: true });
    last = m.index + m[0].length;
  }
  if (last < text.length) {
    out.push({ text: text.slice(last), hit: false });
  }
  return out.length ? out : [{ text, hit: false }];
}

function Highlight(props: { text: string; tokens: string[] }) {
  const parts = createMemo(() => splitHighlightParts(props.text, props.tokens));
  return (
    <For each={parts()}>
      {(part) => (part.hit ? <mark class="search-hl">{part.text}</mark> : part.text)}
    </For>
  );
}

function matchesAnyToken(text: string, tokens: string[]): boolean {
  if (!tokens.length) return true;
  const lower = text.toLowerCase();
  return tokens.some((t) => lower.includes(t.toLowerCase()));
}

function scoreCommand(cmd: PaletteCommand, q: string): number {
  const hay = [cmd.label, cmd.pluginName, cmd.subtitle || '', cmd.group || '', ...(cmd.keywords || [])]
    .join(' ')
    .toLowerCase();
  if (hay.includes(q)) return 2;
  const tokens = q.split(/\s+/).filter(Boolean);
  if (tokens.length > 1 && tokens.every((t) => hay.includes(t))) return 1;
  const compactQuery = q.replace(/\s+/g, '');
  if (!compactQuery) return 0;
  const compact = (cmd.label + ' ' + cmd.pluginName + ' ' + (cmd.keywords || []).join('')).toLowerCase();
  let pos = 0;
  for (const ch of compactQuery) {
    const idx = compact.indexOf(ch, pos);
    if (idx === -1) return 0;
    pos = idx + 1;
  }
  return 1;
}

function CommandIcon(props: { cmd: PaletteCommand }) {
  if (!props.cmd.builtin) return <Plug class="search-plugin-icon" />;
  switch (props.cmd.icon) {
    case 'new-file':
      return <FilePlus2 class="search-builtin-icon" />;
    case 'mkdir':
      return <FolderPlus class="search-builtin-icon" />;
    case 'upload':
      return <Upload class="search-builtin-icon" />;
    case 'refresh':
      return <RefreshCw class="search-builtin-icon" />;
    case 'list':
      return <List class="search-builtin-icon" />;
    case 'grid':
      return <LayoutGrid class="search-builtin-icon" />;
    case 'columns':
      return <Columns3 class="search-builtin-icon" />;
    case 'group':
      return <Layers class="search-builtin-icon" />;
    case 'sidebar':
      return <PanelLeft class="search-builtin-icon" />;
    case 'inspector':
      return <PanelRight class="search-builtin-icon" />;
    case 'dark':
      return <Moon class="search-builtin-icon" />;
    case 'light':
      return <Sun class="search-builtin-icon" />;
    case 'system':
      return <Monitor class="search-builtin-icon" />;
    case 'local':
      return <HardDrive class="search-builtin-icon" />;
    case 'jobs':
      return <ListChecks class="search-builtin-icon" />;
    case 'trash':
      return <Trash2 class="search-builtin-icon" />;
    case 'plugins':
      return <Plug class="search-builtin-icon" />;
    case 'settings':
      return <Settings2 class="search-builtin-icon" />;
    case 'account':
      return <User class="search-builtin-icon" />;
    case 'hotkeys':
      return <Keyboard class="search-builtin-icon" />;
    default:
      return <CornerDownLeft class="search-builtin-icon" />;
  }
}

function PluginHitIcon(props: { icon?: string; directory?: boolean }) {
  if (props.directory || props.icon === 'folder') return <Folder class="search-plugin-icon" />;
  if (props.icon === 'tag') return <Tag class="search-plugin-icon" />;
  if (props.icon === 'clock') return <Clock class="search-plugin-icon" />;
  if (props.icon === 'file') return <FileText class="search-plugin-icon" />;
  return <Plug class="search-plugin-icon" />;
}

function readHistory(): string[] {
  try {
    const raw = localStorage.getItem(HISTORY_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed
      .filter((item): item is string => typeof item === 'string' && item.trim().length > 0)
      .slice(0, MAX_HISTORY);
  } catch {
    return [];
  }
}

function writeHistory(items: string[]) {
  try {
    localStorage.setItem(HISTORY_KEY, JSON.stringify(items.slice(0, MAX_HISTORY)));
  } catch {
    /* Storage may be restricted */
  }
}

export default function SearchDialog(props: {
  currentPath: string[];
  fileTypes?: Map<string, FileTypeBadge>;
  commands?: PaletteCommand[];
  hasPluginSearch?: boolean;
  isAdmin?: boolean;
  activeVault?: VaultScopeRef;
  mountedVaults?: VaultScopeRef[];
  onClose: () => void;
  onOpen: (path: string[], directory: boolean) => void;
  onOpenVault?: (
    provider: Provider,
    location: Connection,
    path: string[],
    directory: boolean,
  ) => void;
  onPluginHit?: (hit: PluginSearchHit) => void;
}) {
  let input!: HTMLInputElement;
  let listEl: HTMLDivElement | undefined;

  const initialScope: SearchScope = props.activeVault
    ? {
        kind: 'vault',
        provider: props.activeVault.provider,
        location: props.activeVault.location,
        sub: 'all',
      }
    : { kind: 'local', sub: 'all' };

  const [query, setQuery] = createSignal('');
  const [scope, setScope] = createSignal<SearchScope>(initialScope);
  const [content, setContent] = createSignal(false);
  const [hits, setHits] = createSignal<SearchHit[]>();
  const [pluginHits, setPluginHits] = createSignal<PluginSearchHit[]>([]);
  const [fileBusy, setFileBusy] = createSignal(false);
  const [pluginBusy, setPluginBusy] = createSignal(false);
  const [cancelled, setCancelled] = createSignal(false);
  const [error, setError] = createSignal('');
  const [history, setHistory] = createSignal<string[]>(readHistory());
  const [activeIndex, setActiveIndex] = createSignal(0);
  const [lastKey, setLastKey] = createSignal('');
  const [streamProgress, setStreamProgress] = createSignal<StreamProgress>();
  const [streamMeta, setStreamMeta] = createSignal<StreamMeta>();
  const [indexStatus, setIndexStatus] = createSignal<SearchStatus>();
  const [reindexing, setReindexing] = createSignal(false);

  const busy = () => fileBusy() || pluginBusy();

  let controller: AbortController | undefined;
  let debounceTimer: number | undefined;
  let composing = false;
  let runningKey = '';

  const statusController = new AbortController();
  let statusFetched = false;
  let statusPollTimer: number | undefined;
  let statusPollCount = 0;

  const currentDirName = () => props.currentPath.at(-1) || '';
  const hasSubfolder = () => props.currentPath.length > 0;
  const localHasSubfolder = () => !props.activeVault && hasSubfolder();
  const activeVaultHasSubfolder = () => !!props.activeVault && hasSubfolder();

  const otherMountedVaults = createMemo<VaultScopeRef[]>(() => {
    const list = props.mountedVaults || [];
    const active = props.activeVault;
    if (!active) return list;
    return list.filter((v) => v.location.id !== active.location.id);
  });

  const canSwitchToCurrent = () => {
    const sc = scope();
    if (sc.sub !== 'all' || !hasSubfolder()) return false;
    if (sc.kind === 'local') return !props.activeVault;
    return !!props.activeVault && sc.location.id === props.activeVault.location.id;
  };

  const targetPath = () => {
    const sc = scope();
    if (sc.sub !== 'current' || !hasSubfolder()) return [];
    if (sc.kind === 'local') return !props.activeVault ? props.currentPath : [];
    return props.activeVault && sc.location.id === props.activeVault.location.id
      ? props.currentPath
      : [];
  };

  const scopeKey = () => {
    const sc = scope();
    return sc.kind === 'vault'
      ? `vault:${sc.provider.id}:${sc.location.id}:${sc.sub}`
      : `local:${sc.sub}`;
  };

  const searchKey = () =>
    JSON.stringify([query().trim(), scopeKey(), targetPath(), content()]);

  const showHistory = () => !query().trim() && history().length > 0;

  const highlightTokens = createMemo(() => extractHighlightTokens(query()));
  const shouldHighlightPath = createMemo(() => {
    const q = query().trim();
    return q.includes('/') || highlightTokens().length > 1;
  });

  const matchingCommands = createMemo<PaletteCommand[]>(() => {
    const cmds = props.commands || [];
    const q = query().trim().toLowerCase();
    if (!q) return cmds.slice(0, 8);
    return cmds
      .map((cmd, order) => ({ cmd, order, score: scoreCommand(cmd, q) }))
      .filter((x) => x.score > 0)
      .sort((a, b) => b.score - a.score || a.order - b.order)
      .slice(0, 12)
      .map((x) => x.cmd);
  });

  const navItems = createMemo<NavItem[]>(() => {
    const q = query().trim();
    const out: NavItem[] = [];
    if (!q) {
      for (const term of history()) out.push({ kind: 'history', term });
      for (const cmd of matchingCommands()) out.push({ kind: 'command', cmd });
      return out;
    }
    for (const cmd of matchingCommands()) out.push({ kind: 'command', cmd });
    for (const hit of pluginHits()) out.push({ kind: 'plugin', hit });
    for (const hit of hits() || []) out.push({ kind: 'file', hit });
    return out;
  });

  const hasVisibleResults = () =>
    matchingCommands().length > 0 || pluginHits().length > 0 || (hits() && hits()!.length > 0);

  const loadingMessage = () => {
    const prog = streamProgress();
    const st = indexStatus();
    const sc = scope();
    const indexing = prog?.indexing ?? (sc.kind === 'local' && !!st?.indexing);
    const indexedCount = prog?.indexed || (sc.kind === 'local' ? st?.indexed || 0 : 0);
    const scannedCount = prog?.scanned || 0;
    if (content()) {
      return scannedCount > 0
        ? `正在搜索文件内容（已扫描 ${formatCount(scannedCount)} 个文档）…`
        : '正在搜索文件内容…';
    }
    if (indexing) {
      const n = indexedCount || scannedCount;
      return n > 0
        ? `正在建立本地索引（已扫描 ${formatCount(n)} 项）…`
        : '正在建立本地索引…';
    }
    if (sc.kind === 'vault') {
      return scannedCount > 0
        ? `正在搜索加密卷（已扫描 ${formatCount(scannedCount)} 项）…`
        : `正在搜索加密卷“${sc.location.label}”…`;
    }
    if (scannedCount > 0) {
      return `正在搜索（已扫描 ${formatCount(scannedCount)} 项）…`;
    }
    return '正在搜索…';
  };

  const statusText = createMemo(() => {
    const rows = hits();
    if (rows !== undefined) {
      const meta = streamMeta();
      const pCount = pluginHits().length;
      let label: string;
      if (meta?.truncated && meta.total > rows.length) {
        label = `显示前 ${rows.length.toLocaleString('zh-CN')} 项（共 ${meta.total.toLocaleString('zh-CN')} 项）`;
      } else if (meta?.truncated) {
        label = `仅显示前 ${rows.length.toLocaleString('zh-CN')} 项`;
      } else {
        label = `找到 ${(rows.length + pCount).toLocaleString('zh-CN')} 项`;
      }
      if (meta?.truncated && pCount > 0) {
        label += ` · ${pCount} 项插件`;
      }
      if (meta && typeof meta.elapsedMs === 'number') {
        label += ` · ${formatElapsed(meta.elapsedMs)}`;
      }
      return label;
    }
    if (!query().trim() && scope().kind === 'local') {
      const st = indexStatus();
      if (!st) return '';
      if (st.indexing) {
        return st.indexed > 0 ? `正在索引 ${formatCount(st.indexed)} 项…` : '正在建立索引…';
      }
      if (st.ready && st.indexed > 0) {
        return `已索引 ${formatCount(st.indexed)} 项`;
      }
    }
    return '';
  });

  const noticeInfo = createMemo<{ text: string; warning: boolean; suggestCurrent: boolean } | null>(
    () => {
      const meta = streamMeta();
      const prog = streamProgress();
      const st = indexStatus();
      const sc = scope();
      const fullLoadingShowing = !!query().trim() && busy() && !hasVisibleResults();

      if (meta?.truncated) {
        return {
          text: meta.truncateReason || '结果过多已截断，可补充关键词或缩小目录范围',
          warning: true,
          suggestCurrent: canSwitchToCurrent(),
        };
      }
      const isIndexing =
        sc.kind === 'local' && !!(meta?.indexing || prog?.indexing || st?.indexing);
      if (isIndexing && !fullLoadingShowing) {
        const n = prog?.indexed || meta?.indexed || st?.indexed || 0;
        return {
          text:
            n > 0
              ? `后台正在建立索引（已扫描 ${formatCount(n)} 项），结果将随索引完成自动补全`
              : '后台正在建立本地索引，结果将随索引完成自动补全',
          warning: false,
          suggestCurrent: canSwitchToCurrent(),
        };
      }
      if (!query().trim() && sc.kind === 'local' && st?.truncated) {
        return {
          text: `本地索引已达上限（${formatCount(st.indexed)} 项），超出部分将在搜索时实时补查`,
          warning: false,
          suggestCurrent: false,
        };
      }
      return null;
    },
  );

  function cancelPending(userInitiated = false) {
    clearTimeout(debounceTimer);
    controller?.abort();
    controller = undefined;
    runningKey = '';
    setFileBusy(false);
    setPluginBusy(false);
    if (userInitiated) setCancelled(true);
  }

  async function fetchIndexStatus(pollIfIndexing = true) {
    statusPollTimer = undefined;
    try {
      const prevIndexing = indexStatus()?.indexing || streamMeta()?.indexing;
      const st = await json<SearchStatus>('library/search-status', {}, statusController.signal);
      if (statusController.signal.aborted) return;
      setIndexStatus(st);
      if (st.indexing && pollIfIndexing && statusPollCount < 60) {
        statusPollCount++;
        statusPollTimer = window.setTimeout(() => void fetchIndexStatus(true), 1200);
      } else {
        statusPollCount = 0;
        if (
          prevIndexing &&
          !st.indexing &&
          scope().kind === 'local' &&
          !content() &&
          query().trim() &&
          !busy() &&
          !composing
        ) {
          void executeSearch(false);
        }
      }
    } catch {
      /* Ignore status fetch errors quietly */
    }
  }

  function ensureIndexStatus() {
    if (statusFetched) return;
    statusFetched = true;
    void fetchIndexStatus(true);
  }

  async function triggerReindex() {
    if (reindexing() || indexStatus()?.indexing) return;
    setReindexing(true);
    setError('');
    clearTimeout(statusPollTimer);
    statusPollTimer = undefined;
    try {
      const st = await json<SearchStatus>('library/search-reindex', {}, statusController.signal);
      if (statusController.signal.aborted) return;
      statusFetched = true;
      setIndexStatus(st);
      if (st.indexing) {
        statusPollCount = 0;
        statusPollTimer = window.setTimeout(() => void fetchIndexStatus(true), 1000);
      } else if (scope().kind === 'local' && !content() && query().trim() && !busy()) {
        void executeSearch(false);
      }
    } catch (e) {
      if (!statusController.signal.aborted) setError(message(e));
    } finally {
      if (!statusController.signal.aborted) setReindexing(false);
    }
  }

  onMount(() => {
    input.focus();
    if (scope().kind === 'local') {
      ensureIndexStatus();
    }
  });

  onCleanup(() => {
    cancelPending(false);
    clearTimeout(statusPollTimer);
    statusController.abort();
  });

  function recordHistory(term: string) {
    const clean = term.trim();
    if (!clean) return;
    const next = [clean, ...history().filter((item) => item !== clean)].slice(0, MAX_HISTORY);
    setHistory(next);
    writeHistory(next);
  }

  function clearHistory() {
    setHistory([]);
    writeHistory([]);
    input.focus();
  }

  function resetResults() {
    setHits(undefined);
    setPluginHits([]);
    setStreamMeta(undefined);
    setStreamProgress(undefined);
    setError('');
    setLastKey('');
    setCancelled(false);
    setActiveIndex(0);
  }

  async function executeSearch(saveTerm = false) {
    const q = query().trim();
    clearTimeout(debounceTimer);
    if (!q) {
      cancelPending(false);
      resetResults();
      return;
    }
    if (saveTerm) recordHistory(q);

    controller?.abort();
    controller = new AbortController();
    const { signal } = controller;
    const key = searchKey();
    runningKey = key;
    const sc = scope();
    const isLocal = sc.kind === 'local';

    setError('');
    setCancelled(false);
    setHits(undefined);
    setStreamMeta(undefined);
    setStreamProgress(undefined);
    setActiveIndex(0);
    setFileBusy(true);

    // 1. Launch plugin search independently (local scope only); updates pluginHits immediately.
    if (isLocal && props.hasPluginSearch) {
      setPluginBusy(true);
      void json<PluginSearchHit[]>(
        'plugins/search',
        { query: q, directory: props.currentPath },
        signal,
      )
        .then((rows) => {
          if (signal.aborted) return;
          setPluginHits(Array.isArray(rows) ? rows : []);
        })
        .catch(() => {
          if (!signal.aborted) setPluginHits([]);
        })
        .finally(() => {
          if (!signal.aborted) setPluginBusy(false);
        });
    } else {
      setPluginHits([]);
      setPluginBusy(false);
    }

    // 2. Launch NDJSON streaming file search independently.
    const reqBody: {
      path: string[];
      query: string;
      content: boolean;
      provider?: string;
      location?: string;
    } = {
      path: targetPath(),
      query: q,
      content: content(),
    };
    if (sc.kind === 'vault') {
      reqBody.provider = sc.provider.id;
      reqBody.location = sc.location.id;
    }

    let gotError = false;
    try {
      await streamNDJSON<SearchStreamEvent>(
        'library/search-stream',
        reqBody,
        (ev) => {
          if (signal.aborted) return;
          switch (ev.type) {
            case 'status':
              setStreamProgress({
                indexing: ev.indexing,
                indexed: ev.indexed,
                scanned: ev.scanned,
              });
              if (isLocal) {
                setIndexStatus((prev) =>
                  prev
                    ? { ...prev, indexing: ev.indexing, indexed: ev.indexed }
                    : {
                        ready: !ev.indexing && ev.indexed > 0,
                        indexing: ev.indexing,
                        indexed: ev.indexed,
                        truncated: false,
                        updatedAt: 0,
                      },
                );
              }
              break;
            case 'hits': {
              const incoming = Array.isArray(ev.hits) ? ev.hits : [];
              if (ev.replace) {
                setHits(incoming);
              } else if (incoming.length > 0) {
                setHits((prev) => (prev ? [...prev, ...incoming] : [...incoming]));
              }
              setLastKey(key);
              break;
            }
            case 'done':
              setHits((prev) => prev ?? []);
              setStreamMeta({
                total: ev.total,
                truncated: ev.truncated,
                truncateReason: ev.truncateReason,
                indexing: ev.indexing,
                indexed: ev.indexed,
                scanned: ev.scanned,
                elapsedMs: ev.elapsedMs,
              });
              setStreamProgress({
                indexing: ev.indexing,
                indexed: ev.indexed,
                scanned: ev.scanned,
              });
              if (isLocal) {
                setIndexStatus((prev) => ({
                  ready: !ev.indexing,
                  indexing: ev.indexing,
                  indexed: ev.indexed,
                  truncated: prev?.truncated ?? false,
                  updatedAt: prev?.updatedAt ?? Date.now(),
                  lastError: prev?.lastError,
                }));
                if (ev.indexing && statusPollTimer === undefined) {
                  statusPollCount = 0;
                  statusPollTimer = window.setTimeout(() => void fetchIndexStatus(true), 1200);
                }
              }
              setLastKey(key);
              break;
            case 'error':
              gotError = true;
              setError(ev.error || '搜索失败');
              break;
          }
        },
        signal,
      );
      if (!signal.aborted && !gotError) {
        setHits((prev) => prev ?? []);
        setLastKey(key);
      }
    } catch (e) {
      if (!signal.aborted) setError(message(e));
    } finally {
      if (!signal.aborted) {
        if (runningKey === key) runningKey = '';
        setFileBusy(false);
      }
    }
  }

  function scheduleSearch() {
    clearTimeout(debounceTimer);
    setCancelled(false);
    const q = query().trim();
    if (!q) {
      cancelPending(false);
      resetResults();
      return;
    }
    if (content()) return;
    debounceTimer = window.setTimeout(() => {
      void executeSearch(false);
    }, 250);
  }

  function onCompositionStart() {
    composing = true;
    clearTimeout(debounceTimer);
  }

  function onCompositionEnd(e: CompositionEvent & { currentTarget: HTMLInputElement }) {
    composing = false;
    setQuery(e.currentTarget.value);
    setActiveIndex(0);
    scheduleSearch();
  }

  function onInput(e: InputEvent & { currentTarget: HTMLInputElement }) {
    setQuery(e.currentTarget.value);
    setActiveIndex(0);
    if (composing || e.isComposing) {
      clearTimeout(debounceTimer);
      return;
    }
    scheduleSearch();
  }

  function clearQuery() {
    setQuery('');
    cancelPending(false);
    resetResults();
    input.focus();
  }

  function sameScope(a: SearchScope, b: SearchScope): boolean {
    if (a.kind !== b.kind || a.sub !== b.sub) return false;
    if (a.kind === 'vault' && b.kind === 'vault') {
      return a.provider.id === b.provider.id && a.location.id === b.location.id;
    }
    return true;
  }

  function switchScope(next: SearchScope) {
    if (sameScope(scope(), next)) return;
    cancelPending(false);
    setScope(next);
    resetResults();
    if (next.kind === 'local') {
      ensureIndexStatus();
    }
    if (query().trim() && !content()) {
      void executeSearch(false);
    }
  }

  function switchToCurrentFolder() {
    const sc = scope();
    if (sc.kind === 'local') {
      switchScope({ kind: 'local', sub: 'current' });
    } else {
      switchScope({
        kind: 'vault',
        provider: sc.provider,
        location: sc.location,
        sub: 'current',
      });
    }
  }

  function toggleContent() {
    const next = !content();
    cancelPending(false);
    setContent(next);
    setLastKey('');
    setCancelled(false);
    setStreamMeta(undefined);
    setStreamProgress(undefined);
    if (!next && query().trim()) {
      void executeSearch(false);
    }
  }

  function appendFilterToken(token: string) {
    const cur = query().trim();
    const parts = cur ? cur.split(/\s+/) : [];
    const next = parts.includes(token) ? `${cur} ` : cur ? `${cur} ${token}` : token;
    setQuery(next);
    setCancelled(false);
    setActiveIndex(0);
    input.focus();
    const len = next.length;
    requestAnimationFrame(() => input.setSelectionRange(len, len));
    if (!content()) {
      void executeSearch(false);
    } else {
      setLastKey('');
    }
  }

  function pickHistory(term: string) {
    setQuery(term);
    setActiveIndex(0);
    input.focus();
    void executeSearch(true);
  }

  function openHit(hit: SearchHit) {
    recordHistory(query());
    const sc = scope();
    if (sc.kind === 'vault') {
      props.onOpenVault?.(sc.provider, sc.location, hit.path, hit.directory);
    } else {
      props.onOpen(hit.path, hit.directory);
    }
  }

  function runCommand(cmd: PaletteCommand) {
    props.onClose();
    cmd.run();
  }

  function openPluginHit(hit: PluginSearchHit) {
    recordHistory(query());
    props.onClose();
    props.onPluginHit?.(hit);
  }

  createEffect(() => {
    const count = navItems().length;
    if (count > 0 && activeIndex() >= count) {
      setActiveIndex(count - 1);
    } else if (count === 0 && activeIndex() !== 0) {
      setActiveIndex(0);
    }
  });

  createEffect(() => {
    const idx = activeIndex();
    const row = listEl?.querySelector<HTMLElement>(`[data-idx="${idx}"]`);
    row?.scrollIntoView({ block: 'nearest' });
  });

  function onKeyDown(e: KeyboardEvent) {
    if (composing || e.isComposing) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      props.onClose();
      return;
    }
    if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
      e.preventDefault();
      e.stopPropagation();
      props.onClose();
      return;
    }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      const count = navItems().length;
      if (!count) return;
      e.preventDefault();
      const delta = e.key === 'ArrowDown' ? 1 : -1;
      setActiveIndex((cur) => (cur + delta + count) % count);
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      const q = query().trim();
      const items = navItems();
      if (!q) {
        const item = items[activeIndex()];
        if (item?.kind === 'history') pickHistory(item.term);
        else if (item?.kind === 'command') runCommand(item.cmd);
        return;
      }
      const key = searchKey();
      const needsSearch = lastKey() !== key || hits() === undefined;
      if (needsSearch) {
        const current = items[activeIndex()];
        if (!content() && current?.kind === 'command') {
          runCommand(current.cmd);
          return;
        }
        if (!content() && current?.kind === 'plugin') {
          openPluginHit(current.hit);
          return;
        }
        if (busy() && runningKey === key) return;
        void executeSearch(true);
        return;
      }
      if (items.length > 0) {
        const item = items[Math.min(activeIndex(), items.length - 1)];
        if (item.kind === 'command') runCommand(item.cmd);
        else if (item.kind === 'plugin') openPluginHit(item.hit);
        else if (item.kind === 'file') openHit(item.hit);
      }
    }
  }

  return (
    <div
      class="overlay search-overlay"
      onMouseDown={(e) => {
        if (e.target === e.currentTarget) props.onClose();
      }}
    >
      <section
        class="search-dialog"
        role="dialog"
        aria-modal="true"
        aria-label="搜索"
        onKeyDown={onKeyDown}
      >
        <div class="search-dialog-input">
          <Search class="search-dialog-icon" />
          <input
            ref={input}
            type="text"
            autocomplete="off"
            data-1p-ignore="true"
            data-lpignore="true"
            data-bwignore="true"
            spellcheck={false}
            aria-label="搜索词"
            placeholder={
              props.commands?.length || props.hasPluginSearch
                ? '搜索文件名、插件内容或执行命令…'
                : '搜索文件名或通配符，如 *.pdf'
            }
            value={query()}
            onCompositionStart={onCompositionStart}
            onCompositionEnd={onCompositionEnd}
            onInput={onInput}
          />
          <Show when={busy()}>
            <RefreshCw class="spin search-dialog-spin" />
          </Show>
          <Show when={query()}>
            <button
              type="button"
              class="search-clear"
              title="清空搜索"
              aria-label="清空搜索"
              onClick={clearQuery}
            >
              <X />
            </button>
          </Show>
          <Show
            when={busy()}
            fallback={
              <Show when={content()}>
                <button
                  type="button"
                  class="primary search-submit"
                  disabled={!query().trim()}
                  onClick={() => void executeSearch(true)}
                >
                  搜索
                </button>
              </Show>
            }
          >
            <button
              type="button"
              class="secondary search-submit"
              onClick={() => cancelPending(true)}
            >
              取消
            </button>
          </Show>
          <span class="search-input-sep" aria-hidden="true" />
          <button
            type="button"
            class="search-close"
            title="关闭 (Esc)"
            aria-label="关闭"
            onClick={props.onClose}
          >
            <X />
          </button>
        </div>

        <div class="search-dialog-bar">
          <div class="search-pills">
            <Show
              when={props.activeVault}
              fallback={
                <>
                  <button
                    type="button"
                    class="search-pill"
                    classList={{ active: scope().kind === 'local' && scope().sub === 'all' }}
                    onClick={() => switchScope({ kind: 'local', sub: 'all' })}
                  >
                    全部位置
                  </button>
                  <Show when={localHasSubfolder()}>
                    <span class="search-divider" aria-hidden="true" />
                    <button
                      type="button"
                      class="search-pill"
                      classList={{ active: scope().kind === 'local' && scope().sub === 'current' }}
                      title={'在当前文件夹中搜索：/' + props.currentPath.join('/')}
                      onClick={() => switchScope({ kind: 'local', sub: 'current' })}
                    >
                      <Folder />
                      <span>当前文件夹 (&apos;{currentDirName()}&apos;)</span>
                    </button>
                  </Show>
                  <Show when={otherMountedVaults().length > 0}>
                    <span class="search-divider" aria-hidden="true" />
                    <For each={otherMountedVaults()}>
                      {(v) => (
                        <button
                          type="button"
                          class="search-pill is-vault"
                          classList={{
                            active:
                              scope().kind === 'vault' &&
                              (scope() as Extract<SearchScope, { kind: 'vault' }>).location.id ===
                                v.location.id,
                          }}
                          title={`在已挂载加密卷“${v.location.label}”中搜索`}
                          onClick={() =>
                            switchScope({
                              kind: 'vault',
                              provider: v.provider,
                              location: v.location,
                              sub: 'all',
                            })
                          }
                        >
                          <Lock />
                          <span>{v.location.label}</span>
                        </button>
                      )}
                    </For>
                  </Show>
                </>
              }
            >
              {(vault) => (
                <>
                  <button
                    type="button"
                    class="search-pill is-vault"
                    classList={{
                      active:
                        scope().kind === 'vault' &&
                        (scope() as Extract<SearchScope, { kind: 'vault' }>).location.id ===
                          vault().location.id &&
                        scope().sub === 'all',
                    }}
                    title={`在加密卷“${vault().location.label}”全部位置搜索`}
                    onClick={() =>
                      switchScope({
                        kind: 'vault',
                        provider: vault().provider,
                        location: vault().location,
                        sub: 'all',
                      })
                    }
                  >
                    <Lock />
                    <span>{vault().location.label}</span>
                  </button>
                  <Show when={activeVaultHasSubfolder()}>
                    <span class="search-divider" aria-hidden="true" />
                    <button
                      type="button"
                      class="search-pill"
                      classList={{
                        active:
                          scope().kind === 'vault' &&
                          (scope() as Extract<SearchScope, { kind: 'vault' }>).location.id ===
                            vault().location.id &&
                          scope().sub === 'current',
                      }}
                      title={`在加密卷当前文件夹中搜索：/${props.currentPath.join('/')}`}
                      onClick={() =>
                        switchScope({
                          kind: 'vault',
                          provider: vault().provider,
                          location: vault().location,
                          sub: 'current',
                        })
                      }
                    >
                      <Folder />
                      <span>当前文件夹 (&apos;{currentDirName()}&apos;)</span>
                    </button>
                  </Show>
                  <span class="search-divider" aria-hidden="true" />
                  <button
                    type="button"
                    class="search-pill"
                    classList={{ active: scope().kind === 'local' }}
                    onClick={() => switchScope({ kind: 'local', sub: 'all' })}
                  >
                    <HardDrive />
                    <span>本地文件</span>
                  </button>
                  <For each={otherMountedVaults()}>
                    {(v) => (
                      <button
                        type="button"
                        class="search-pill is-vault"
                        classList={{
                          active:
                            scope().kind === 'vault' &&
                            (scope() as Extract<SearchScope, { kind: 'vault' }>).location.id ===
                              v.location.id,
                        }}
                        title={`在已挂载加密卷“${v.location.label}”中搜索`}
                        onClick={() =>
                          switchScope({
                            kind: 'vault',
                            provider: v.provider,
                            location: v.location,
                            sub: 'all',
                          })
                        }
                      >
                        <Lock />
                        <span>{v.location.label}</span>
                      </button>
                    )}
                  </For>
                </>
              )}
            </Show>

            <span class="search-divider" aria-hidden="true" />
            <button
              type="button"
              class="search-pill content-toggle"
              classList={{ active: content() }}
              aria-pressed={content()}
              onClick={toggleContent}
            >
              <FileText />
              <span>同时搜索文件内容</span>
            </button>
          </div>

          <div class="search-bar-status">
            <Show when={statusText()}>
              <span class="search-count" role="status">
                {statusText()}
              </span>
            </Show>
            <Show when={props.isAdmin && scope().kind === 'local'}>
              <button
                type="button"
                class="search-reindex-btn"
                title={reindexing() || indexStatus()?.indexing ? '正在重建搜索索引…' : '重建搜索索引'}
                aria-label="重建搜索索引"
                disabled={reindexing() || !!indexStatus()?.indexing}
                onClick={() => void triggerReindex()}
              >
                <RefreshCw classList={{ spin: reindexing() || !!indexStatus()?.indexing }} />
              </button>
            </Show>
          </div>
        </div>

        <Show when={content()}>
          <div class="search-hint">
            正文按字面匹配，按 Enter 或点击搜索执行。单文件上限 4 MiB（办公文档/PDF 32 MiB），总读取预算 256 MiB。
          </div>
        </Show>

        <Show when={noticeInfo()}>
          {(info) => (
            <div class="search-notice" classList={{ 'is-warning': info().warning }} role="status">
              <div class="search-notice-main">
                <Show when={info().warning} fallback={<Info />}>
                  <CircleAlert />
                </Show>
                <span>{info().text}</span>
              </div>
              <Show when={info().suggestCurrent}>
                <button
                  type="button"
                  class="search-notice-action"
                  onClick={switchToCurrentFolder}
                >
                  仅搜当前文件夹
                </button>
              </Show>
            </div>
          )}
        </Show>

        <Show when={query().trim() && busy() && hasVisibleResults()}>
          <div class="search-stream-bar" role="status" aria-live="polite">
            <RefreshCw class="spin" />
            <span>{loadingMessage()}</span>
            <button
              type="button"
              class="search-stream-cancel"
              onClick={() => cancelPending(true)}
            >
              取消
            </button>
          </div>
        </Show>

        <Show when={error()}>
          <div class="search-error" role="alert">
            {error()}
          </div>
        </Show>

        <div class="search-dialog-body" ref={listEl}>
          <Show when={!query().trim()}>
            <div class="search-filter-chips" aria-label="快捷筛选语法">
              <span class="search-filter-label">筛选语法</span>
              <For each={QUICK_FILTERS}>
                {(chip) => (
                  <button
                    type="button"
                    class="search-filter-chip"
                    title={chip.title}
                    onClick={() => appendFilterToken(chip.token)}
                  >
                    {chip.token}
                  </button>
                )}
              </For>
            </div>
          </Show>

          <Show when={showHistory()}>
            <div class="search-history">
              <div class="search-history-head">
                <span>最近搜索</span>
                <button
                  type="button"
                  title="清空搜索历史"
                  aria-label="清空搜索历史"
                  onClick={clearHistory}
                >
                  <Trash2 />
                </button>
              </div>
              <div class="search-history-list">
                <For each={history()}>
                  {(term, i) => (
                    <button
                      type="button"
                      class="search-history-item"
                      classList={{ active: activeIndex() === i() }}
                      data-idx={i()}
                      onMouseEnter={() => setActiveIndex(i())}
                      onClick={() => pickHistory(term)}
                    >
                      <Clock />
                      <span>{term}</span>
                      <CornerDownLeft class="search-enter-icon" />
                    </button>
                  )}
                </For>
              </div>
            </div>
          </Show>

          <Show when={!query().trim() && matchingCommands().length > 0}>
            <div class="search-results search-cmd-group" role="listbox" aria-label="快捷命令">
              <div class="search-section-label">快捷命令</div>
              <For each={matchingCommands()}>
                {(cmd, i) => {
                  const idx = () => history().length + i();
                  return (
                    <button
                      type="button"
                      role="option"
                      aria-selected={activeIndex() === idx()}
                      class="search-cmd-item"
                      classList={{ active: activeIndex() === idx() }}
                      data-idx={idx()}
                      onMouseEnter={() => setActiveIndex(idx())}
                      onClick={() => runCommand(cmd)}
                    >
                      <CommandIcon cmd={cmd} />
                      <div class="search-cmd-main">
                        <strong>{cmd.label}</strong>
                        <Show when={cmd.subtitle}>
                          <small>{cmd.subtitle}</small>
                        </Show>
                      </div>
                      <Show when={cmd.hotkey}>
                        <Kbd hotkey={cmd.hotkey} class="search-cmd-kbd" />
                      </Show>
                      <span
                        class="search-plugin-badge"
                        classList={{ 'is-builtin': !!cmd.builtin }}
                      >
                        {cmd.group || cmd.pluginName}
                      </span>
                      <CornerDownLeft class="search-enter-icon" />
                    </button>
                  );
                }}
              </For>
            </div>
          </Show>

          <Show when={!showHistory() && !query().trim() && matchingCommands().length === 0}>
            <div class="search-empty">
              <Search />
              <strong>快速定位文件和文件夹</strong>
              <p>输入关键词、路径片段或筛选条件（如 ext:pdf、size:&gt;10m），即时匹配结果。</p>
            </div>
          </Show>

          <Show when={query().trim() && busy() && !hasVisibleResults()}>
            <div class="search-loading" role="status" aria-live="polite">
              <RefreshCw class="spin search-loading-spin" />
              <span class="search-loading-text">{loadingMessage()}</span>
              <button
                type="button"
                class="secondary search-loading-cancel"
                onClick={() => cancelPending(true)}
              >
                取消
              </button>
            </div>
          </Show>

          <Show
            when={
              query().trim() &&
              !busy() &&
              cancelled() &&
              !error() &&
              !hasVisibleResults()
            }
          >
            <div class="search-empty">
              <Search />
              <strong>已取消搜索</strong>
              <button
                type="button"
                class="secondary"
                onClick={() => void executeSearch(false)}
              >
                重新搜索
              </button>
            </div>
          </Show>

          <Show
            when={
              query().trim() &&
              !busy() &&
              !cancelled() &&
              hits() &&
              hits()!.length === 0 &&
              matchingCommands().length === 0 &&
              pluginHits().length === 0
            }
          >
            <div class="search-empty">
              <Search />
              <strong>
                {(() => {
                  const sc = scope();
                  if (sc.kind === 'local' && sc.sub === 'current') {
                    return `在“${currentDirName()}”中未找到“${query().trim()}”`;
                  }
                  if (sc.kind === 'vault' && sc.sub === 'current') {
                    return `在“${sc.location.label} / ${currentDirName()}”中未找到“${query().trim()}”`;
                  }
                  if (sc.kind === 'vault') {
                    return `在加密卷“${sc.location.label}”中未找到“${query().trim()}”`;
                  }
                  return `未找到与“${query().trim()}”匹配的项目`;
                })()}
              </strong>
              <Show when={scope().kind === 'local' && scope().sub === 'current'}>
                <button
                  type="button"
                  class="secondary"
                  onClick={() => switchScope({ kind: 'local', sub: 'all' })}
                >
                  在全部位置搜索
                </button>
              </Show>
              <Show when={scope().kind === 'vault' && scope().sub === 'current'}>
                <button
                  type="button"
                  class="secondary"
                  onClick={() => {
                    const sc = scope();
                    if (sc.kind === 'vault') {
                      switchScope({
                        kind: 'vault',
                        provider: sc.provider,
                        location: sc.location,
                        sub: 'all',
                      });
                    }
                  }}
                >
                  在整个加密卷搜索
                </button>
              </Show>
              <Show when={scope().kind === 'vault' && scope().sub === 'all'}>
                <button
                  type="button"
                  class="secondary"
                  onClick={() => switchScope({ kind: 'local', sub: 'all' })}
                >
                  在本地文件中搜索
                </button>
              </Show>
            </div>
          </Show>

          <Show
            when={
              query().trim() &&
              content() &&
              hits() === undefined &&
              !busy() &&
              !cancelled() &&
              !error() &&
              matchingCommands().length === 0 &&
              pluginHits().length === 0
            }
          >
            <div class="search-empty">
              <FileText />
              <strong>按 Enter 开始正文检索</strong>
              <p>为避免频繁扫描磁盘，正文搜索不会在输入时自动触发。</p>
            </div>
          </Show>

          <Show when={query().trim() && hasVisibleResults()}>
            <div class="search-results" role="listbox" aria-label="搜索结果">
              <Show when={matchingCommands().length > 0}>
                <div class="search-section-label">快捷命令</div>
                <For each={matchingCommands()}>
                  {(cmd, i) => (
                    <button
                      type="button"
                      role="option"
                      aria-selected={activeIndex() === i()}
                      class="search-cmd-item"
                      classList={{ active: activeIndex() === i() }}
                      data-idx={i()}
                      onMouseEnter={() => setActiveIndex(i())}
                      onClick={() => runCommand(cmd)}
                    >
                      <CommandIcon cmd={cmd} />
                      <div class="search-cmd-main">
                        <strong>{cmd.label}</strong>
                        <Show when={cmd.subtitle}>
                          <small>{cmd.subtitle}</small>
                        </Show>
                      </div>
                      <Show when={cmd.hotkey}>
                        <Kbd hotkey={cmd.hotkey} class="search-cmd-kbd" />
                      </Show>
                      <span
                        class="search-plugin-badge"
                        classList={{ 'is-builtin': !!cmd.builtin }}
                      >
                        {cmd.group || cmd.pluginName}
                      </span>
                      <CornerDownLeft class="search-enter-icon" />
                    </button>
                  )}
                </For>
              </Show>

              <Show when={pluginHits().length > 0}>
                <div class="search-section-label">插件搜索结果</div>
                <For each={pluginHits()}>
                  {(hit, i) => {
                    const idx = () => matchingCommands().length + i();
                    return (
                      <button
                        type="button"
                        role="option"
                        aria-selected={activeIndex() === idx()}
                        class="search-hit"
                        classList={{ active: activeIndex() === idx() }}
                        data-idx={idx()}
                        onMouseEnter={() => setActiveIndex(idx())}
                        onClick={() => openPluginHit(hit)}
                      >
                        <PluginHitIcon icon={hit.icon} directory={hit.directory} />
                        <div class="search-hit-main">
                          <div class="search-hit-top">
                            <strong>
                              <Highlight text={hit.title} tokens={highlightTokens()} />
                            </strong>
                            <span class="search-plugin-badge">{hit.pluginName}</span>
                          </div>
                          <Show when={hit.subtitle || hit.path?.length}>
                            <small class="search-hit-path">
                              {hit.subtitle || '/' + hit.path!.join('/')}
                            </small>
                          </Show>
                          <Show when={hit.snippet}>
                            <span class="search-hit-snippet">
                              <Highlight text={hit.snippet!} tokens={highlightTokens()} />
                            </span>
                          </Show>
                        </div>
                      </button>
                    );
                  }}
                </For>
              </Show>

              <Show when={hits() && hits()!.length > 0}>
                <Show when={matchingCommands().length > 0 || pluginHits().length > 0}>
                  <div class="search-section-label">
                    {scope().kind === 'vault'
                      ? `加密卷文件 · ${(scope() as Extract<SearchScope, { kind: 'vault' }>).location.label}`
                      : '文件'}
                  </div>
                </Show>
                <For each={hits()}>
                  {(hit, i) => {
                    const idx = () => matchingCommands().length + pluginHits().length + i();
                    const hitPath = () => (Array.isArray(hit.path) ? hit.path : []);
                    const dirPath = () => '/' + hitPath().slice(0, -1).join('/');
                    const hlPath = () =>
                      shouldHighlightPath() || !matchesAnyToken(hit.name, highlightTokens());
                    return (
                      <button
                        type="button"
                        role="option"
                        aria-selected={activeIndex() === idx()}
                        class="search-hit"
                        classList={{ active: activeIndex() === idx() }}
                        data-idx={idx()}
                        onMouseEnter={() => setActiveIndex(idx())}
                        onClick={() => openHit(hit)}
                      >
                        <EntryIcon
                          entry={hit}
                          path={hitPath().slice(0, -1)}
                          thumbnails={false}
                          fileTypes={props.fileTypes}
                        />
                        <div class="search-hit-main">
                          <div class="search-hit-top">
                            <strong>
                              <Highlight text={hit.name} tokens={highlightTokens()} />
                            </strong>
                            <small>{hit.directory ? '文件夹' : size(hit.size)}</small>
                          </div>
                          <small class="search-hit-path">
                            <Show when={hlPath()} fallback={dirPath()}>
                              <Highlight text={dirPath()} tokens={highlightTokens()} />
                            </Show>
                          </small>
                          <Show when={hit.snippet}>
                            <span class="search-hit-snippet">
                              <Highlight text={hit.snippet!} tokens={highlightTokens()} />
                            </span>
                          </Show>
                        </div>
                      </button>
                    );
                  }}
                </For>
              </Show>
            </div>
          </Show>
        </div>

        <footer class="search-dialog-footer">
          <span>
            <kbd>↑</kbd> <kbd>↓</kbd> 选择
          </span>
          <span>
            <kbd>Enter</kbd> 打开
          </span>
          <span>
            <kbd>Esc</kbd> 关闭
          </span>
        </footer>
      </section>
    </div>
  );
}
