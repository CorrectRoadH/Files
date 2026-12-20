import {
  createEffect,
  createMemo,
  createSignal,
  For,
  Match,
  on,
  onCleanup,
  onMount,
  Show,
  Switch,
  type JSX,
} from 'solid-js';
import {
  Archive,
  ArrowDownToLine,
  ArrowUpFromLine,
  Check,
  ChevronsUpDown,
  CircleAlert,
  CircleCheck,
  ClipboardPaste,
  Cloud,
  Copy,
  FilePlus2,
  Folder,
  FolderPlus,
  HardDrive,
  History,
  Info,
  Link2,
  ListChecks,
  LogOut,
  Menu,
  Move,
  Pencil,
  Plug,
  Plus,
  Puzzle,
  RefreshCw,
  Scissors,
  Search,
  Settings2,
  Share2,
  Star,
  Trash2,
  Upload,
  UserRound,
  X,
} from 'lucide-solid';
import {
  json,
  mediaURL,
  message,
  request,
  saveAs,
  size,
  type App,
  type Connection,
  type Entry,
  type Job,
  type Provider,
  type Right,
  type Session,
} from './api';
import { Modal } from './ui';
import Catalog from './Catalog';
import PluginSettings, { type Remote } from './PluginSettings';
import { contributions } from './Contributions';
import { Browser, EntryIcon } from './Browser';
import {
  defaults,
  Destination,
  NameInput,
  PreferencesPanel,
  Tasks,
  type Preferences,
} from './Panels';
import Accounts from './identity/Accounts';
import { Shares, CreateShare } from './sharing/Shares';
import Viewer, { supportsMedia } from './media/Viewer';
import Editor, { isText } from './documents/Editor';
import { SearchPanel, ArchivePanel, InfoPanel } from './library/Library';
import TrashPanel from './trash/TrashPanel';
import Uploader, { droppedFiles, type Upload as UploadFile } from './uploads/Uploader';

type Page =
  | 'local'
  | 'remote'
  | 'plugins'
  | 'settings'
  | 'page'
  | 'trash'
  | 'account'
  | 'preferences'
  | 'shares'
  | 'jobs';
type Dialog =
  | 'upload'
  | 'search'
  | 'new'
  | 'mkdir'
  | 'rename'
  | 'move'
  | 'import'
  | 'trash'
  | 'info'
  | 'share'
  | 'editor'
  | 'history'
  | 'archive'
  | 'media'
  | 'preview';
type Focus = { kind: Dialog; items: Entry[]; uploads?: UploadFile[]; destination?: string[] };
type MenuState = { items: Entry[]; x: number; y: number };
type Clipboard = { directory: string[]; items: Entry[]; move: boolean };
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
  shares: '分享',
  jobs: '后台任务',
};
const scoped = (path: string[]) => path.map(encodeURIComponent).join('/');
const can = (entry: Entry, right: Right) => !!entry.rights?.includes(right);

