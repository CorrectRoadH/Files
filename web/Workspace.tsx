import {
  batch,
  createEffect,
  createMemo,
  createSignal,
  Match,
  onCleanup,
  onMount,
  Show,
  Switch,
} from 'solid-js';
import {
  ArrowDownToLine,
  CircleAlert,
  CircleCheck,
  ClipboardPaste,
  FilePlus2,
  FolderPlus,
  Lock,
  Menu,
  PanelLeftOpen,
  Plus,
  Puzzle,
  Settings2,
  Shield,
  Trash2,
  Upload,
  X,
} from 'lucide-solid';
import {
  json,
  mediaURL,
  message,
  request,
  saveAs,
  size,
  type Connection,
  type Entry,
  type FileTypeBadge,
  type Job,
  type Provider,
  type Right,
  type Session,
} from './api';
import { Modal } from './ui';
import Catalog, { type Source, type Tab } from './Catalog';
import McpSettings from './McpSettings';
import PluginSettings, { type Remote } from './PluginSettings';
import { contributions, type ActionLocation, type PaletteCommand } from './Contributions';
import { Browser, entryKind, type EntryKind, type GroupBy } from './Browser';
import Inspector from './Inspector';
import {
  defaults,
  Destination,
  NameInput,
  PreferencesPanel,
  type CopyTarget,
  type Preferences,
} from './Panels';
import Tasks from './Tasks';
import Sidebar, { type Page } from './Sidebar';
import SearchDialog from './SearchDialog';
import HotkeysModal from './HotkeysModal';
import { VaultCreateModal, VaultMountModal } from './VaultModals';
import {
  collectPluginHotkeys,
  createAppHotkey,
  createHotkey,
  createHotkeyScope,
  formatKey,
  getEffectiveAppBinding,
  platform,
} from './hotkeys';
import { getHotkeyManager, type HotkeyRegistrationHandle } from '@tanstack/hotkeys';
import { ContextMenu, MenuActions, type MenuContext, type MenuState } from './ContextMenu';
import { applyTheme, cycleTheme, getStoredTheme, type ThemeMode } from './theme';
import Accounts from './identity/Accounts';
import Viewer, { supportsMedia } from './media/Viewer';
import Editor, { canEditAsText, isMarkdown, isText, type EditorViewMode } from './documents/Editor';
import { ArchivePanel, InfoPanel } from './library/Library';
import TrashPanel from './trash/TrashPanel';
import Uploader, { droppedFiles, type Upload as UploadFile } from './uploads/Uploader';

type Dialog =
  | 'upload'
  | 'search'
  | 'hotkeys'
  | 'new'
  | 'mkdir'
  | 'rename'
  | 'move'
  | 'import'
  | 'trash'
  | 'info'
  | 'editor'
  | 'history'
  | 'archive'
  | 'media'
  | 'preview'
  | 'vault-mount'
  | 'vault-create'
  | 'vault-delete'
  | 'vault-editor';
type Focus = {
  kind: Dialog;
  items: Entry[];
  directory?: string[];
  uploads?: UploadFile[];
  destination?: string[];
  vaultLocation?: Connection;
  initialError?: string;
  initialEditorMode?: EditorViewMode;
};
type Clipboard = {
  directory: string[];
  items: Entry[];
  move: boolean;
  source?: { providerId: string; locationId: string; revision?: string; label: string };
};
type Preview = { text?: string; url?: string };

const same = (a: string[], b: string[]) => a.length === b.length && a.every((s, i) => b[i] === s);
const translated: Record<Page, string> = {
  local: '本地文件',
  remote: '远程文件',
  plugins: '插件',
  settings: '插件设置',
  page: '插件页面',
  trash: '回收站',
  account: '账号与安全',
  preferences: '偏好设置',
  mcp: 'MCP 服务',
  jobs: '后台任务',
};
const scoped = (path: string[]) => path.map(encodeURIComponent).join('/');
const can = (entry: Entry, right: Right) => !!entry.rights?.includes(right);
const nameCollator = new Intl.Collator('zh-CN', { numeric: true, sensitivity: 'base' });

