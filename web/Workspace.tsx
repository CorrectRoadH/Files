import { createSignal, createMemo, For, Show, onCleanup, onMount } from 'solid-js';
import {
  Trash2,
  ArrowDownToLine,
  ArrowLeft,
  ChevronRight,
  CircleCheck,
  Cloud,
  Copy,
  File,
  Folder,
  HardDrive,
  LogOut,
  Plug,
  RefreshCw,
  Search,
  Settings,
  X,
} from 'lucide-solid';
import { json, request, type Session, type Entry, type Profile } from './api';

import Catalog from './Catalog';
import { ItemActions, LocalActions, Trash } from './LocalActions';
const defaults = (): Profile => ({ host: '', port: 445, user: '', domain: '', share: '' });
const size = (n: number) =>
  n < 1024
    ? n + ' B'
    : n < 1048576
      ? (n / 1024).toFixed(1) + ' KB'
      : (n / 1048576).toFixed(1) + ' MB';
const limit = 32 * 1024 * 1024;
const imageType = (name: string) =>
  (
    ({
      jpg: 'image/jpeg',
      jpeg: 'image/jpeg',
      png: 'image/png',
      gif: 'image/gif',
      webp: 'image/webp',
    }) as Record<string, string>
  )[name.split('.').pop()!.toLowerCase()];
const previewable = (e: Entry) =>
  e.size <= 4 * 1024 * 1024 &&
  (imageType(e.name) || /\.(txt|md|csv|json|log|ini|ts|js|css|xml|html|go|py)$/i.test(e.name));