export default function Workspace(props: {
  session: Session;
  update: (s: Session) => void;
  logout: () => void;
}) {
  const [view, setView] = createSignal<Page>('local');
  const [path, setPath] = createSignal<string[]>([]);
  const [entries, setEntries] = createSignal<Entry[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [prefs, setPrefs] = createSignal<Preferences>(defaults);
  const [filter, setFilter] = createSignal('');
  const [selected, setSelected] = createSignal<Entry[]>([]);
  const [menu, setMenu] = createSignal<MenuState>();
  const [focus, setFocus] = createSignal<Focus>();
  const [clipboard, setClipboard] = createSignal<Clipboard>();
  const [preview, setPreview] = createSignal<Preview>();
  const [remote, setRemote] = createSignal<Remote>();
  const [plugin, setPlugin] = createSignal('');
  const [initial, setInitial] = createSignal('');
  const [sidebar, setSidebar] = createSignal(false);
  const [add, setAdd] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [jobs, setJobs] = createSignal<Job[]>([]);
  const [uploadBusy, setUploadBusy] = createSignal(false);
  const local = () => view() === 'local';
  const files = () => local() || view() === 'remote';
  const rootLabel = () => remote()?.location.label || '本地文件';
  const activeApp = () => props.session.apps.find((a) => a.id === plugin() && a.enabled);
  const currentProvider = () => props.session.providers.find((p) => p.id === plugin() && p.enabled);
  const enabled = () => props.session.providers.filter((p) => p.manifest && p.enabled);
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
  const writable = () => local() && props.session.rights.includes('write');
  const removable = () =>
    local() && props.session.rights.includes('delete') && !props.session.restricted;
  const pathOf = (e: Entry) => [...path(), e.name];
  const activeJobs = () => jobs().filter((j) => ['queued', 'running'].includes(j.status));
  const visible = createMemo(() => {
    const q = filter().toLowerCase().trim(),
      p = prefs();
    return entries()
      .filter((e) => (p.hidden || !e.name.startsWith('.')) && e.name.toLowerCase().includes(q))
      .sort(
        (a, b) =>
          Number(b.directory) - Number(a.directory) ||
          (p.descending ? -1 : 1) *
            (p.sort === 'size'
              ? a.size - b.size
              : p.sort === 'modified'
                ? (a.modified || 0) - (b.modified || 0)
                : a.name.localeCompare(b.name, 'zh-CN', { numeric: true, sensitivity: 'base' })),
      );
  });
  let pending: AbortController | undefined;
  const life = new AbortController();
  let noticeTimer: number | undefined, idleTimer: number | undefined, jobTimer: number | undefined;
  let anchor = '',
    dragging: Clipboard | undefined;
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
  );
  let saving = Promise.resolve();
  function save(changes: Partial<Preferences>) {
    const next = { ...prefs(), ...changes };
    setPrefs(next);
    saving = saving
      .then(() => json<Preferences>('workspace/save', next, life.signal))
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
  function dialog(kind: Dialog, items: Entry[] = []) {
    setMenu();
    setAdd(false);
    setFocus({ kind, items });
  }
  function pick(entry: Entry, event?: MouseEvent) {
    if (event?.shiftKey && anchor) {
      const a = visible().findIndex((e) => e.name === anchor),
        b = visible().indexOf(entry);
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
  let main!: HTMLElement;
  let navList!: HTMLDivElement;
  function clearView() {
    if (main) main.scrollTop = 0;
    cancel();
    clearTimeout(idleTimer);
    ext.clear();
    closeDialog(true);
    clear();
    setFilter('');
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
    navigate('settings', id, connection);
  }
  function idle() {
    clearTimeout(idleTimer);
    if (remote() && Object.keys(remote()!.secrets).length) {
      idleTimer = window.setTimeout(() => {
        const r = remote();
        if (r) {
          configure(r.provider.id, r.location.id);
          notify('连接闲置超过 5 分钟，临时密码已清除');
        }
      }, 300000);
    }
  }
  function connected(next: Remote, rows: Entry[]) {
    clearView();
    setRemote(next);
    setPlugin(next.provider.id);
    setView('remote');
    setEntries(rows);
    history.replaceState(null, '', '#/settings/' + encodeURIComponent(next.provider.id));
    idle();
  }
  async function connect(provider: Provider, loc: Connection) {
    if (!loc.savedSecret) {
      configure(provider.id, loc.id);
      return;
    }
    await run(async (signal) => {
      try {
        const rows = await json<Entry[]>(
          'providers/' + provider.id + '/list',
          { id: loc.id, revision: provider.revision },
          signal,
        );
        if (!signal.aborted) connected({ provider, location: loc, secrets: {} }, rows);
      } catch (e) {
        if (!signal.aborted) {
          configure(provider.id, loc.id);
          alert(e);
        }
      }
    });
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
    if (changed) main.scrollTop = 0;
    setEntries(rows);
    setPath(dir);
    setFilter('');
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
    await run(async (signal) => {
      const rows = await json<Entry[]>(
        local() ? 'providers/local/list' : 'providers/' + remote()!.provider.id + '/list',
        local() ? { path: next } : remoteBody(next),
        signal,
      );
      if (signal.aborted) return;
      applyRows(next, rows, push);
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
  function download(entry: Entry) {
    if (local()) {
      const a = document.createElement('a');
      a.href = mediaURL('download', pathOf(entry));
      a.download = entry.name;
      a.click();
      return;
    }
    void readRemote(entry, true);
  }
  function downloadMany(items: Entry[]) {
    if (local()) {
      items.forEach(download);
      return;
    }
    const r = remote();
    if (!r) return;
    if (items.some((entry) => entry.size > 32 * 1024 * 1024)) {
      setError('远程文件读取上限为 32 MiB');
      return;
    }
    void run(async (signal) => {
      for (const entry of items) {
        if (signal.aborted) return;
        const response = await request(
          'providers/' + r.provider.id + '/read',
          remoteBody(pathOf(entry), entry),
          signal,
        );
        const blob = await response.blob();
        if (signal.aborted) return;
        saveAs(blob, entry.name);
      }
    });
  }
  async function readRemote(entry: Entry, downloadIt = false) {
    const r = remote();
    if (!r) return;
    if (entry.size > 32 * 1024 * 1024) {
      setError('远程文件读取上限为 32 MiB');
      return;
    }
    await run(async (signal) => {
      const response = await request(
        'providers/' + r.provider.id + '/read',
        remoteBody(pathOf(entry), entry),
        signal,
      );
      const blob = await response.blob();
      if (signal.aborted) return;
      if (downloadIt) {
        saveAs(blob, entry.name);
        return;
      }
      const type = entry.name.split('.').at(-1)?.toLowerCase() || '';
      if (['jpg', 'jpeg', 'png', 'webp', 'gif', 'avif', 'bmp'].includes(type)) {
        setPreview({
          url: URL.createObjectURL(
            blob.slice(0, blob.size, 'image/' + (type === 'jpg' ? 'jpeg' : type)),
          ),
        });
      } else if (isText(entry.name) && entry.size <= 4 * 1024 * 1024) {
        const text = await blob.text();
        if (signal.aborted) return;
        setPreview({ text });
      } else setPreview({ text: '此格式暂不支持远程预览，可下载或复制到本地打开。' });
      dialog('preview', [entry]);
    });
  }
  async function openEntry(entry: Entry, forceHere = false) {
    setMenu();
    if (entry.directory) {
      await list(pathOf(entry));
      return;
    }
    if (!local()) {
      await readRemote(entry);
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
      if ((await ext.open(entry, path(), signal)) || signal.aborted) return;
      history.replaceState(null, '', url);
      const name = entry.name;
      if (supportsMedia(name)) dialog('media', [entry]);
      else if (/\.(zip|tar|tar\.gz|tgz|7z|rar)$/i.test(name)) dialog('archive', [entry]);
      else if (isText(name) && entry.size <= 4 * 1024 * 1024) dialog('editor', [entry]);
      else dialog('info', [entry]);
    });
  }
  function zip(items: Entry[]) {
    setMenu();
    void run(async (signal) => {
      const blob = await (
        await request('library/zip', { paths: items.map(pathOf) }, signal)
      ).blob();
      if (!signal.aborted) saveAs(blob, 'Files.zip');
    });
  }
  async function transfer(clip: Clipboard, dest: string[]) {
    const { directory, items, move } = clip;
    if (!local()) {
      const r = remote()!;
      for (const item of items) {
        await json(
          'providers/' + r.provider.id + '/import',
          { ...remoteBody([...directory, item.name], item), destination: dest },
          life.signal,
        );
      }
      notify('已复制到本地文件 / ' + dest.join(' / '));
      return;
    }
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

  let loadingJobs = false,
    refreshJobsAgain = false;
  async function loadJobs() {
    if (loadingJobs) {
      refreshJobsAgain = true;
      return;
    }
    loadingJobs = true;
    clearTimeout(jobTimer);
    try {
      const next = await json<Job[]>('jobs/list', {}, life.signal);
      if (life.signal.aborted) return;
      const completed = next.filter(
        (j) =>
          !['running', 'queued'].includes(j.status) &&
          !jobs().some((old) => old.id === j.id && old.status === j.status),
      );
      if (completed.length && jobsInitialized) {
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
      if (!life.signal.aborted && (refreshJobsAgain || activeJobs().length || view() === 'jobs')) {
        jobTimer = window.setTimeout(
          () => void loadJobs(),
          refreshJobsAgain ? 20 : activeJobs().length ? 850 : 5000,
        );
      }
      refreshJobsAgain = false;
    }
  }
  let jobsInitialized = false;
  async function logout() {
    try {
      await json('logout');
      clearView();
      props.logout();
    } catch (e) {
      alert(e);
    }
  }
  function shortcut(e: KeyboardEvent) {
    idle();
    if (e.key === 'Escape') {
      if (e.isComposing || document.querySelector('dialog[open]') || e.defaultPrevented) return;
      if (menu()) setMenu();
      else if (focus()) closeDialog();
      else if (add()) setAdd(false);
      else if (sidebar()) setSidebar(false);
      else if (busy()) cancel();
      else clear();
      return;
    }
    if (
      !files() ||
      focus() ||
      menu() ||
      e.isComposing ||
      (e.target instanceof Element &&
        e.target.closest('input,textarea,select,[contenteditable],dialog'))
    )
      return;
    const key = e.key.toLowerCase(),
      hot = e.ctrlKey || e.metaKey,
      items = selected();
    if (hot && key === 'a') {
      e.preventDefault();
      selectAll();
      return;
    }
    if (['arrowdown', 'arrowup', 'home', 'end'].includes(key)) {
      const listRows = visible();
      if (!listRows.length) return;
      e.preventDefault();
      const currentName = anchor || items.at(-1)?.name || '';
      const currentIndex = listRows.findIndex((r) => r.name === currentName);
      let nextIndex = 0;
      if (key === 'home') nextIndex = 0;
      else if (key === 'end') nextIndex = listRows.length - 1;
      else if (key === 'arrowdown')
        nextIndex = currentIndex < 0 ? 0 : Math.min(listRows.length - 1, currentIndex + 1);
      else
        nextIndex =
          currentIndex < 0 ? listRows.length - 1 : Math.max(0, currentIndex - 1);
      const target = listRows[nextIndex];
      if (e.shiftKey && anchor) {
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
      return;
    }
    if (key === 'backspace' && path().length) {
      e.preventDefault();
      void list(path().slice(0, -1));
      return;
    }
    if (key === 'enter' && items.length === 1 && !(e.target as Element)?.closest('button:not(.check)')) {
      e.preventDefault();
      void openEntry(items[0]);
      return;
    }
    if (!local()) return;
    if (hot && key === 'k') {
      e.preventDefault();
      dialog('search');
      return;
    }
    if (hot && (key === 'c' || key === 'x') && items.length) {
      e.preventDefault();
      copyItems(items, key === 'x');
      return;
    }
    if (hot && key === 'v' && clipboard() && writable()) {
      e.preventDefault();
      void transfer(clipboard()!, path()).catch(alert);
      return;
    }
    if (key === 'f2' && items.length === 1 && can(items[0], 'delete') && can(items[0], 'write'))
      dialog('rename', items);
    if (key === 'delete' && items.length && removable()) dialog('trash', items);
  }
  function copyItems(items: Entry[], move: boolean) {
    setClipboard({ items, directory: path(), move });
    setMenu();
    notify((move ? '已剪切 ' : '已复制 ') + items.length + ' 项，可在目标文件夹粘贴');
  }
  function externalClick(e: PointerEvent) {
    const target = e.target as Element;
    if (!target.closest('.context-menu')) setMenu();
    if (!target.closest('.create-menu')) setAdd(false);
    idle();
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
        if (invalidView) {
          navigate('local');
        }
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
  // After connecting from a settings page the location may be far above
  // the scrolled menu. Recheck when the mobile drawer becomes visible too.
  createEffect(
    on([view, plugin, remote, sidebar], () => {
      const active = navList.querySelector('button[aria-current]');
      active?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
    }),
  );
  function applyHash() {
    const [page, ...parts] = location.hash.replace(/^#\/?/, '').split('/');
    const app = props.session.apps.find((a) => a.enabled && a.id === parts[0]);
    if ((page === 'settings' || page === 'page') && app) {
      navigate(page, app.id, '', false);
      return;
    }
    if (
      (page === 'plugins' && props.session.admin) ||
      page === 'jobs' ||
      page === 'shares' ||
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
  let interval: number | undefined;
  onMount(async () => {
    window.addEventListener('keydown', shortcut);
    window.addEventListener('pagehide', hide);
    window.addEventListener('popstate', applyHash);
    document.addEventListener('pointerdown', externalClick);
    document.addEventListener('visibilitychange', checkSession);
    interval = window.setInterval(checkSession, 45000);
    try {
      setPrefs(await json<Preferences>('workspace/preferences', {}, life.signal));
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
    clearTimeout(idleTimer);
    clearTimeout(jobTimer);
    window.removeEventListener('keydown', shortcut);
    window.removeEventListener('pagehide', hide);
    window.removeEventListener('popstate', applyHash);
    document.removeEventListener('pointerdown', externalClick);
    document.removeEventListener('visibilitychange', checkSession);
    if (preview()?.url) URL.revokeObjectURL(preview()!.url!);
  });

  function MenuActions(p: { items: Entry[]; compact?: boolean }) {
    const many = () => p.items.length > 1,
      one = () => p.items[0];
    const any = () => p.items.length > 0;
    const all = (right: Right) => local() && p.items.every((e) => can(e, right));
    const downloadOK = () =>
      local() ? all('download') : p.items.every((e) => !e.directory && e.size <= 32 * 1024 * 1024);
    const zipped = () => local() && (p.items.some((x) => x.directory) || (many() && !prefs().separate));

    return (
      <>
        <Show
          when={any()}
          fallback={
            <>
              <Show when={writable()}>
                <button onClick={() => dialog('new')}>
                  <FilePlus2 />
                  新建文件
                </button>
                <button onClick={() => dialog('mkdir')}>
                  <FolderPlus />
                  新建文件夹
                </button>
                <button onClick={() => dialog('upload')}>
                  <Upload />
                  上传
                </button>
                <Show when={clipboard()}>
                  <button
                    onClick={() => {
                      setMenu();
                      void transfer(clipboard()!, path()).catch(alert);
                    }}
                  >
                    <ClipboardPaste />
                    粘贴
                  </button>
                </Show>
              </Show>
              <button
                onClick={() => {
                  setMenu();
                  reload();
                }}
              >
                <RefreshCw />
                刷新
              </button>
              <Show when={local()}>
                <button onClick={() => dialog('info')}>
                  <Info />
                  当前位置详情
                </button>
                <ext.Actions
                  slot="background"
                  directory={path()}
                  items={[]}
                  done={() => setMenu()}
                />
              </Show>
            </>
          }
        >
          <Show when={!many() && !p.compact}>
            <button onClick={() => void openEntry(one())}>
              <Folder />
              打开
            </button>
          </Show>
          <Show when={downloadOK() && (!zipped() || !props.session.restricted)}>
            <button
              onClick={() => {
                setMenu();
                if (zipped()) zip(p.items);
                else downloadMany(p.items);
              }}
            >
              <ArrowDownToLine />
              {zipped() ? '下载 ZIP' : '下载'}
            </button>
          </Show>
          <Show
            when={
              many() &&
              local() &&
              downloadOK() &&
              !props.session.restricted &&
              !p.items.some((x) => x.directory)
            }
          >
            <button
              onClick={() => {
                setMenu();
                if (zipped()) downloadMany(p.items);
                else zip(p.items);
              }}
            >
              <Archive />
              {zipped() ? '分别下载' : '下载 ZIP'}
            </button>
          </Show>
          <Show when={downloadOK() && (!local() || writable())}>
            <button onClick={() => dialog('import', p.items)}>
              <Copy />
              {local() ? '复制到…' : '复制到本地'}
            </button>
          </Show>
          <Show when={all('delete') && writable() && downloadOK()}>
            <button onClick={() => dialog('move', p.items)}>
              <Move />
              移动到…
            </button>
            <Show when={!many() && !p.compact}>
              <button onClick={() => dialog('rename', p.items)}>
                <Pencil />
                重命名
              </button>
            </Show>
          </Show>
          <Show when={!p.compact && local() && downloadOK()}>
            <button onClick={() => copyItems(p.items, false)}>
              <Copy />
              复制
            </button>
            <Show when={all('delete') && writable()}>
              <button onClick={() => copyItems(p.items, true)}>
                <Scissors />
                剪切
              </button>
            </Show>
          </Show>
          <Show when={local() && !many()}>
            <Show when={one().directory}>
              <button
                onClick={() => {
                  star(pathOf(one()));
                  setMenu();
                }}
              >
                <Star />
                {isFavorite(pathOf(one())) ? '取消收藏' : '收藏'}
              </button>
            </Show>
            <Show when={downloadOK() && !props.session.restricted}>
              <button onClick={() => dialog('share', p.items)}>
                <Share2 />
                分享
              </button>
            </Show>
            <button onClick={() => dialog('info', p.items)}>
              <Info />
              详细信息
            </button>
            <Show when={!one().directory && downloadOK() && isText(one().name)}>
              <button onClick={() => dialog('history', p.items)}>
                <History />
                历史版本
              </button>
            </Show>
          </Show>
          <Show when={local() && downloadOK()}>
            <ext.Actions
              slot={p.compact ? ['selection', 'toolbar'] : many() ? 'selection' : 'menu'}
              items={p.items}
              directory={path()}
              done={() => setMenu()}
            />
          </Show>
          <Show when={all('delete') && removable()}>
            <button class="subtle-danger" onClick={() => dialog('trash', p.items)}>
              <Trash2 />
              移入回收站
            </button>
          </Show>
        </Show>
      </>
    );
  }
  function ContextMenu(p: { m: MenuState }) {
    let el!: HTMLDivElement;
    onMount(() => {
      const width = el.offsetWidth,
        height = el.offsetHeight;
      el.style.left = Math.max(8, Math.min(window.innerWidth - width - 10, p.m.x)) + 'px';
      el.style.top = Math.max(8, Math.min(window.innerHeight - height - 10, p.m.y)) + 'px';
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
          buttons[
            (i + (e.key === 'ArrowDown' ? 1 : -1) + buttons.length) % buttons.length
          ]?.focus();
        }}
      >
        <MenuActions items={p.m.items} />
      </div>
    );
  }

  function DialogContent(p: { kind: Dialog }) {
    const current = () => focus();
    const items = () => current()?.items || [];
    const entry = () => {
      const item = items()[0];
      if (!item) return undefined;
      return local() ? entries().find((e) => e.name === item.name) || item : item;
    };
    const mode = p.kind;
    const [problem, setProblem] = createSignal('');
    const openPath = () => {
      const e = entry();
      return e ? pathOf(e) : path();
    };
    const extra = (slot: 'inspector' | 'preview') => (
      <div class="actions">
        <Show when={entry() && local() && can(entry()!, 'download')}>
          <Show when={!entry()?.directory}>
            <button title="下载" onClick={() => download(entry()!)}>
              <ArrowDownToLine />
            </button>
          </Show>
          <ext.Actions slot={slot} items={entry() ? [entry()!] : []} directory={path()} />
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
              const next = [...path(), name];
              if (mode === 'new') await json('documents/create', { path: next, text: '' });
              else if (mode === 'mkdir') await json('providers/local/mkdir', { path: next });
              else {
                const oldPath = openPath();
                await json('providers/local/move', { path: oldPath, destination: next });
                if (prefs().favorites.some((f) => f.length >= oldPath.length && oldPath.every((s, i) => f[i] === s))) {
                  save({
                    favorites: prefs().favorites.map((f) =>
                      f.length >= oldPath.length && oldPath.every((s, i) => f[i] === s)
                        ? [...next, ...f.slice(oldPath.length)]
                        : f,
                    ),
                  });
                }
              }
              reload();
            }}
          />
        );
      case 'upload':
        return (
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
        );
      case 'move':
      case 'import':
        return (
          <Destination
            title={(mode === 'move' ? '移动' : '复制') + ' ' + items().length + ' 项到本地文件'}
            initial={local() ? path() : []}
            close={() => closeDialog()}
            onChoose={(dest) =>
              transfer({ items: items(), directory: path(), move: mode === 'move' }, dest)
            }
          />
        );
      case 'trash':
        return (
          <Modal title="移入回收站" onClose={() => closeDialog()}>
            <div class="stack">
              <p>
                {items().length > 1 ? '选中的 ' + items().length + ' 项' : entry()?.name}{' '}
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
                        if (prefs().favorites.some((f) => f.length >= target.length && target.every((s, i) => f[i] === s))) {
                          save({
                            favorites: prefs().favorites.filter(
                              (f) => !(f.length >= target.length && target.every((s, i) => f[i] === s)),
                            ),
                          });
                        }
                        reload();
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
      case 'media':
        return (
          <Show when={entry()}>
            {(e) => (
              <Viewer
                entry={e()}
                entries={visible().filter((item) => can(item, 'download'))}
                directory={path()}
                onOpen={(next) => {
                  history.replaceState(null, '', '#/open/' + scoped(pathOf(next)));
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
              <Match when={mode === 'search'}>
                <SearchPanel {...common()} />
              </Match>
              <Match when={mode === 'info'}>
                <InfoPanel {...common()} />
              </Match>
              <Match when={mode === 'archive'}>
                <ArchivePanel {...common()} />
              </Match>
              <Match when={mode === 'share'}>
                <CreateShare
                  path={openPath()}
                  directory={!!entry()?.directory}
                  onClose={() => closeDialog()}
                />
              </Match>
            </Switch>
          </div>
        );
    }
  }
  function Nav(p: { page: Page; label: string; icon: JSX.Element; id?: string; count?: number }) {
    const active = () => view() === p.page && (!p.id || p.id === plugin());
    return (
      <button
        classList={{ active: active() }}
        aria-current={active() ? 'page' : undefined}
        onClick={() => navigate(p.page, p.id)}
      >
        {p.icon}
        <span>{p.label}</span>
        <Show when={p.count}>
          <b>{p.count}</b>
        </Show>
      </button>
    );
  }
  return (
    <div class="app" classList={{ 'show-nav': sidebar() }}>
      <Show when={sidebar()}>
        <button class="shade" aria-label="关闭导航" onClick={() => setSidebar(false)} />
      </Show>
      <aside class="side">
        <div class="brand">
          <img src="/files.svg" width="31" height="31" alt="" />
          <h1>Files</h1>
          <button class="mobile-only" aria-label="收起侧栏" onClick={() => setSidebar(false)}>
            <X />
          </button>
        </div>
        <div class="side-scroll" ref={navList}>
          <section class="side-card">
            <small>位置</small>
            <Nav page="local" icon={<HardDrive />} label="本地文件" />
            <For each={enabled().filter((p) => p.manifest?.provider)}>
              {(provider) => (
                <For
                  each={provider.locations}
                  fallback={
                    <button onClick={() => configure(provider.id)}>
                      <Cloud />
                      <span>{provider.label}</span>
                      <Plus />
                    </button>
                  }
                >
                  {(location) => (
                    <button
                      classList={{ active: remote()?.location.id === location.id }}
                      aria-current={remote()?.location.id === location.id ? 'location' : undefined}
                      title={provider.label + ' · ' + location.label}
                      onClick={() => void connect(provider, location)}
                    >
                      <Cloud />
                      <span>{location.label}</span>
                      <Show when={remote()?.location.id === location.id}>
                        <i />
                      </Show>
                    </button>
                  )}
                </For>
              )}
            </For>
          </section>
          <Show when={prefs().favorites.length}>
            <section class="side-card">
              <small>收藏</small>
              <For each={prefs().favorites}>
                {(dir) => (
                  <div class="fav-row">
                    <button
                      title={dir.join(' / ')}
                      onClick={() => selectLocal(dir)}
                      onDragOver={(e) => e.preventDefault()}
                      onDrop={(e) => void drop(e, dir)}
                    >
                      <Star />
                      <span>{dir.at(-1)}</span>
                    </button>
                    <button
                      class="fav-remove"
                      title="移除收藏"
                      aria-label={'取消收藏 ' + dir.join(' / ')}
                      onClick={(e) => {
                        e.stopPropagation();
                        star(dir);
                      }}
                    >
                      <X />
                    </button>
                  </div>
                )}
              </For>
            </section>
          </Show>
          <section class="side-card">
            <small>工作区</small>
            <Nav page="shares" label="分享" icon={<Link2 />} />
            <Nav page="jobs" label="后台任务" icon={<ListChecks />} count={activeJobs().length} />
            <Show when={props.session.rights.includes('delete') && !props.session.restricted}>
              <Nav page="trash" label="回收站" icon={<Trash2 />} />
            </Show>
            <For each={props.session.apps.filter((a) => a.page && a.enabled)}>
              {(app) => <Nav page="page" id={app.id} label={app.page!} icon={<Puzzle />} />}
            </For>
          </section>
          <section class="side-card">
            <small>设置</small>
            <Nav page="preferences" label="偏好设置" icon={<Settings2 />} />
            <Show when={props.session.admin}>
              <Nav page="plugins" label="插件" icon={<Plug />} />
              <For each={enabled().filter((p) => p.configurable)}>
                {(provider) => (
                  <Nav
                    page="settings"
                    id={provider.id}
                    label={provider.label + ' 设置'}
                    icon={<Settings2 />}
                  />
                )}
              </For>
            </Show>
          </section>
        </div>
        <div class="identity-bar">
          <button
            class="profile"
            classList={{ active: view() === 'account' }}
            onClick={() => navigate('account')}
            aria-label="账号与安全"
          >
            <div class="avatar">{props.session.user.slice(0, 1).toUpperCase()}</div>
            <div>
              <span>{props.session.user}</span>
              <small>{props.session.admin ? '管理员' : '个人账号'}</small>
            </div>
          </button>
          <button title="退出登录" aria-label="退出登录" onClick={() => void logout()}>
            <LogOut />
          </button>
        </div>
      </aside>
      <main class="workspace" classList={{ 'is-browser': files() }} ref={main}>
        <Show when={!files()}>
          <header class="topbar">
            <div class="page-title">
              <button class="mobile-only" aria-label="打开侧栏" onClick={() => setSidebar(true)}>
                <Menu />
              </button>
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
              favorite={isFavorite(path())}
              leading={
                <>
                  <button
                    class="mobile-only"
                    aria-label="打开侧栏"
                    onClick={() => setSidebar(true)}
                  >
                    <Menu />
                  </button>
                  <Show when={busy()}>
                    <button onClick={cancel}>取消</button>
                  </Show>
                </>
              }
              trailing={
                <div class="header-actions">
                  <Show when={writable()}>
                    <div class="create-menu">
                      <button class="secondary" aria-expanded={add()} onClick={() => setAdd(!add())}>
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
                      <button
                        class="secondary"
                        onClick={() => configure(r().provider.id, r().location.id)}
                      >
                        <Settings2 />
                        断开并设置
                      </button>
                    )}
                  </Show>
                </div>
              }
              filter={(q) => {
                setFilter(q);
                clear();
              }}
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
              search={() => dialog('search')}
              drag={drag}
              drop={drop}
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
                  <MenuActions items={selected()} compact />
                </Show>
              }
            />
          </Match>
          <Match when={view() === 'plugins' && props.session.admin}>
            <Catalog session={props.session} update={props.update} configure={configure} />
          </Match>
          <Match when={view() === 'settings' && activeApp() && currentProvider()}>
            <Show when={plugin() + '|' + initial()} keyed>
              {(_key) => (
                <PluginSettings
                  app={activeApp()!}
                  provider={currentProvider()!}
                  session={props.session}
                  initial={initial()}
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
            <ext.Page app={activeApp()!} />
          </Match>
          <Match when={view() === 'preferences'}>
            <PreferencesPanel prefs={prefs()} save={save} />
          </Match>
          <Match when={view() === 'account'}>
            <Accounts session={props.session} />
          </Match>
          <Match when={view() === 'shares'}>
            <Shares session={props.session} />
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
        {(m) => <ContextMenu m={m} />}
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