export default function Workspace(props: {
  session: Session;
  update: (s: Session) => void;
  logout: () => void;
}) {
  const [view, setView] = createSignal<Page>('local');
  const [path, setPath] = createSignal<string[]>([]);
  const [entries, setEntries] = createSignal<Entry[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [prefs, setPrefs] = createSignal<Preferences>({ ...defaults, theme: getStoredTheme() });
  const [filter, setFilter] = createSignal('');
  const [kindFilter, setKindFilter] = createSignal<EntryKind | null>(null);
  const readFlag = (key: string, fallback: string) => {
    try {
      return localStorage.getItem(key) || fallback;
    } catch {
      return fallback;
    }
  };
  const writeFlag = (key: string, value: string) => {
    try {
      localStorage.setItem(key, value);
    } catch {
      /* ignore */
    }
  };
  const [sideCollapsed, setSideCollapsed] = createSignal(
    readFlag('files_side_collapsed_v1', '0') === '1',
  );
  const [inspectorOpen, setInspectorOpen] = createSignal(
    readFlag('files_inspector_open_v1', '0') === '1',
  );
  const [groupBy, setGroupBy] = createSignal<GroupBy>(
    readFlag('files_group_by_v1', 'none') === 'kind' ? 'kind' : 'none',
  );
  function toggleSideCollapse() {
    setSideCollapsed((v) => {
      const next = !v;
      writeFlag('files_side_collapsed_v1', next ? '1' : '0');
      return next;
    });
  }
  function toggleInspector() {
    setInspectorOpen((v) => {
      const next = !v;
      writeFlag('files_inspector_open_v1', next ? '1' : '0');
      return next;
    });
  }
  function updateGroupBy(next: GroupBy) {
    setGroupBy(next);
    writeFlag('files_group_by_v1', next);
  }
  const [selected, setSelected] = createSignal<Entry[]>([]);
  const [menu, setMenu] = createSignal<MenuState>();
  const [focus, setFocus] = createSignal<Focus>();
  const [clipboard, setClipboard] = createSignal<Clipboard>();
  const [preview, setPreview] = createSignal<Preview>();
  const [remote, setRemote] = createSignal<Remote>();
  const [plugin, setPlugin] = createSignal('');
  const [initial, setInitial] = createSignal('');
  const [pageInput, setPageInput] = createSignal('');
  const [sidebar, setSidebar] = createSignal(false);
  const [add, setAdd] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [jobs, setJobs] = createSignal<Job[]>([]);
  const [uploadBusy, setUploadBusy] = createSignal(false);
  const [pluginSources, setPluginSources] = createSignal<Source[]>([]);
  const [catalogTab, setCatalogTab] = createSignal<Tab>('插件市场');
  let lastCatalogCheck = 0;
  const pluginUpdates = () => props.session.apps.filter((app) =>
    pluginSources().some((source) => source.packages.some((pkg) =>
      pkg.source === app.source && pkg.id === app.id && pkg.update,
    )),
  ).length;

  const local = () => view() === 'local';
  const files = () => local() || view() === 'remote';
  const rootLabel = () => remote()?.location.label || '本地文件';
  const activeApp = () => props.session.apps.find((a) => a.id === plugin() && a.enabled);
  const currentProvider = () => props.session.providers.find((p) => p.id === plugin() && p.enabled);
  const title = () =>
    view() === 'settings'
      ? (activeApp()?.name || '插件') + ' 设置'
      : view() === 'page'
        ? activeApp()?.page
        : files() && path().length
          ? path().at(-1)
          : view() === 'remote'
            ? rootLabel()
            : translated[view()];
  const isFavorite = (dir: string[]) => prefs().favorites.some((f) => same(f, dir));
  const vaultProvider = () =>
    props.session.providers.find((p) => p.id === 'veracrypt' && p.enabled && p.manifest?.provider);
  const vaultEnabled = () => !!vaultProvider();
  const mountedVaults = createMemo<{ provider: Provider; location: Connection }[]>(() => {
    const vc = vaultProvider();
    if (!vc?.locations?.length) return [];
    return vc.locations
      .filter((loc) => !!loc.mounted)
      .map((loc) => ({ provider: vc, location: loc }));
  });
  const activeVault = () => {
    if (view() !== 'remote') return undefined;
    const r = remote();
    if (!r || r.provider.id !== 'veracrypt') return undefined;
    return { provider: r.provider, location: r.location };
  };
  const isWritableRemote = () => {
    const r = remote();
    if (view() !== 'remote' || !r || !r.provider.writable) return false;
    if (r.provider.id === 'smb' && !r.location.profile?.share && path().length === 0) return false;
    return true;
  };
  const remoteTargets = createMemo<CopyTarget[]>(() => {
    const out: CopyTarget[] = [];
    for (const p of props.session.providers) {
      if (!p.enabled || !p.writable || !p.manifest?.provider || !p.locations?.length) continue;
      for (const loc of p.locations) {
        if (p.id === 'veracrypt' && !loc.mounted && !loc.savedSecret) continue;
        out.push({
          id: p.id + ':' + loc.id,
          label: loc.label,
          providerId: p.id,
          locationId: loc.id,
          revision: p.revision,
          needSubdir: p.id === 'smb' && !loc.profile?.share,
        });
      }
    }
    return out;
  });
  const writable = () =>
    (local() && props.session.rights.includes('write')) || isWritableRemote();
  const removable = () =>
    local() && props.session.rights.includes('delete') && !props.session.restricted;
  const pathOf = (e: Entry) => [...path(), e.name];
  const activeJobs = () => jobs().filter((j) => ['queued', 'running'].includes(j.status));
  const pluginThumbExts = createMemo(() => {
    const set = new Set<string>();
    for (const app of props.session.apps) {
      if (!app.enabled || app.damaged) continue;
      for (const ext of app.thumbnails || []) {
        const clean = ext.toLowerCase().replace(/^\./, '').trim();
        if (clean) set.add(clean);
      }
    }
    return set;
  });
  const pluginFileTypes = createMemo(() => {
    const map = new Map<string, FileTypeBadge>();
    for (const app of props.session.apps) {
      if (!app.enabled || app.damaged) continue;
      for (const badge of app.fileTypes || []) {
        for (const ext of badge.extensions || []) {
          const clean = ext.toLowerCase().replace(/^\./, '').trim();
          if (clean && !map.has(clean)) map.set(clean, badge);
        }
      }
    }
    return map;
  });
  const sortKey = createMemo(() => prefs().sort);
  const descending = createMemo(() => prefs().descending);
  const showHidden = createMemo(() => prefs().hidden);
  const visible = createMemo(() => {
    const q = filter().toLowerCase().trim();
    const kf = kindFilter();
    const hidden = showHidden();
    const sort = sortKey();
    const desc = descending();
    return entries()
      .filter(
        (e) =>
          (hidden || !e.name.startsWith('.')) &&
          (!kf || entryKind(e) === kf) &&
          (!q || e.name.toLowerCase().includes(q)),
      )
      .sort(
        (a, b) =>
          Number(b.directory) - Number(a.directory) ||
          (desc ? -1 : 1) *
            (sort === 'size'
              ? a.size - b.size
              : sort === 'modified'
                ? (a.modified || 0) - (b.modified || 0)
                : nameCollator.compare(a.name, b.name)),
      );
  });

  let pending: AbortController | undefined;
  const life = new AbortController();
  let noticeTimer: number | undefined;
  let jobTimer: number | undefined;
  let anchor = '';
  let dragging: Clipboard | undefined;
  let main!: HTMLElement;

  function notify(text: string) {
    clearTimeout(noticeTimer);
    setNotice(text);
    noticeTimer = window.setTimeout(() => setNotice(''), 4200);
  }
  function alert(e: unknown) {
    setError(message(e));
  }

  const ext = contributions(
    () => props.session,
    () => {
      notify('任务已加入后台任务');
      void loadJobs();
    },
    notify,
    (entry) => dialog('vault-mount', [entry]),
    () => reload(),
    (dir) => void list(dir, true),
    (appId) => navigate('page', appId),
  );

  let saving = Promise.resolve();
  function save(changes: Partial<Preferences>) {
    const next = { ...prefs(), ...changes };
    setPrefs(next);
    if ('theme' in changes && next.theme) {
      applyTheme(next.theme, true);
    }
    const hasServerChanges = Object.keys(changes).some((key) => key !== 'theme');
    if (!hasServerChanges) return;
    const { theme: _theme, ...serverPrefs } = next;
    saving = saving
      .then(() => json<Preferences>('workspace/save', serverPrefs, life.signal))
      .then(() => {})
      .catch((e) => {
        if (!life.signal.aborted) alert(e);
      });
  }
  function star(dir: string[]) {
    const previous = prefs().favorites;
    save({
      favorites: isFavorite(dir) ? previous.filter((p) => !same(p, dir)) : [...previous, dir],
    });
  }
  function cancel() {
    pending?.abort();
    setBusy(false);
  }
  async function run(fn: (signal: AbortSignal) => Promise<void>) {
    cancel();
    pending = new AbortController();
    const { signal } = pending;
    setBusy(true);
    setError('');
    try {
      await fn(signal);
    } catch (e) {
      if (!signal.aborted) alert(e);
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }
  function closeDialog(force = false) {
    if (
      !force &&
      focus()?.kind === 'upload' &&
      uploadBusy() &&
      !confirm('仍有未完成的上传，关闭窗口会取消这些上传。确定关闭吗？')
    )
      return;
    if (preview()?.url) URL.revokeObjectURL(preview()!.url!);
    setUploadBusy(false);
    setFocus();
    setPreview();
    setMenu();
    setAdd(false);
    if (location.hash.startsWith('#/open/'))
      history.replaceState(null, '', '#/browse/' + scoped(path()));
  }
  function dialog(kind: Dialog, items: Entry[] = [], directory?: string[]) {
    setMenu();
    setAdd(false);
    setSidebar(false);
    setFocus({ kind, items, directory });
  }
  function pick(entry: Entry, event?: MouseEvent) {
    if (event?.shiftKey && anchor) {
      const a = visible().findIndex((e) => e.name === anchor);
      const b = visible().indexOf(entry);
      if (a >= 0 && b >= 0) {
        setSelected(visible().slice(Math.min(a, b), Math.max(a, b) + 1));
        return;
      }
    }
    anchor = entry.name;
    setSelected((rows) =>
      rows.includes(entry) ? rows.filter((x) => x !== entry) : [...rows, entry],
    );
  }
  function selectAll() {
    setSelected(selected().length === visible().length ? [] : visible());
  }
  function clear() {
    setSelected([]);
    anchor = '';
  }
  function showMenu(m: MenuState) {
    setAdd(false);
    setMenu(m);
  }
  function clearView() {
    if (main) main.scrollTop = 0;
    cancel();
    ext.clear();
    closeDialog(true);
    clear();
    setFilter('');
    setKindFilter(null);
    setSidebar(false);
    setError('');
    setRemote();
    setEntries([]);
    setPath([]);
    setNotice('');
  }
  function syncHash(hash: string, push = false) {
    if (location.hash === hash) return;
    if (push) history.pushState(null, '', hash);
    else history.replaceState(null, '', hash);
  }
  function navigate(page: Page, id = '', locationID = '', push = true) {
    clearView();
    setView(page);
    setPlugin(id);
    setInitial(locationID);
    syncHash(
      page === 'local' ? '#/browse/' : '#/' + page + (id ? '/' + encodeURIComponent(id) : ''),
      push,
    );
    if (page === 'local') void list([], false, '', false);
    if (page === 'jobs') void loadJobs();
  }
  function configure(id: string, connection = '') {
    if (!props.session.providers.find((provider) => provider.id === id)?.manifest?.provider) {
      setCatalogTab('已安装');
    }
    navigate('settings', id, connection);
  }
  function connected(next: Remote, rows: Entry[]) {
    clearView();
    setRemote(next);
    setPlugin(next.provider.id);
    setView('remote');
    setEntries(rows);
    if (next.provider.configurable) {
      history.replaceState(null, '', '#/settings/' + encodeURIComponent(next.provider.id));
    }
  }
  function promptVaultMount(loc: Connection, err?: unknown) {
    setMenu();
    setFocus({
      kind: 'vault-mount',
      items: [],
      vaultLocation: loc,
      initialError: err ? message(err) : undefined,
    });
  }
  async function connect(provider: Provider, loc: Connection) {
    if (provider.id === 'veracrypt' && !loc.mounted && !loc.savedSecret) {
      promptVaultMount(loc);
      return;
    }
    clearView();
    setRemote({ provider, location: loc, secrets: {} });
    setPlugin(provider.id);
    setView('remote');
    setPath([]);
    setEntries([]);
    if (provider.configurable) {
      history.replaceState(null, '', '#/settings/' + encodeURIComponent(provider.id));
    }
    await run(async (signal) => {
      try {
        const rows = await json<Entry[]>(
          'providers/' + provider.id + '/list',
          { id: loc.id, revision: provider.revision },
          signal,
        );
        if (signal.aborted) return;
        setEntries(rows);
        if (provider.mountable && !loc.mounted) {
          const nextSession = await json<Session>('session', {}, signal);
          if (!signal.aborted) {
            props.update(nextSession);
            const freshProv = nextSession.providers.find((x) => x.id === provider.id);
            const freshLoc = freshProv?.locations?.find((x) => x.id === loc.id);
            if (freshProv && freshLoc) {
              setRemote({ provider: freshProv, location: freshLoc, secrets: {} });
            }
          }
        }
      } catch (e) {
        if (!signal.aborted) {
          if (provider.mountable) {
            const nextSession = await json<Session>('session', {}, signal).catch(() => null);
            if (nextSession && !signal.aborted) props.update(nextSession);
            selectLocal([]);
            notify('加密卷已锁定并卸载，请重新挂载');
          } else {
            configure(provider.id, loc.id);
            alert(e);
          }
        }
      }
    });
  }
  async function unmountVault(provider: Provider, loc: Connection) {
    await run(async (signal) => {
      await json(
        'providers/veracrypt/unmount',
        { id: loc.id, revision: provider.revision },
        signal,
      );
      const nextSession = await json<Session>('session', {}, signal);
      if (signal.aborted) return;
      props.update(nextSession);
      if (view() === 'remote' && remote()?.location.id === loc.id) {
        selectLocal([]);
      }
      notify('加密卷已锁定并卸载');
    });
  }
  async function forgetVault(provider: Provider, loc: Connection) {
    await run(async (signal) => {
      await json(
        'providers/veracrypt/forget',
        { id: loc.id, revision: provider.revision },
        signal,
      );
      const nextSession = await json<Session>('session', {}, signal);
      if (signal.aborted) return;
      props.update(nextSession);
      closeDialog(true);
      if (view() === 'remote' && remote()?.location.id === loc.id) {
        selectLocal([]);
      }
      notify('已锁定并从侧栏移除（原加密卷文件未删除）');
    });
  }
  function mountedVaultFor(entry: Entry): Connection | undefined {
    const vc = vaultProvider();
    if (!vc?.locations?.length) return undefined;
    const target = pathOf(entry).join('/');
    return vc.locations.find(
      (loc) =>
        loc.mounted &&
        (loc.profile?.path || '').replace(/^\/+/, '').replace(/\/+$/, '') === target,
    );
  }
  function editEntry(entry: Entry) {
    setMenu();
    const initialMode: EditorViewMode = isMarkdown(entry.name)
      ? typeof window !== 'undefined' && window.innerWidth >= 920
        ? 'split'
        : 'code'
      : 'code';
    if (!local()) {
      setFocus({ kind: 'vault-editor', items: [entry], initialEditorMode: initialMode });
      return;
    }
    if (!can(entry, 'download')) {
      dialog('info', [entry]);
      return;
    }
    history.replaceState(null, '', '#/open/' + scoped(pathOf(entry)));
    setFocus({ kind: 'editor', items: [entry], initialEditorMode: initialMode });
  }
  function remoteBody(next: string[], entry?: Entry) {
    const r = remote()!;
    return {
      id: r.location.id,
      revision: r.provider.revision,
      secrets: r.secrets,
      path: next,
      size: entry?.size,
    };
  }
  function applyRows(dir: string[], rows: Entry[], push = true) {
    const changed = !same(dir, path());
    if (changed && main) main.scrollTop = 0;
    setEntries(rows);
    setPath(dir);
    setFilter('');
    setKindFilter(null);
    clear();
    setMenu();
    setAdd(false);
    setSidebar(false);
    if (local()) syncHash('#/browse/' + scoped(dir), push && changed);
  }
  async function list(next: string[], forceLocal = false, openName = '', push = true) {
    if (forceLocal && !local()) {
      clearView();
      setView('local');
    }
    setMenu();
    await run(async (signal) => {
      const rows = await json<Entry[]>(
        local() ? 'providers/local/list' : 'providers/' + remote()!.provider.id + '/list',
        local() ? { path: next } : remoteBody(next),
        signal,
      );
      if (signal.aborted) return;
      batch(() => applyRows(next, rows, push));
      if (openName) {
        const entry = rows.find((e) => e.name === openName);
        if (entry) void openEntry(entry, true);
        else setError('文件不存在或已移动');
      }
    });
  }
  function reload() {
    if (files()) void list(path(), false, '', false);
  }
  function selectLocal(dir: string[]) {
    if (!local()) clearView();
    setView('local');
    void list(dir);
  }
  function showPath(parts: string[], directory: boolean) {
    closeDialog();
    if (directory) selectLocal(parts);
    else void list(parts.slice(0, -1), true, parts.at(-1));
  }
  function showVaultPath(
    provider: Provider,
    loc: Connection,
    parts: string[],
    directory: boolean,
  ) {
    const alreadyThere =
      view() === 'remote' &&
      remote()?.provider.id === provider.id &&
      remote()?.location.id === loc.id;
    if (alreadyThere) {
      closeDialog();
    } else {
      clearView();
      setRemote({ provider, location: loc, secrets: {} });
      setPlugin(provider.id);
      setView('remote');
    }
    void list(
      directory ? parts : parts.slice(0, -1),
      false,
      directory ? '' : parts.at(-1) || '',
    );
  }
  function download(entry: Entry, directory = path()) {
    if (local()) {
      const a = document.createElement('a');
      a.href = mediaURL('download', [...directory, entry.name]);
      a.download = entry.directory ? entry.name + '.zip' : entry.name;
      a.click();
      return;
    }
    const r = remote();
    if (!r) return;
    const a = document.createElement('a');
    a.href = mediaURL('download', pathOf(entry), {
      provider: r.provider.id,
      location: r.location.id,
    });
    a.download = entry.name;
    a.click();
  }
  function downloadMany(items: Entry[], directory = path()) {
    items.forEach((item) => download(item, directory));
  }
  function currentLocation(): ActionLocation {
    const r = remote();
    if (!local() && r) {
      return {
        provider: r.provider.id,
        locationId: r.location.id,
        locality: r.provider.id === 'veracrypt' ? 'virtual' : 'remote',
      };
    }
    return { provider: 'local', locationId: 'local', locality: 'local' };
  }
  function openEntryDefault(entry: Entry) {
    setMenu();
    if (entry.directory) {
      void list(pathOf(entry));
      return;
    }
    if (!local()) {
      if (supportsMedia(entry.name)) {
        dialog('media', [entry]);
        return;
      }
      if (isText(entry.name) && entry.size <= 4 * 1024 * 1024) {
        dialog('vault-editor', [entry]);
        return;
      }
      download(entry);
      return;
    }
    if (!can(entry, 'download')) {
      dialog('info', [entry]);
      return;
    }
    const url = '#/open/' + scoped(pathOf(entry));
    history.replaceState(null, '', url);
    const name = entry.name;
    if (/\.(hc|tc|vc)$/i.test(name) && vaultProvider()) dialog('vault-mount', [entry]);
    else if (supportsMedia(name)) dialog('media', [entry]);
    else if (/\.(zip|tar|tar\.gz|tgz|7z|rar)$/i.test(name)) dialog('archive', [entry]);
    else if (isText(name) && entry.size <= 4 * 1024 * 1024) dialog('editor', [entry]);
    else dialog('info', [entry]);
  }
  async function openEntry(entry: Entry, forceHere = false) {
    setMenu();
    if (entry.directory) {
      await list(pathOf(entry));
      return;
    }
    if (!local()) {
      if (!ext.previewersFor(entry).length) {
        openEntryDefault(entry);
        return;
      }
      await run(async (signal) => {
        if ((await ext.open(entry, path(), signal, currentLocation())) || signal.aborted) return;
        openEntryDefault(entry);
      });
      return;
    }
    if (!can(entry, 'download')) {
      dialog('info', [entry]);
      return;
    }
    const url = '#/open/' + scoped(pathOf(entry));
    if (prefs().newTab && !forceHere) {
      window.open(url, '_blank', 'noopener');
      return;
    }
    await run(async (signal) => {
      if ((await ext.open(entry, path(), signal, currentLocation())) || signal.aborted) return;
      openEntryDefault(entry);
    });
  }
  function zip(items: Entry[], directory = path()) {
    setMenu();
    void run(async (signal) => {
      const blob = await (
        await request('library/zip', { paths: items.map((entry) => [...directory, entry.name]) }, signal)
      ).blob();
      if (!signal.aborted) saveAs(blob, 'Files.zip');
    });
  }
  async function transfer(clip: Clipboard, dest: string[], target?: CopyTarget) {
    const { directory, items, move, source } = clip;
    // Same-remote move (e.g. SMB/VeraCrypt 移动到… or 剪切→粘贴)
    if (
      source &&
      target?.providerId === source.providerId &&
      target?.locationId === source.locationId
    ) {
      if (!move) {
        throw Error('同一远程位置内暂仅支持「移动/剪切」，复制到本地或其它位置请切换目标');
      }
      for (const item of items) {
        await json(
          'providers/' + source.providerId + '/move',
          {
            id: source.locationId,
            revision: source.revision,
            path: [...directory, item.name],
            destination: [...dest, item.name],
          },
          life.signal,
        );
      }
      if (clip === clipboard()) setClipboard();
      notify('已移动 ' + items.length + ' 项');
      reload();
      return;
    }
    // Remote → Local
    if (source && !target?.providerId) {
      if (move) {
        throw Error('跨位置暂仅支持复制，请先复制再删除原文件');
      }
      await json(
        'jobs/submit',
        {
          operation: 'remote-to-local',
          provider: source.providerId,
          locationId: source.locationId,
          revision: source.revision,
          paths: items.map((i) => [...directory, i.name]),
          destination: dest,
        },
        life.signal,
      );
      notify('已加入后台任务（复制到本地）');
      void loadJobs();
      return;
    }
    // Local → Remote
    if (!source && target?.providerId && target.locationId) {
      if (move) {
        throw Error('跨位置暂仅支持复制，请先复制再删除原文件');
      }
      await json(
        'jobs/submit',
        {
          operation: 'local-to-remote',
          provider: target.providerId,
          locationId: target.locationId,
          revision: target.revision,
          paths: items.map((i) => [...directory, i.name]),
          destination: dest,
        },
        life.signal,
      );
      notify('已加入后台任务（复制到 ' + target.label + '）');
      void loadJobs();
      return;
    }
    if (source && target?.providerId) {
      throw Error('暂不支持两个远程位置间直接传输，请先复制到本地');
    }
    // Local → Local
    const operation = move ? 'move' : 'import';
    await json(
      'jobs/submit',
      { operation, paths: items.map((i) => [...directory, i.name]), destination: dest },
      life.signal,
    );
    if (clip === clipboard() && move) setClipboard();
    notify('已加入后台任务');
    void loadJobs();
  }
  function currentRemoteTarget(): CopyTarget | undefined {
    const r = remote();
    if (local() || !r) return undefined;
    return {
      id: r.provider.id + ':' + r.location.id,
      label: r.location.label,
      providerId: r.provider.id,
      locationId: r.location.id,
      revision: r.provider.revision,
      needSubdir: r.provider.id === 'smb' && !r.location.profile?.share,
    };
  }
  function currentClipboardSource() {
    const r = remote();
    if (local() || !r) return undefined;
    return {
      providerId: r.provider.id,
      locationId: r.location.id,
      revision: r.provider.revision,
      label: r.location.label,
    };
  }
  function drag(ev: DragEvent, item: Entry) {
    if (!local() || !ev.dataTransfer) return;
    dragging = {
      directory: path(),
      items: selected().includes(item) ? selected() : [item],
      move: true,
    };
    ev.dataTransfer.effectAllowed = 'copyMove';
    ev.dataTransfer.setData('application/x-files', 'items');
  }
  async function drop(ev: DragEvent, dest: string[]) {
    ev.preventDefault();
    ev.stopPropagation();
    if (!local() || !ev.dataTransfer || !writable()) return;
    if (dragging && ev.dataTransfer.types.includes('application/x-files')) {
      const clip = dragging;
      dragging = undefined;
      try {
        await transfer({ ...clip, move: !ev.altKey }, dest);
      } catch (e) {
        alert(e);
      }
    } else {
      const data = ev.dataTransfer;
      await run(async (signal) => {
        const uploads = await droppedFiles(data, signal);
        if (signal.aborted) return;
        if (!uploads.length) {
          notify('没有可上传的文件，空文件夹会被忽略');
          return;
        }
        setMenu();
        setAdd(false);
        setFocus({ kind: 'upload', items: [], uploads, destination: dest });
      });
    }
  }

  let loadingJobs = false;
  let refreshJobsAgain = false;
  let jobsInitialized = false;
  async function loadJobs() {
    if (loadingJobs) {
      refreshJobsAgain = true;
      return;
    }
    loadingJobs = true;
    clearTimeout(jobTimer);
    jobTimer = undefined;
    try {
      const next = await json<Job[]>('jobs/list', { summary: true, history: true }, life.signal);
      if (life.signal.aborted) return;
      const completed = next.filter(
        (j) =>
          !['running', 'queued'].includes(j.status) &&
          !jobs().some((old) => old.id === j.id && old.status === j.status),
      );
      if (completed.length && jobsInitialized && view() !== 'jobs') {
        const failed = completed.find((j) => j.status === 'failed');
        if (failed) setError(failed.label + ' · ' + failed.message);
        else notify(completed[0].label + ' · ' + completed[0].message);
        if (local() && !focus() && completed.some((j) => !j.plugin)) reload();
      }
      jobsInitialized = true;
      setJobs(next);
    } catch (e) {
      if (view() === 'jobs' && !life.signal.aborted) alert(e);
    } finally {
      loadingJobs = false;
      if (
        !life.signal.aborted &&
        (refreshJobsAgain || (!document.hidden && (activeJobs().length || view() === 'jobs')))
      ) {
        jobTimer = window.setTimeout(
          () => void loadJobs(),
          refreshJobsAgain ? 20 : activeJobs().length ? 850 : 5000,
        );
      }
      refreshJobsAgain = false;
    }
  }

  async function logout() {
    try {
      await json('logout');
      clearView();
      props.logout();
    } catch (e) {
      alert(e);
    }
  }

  function copyItems(items: Entry[], move: boolean, directory = path()) {
    setClipboard({ items, directory, move, source: currentClipboardSource() });
    setMenu();
    notify((move ? '已剪切 ' : '已复制 ') + items.length + ' 项，可在目标文件夹粘贴');
  }

  const noOverlay = () => !focus() && !menu() && !document.querySelector('dialog[open]');
  const filesActive = () => files() && noOverlay();

  // Activate the TanStack Hotkeys 'files' scope whenever browsing files cleanly.
  createHotkeyScope('files', filesActive);

  function moveListCursor(kind: 'down' | 'up' | 'home' | 'end', extend: boolean) {
    const listRows = visible();
    if (!listRows.length) return;
    const items = selected();
    const currentName = anchor || items.at(-1)?.name || '';
    const currentIndex = listRows.findIndex((r) => r.name === currentName);
    let nextIndex = 0;
    if (kind === 'home') nextIndex = 0;
    else if (kind === 'end') nextIndex = listRows.length - 1;
    else if (kind === 'down')
      nextIndex = currentIndex < 0 ? 0 : Math.min(listRows.length - 1, currentIndex + 1);
    else nextIndex = currentIndex < 0 ? listRows.length - 1 : Math.max(0, currentIndex - 1);
    const target = listRows[nextIndex];
    if (extend && anchor) {
      const a = listRows.findIndex((r) => r.name === anchor);
      if (a >= 0) {
        setSelected(listRows.slice(Math.min(a, nextIndex), Math.max(a, nextIndex) + 1));
      } else {
        anchor = target.name;
        setSelected([target]);
      }
    } else {
      anchor = target.name;
      setSelected([target]);
    }
    const el = main?.querySelector(`[data-entry="${CSS.escape(target.name)}"]`);
    el?.scrollIntoView({ block: 'nearest' });
    el?.querySelector<HTMLButtonElement>('button.check')?.focus({ preventScroll: true });
  }

  // Global shortcuts (Mod+K, ?, theme, Escape)
  createHotkey(
    () => 'Escape',
    (e) => {
      if (e.isComposing || document.querySelector('dialog[open]') || e.defaultPrevented) return;
      if (menu()) setMenu();
      else if (focus()) closeDialog();
      else if (add()) setAdd(false);
      else if (sidebar()) setSidebar(false);
      else if (busy()) cancel();
      else clear();
    },
    { ignoreInputs: false, preventDefault: false, stopPropagation: false },
  );

  createAppHotkey(
    'search.open',
    () => {
      if (document.querySelector('dialog[open]')) return;
      if (focus()?.kind === 'search') {
        closeDialog();
        return;
      }
      if (!focus()) dialog('search');
    },
    { enabled: () => !document.querySelector('dialog[open]') && (!focus() || focus()?.kind === 'search') },
  );

  createAppHotkey(
    'search.slash',
    () => {
      if (filesActive()) dialog('search');
    },
    { enabled: filesActive },
  );

  createAppHotkey(
    'hotkeys.help',
    () => {
      if (focus()?.kind === 'hotkeys') {
        closeDialog();
        return;
      }
      if (noOverlay()) dialog('hotkeys');
    },
    { enabled: noOverlay },
  );

  createAppHotkey(
    'theme.cycle',
    () => {
      if (!noOverlay()) return;
      save({ theme: cycleTheme(prefs().theme || 'system') });
    },
    { enabled: noOverlay },
  );

  createAppHotkey('ui.sidebar', () => toggleSideCollapse(), { enabled: noOverlay });
  createAppHotkey('ui.inspector', () => toggleInspector(), { enabled: filesActive });

  // Vim-style two-key navigation sequences (G H, G J, G T, G P, G ,)
  createAppHotkey('nav.local', () => navigate('local'), { enabled: noOverlay });
  createAppHotkey('nav.jobs', () => navigate('jobs'), { enabled: noOverlay });
  createAppHotkey('nav.trash', () => navigate('trash'), {
    enabled: () => noOverlay() && props.session.rights.includes('delete') && !props.session.restricted,
  });
  createAppHotkey('nav.plugins', () => navigate('plugins'), {
    enabled: () => noOverlay() && props.session.admin,
  });
  createAppHotkey('nav.prefs', () => navigate('preferences'), { enabled: noOverlay });

  // File browser actions (scoped to 'files')
  createAppHotkey('files.selectAll', () => selectAll(), { enabled: filesActive });
  createAppHotkey(
    'files.copy',
    () => {
      const items = selected();
      if (items.length) copyItems(items, false);
    },
    { enabled: () => filesActive() && selected().length > 0 },
  );
  createAppHotkey(
    'files.copyPath',
    () => {
      copyPaths(selected());
    },
    { enabled: filesActive },
  );
  createAppHotkey(
    'files.cut',
    () => {
      const items = selected();
      if (items.length && writable()) copyItems(items, true);
    },
    { enabled: () => filesActive() && selected().length > 0 && writable() },
  );
  createAppHotkey(
    'files.paste',
    () => {
      if (clipboard() && writable()) {
        void transfer(clipboard()!, path(), currentRemoteTarget()).catch(alert);
      }
    },
    { enabled: () => filesActive() && !!clipboard() && writable() },
  );
  createAppHotkey(
    'files.rename',
    () => {
      const items = selected();
      if (items.length !== 1) return;
      if (local() ? can(items[0], 'delete') && can(items[0], 'write') : isWritableRemote()) {
        dialog('rename', items);
      }
    },
    { enabled: () => filesActive() && selected().length === 1 },
  );
  createAppHotkey(
    'files.delete',
    () => {
      const items = selected();
      if (!items.length) return;
      if (local() && removable()) dialog('trash', items);
      else if (isWritableRemote()) dialog('vault-delete', items);
    },
    { enabled: () => filesActive() && selected().length > 0 },
  );
  createAppHotkey(
    'files.open',
    (e) => {
      const items = selected();
      if (items.length !== 1) return;
      if ((e.target as Element)?.closest('button:not(.check)')) return;
      e.preventDefault();
      void openEntry(items[0]);
    },
    {
      enabled: () => filesActive() && selected().length === 1,
      preventDefault: false,
      stopPropagation: false,
    },
  );
  createAppHotkey(
    'files.parent',
    () => {
      if (path().length) void list(path().slice(0, -1));
    },
    { enabled: () => filesActive() && path().length > 0 },
  );
  createAppHotkey('files.mkdir', () => dialog('mkdir'), {
    enabled: () => filesActive() && writable(),
  });
  createAppHotkey('files.newFile', () => dialog('new'), {
    enabled: () => filesActive() && writable(),
  });
  createAppHotkey('files.upload', () => dialog('upload'), {
    enabled: () => filesActive() && writable(),
  });
  createAppHotkey('files.refresh', () => reload(), { enabled: filesActive });
  createAppHotkey(
    'files.toggleHidden',
    () => {
      const next = !prefs().hidden;
      save({ hidden: next });
      notify(next ? '已显示隐藏项目' : '已隐藏点开头项目');
    },
    { enabled: filesActive },
  );
  createAppHotkey('files.viewList', () => save({ view: 'list' }), { enabled: filesActive });
  createAppHotkey('files.viewGrid', () => save({ view: 'grid' }), { enabled: filesActive });
  createAppHotkey('files.viewColumns', () => save({ view: 'columns' }), { enabled: filesActive });

  // File list keyboard cursor navigation
  createHotkey(() => 'ArrowDown', () => moveListCursor('down', false), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });
  createHotkey(() => 'ArrowUp', () => moveListCursor('up', false), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });
  createHotkey(() => 'Shift+ArrowDown', () => moveListCursor('down', true), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });
  createHotkey(() => 'Shift+ArrowUp', () => moveListCursor('up', true), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });
  createHotkey(() => 'Home', () => moveListCursor('home', false), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });
  createHotkey(() => 'End', () => moveListCursor('end', false), {
    scope: 'files',
    ignoreInputs: true,
    enabled: filesActive,
  });

  // Dynamic plugin-declared hotkeys (respecting user overrides from HotkeysModal / Preferences)
  createEffect(() => {
    const entriesList = collectPluginHotkeys(props.session.apps);
    const manager = getHotkeyManager();
    const handles: HotkeyRegistrationHandle[] = [];
    for (const entry of entriesList) {
      if (!entry.effectiveHotkey) continue;
      const isGlobalCommand =
        entry.action.kind === 'background' && entry.action.slots.includes('command');
      const handle = manager.register(
        entry.effectiveHotkey as never,
        () => {
          if (!noOverlay()) return;
          if (!isGlobalCommand && !files()) return;
          ext.runHotkeyAction(
            entry.app,
            entry.action,
            selected(),
            local() ? path() : [],
            currentLocation(),
          );
        },
        {
          platform,
          scope: isGlobalCommand ? 'global' : 'files',
          ignoreInputs: true,
          enabled: () => (isGlobalCommand ? noOverlay() : filesActive()),
        },
      );
      handles.push(handle);
    }
    onCleanup(() => {
      for (const h of handles) h.unregister();
    });
  });

  function externalClick(e: PointerEvent) {
    const target = e.target as Element;
    if (!target.closest('.context-menu')) setMenu();
    if (!target.closest('.create-menu')) setAdd(false);
  }

  async function checkSession() {
    if (document.hidden || life.signal.aborted) return;
    try {
      const current = await json<Session>('session', {}, life.signal);
      if (life.signal.aborted) return;
      if (current.user !== props.session.user) {
        clearView();
        location.reload();
        return;
      }
      const stamp = (s: Session) =>
        JSON.stringify([s.providers, s.admin, s.apps, s.rights, s.restricted]);
      if (stamp(props.session) !== stamp(current)) {
        props.update(current);
        const currentView = view();
        const activePlugin = plugin();
        const invalidView =
          (currentView === 'plugins' && !current.admin) ||
          ((currentView === 'settings' || currentView === 'page') &&
            !current.apps.some((a) => a.id === activePlugin && a.enabled)) ||
          (currentView === 'remote' &&
            !current.providers.some(
              (p) =>
                p.id === remote()?.provider.id &&
                p.enabled &&
                p.locations?.some((l) => l.id === remote()?.location.id),
            ));
        if (invalidView) navigate('local');
        notify('权限或插件状态已变化，已刷新');
      }
    } catch {
      /* Session expiry is handled by the shared client. */
    }
  }

  function hide() {
    clearView();
    setClipboard();
  }

  function applyHash() {
    const [page, ...parts] = location.hash.replace(/^#\/?/, '').split('/');
    const app = props.session.apps.find((a) => a.enabled && a.id === parts[0]);
    if ((page === 'settings' || page === 'page') && app) {
      navigate(page, app.id, '', false);
      return;
    }
    if (
      ((page === 'plugins' || page === 'mcp') && props.session.admin) ||
      page === 'jobs' ||
      page === 'account' ||
      page === 'preferences' ||
      page === 'trash'
    ) {
      navigate(page as Page, '', '', false);
      return;
    }
    if (page === 'open' || page === 'browse') {
      try {
        const dir = parts.filter(Boolean).map(decodeURIComponent);
        if (page === 'open' && dir.length) showPath(dir, false);
        else void list(dir, true, '', false);
        return;
      } catch {
        /* Unknown deep link falls back to the root. */
      }
    }
    void list([], true, '', false);
  }

  function onVisibilityChange() {
    if (document.hidden) {
      clearTimeout(jobTimer);
      jobTimer = undefined;
      return;
    }
    void checkSession();
    if (!life.signal.aborted && (activeJobs().length || view() === 'jobs')) {
      void loadJobs();
    }
  }

  let interval: number | undefined;
  onMount(async () => {
    window.addEventListener('pagehide', hide);
    window.addEventListener('popstate', applyHash);
    document.addEventListener('pointerdown', externalClick);
    document.addEventListener('visibilitychange', onVisibilityChange);
    interval = window.setInterval(checkSession, 45000);
    try {
      const loaded = await json<Preferences>('workspace/preferences', {}, life.signal);
      const theme: ThemeMode = loaded.theme || getStoredTheme();
      setPrefs({ ...defaults, ...loaded, theme });
      applyTheme(theme, false);
    } catch (e) {
      if (!life.signal.aborted) alert(e);
    }
    if (life.signal.aborted) return;
    void loadJobs();
    applyHash();
  });
  onCleanup(() => {
    life.abort();
    cancel();
    clearInterval(interval);
    clearTimeout(noticeTimer);
    clearTimeout(jobTimer);
    window.removeEventListener('pagehide', hide);
    window.removeEventListener('popstate', applyHash);
    document.removeEventListener('pointerdown', externalClick);
    document.removeEventListener('visibilitychange', onVisibilityChange);
    if (preview()?.url) URL.revokeObjectURL(preview()!.url!);
  });

  function copyPaths(items: Entry[], directory = path()) {
    const formatOne = (segs: string[]) =>
      local()
        ? '/' + segs.join('/')
        : [remote()?.location.label || rootLabel(), ...segs].filter(Boolean).join('/');
    const paths = items.length ? items.map((e) => formatOne([...directory, e.name])) : [formatOne(directory)];
    const text = paths.join('\n');
    const fallbackCopy = () => {
      const ta = document.createElement('textarea');
      ta.value = text;
      ta.style.position = 'fixed';
      ta.style.opacity = '0';
      document.body.appendChild(ta);
      ta.select();
      document.execCommand('copy');
      document.body.removeChild(ta);
    };
    const done = () =>
      notify(paths.length === 1 ? '已复制路径：' + paths[0] : `已复制 ${paths.length} 条路径`);
    if (navigator.clipboard?.writeText) {
      void navigator.clipboard.writeText(text).then(done, () => {
        try {
          fallbackCopy();
          done();
        } catch {
          notify('复制失败，请检查浏览器剪贴板权限');
        }
      });
    } else {
      try {
        fallbackCopy();
        done();
      } catch {
        notify('复制失败，请检查浏览器剪贴板权限');
      }
    }
  }

  const menuContext = (directory = path): MenuContext => ({
    local,
    writable,
    vaultEnabled,
    writableRemote: isWritableRemote,
    hasRemoteTargets: () => remoteTargets().length > 0,
    removable,
    restricted: () => !!props.session.restricted,
    separate: () => prefs().separate,
    hasClipboard: () => !!clipboard(),
    path: directory,
    pathOf: (entry) => [...directory(), entry.name],
    isFavorite,
    closeMenu: () => setMenu(),
    openDialog: (kind, items = []) => dialog(kind, items, directory()),
    openEntry: (entry) => {
      if (entry.directory) {
        setMenu();
        void list([...directory(), entry.name]);
      } else void openEntry(entry);
    },
    openEntryDefault,
    editEntry,
    mountedVaultFor,
    unmountVaultLocation: (loc) => {
      const vc = vaultProvider();
      if (vc) void unmountVault(vc, loc);
    },
    previewersFor: (entry) => (local() && !can(entry, 'download') ? [] : ext.previewersFor(entry)),
    openWithPlugin: (app, entry) => {
      setMenu();
      void ext.openWith(app, entry, path(), currentLocation()).then((ok) => {
        if (ok === false) openEntryDefault(entry);
      });
    },
    paste: () => {
      if (clipboard()) void transfer(clipboard()!, path(), currentRemoteTarget()).catch(alert);
    },
    reload,
    zip: (items) => zip(items, directory()),
    downloadMany: (items) => downloadMany(items, directory()),
    copyItems: (items, move) => copyItems(items, move, directory()),
    copyPaths: (items) => copyPaths(items, directory()),
    star,
    renderExtensions: (slot, items, nested) => (
      <ext.Actions
        slot={slot}
        items={items}
        directory={directory()}
        location={currentLocation()}
        nested={nested}
        done={() => setMenu()}
      />
    ),
  });
  const menuCtx = menuContext();

  function DialogContent(p: { kind: Dialog }) {
    const current = () => focus();
    const items = () => current()?.items || [];
    const directory = () => current()?.directory ?? path();
    const entry = () => {
      const item = items()[0];
      if (!item) return undefined;
      return local() && same(directory(), path())
        ? entries().find((e) => e.name === item.name) || item
        : item;
    };
    const mode = p.kind;
    const [problem, setProblem] = createSignal('');
    const openPath = () => {
      const e = entry();
      return e ? [...directory(), e.name] : directory();
    };
    const extra = (slot: 'inspector' | 'preview') => (
      <div class="actions">
        <Show when={entry() && local() && can(entry()!, 'download')}>
          <Show when={!entry()?.directory}>
            <button title="下载" onClick={() => download(entry()!)}>
              <ArrowDownToLine />
            </button>
          </Show>
          <ext.Actions slot={slot} items={entry() ? [entry()!] : []} directory={directory()} />
        </Show>
      </div>
    );
    const common = () => ({
      path: openPath(),
      onClose: () => closeDialog(),
      onOpen: showPath,
      onRefresh: reload,
      writable: writable() && !props.session.restricted,
      restricted: props.session.restricted,
      actions: extra('inspector'),
    });
    switch (mode) {
      case 'hotkeys':
        return <HotkeysModal apps={props.session.apps} onClose={() => closeDialog()} />;
      case 'search': {
        const builtinCommands: PaletteCommand[] = [
          ...(files() && writable()
            ? [
                {
                  id: 'builtin:new-file',
                  label: '新建文件',
                  subtitle: '在当前目录创建空白文件',
                  pluginName: 'Files',
                  group: '操作',
                  icon: 'new-file',
                  builtin: true,
                  keywords: ['new', 'file', 'create', 'touch'],
                  hotkey: getEffectiveAppBinding('files.newFile'),
                  run: () => dialog('new'),
                },
                {
                  id: 'builtin:mkdir',
                  label: '新建文件夹',
                  subtitle: '在当前目录创建新文件夹',
                  pluginName: 'Files',
                  group: '操作',
                  icon: 'mkdir',
                  builtin: true,
                  keywords: ['new', 'folder', 'dir', 'mkdir'],
                  hotkey: getEffectiveAppBinding('files.mkdir'),
                  run: () => dialog('mkdir'),
                },
                {
                  id: 'builtin:upload',
                  label: '上传文件或文件夹',
                  subtitle: '支持断点续传与批量上传',
                  pluginName: 'Files',
                  group: '操作',
                  icon: 'upload',
                  builtin: true,
                  keywords: ['upload', 'import'],
                  hotkey: getEffectiveAppBinding('files.upload'),
                  run: () => dialog('upload'),
                },
              ]
            : []),
          ...(files()
            ? [
                {
                  id: 'builtin:inspector',
                  label: inspectorOpen() ? '隐藏右侧详情面板' : '显示右侧详情面板',
                  subtitle: '查看当前目录或选中文件的属性与预览',
                  pluginName: 'Files',
                  group: '视图',
                  icon: 'inspector',
                  builtin: true,
                  keywords: ['inspector', 'info', 'details', 'preview', 'panel'],
                  hotkey: getEffectiveAppBinding('ui.inspector'),
                  run: () => toggleInspector(),
                },
                {
                  id: 'builtin:group-kind',
                  label: groupBy() === 'kind' ? '取消按类型分组' : '按文件类型分组显示',
                  subtitle: '折叠查看文件夹、文档、图片、音视频、代码与归档',
                  pluginName: 'Files',
                  group: '视图',
                  icon: 'group',
                  builtin: true,
                  keywords: ['group', 'category', 'kind', 'type'],
                  run: () => updateGroupBy(groupBy() === 'kind' ? 'none' : 'kind'),
                },
                {
                  id: 'builtin:view-list',
                  label: '切换到列表视图',
                  pluginName: 'Files',
                  group: '视图',
                  icon: 'list',
                  builtin: true,
                  keywords: ['view', 'list', 'table'],
                  hotkey: getEffectiveAppBinding('files.viewList'),
                  run: () => save({ view: 'list' }),
                },
                {
                  id: 'builtin:view-grid',
                  label: '切换到网格视图',
                  pluginName: 'Files',
                  group: '视图',
                  icon: 'grid',
                  builtin: true,
                  keywords: ['view', 'grid', 'tiles', 'thumbnails'],
                  hotkey: getEffectiveAppBinding('files.viewGrid'),
                  run: () => save({ view: 'grid' }),
                },
                {
                  id: 'builtin:view-columns',
                  label: '切换到分栏视图',
                  pluginName: 'Files',
                  group: '视图',
                  icon: 'columns',
                  builtin: true,
                  keywords: ['view', 'columns', 'miller'],
                  hotkey: getEffectiveAppBinding('files.viewColumns'),
                  run: () => save({ view: 'columns' }),
                },
                {
                  id: 'builtin:refresh',
                  label: '刷新当前目录',
                  pluginName: 'Files',
                  group: '操作',
                  icon: 'refresh',
                  builtin: true,
                  keywords: ['refresh', 'reload'],
                  hotkey: getEffectiveAppBinding('files.refresh'),
                  run: () => reload(),
                },
              ]
            : []),
          {
            id: 'builtin:sidebar',
            label: sideCollapsed() ? '展开侧边栏' : '收起侧边栏',
            subtitle: '释放更多水平工作区空间',
            pluginName: 'Files',
            group: '视图',
            icon: 'sidebar',
            builtin: true,
            keywords: ['sidebar', 'collapse', 'expand', 'nav'],
            hotkey: getEffectiveAppBinding('ui.sidebar'),
            run: () => toggleSideCollapse(),
          },
          {
            id: 'builtin:theme-dark',
            label: '外观：深色模式',
            pluginName: 'Files',
            group: '外观',
            icon: 'dark',
            builtin: true,
            keywords: ['theme', 'dark', 'night'],
            run: () => save({ theme: 'dark' }),
          },
          {
            id: 'builtin:theme-light',
            label: '外观：浅色模式',
            pluginName: 'Files',
            group: '外观',
            icon: 'light',
            builtin: true,
            keywords: ['theme', 'light', 'day'],
            run: () => save({ theme: 'light' }),
          },
          {
            id: 'builtin:theme-system',
            label: '外观：跟随系统',
            pluginName: 'Files',
            group: '外观',
            icon: 'system',
            builtin: true,
            keywords: ['theme', 'system', 'auto'],
            run: () => save({ theme: 'system' }),
          },
          {
            id: 'builtin:nav-local',
            label: '前往本地文件',
            pluginName: 'Files',
            group: '导航',
            icon: 'local',
            builtin: true,
            keywords: ['go', 'home', 'local', 'files'],
            hotkey: getEffectiveAppBinding('nav.local'),
            run: () => navigate('local'),
          },
          {
            id: 'builtin:nav-jobs',
            label: '前往后台任务',
            pluginName: 'Files',
            group: '导航',
            icon: 'jobs',
            builtin: true,
            keywords: ['go', 'jobs', 'tasks', 'queue'],
            hotkey: getEffectiveAppBinding('nav.jobs'),
            run: () => navigate('jobs'),
          },
          ...(props.session.rights.includes('delete') && !props.session.restricted
            ? [
                {
                  id: 'builtin:nav-trash',
                  label: '前往回收站',
                  pluginName: 'Files',
                  group: '导航',
                  icon: 'trash',
                  builtin: true,
                  keywords: ['go', 'trash', 'bin', 'deleted'],
                  hotkey: getEffectiveAppBinding('nav.trash'),
                  run: () => navigate('trash'),
                },
              ]
            : []),
          ...(props.session.admin
            ? [
                {
                  id: 'builtin:nav-plugins',
                  label: '前往插件市场',
                  pluginName: 'Files',
                  group: '导航',
                  icon: 'plugins',
                  builtin: true,
                  keywords: ['go', 'plugins', 'extensions', 'market'],
                  hotkey: getEffectiveAppBinding('nav.plugins'),
                  run: () => navigate('plugins'),
                },
              ]
            : []),
          {
            id: 'builtin:nav-prefs',
            label: '前往偏好设置',
            pluginName: 'Files',
            group: '导航',
            icon: 'settings',
            builtin: true,
            keywords: ['go', 'preferences', 'settings'],
            hotkey: getEffectiveAppBinding('nav.prefs'),
            run: () => navigate('preferences'),
          },
          {
            id: 'builtin:nav-account',
            label: '前往账号与安全',
            pluginName: 'Files',
            group: '导航',
            icon: 'account',
            builtin: true,
            keywords: ['go', 'account', 'security', 'profile'],
            run: () => navigate('account'),
          },
          {
            id: 'builtin:hotkeys',
            label: '打开快捷键速查表',
            pluginName: 'Files',
            group: '帮助',
            icon: 'hotkeys',
            builtin: true,
            keywords: ['hotkeys', 'shortcuts', 'keyboard', 'help'],
            hotkey: getEffectiveAppBinding('hotkeys.help'),
            run: () => dialog('hotkeys'),
          },
        ];
        return (
          <SearchDialog
            currentPath={local() || remote()?.provider.id === 'veracrypt' ? path() : []}
            fileTypes={pluginFileTypes()}
            commands={[...ext.commands(local() ? path() : [], currentLocation()), ...builtinCommands]}
            hasPluginSearch={ext.hasSearchPlugins()}
            isAdmin={props.session.admin}
            activeVault={activeVault()}
            mountedVaults={mountedVaults()}
            onClose={() => closeDialog()}
            onOpen={showPath}
            onOpenVault={showVaultPath}
            onPluginHit={(hit) => {
              if (hit.path?.length) {
                showPath(hit.path, !!hit.directory);
              } else if (hit.value && hit.plugin) {
                const target = props.session.apps.find((a) => a.id === hit.plugin && a.enabled);
                if (target?.page) {
                  setPageInput(hit.value);
                  navigate('page', target.id);
                }
              }
            }}
          />
        );
      }
      case 'new':
      case 'mkdir':
      case 'rename':
        return (
          <NameInput
            title={mode === 'new' ? '新建文件' : mode === 'mkdir' ? '新建文件夹' : '重命名'}
            initial={mode === 'rename' ? entry()?.name : mode === 'new' ? '未命名.txt' : ''}
            allowUnchanged={mode === 'new'}
            close={() => closeDialog()}
            submit={async (name) => {
              const next = [...directory(), name];
              if (isWritableRemote()) {
                const r = remote()!;
                const base = { id: r.location.id, revision: r.provider.revision };
                const prefix = 'providers/' + r.provider.id + '/';
                if (mode === 'new') {
                  await json(prefix + 'text-save', {
                    ...base,
                    path: next,
                    text: '',
                    overwrite: false,
                  });
                  reload();
                  if (canEditAsText(name, 0)) {
                    const created: Entry = {
                      name,
                      directory: false,
                      size: 0,
                      modified: Date.now(),
                    };
                    queueMicrotask(() => editEntry(created));
                  }
                  return;
                } else if (mode === 'mkdir') {
                  await json(prefix + 'mkdir', { ...base, path: next });
                } else {
                  await json(prefix + 'move', {
                    ...base,
                    path: openPath(),
                    destination: next,
                  });
                }
                reload();
                return;
              }
              if (mode === 'new') {
                await json('documents/create', { path: next, text: '' });
                reload();
                if (canEditAsText(name, 0)) {
                  const created: Entry = {
                    name,
                    directory: false,
                    size: 0,
                    modified: Date.now(),
                    rights: ['read', 'download', 'write', 'delete'],
                  };
                  queueMicrotask(() => editEntry(created));
                }
                return;
              } else if (mode === 'mkdir') await json('providers/local/mkdir', { path: next });
              else {
                const oldPath = openPath();
                await json('providers/local/move', { path: oldPath, destination: next });
                if (
                  prefs().favorites.some(
                    (f) => f.length >= oldPath.length && oldPath.every((s, i) => f[i] === s),
                  )
                ) {
                  save({
                    favorites: prefs().favorites.map((f) =>
                      f.length >= oldPath.length && oldPath.every((s, i) => f[i] === s)
                        ? [...next, ...f.slice(oldPath.length)]
                        : f,
                    ),
                  });
                }
                if (oldPath.every((part, i) => path()[i] === part)) {
                  await list([...next, ...path().slice(oldPath.length)]);
                  return;
                }
              }
              reload();
            }}
          />
        );
      case 'upload':
        return (
          <Show
            when={!isWritableRemote()}
            fallback={(() => {
              const [uploading, setUploading] = createSignal(false);
              const [doneMsg, setDoneMsg] = createSignal('');
              const r = remote()!;
              const isVault = r.provider.id === 'veracrypt';
              async function uploadFiles(fileList: FileList | null) {
                if (!fileList?.length) return;
                setUploading(true);
                setProblem('');
                setDoneMsg('');
                try {
                  let count = 0;
                  for (const file of Array.from(fileList)) {
                    if (isVault) {
                      const params = new URLSearchParams({
                        location: r.location.id,
                        name: file.name,
                      });
                      for (const seg of path()) params.append('dir', seg);
                      await request('providers/veracrypt/upload?' + params, file);
                    } else {
                      const params = new URLSearchParams({
                        location: r.location.id,
                        revision: r.provider.revision || '',
                        path: JSON.stringify([...path(), file.name]),
                      });
                      await request('providers/' + r.provider.id + '/upload?' + params, file);
                    }
                    count++;
                  }
                  setDoneMsg(isVault ? `已加密写入 ${count} 个文件` : `已上传 ${count} 个文件`);
                  reload();
                  closeDialog();
                } catch (err) {
                  setProblem(message(err));
                } finally {
                  setUploading(false);
                }
              }
              return (
                <Modal
                  title={isVault ? '上传到加密卷' : '上传到 ' + r.location.label}
                  onClose={() => closeDialog()}
                >
                  <div class="stack">
                    <p>
                      {r.location.label} / {path().join(' / ')}
                    </p>
                    <label class="vault-upload-box">
                      <Upload />
                      <span>
                        {uploading()
                          ? isVault
                            ? '正在加密写入…'
                            : '正在上传…'
                          : isVault
                            ? '选择要加密上传的文件'
                            : '选择要上传的文件'}
                      </span>
                      <input
                        type="file"
                        multiple
                        disabled={uploading()}
                        onChange={(e) => void uploadFiles(e.currentTarget.files)}
                      />
                    </label>
                    <Show when={doneMsg()}>
                      <p class="notice">{doneMsg()}</p>
                    </Show>
                    <Show when={problem()}>
                      <p role="alert">{problem()}</p>
                    </Show>
                  </div>
                </Modal>
              );
            })()}
          >
            <Modal title="上传文件" onClose={() => closeDialog()}>
              <div class="stack">
                <p>本地文件 / {(current()?.destination || path()).join(' / ')}</p>
                <Uploader
                  dir={current()?.destination || path()}
                  initial={current()?.uploads}
                  onBusyChange={setUploadBusy}
                  onComplete={() => {
                    if (!life.signal.aborted && local()) reload();
                  }}
                />
              </div>
            </Modal>
          </Show>
        );
      case 'vault-mount':
        return (
          <Show when={vaultProvider()}>
            {(vc) => (
              <VaultMountModal
                provider={vc()}
                session={props.session}
                existing={current()?.vaultLocation}
                initialPath={entry() ? openPath().join('/') : undefined}
                initialLabel={entry()?.name}
                initialError={current()?.initialError}
                onClose={() => closeDialog()}
                onUpdateSession={props.update}
                onConnected={connected}
                onForget={forgetVault}
              />
            )}
          </Show>
        );
      case 'vault-create':
        return (
          <Show when={vaultProvider()}>
            {(vc) => (
              <VaultCreateModal
                provider={vc()}
                session={props.session}
                directory={path()}
                onClose={() => closeDialog()}
                onUpdateSession={props.update}
                onConnected={connected}
              />
            )}
          </Show>
        );
      case 'vault-delete':
        return (() => {
          const r = remote();
          const isVault = r?.provider.id === 'veracrypt';
          return (
            <Modal
              title={isVault ? '删除加密卷内项目' : '删除远程项目'}
              onClose={() => closeDialog()}
            >
              <div class="stack">
                <p>
                  确定从 {r?.location.label || '远程存储'} 中永久删除{' '}
                  {items().length > 1 ? `选中的 ${items().length} 项` : entry()?.name}？此操作不可撤销。
                </p>
                <Show when={problem()}>
                  <p role="alert">{problem()}</p>
                </Show>
                <div class="actions">
                  <button type="button" onClick={() => closeDialog()}>
                    取消
                  </button>
                  <button
                    type="button"
                    class="danger"
                    onClick={async () => {
                      if (!r) return;
                      try {
                        for (const item of items()) {
                          await json('providers/' + r.provider.id + '/delete', {
                            id: r.location.id,
                            revision: r.provider.revision,
                            path: pathOf(item),
                          });
                        }
                        closeDialog();
                        reload();
                      } catch (err) {
                        setProblem(message(err));
                      }
                    }}
                  >
                    确认删除
                  </button>
                </div>
              </div>
            </Modal>
          );
        })();
      case 'vault-editor':
        return (() => {
          const r = remote();
          const e = entry();
          if (!r || !e) return null;
          return (
            <Editor
              path={openPath()}
              writable={isWritableRemote()}
              initialMode={current()?.initialEditorMode}
              remote={{
                providerId: r.provider.id,
                locationId: r.location.id,
                revision: r.provider.revision,
                label: r.location.label,
              }}
              onRefresh={reload}
              onClose={() => closeDialog()}
            />
          );
        })();
      case 'move':
      case 'import': {
        const src = currentClipboardSource();
        const fixed = mode === 'move' && !local() ? currentRemoteTarget() : undefined;
        return (
          <Destination
            title={(mode === 'move' ? '移动 ' : '复制 ') + items().length + ' 项到…'}
            initial={mode === 'move' || local() ? path() : []}
            fixedTarget={fixed}
            targets={mode === 'import' && local() ? remoteTargets() : undefined}
            close={() => closeDialog()}
            onChoose={(dest, target) =>
              transfer(
                { items: items(), directory: directory(), move: mode === 'move', source: src },
                dest,
                target || fixed,
              )
            }
          />
        );
      }
      case 'trash': {
        const trashPath = same(directory(), path()) ? undefined : openPath();
        return (
          <Modal title="移入回收站" onClose={() => closeDialog()}>
            <div class="stack">
              <p>
                {trashPath
                  ? '/' + trashPath.join('/')
                  : items().length > 1
                    ? '选中的 ' + items().length + ' 项'
                    : entry()?.name}{' '}
                将移入回收站，可稍后恢复。
              </p>
              <Show when={problem()}>
                <p role="alert">{problem()}</p>
              </Show>
              <div class="actions">
                <button onClick={() => closeDialog()}>取消</button>
                <button
                  class="danger"
                  onClick={async () => {
                    try {
                      const listItems = items();
                      if (listItems.length > 1) {
                        await json('jobs/submit', {
                          operation: 'trash',
                          paths: listItems.map(pathOf),
                        });
                        notify('已加入后台任务');
                        void loadJobs();
                      } else {
                        const target = openPath();
                        await json('providers/local/trash', { path: target });
                        if (
                          prefs().favorites.some(
                            (f) => f.length >= target.length && target.every((s, i) => f[i] === s),
                          )
                        ) {
                          save({
                            favorites: prefs().favorites.filter(
                              (f) =>
                                !(f.length >= target.length && target.every((s, i) => f[i] === s)),
                            ),
                          });
                        }
                        if (target.every((name, i) => path()[i] === name))
                          void list(target.slice(0, -1));
                        else reload();
                      }
                      closeDialog();
                    } catch (e) {
                      setProblem(message(e));
                    }
                  }}
                >
                  确认移入回收站
                </button>
              </div>
            </div>
          </Modal>
        );
      }
      case 'media':
        return (
          <Show when={entry()}>
            {(e) => (
              <Viewer
                entry={e()}
                entries={visible().filter((item) =>
                  local() ? can(item, 'download') : !item.directory,
                )}
                directory={path()}
                mediaQuery={
                  !local() && remote()
                    ? { provider: remote()!.provider.id, location: remote()!.location.id }
                    : undefined
                }
                onOpen={(next) => {
                  if (local()) history.replaceState(null, '', '#/open/' + scoped(pathOf(next)));
                  setFocus({ kind: 'media', items: [next] });
                }}
                onClose={() => closeDialog()}
                actions={extra('preview')}
              />
            )}
          </Show>
        );
      case 'history':
      case 'editor':
        return (
          <Show when={entry()}>
            {(e) => (
              <Editor
                path={openPath()}
                writable={can(e(), 'write')}
                history={mode === 'history'}
                initialMode={current()?.initialEditorMode}
                onRefresh={reload}
                onClose={() => closeDialog()}
                actions={extra('preview')}
              />
            )}
          </Show>
        );
      case 'preview':
        return (
          <Show when={entry()}>
            {(e) => (
              <Modal title={e().name} onClose={() => closeDialog()}>
                <div class="stack">
                  <Show when={preview()?.url} fallback={<pre>{preview()?.text}</pre>}>
                    <img src={preview()?.url} alt={e().name} />
                  </Show>
                  <button class="secondary" onClick={() => download(e())}>
                    <ArrowDownToLine />
                    下载 · {size(e().size)}
                  </button>
                </div>
              </Modal>
            )}
          </Show>
        );
      default:
        return (
          <div
            class="overlay"
            onMouseDown={(e) => {
              if (e.target === e.currentTarget) closeDialog();
            }}
          >
            <Switch>
              <Match when={mode === 'info'}>
                <Show
                  when={local()}
                  fallback={(() => {
                    const item = entry();
                    const r = remote();
                    const fullPath = [r?.location.label || '远程', ...(item ? openPath() : path())].join(' / ');
                    return (
                      <Modal title={item ? item.name : rootLabel()} onClose={() => closeDialog()}>
                        <div class="stack">
                          <div class="meta-rows">
                            <div>
                              <small>位置</small>
                              <span>{fullPath}</span>
                            </div>
                            <div>
                              <small>类型</small>
                              <span>{!item || item.directory ? '文件夹' : '文件'}</span>
                            </div>
                            <Show when={item && !item.directory}>
                              <div>
                                <small>大小</small>
                                <span>{size(item!.size)}</span>
                              </div>
                            </Show>
                            <Show when={item?.modified}>
                              <div>
                                <small>修改时间</small>
                                <span>{new Date(item!.modified!).toLocaleString('zh-CN')}</span>
                              </div>
                            </Show>
                          </div>
                          <div class="actions">
                            <button
                              type="button"
                              class="secondary"
                              onClick={() => {
                                void navigator.clipboard?.writeText(fullPath);
                                notify('已复制路径');
                              }}
                            >
                              复制路径
                            </button>
                            <Show when={item && !item.directory}>
                              <button
                                type="button"
                                class="primary"
                                onClick={() => {
                                  download(item!);
                                  closeDialog();
                                }}
                              >
                                <ArrowDownToLine />
                                下载
                              </button>
                            </Show>
                          </div>
                        </div>
                      </Modal>
                    );
                  })()}
                >
                  <InfoPanel {...common()} />
                </Show>
              </Match>
              <Match when={mode === 'archive'}>
                <ArchivePanel {...common()} />
              </Match>
            </Switch>
          </div>
        );
    }
  }

  return (
    <div class="app" classList={{ 'show-nav': sidebar(), 'side-collapsed': sideCollapsed() }}>
      <Show when={sidebar()}>
        <button class="shade" aria-label="关闭导航" onClick={() => setSidebar(false)} />
      </Show>
      <Sidebar
        session={props.session}
        view={view()}
        plugin={plugin()}
        remote={remote()}
        favorites={prefs().favorites}
        locationIcons={prefs().locationIcons}
        activeJobs={activeJobs().length}
        pluginUpdates={pluginUpdates()}
        sidebarOpen={sidebar()}
        theme={prefs().theme || 'system'}
        onCloseMobile={() => setSidebar(false)}
        onToggleCollapse={toggleSideCollapse}
        onNavigate={(page, id) => navigate(page, id)}
        onConfigure={(id, conn) => configure(id, conn)}
        onConnect={(provider, loc) => void connect(provider, loc)}
        onUnmountVault={(provider, loc) => void unmountVault(provider, loc)}
        onForgetVault={(provider, loc) => void forgetVault(provider, loc)}
        onSetLocationIcon={(key, icon) => {
          const next = { ...(prefs().locationIcons || {}) };
          if (icon) next[key] = icon;
          else delete next[key];
          save({ locationIcons: next });
        }}
        onSelectLocal={selectLocal}
        onStar={star}
        onDrop={(e, dir) => void drop(e, dir)}
        onSearch={() => dialog('search')}
        onShowHotkeys={() => dialog('hotkeys')}
        onCycleTheme={() => save({ theme: cycleTheme(prefs().theme || 'system') })}
        onLogout={() => void logout()}
      />
      <main class="workspace" classList={{ 'is-browser': files() }} ref={main}>
        <Show when={!files()}>
          <header class="topbar">
            <div class="page-title">
              <button class="mobile-only" aria-label="打开侧栏" onClick={() => setSidebar(true)}>
                <Menu />
              </button>
              <Show when={sideCollapsed()}>
                <button
                  type="button"
                  class="desktop-only square"
                  title="展开侧栏 ([)"
                  aria-label="展开侧栏"
                  onClick={toggleSideCollapse}
                >
                  <PanelLeftOpen />
                </button>
              </Show>
              <h2>{title()}</h2>
              <Show when={busy()}>
                <button onClick={cancel}>取消</button>
              </Show>
            </div>
            <div class="header-actions">
              <Show when={view() === 'settings' || view() === 'page'}>
                <button class="secondary" onClick={() => navigate('plugins')}>
                  <Puzzle />
                  管理插件
                </button>
              </Show>
            </div>
          </header>
        </Show>
        <Show when={error()}>
          <div class="error-line">
            <CircleAlert />
            <p role="alert">{error()}</p>
            <button aria-label="关闭提示" onClick={() => setError('')}>
              <X />
            </button>
          </div>
        </Show>
        <Switch>
          <Match when={files()}>
            <Browser
              rows={visible()}
              all={entries()}
              path={path()}
              local={local()}
              rootLabel={rootLabel()}
              selected={selected()}
              prefs={prefs()}
              busy={busy()}
              query={filter()}
              kindFilter={kindFilter()}
              groupBy={groupBy()}
              inspectorOpen={inspectorOpen()}
              favorite={isFavorite(path())}
              extraThumbExts={pluginThumbExts()}
              fileTypes={pluginFileTypes()}
              leading={
                <>
                  <button
                    class="mobile-only"
                    aria-label="打开侧栏"
                    onClick={() => setSidebar(true)}
                  >
                    <Menu />
                  </button>
                  <Show when={sideCollapsed()}>
                    <button
                      type="button"
                      class="desktop-only square"
                      title="展开侧栏 ([)"
                      aria-label="展开侧栏"
                      onClick={toggleSideCollapse}
                    >
                      <PanelLeftOpen />
                    </button>
                  </Show>
                </>
              }
              cancel={cancel}
              trailing={
                <div class="header-actions">
                  <Show when={writable()}>
                    <div class="create-menu">
                      <button
                        class="secondary"
                        aria-expanded={add()}
                        onClick={() => setAdd(!add())}
                      >
                        <Plus />
                        新建
                      </button>
                      <Show when={add()}>
                        <div class="dropdown">
                          <button onClick={() => dialog('new')}>
                            <FilePlus2 />
                            新建文件
                          </button>
                          <button onClick={() => dialog('mkdir')}>
                            <FolderPlus />
                            新建文件夹
                          </button>
                          <Show when={local() && vaultEnabled()}>
                            <button onClick={() => dialog('vault-create')}>
                              <Shield />
                              新建加密卷
                            </button>
                            <button onClick={() => dialog('vault-mount')}>
                              <Lock />
                              挂载加密卷…
                            </button>
                          </Show>
                        </div>
                      </Show>
                    </div>
                    <button class="primary" onClick={() => dialog('upload')}>
                      <Upload />
                      上传
                    </button>
                  </Show>
                  <Show when={remote()}>
                    {(r) => (
                      <>
                        <Show when={r().provider.mountable}>
                          <button
                            class="secondary"
                            title="锁定加密卷、清除内存密钥并从侧栏移除（不删除原文件）"
                            onClick={() => void unmountVault(r().provider, r().location)}
                          >
                            <Lock />
                            锁定并卸载
                          </button>
                        </Show>
                        <Show when={r().provider.configurable}>
                          <button
                            class="secondary"
                            onClick={() => configure(r().provider.id, r().location.id)}
                          >
                            <Settings2 />
                            设置
                          </button>
                        </Show>
                      </>
                    )}
                  </Show>
                </div>
              }
              filter={(q) => {
                setFilter(q);
                clear();
              }}
              onKindFilter={(k) => {
                setKindFilter(k);
                clear();
              }}
              onGroupBy={updateGroupBy}
              onToggleInspector={toggleInspector}
              save={save}
              select={pick}
              selectAll={selectAll}
              clear={clear}
              go={list}
              open={openEntry}
              context={showMenu}
              download={download}
              history={(e) => dialog('history', [e])}
              star={() => star(path())}
              drag={drag}
              drop={drop}
              inspector={
                <Show when={inspectorOpen()}>
                  <Inspector
                    selected={selected()}
                    allRows={visible()}
                    path={path()}
                    rootLabel={rootLabel()}
                    local={local()}
                    restricted={props.session.restricted}
                    writable={writable()}
                    removable={removable()}
                    extraThumbExts={pluginThumbExts()}
                    fileTypes={pluginFileTypes()}
                    actions={
                      selected().length <= 1 ? (
                        <ext.Actions
                          slot="inspector"
                          items={selected()}
                          directory={path()}
                          location={currentLocation()}
                        />
                      ) : undefined
                    }
                    onClose={toggleInspector}
                    onOpen={openEntry}
                    onEdit={editEntry}
                    onDownload={download}
                    onRename={(item) => dialog('rename', [item])}
                    onHistory={(item) => dialog('history', [item])}
                    onDelete={(item) => dialog(local() ? 'trash' : 'vault-delete', [item])}
                    onNotify={notify}
                  />
                </Show>
              }
              toolbar={
                <Show when={local()}>
                  <div class="extension-bar">
                    <Show when={clipboard() && writable()}>
                      <button onClick={() => void transfer(clipboard()!, path()).catch(alert)}>
                        <ClipboardPaste />
                        粘贴 {clipboard()!.items.length} 项
                      </button>
                    </Show>
                    <ext.Actions slot="toolbar" items={[]} directory={path()} />
                  </div>
                </Show>
              }
              actions={
                <Show when={selected().length}>
                  <MenuActions items={selected()} compact ctx={menuCtx} />
                </Show>
              }
            />
          </Match>
          <Match when={view() === 'plugins' && props.session.admin}>
            <Catalog
              session={props.session}
              update={props.update}
              configure={configure}
              sources={pluginSources()}
              setSources={setPluginSources}
              tab={catalogTab()}
              setTab={setCatalogTab}
              shouldCheck={() => Date.now() - lastCatalogCheck >= 5 * 60_000}
              checked={() => { lastCatalogCheck = Date.now(); }}
            />
          </Match>
          <Match when={view() === 'settings' && activeApp() && currentProvider()}>
            <Show when={plugin() + '|' + activeApp()!.revision + '|' + initial()} keyed>
              {(_key) => (
                <PluginSettings
                  app={activeApp()!}
                  provider={currentProvider()!}
                  session={props.session}
                  initial={initial()}
                  actionRevision={ext.revision()}
                  connected={connected}
                  update={props.update}
                  actions={
                    <ext.Actions slot="settings" plugin={plugin()} directory={[]} items={[]} />
                  }
                />
              )}
            </Show>
          </Match>
          <Match when={view() === 'page' && activeApp()}>
            <ext.Page
              app={activeApp()!}
              initialInput={pageInput()}
              onConsumedInitial={() => setPageInput('')}
            />
          </Match>
          <Match when={view() === 'mcp' && props.session.admin}>
            <McpSettings />
          </Match>
          <Match when={view() === 'preferences'}>
            <PreferencesPanel prefs={prefs()} apps={props.session.apps} save={save} />
          </Match>
          <Match when={view() === 'account'}>
            <Accounts session={props.session} />
          </Match>
          <Match when={view() === 'trash'}>
            <TrashPanel canDownload={props.session.rights.includes('download')} />
          </Match>
          <Match when={view() === 'jobs'}>
            <Tasks
              items={jobs()}
              reload={loadJobs}
              open={(out) => selectLocal(out.slice(0, -1))}
              result={ext.showResult}
            />
          </Match>
        </Switch>
      </main>
      <Show when={menu()} keyed>
        {(m) => <ContextMenu m={m} ctx={m.parent ? menuContext(() => m.parent!) : menuCtx} />}
      </Show>
      <Show when={focus()?.kind} keyed>
        {(kind) => <DialogContent kind={kind} />}
      </Show>
      <ext.Dialog />
      <Show when={notice()}>
        <div class="toast" role="status">
          <CircleCheck />
          <span>{notice()}</span>
          <button aria-label="关闭通知" onClick={() => setNotice('')}>
            <X />
          </button>
        </div>
      </Show>
    </div>
  );
}