export default function Workspace(props: {
  session: Session;
  update: (s: Session) => void;
  logout: () => void;
}) {
  const [view, setView] = createSignal('local');
  const smb = () => props.session.providers.find((p) => p.id === 'smb')!;
  const [profile, setProfile] = createSignal(smb().profile || defaults());
  const [password, setPassword] = createSignal('');
  const [path, setPath] = createSignal<string[]>([]);
  const [entries, setEntries] = createSignal<Entry[]>([]);
  const [query, setQuery] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [preview, setPreview] = createSignal<{ name: string; url?: string; text?: string }>();
  const [operation, setOperation] = createSignal<'copy' | 'move'>('copy');
  const [copy, setCopy] = createSignal<Entry>();
  const [destination, setDestination] = createSignal<string[]>([]);
  const [folders, setFolders] = createSignal<Entry[]>([]);
  const [connected, setConnected] = createSignal(false);

  const title = () =>
    view() === 'trash'
      ? '回收站'
      : view() === 'plugins'
        ? '插件管理'
        : view() === 'settings'
          ? 'SMB 设置'
          : view() === 'local'
            ? '本地文件'
            : profile().share;
  const visible = createMemo(() =>
    entries()
      .filter((e) => e.name.toLowerCase().includes(query().trim().toLowerCase()))
      .sort(
        (a, b) =>
          Number(b.directory) - Number(a.directory) ||
          a.name.localeCompare(b.name, 'zh', { numeric: true })
      )
  );
  let timer: number | undefined;
  let controller: AbortController | undefined;
  const closePreview = () => {
    if (preview()?.url) URL.revokeObjectURL(preview()!.url!);
    setPreview(undefined);
  };
  const cancel = () => {
    controller?.abort();
    setBusy(false);
  };
  function clear() {
    cancel();
    clearTimeout(timer);
    setPassword('');
    setConnected(false);
    closePreview();
    setCopy(undefined);
    setNotice('');
    setError('');
    setEntries([]);
    setQuery('');
    setPath([]);
  }
  function idle() {
    clearTimeout(timer);
    if (password())
      timer = window.setTimeout(() => {
        clear();
        setView('settings');
        setNotice('连接已结束，请重新输入密码。');
      }, 300000);
  }
  async function run(fn: (signal: AbortSignal) => Promise<void>) {
    cancel();
    const current = (controller = new AbortController());
    setBusy(true);
    setError('');
    setNotice('');
    try {
      await fn(current.signal);
    } catch (e) {
      if (!current.signal.aborted) setError((e as Error).message);
    } finally {
      if (controller === current) setBusy(false);
    }
  }
  const connection = () => ({ profile: profile(), password: password() });
  const body = (e: Entry) => ({
    path: [...path(), e.name],
    size: e.size,
    ...(view() === 'smb' ? connection() : {}),
  });
  function list(next: string[], source = view()) {
    return run(async (signal) => {
      const result = await json<Entry[]>(
        'providers/' + source + '/list',
        { path: next, ...(source === 'smb' ? connection() : {}) },
        signal
      );
      if (signal.aborted) return;
      setView(source);
      setEntries(result);
      setPath(next);
      setQuery('');
      setConnected(source === 'smb');
      idle();
    });
  }
  function go(to: string) {
    clear();
    setProfile(smb().profile || defaults());
    setView(to === 'smb' ? 'settings' : to);
    setOperation('copy');
    if (to === 'local') void list([], 'local');
  }
  async function change(action: string) {
    await run(async (signal) => {
      const session = await json<Session>(
        'providers/smb/' + action,
        action === 'save'
          ? { profile: profile() }
          : action === 'enable'
            ? { enabled: !smb().enabled }
            : {},
        signal
      );
      if (signal.aborted) return;
      props.update(session);
      setProfile(smb().profile || defaults());
      if (action !== 'save') setPassword('');
      setNotice(
        action === 'save'
          ? '已保存连接参数，密码不会保存。'
          : action === 'forget'
            ? '已删除连接配置。'
            : '插件状态已更新。'
      );
    });
  }
  function read(e: Entry, download = false) {
    return run(async (signal) => {
      const response = await request('providers/' + view() + '/read', body(e), signal);
      const blob = await response.blob();
      if (signal.aborted) return;
      if (download) {
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = e.name;
        a.click();
        setTimeout(() => URL.revokeObjectURL(a.href), 10000);
      } else if (imageType(e.name)) {
        setPreview({
          name: e.name,
          url: URL.createObjectURL(blob.slice(0, blob.size, imageType(e.name))),
        });
      } else {
        const text = await blob.text();
        if (!signal.aborted) setPreview({ name: e.name, text });
      }
    });
  }
  function choose(e: Entry, next: string[]) {
    return run(async (signal) => {
      const result = await json<Entry[]>('providers/local/list', { path: next }, signal);
      if (signal.aborted) return;
      setFolders(result.filter((f) => f.directory));
      setDestination(next);
      setCopy(e);
    });
  }
  function importFile(e: Entry) {
    return run(async (signal) => {
      const moving = operation() === 'move';
      await json(
        'providers/' + view() + (moving ? '/move' : '/import'),
        { ...body(e), destination: moving ? [...destination(), e.name] : destination() },
        signal
      );
      if (signal.aborted) return;
      setCopy(undefined);
      if (view() === 'local') await list(path());
      setNotice(
        (moving ? '已移动' : '已复制') + '到本地文件 / ' + [...destination(), e.name].join(' / ')
      );
    });
  }
  const pagehide = () => {
    clear();
    setView('plugins');
  };
  onMount(() => {
    window.addEventListener('pagehide', pagehide);
    void list([]);
  });
  onCleanup(() => {
    window.removeEventListener('pagehide', pagehide);
    clear();
  });
  const feedback = () => (
    <>
      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <Show when={notice()}>
        <p class="notice">
          <CircleCheck size={16} />
          {notice()}
        </p>
      </Show>
    </>
  );
  return (
    <div
      class="app"
      onPointerDown={idle}
      onKeyDown={(e) => {
        idle();
        if (e.key === 'Escape') {
          cancel();
          setCopy(undefined);
          closePreview();
        }
      }}
    >
      <aside>
        <h1>
          <img width="30" height="30" src="/files.svg" alt="" />
          Files
        </h1>
        <small>位置</small>
        <For each={props.session.providers.filter((p) => p.enabled)}>
          {(p) => (
            <button
              classList={{ active: view() === p.id || (p.id === 'smb' && view() === 'settings') }}
              onClick={() => go(p.id)}
            >
              {p.id === 'local' ? <HardDrive /> : <Cloud />}
              <span>
                {p.configurable
                  ? connected()
                    ? profile().share
                    : p.profile?.share || p.label
                  : p.label}
              </span>
              <Show when={p.configurable && connected()}>
                <i />
              </Show>
            </button>
          )}
        </For>
        <button classList={{ active: view() === 'trash' }} onClick={() => go('trash')}>
          <Trash2 />
          回收站
        </button>
        <small>管理</small>
        <button classList={{ active: view() === 'plugins' }} onClick={() => go('plugins')}>
          <Plug />
          插件
        </button>
        <Show when={smb().enabled}>
          <button onClick={() => go('settings')}>
            <Settings />
            SMB 设置
          </button>
        </Show>
        <footer>
          <span>{props.session.user}</span>
          <button
            aria-label="退出登录"
            onClick={() =>
              run(async (signal) => {
                await json('logout', {}, signal);
                props.logout();
              })
            }
          >
            <LogOut />
          </button>
        </footer>
      </aside>
      <main aria-busy={busy()}>
        <header>
          <h2>{title()}</h2>
          <Show when={view() === 'local'}>
            <LocalActions path={path()} busy={busy()} run={run} reload={() => list(path())} />
          </Show>
          <Show when={busy()}>
            <button onClick={cancel}>取消</button>
          </Show>
        </header>
        <Show when={!copy()}>{feedback()}</Show>
        <Show when={view() === 'plugins'}>
          <Catalog
            providers={props.session.providers}
            busy={busy()}
            toggle={() => change('enable')}
            configure={() => go('settings')}
          />
        </Show>
        <Show when={view() === 'trash'}>
          <Trash />
        </Show>
        <Show when={view() === 'settings'}>
          <form
            class="panel"
            onSubmit={(e) => {
              e.preventDefault();
              void list([], 'smb');
            }}
          >
            <fieldset disabled={busy()}>
              <div class="pair">
                <label>
                  服务器地址
                  <input
                    required
                    placeholder="nas.example.com"
                    value={profile().host}
                    onInput={(e) => {
                      setPassword('');
                      setProfile({ ...profile(), host: e.currentTarget.value.trim() });
                    }}
                  />
                </label>
                <label>
                  端口
                  <input
                    type="number"
                    min="1"
                    max="65535"
                    required
                    value={profile().port}
                    onInput={(e) => {
                      setPassword('');
                      setProfile({ ...profile(), port: +e.currentTarget.value });
                    }}
                  />
                </label>
              </div>
              <For each={['share', 'user', 'domain'] as const}>
                {(key) => (
                  <label>
                    {{ share: '共享名称', user: '用户名', domain: '域（可选）' }[key]}
                    <input
                      required={key !== 'domain'}
                      value={profile()[key]}
                      onInput={(e) => {
                        setPassword('');
                        setProfile({ ...profile(), [key]: e.currentTarget.value });
                      }}
                    />
                  </label>
                )}
              </For>
              <label>
                密码
                <input
                  type="password"
                  required
                  autocomplete="off"
                  value={password()}
                  onInput={(e) => {
                    setPassword(e.currentTarget.value);
                    idle();
                  }}
                />
              </label>
              <p>只保存连接参数。切换位置、离开页面或闲置 5 分钟后清空密码。</p>
              <div class="actions">
                <Show when={smb().profile}>
                  <button type="button" onClick={() => change('forget')}>
                    移除配置
                  </button>
                </Show>
                <button type="button" onClick={() => change('save')}>
                  保存配置
                </button>
                <button class="primary">连接并浏览</button>
              </div>
            </fieldset>
          </form>
        </Show>
        <Show when={view() === 'local' || view() === 'smb'}>
          <div class="toolbar">
            <button
              disabled={busy() || !path().length}
              title="上一级"
              onClick={() => list(path().slice(0, -1))}
            >
              <ArrowLeft />
            </button>
            <nav>
              <For each={[title(), ...path()]}>
                {(part, i) => (
                  <>
                    <Show when={i()}>
                      <ChevronRight />
                    </Show>
                    <button disabled={busy()} onClick={() => list(path().slice(0, i()))}>
                      {part}
                    </button>
                  </>
                )}
              </For>
            </nav>
            <div class="search">
              <Search />
              <input
                placeholder="筛选文件"
                value={query()}
                onInput={(e) => setQuery(e.currentTarget.value)}
              />
            </div>
            <button disabled={busy()} onClick={() => list(path())} title="刷新">
              <RefreshCw />
            </button>
            <Show when={connected()}>
              <button onClick={() => go('settings')}>断开</button>
            </Show>
          </div>
          <div class="row heading">
            <span>名称 · {visible().length}</span>
            <span>大小</span>
            <span>操作</span>
          </div>
          <For
            each={visible()}
            fallback={
              <p class="empty">
                {busy() ? '正在读取…' : error() ? '' : query() ? '没有匹配的文件' : '目录为空'}
              </p>
            }
          >
            {(e) => (
              <div class="row">
                <button
                  class="filename"
                  disabled={busy() || (!e.directory && !previewable(e))}
                  onClick={() => (e.directory ? list([...path(), e.name]) : read(e))}
                >
                  {e.directory ? <Folder class="folder" /> : <File />}
                  <span>{e.name}</span>
                </button>
                <span>{e.directory ? '—' : size(e.size)}</span>
                <div class="actions">
                  <Show when={!e.directory}>
                    <Show
                      when={e.size >= 0 && e.size <= limit}
                      fallback={<small>超过 32 MiB</small>}
                    >
                      <button
                        disabled={busy()}
                        title="下载"
                        aria-label={'下载 ' + e.name}
                        onClick={() => read(e, true)}
                      >
                        <ArrowDownToLine />
                      </button>
                      <Show when={connected() && smb().importable}>
                        <button
                          disabled={busy()}
                          title="复制到本地"
                          aria-label={'复制 ' + e.name}
                          onClick={() => choose(e, [])}
                        >
                          <Copy />
                        </button>
                      </Show>
                    </Show>
                  </Show>
                  <Show when={view() === 'local'}>
                    <ItemActions
                      entry={e}
                      path={path()}
                      busy={busy()}
                      run={run}
                      reload={() => list(path())}
                      choose={(mode) => {
                        setOperation(mode);
                        void choose(e, []);
                      }}
                    />
                  </Show>
                </div>
              </div>
            )}
          </For>
        </Show>
      </main>
      <Show when={preview()}>
        {(item) => (
          <div class="overlay">
            <section role="dialog">
              <h3>
                {item().name}
                <button aria-label="关闭" onClick={closePreview}>
                  <X />
                </button>
              </h3>
              <Show when={item().url} fallback={<pre>{item().text}</pre>}>
                <img src={item().url} alt={item().name} />
              </Show>
            </section>
          </div>
        )}
      </Show>
      <Show when={copy()}>
        {(item) => (
          <div class="overlay">
            <section role="dialog">
              <h3>
                {operation() === 'move' ? '移动' : '复制'} {item().name}
                <button
                  aria-label="关闭"
                  onClick={() => {
                    cancel();
                    setCopy(undefined);
                  }}
                >
                  <X />
                </button>
              </h3>
              {feedback()}
              <p>本地文件 / {destination().join(' / ')}</p>
              <Show when={destination().length}>
                <button
                  disabled={busy()}
                  onClick={() => choose(item(), destination().slice(0, -1))}
                >
                  <ArrowLeft />
                  上一级
                </button>
              </Show>
              <For each={folders()}>
                {(f) => (
                  <button
                    disabled={busy()}
                    onClick={() => choose(item(), [...destination(), f.name])}
                  >
                    <Folder />
                    {f.name}
                  </button>
                )}
              </For>
              <div class="actions">
                <button class="primary" disabled={busy()} onClick={() => importFile(item())}>
                  {operation() === 'move' ? '移动到这里' : '复制到这里'}
                </button>
              </div>
            </section>
          </div>
        )}
      </Show>
    </div>
  );
}
