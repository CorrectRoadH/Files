import { createEffect, createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import {
  ArrowUpCircle,
  Check,
  CircleAlert,
  Download,
  GitCommitHorizontal,
  Globe,
  Plus,
  RefreshCw,
  Search,
  Settings2,
  Trash2,
} from 'lucide-solid';
import { json, message, type App, type Package, type Session, type Slot } from './api';
import { AppIcon, Modal } from './ui';

type Listing = Package & { installed?: string; update?: boolean; conflict?: boolean };
export type Source = {
  url: string;
  official: boolean;
  checked?: number;
  error?: string;
  packages: Listing[];
};
type Retained = { id: string; source: string; revision: string };
type PluginCommit = {
  sha: string;
  message: string;
  author?: string;
  date?: string;
  url?: string;
};
type PluginCommitLog = {
  commits: PluginCommit[];
  supported: boolean;
  sinceLast?: boolean;
  baseCommit?: string;
};
export type Tab = '插件市场' | '已安装' | '来源';

const grants: Record<string, string> = {
  'files.read': '读取选中文件',
  'files.write': '写入与重命名文件（在当前目录创建、导出或重命名）',
  'files.metadata': '查看项目大小和元数据',
  store: '持久保存偏好',
  collections: '管理插件记录',
  events: '订阅文件与任务事件',
  secrets: '使用独立加密存储',
  cache: '临时缓存数据',
  vault: '验证卷并读取卷信息',
  'storage.vault': '创建与挂载加密卷',
  services: '将所选项目交给管理员授权的本机服务',
  exec: '执行本机命令（PATH 中的 CLI 工具）',
  network: '访问外部 HTTPS 网络接口',
  'ui.custom': '在隔离视图中运行插件 HTML 和脚本',
  schedule: '允许管理员单独启用定时任务',
};
const elevatedGrants = new Set(['files.write', 'exec', 'network', 'services', 'ui.custom', 'schedule']);
export const isElevatedGrant = (key: string) => elevatedGrants.has(key);
export const grantLabel = (key: string) =>
  grants[key] ||
  (key.startsWith('storage.') ? '访问 ' + key.slice(8).toUpperCase() + ' 服务器' : key);
const slots: Record<Slot, string> = {
  toolbar: '工具栏',
  background: '目录空白处菜单',
  menu: '右键菜单',
  selection: '选中项操作栏',
  inspector: '文件详情面板',
  preview: '预览工具栏',
  result: '结果操作栏',
  page: '插件页面',
  settings: '插件设置',
  command: '命令面板 (⌘K)',
};
export const slotLabel = (slot: Slot) => slots[slot] || slot;
function shortSource(url: string) {
  if (url === 'local://dev') return '本地开发';
  try {
    const u = new URL(url);
    if (u.host === 'raw.githubusercontent.com' || u.host === 'github.com') {
      return u.pathname.split('/').slice(1, 3).join('/');
    }
    const parts = u.pathname.split('/').filter(Boolean);
    if (parts.length === 2) return u.host + ' · ' + parts.join('/');
    return u.host;
  } catch {
    return url;
  }
}
function formatCommitDate(raw?: string) {
  if (!raw) return '';
  const d = new Date(raw);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit' });
}

export default function Catalog(props: {
  session: Session;
  update: (s: Session) => void;
  configure: (id: string) => void;
  sources: Source[];
  setSources: (sources: Source[]) => void;
  tab: Tab;
  setTab: (tab: Tab) => void;
  shouldCheck: () => boolean;
  checked: () => void;
}) {
  const tab = () => props.tab;
  const setTab = props.setTab;
  const sources = () => props.sources;
  const setSources = props.setSources;
  const [filter, setFilter] = createSignal('');
  const [activeTag, setActiveTag] = createSignal('');
  const [newSource, setNewSource] = createSignal('');
  const [checking, setChecking] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [install, setInstall] = createSignal<Listing>();
  const [remove, setRemove] = createSignal<App>();
  const [retained, setRetained] = createSignal<Retained[]>([]);
  const [purge, setPurge] = createSignal<Retained>();
  const [erase, setErase] = createSignal(false);
  const [forget, setForget] = createSignal<Source>();
  const [token, setToken] = createSignal('');
  const [privateSource, setPrivateSource] = createSignal<Source>();
  const [commitLog, setCommitLog] = createSignal<PluginCommitLog>();
  const [commitsLoading, setCommitsLoading] = createSignal(false);
  const [commitsError, setCommitsError] = createSignal('');
  const ctrl = new AbortController();
  const apps = () => props.session.apps;
  const all = createMemo(() => sources().flatMap((s) => s.packages || []));
  const officialTags = () => props.session.pluginTags || [];
  const tagLabel = (id: string) => officialTags().find((t) => t.id === id)?.label || id;
  const match = (item: Package) => {
    if (activeTag() && !(item.tags || []).includes(activeTag())) return false;
    const q = filter().trim().toLowerCase();
    if (!q) return true;
    return [item.name, item.description, item.id, ...(item.tags || []).map(tagLabel)]
      .join(' ')
      .toLowerCase()
      .includes(q);
  };
  const installed = (id: string) => apps().find((a) => a.id === id);
  const isConfigurable = (id: string) =>
    !!props.session.providers.find((p) => p.id === id)?.configurable;
  const available = (a: App) => all().find((p) => p.id === a.id && p.source === a.source);
  const updates = () => apps().filter((a) => available(a)?.update).length;
  function close() {
    if (busy()) return;
    setInstall();
    setRemove();
    setForget();
    setPurge();
    setPrivateSource();
    setToken('');
    setErase(false);
    setError('');
  }
  let check: AbortController | undefined;
  async function refresh(online: boolean, only?: string, credential = '', silent = false) {
    check?.abort();
    check = new AbortController();
    const { signal } = check;
    setChecking(true);
    setError('');
    try {
      const [urls, kept] = await Promise.all([
        json<string[]>('plugins/sources', {}, signal),
        json<Retained[]>('plugins/retained', {}, signal),
      ]);
      if (signal.aborted) return;
      setRetained(kept);
      const next: Source[] = urls.map(
        (url, i) =>
          sources().find((s) => s.url === url) ?? { url, official: i === 0, packages: [] },
      );
      setSources([...next]);
      async function load(i: number, fetchRemote: boolean) {
        const previous = next[i],
          url = previous.url;
        if (signal.aborted || (only && only !== url)) return;
        try {
          const source = await json<Source>(
            'plugins/' + (fetchRemote ? 'check-updates' : 'catalog'),
            { source: url, token: only === url && fetchRemote ? credential : '' },
            signal,
          );
          if (!fetchRemote) source.error = previous.error;
          next[i] = source;
        } catch (e) {
          next[i] = { ...previous, error: message(e) };
        }
        if (!signal.aborted) setSources([...next]);
      }
      async function round(fetchRemote: boolean) {
        let cursor = 0;
        async function worker() {
          while (!signal.aborted && cursor < urls.length) await load(cursor++, fetchRemote);
        }
        await Promise.all(Array.from({ length: Math.min(urls.length, 3) }, worker));
      }
      await round(false);
      if (online && !signal.aborted) {
        await round(true);
        if (!only && !signal.aborted) props.checked();
      }
    } catch (e) {
      if (!silent && !signal.aborted) setError(message(e));
    } finally {
      if (!signal.aborted) setChecking(false);
    }
  }
  async function mutate(action: string, payload: object, note: string) {
    if (busy()) return;
    check?.abort();
    setChecking(false);
    setBusy(true);
    setNotice('');
    setError('');
    try {
      const next = await json<Session>('plugins/' + action, payload, ctrl.signal);
      if (ctrl.signal.aborted) return;
      props.update(next);
      setBusy(false);
      close();
      setNotice(note);
      if (action === 'add-source') {
        setNewSource('');
        await refresh(true);
      } else await refresh(false);
    } catch (e) {
      if (!ctrl.signal.aborted) setError(message(e));
    } finally {
      setToken('');
      setBusy(false);
    }
  }
  let commitCtrl: AbortController | undefined;
  function loadCommits(pkg: Listing, accessToken = '') {
    commitCtrl?.abort();
    commitCtrl = new AbortController();
    const { signal } = commitCtrl;
    setCommitLog(undefined);
    setCommitsLoading(true);
    setCommitsError('');
    void json<PluginCommitLog>(
      'plugins/commits',
      { id: pkg.id, source: pkg.source, token: accessToken },
      signal,
    )
      .then((res) => {
        if (!signal.aborted) {
          setCommitLog({
            commits: Array.isArray(res?.commits) ? res.commits : [],
            supported: !!res?.supported,
            sinceLast: !!res?.sinceLast,
            baseCommit: res?.baseCommit || '',
          });
        }
      })
      .catch((e) => {
        if (!signal.aborted) setCommitsError(message(e));
      })
      .finally(() => {
        if (!signal.aborted) setCommitsLoading(false);
      });
  }
  createEffect(() => {
    const pkg = install();
    if (!pkg) {
      commitCtrl?.abort();
      setCommitLog(undefined);
      setCommitsLoading(false);
      setCommitsError('');
      return;
    }
    loadCommits(pkg);
  });
  onMount(() => void refresh(props.shouldCheck(), undefined, '', true));
  onCleanup(() => {
    setToken('');
    check?.abort();
    commitCtrl?.abort();
    ctrl.abort();
  });
  function confirmItem(p: Listing) {
    setInstall(p);
    setError('');
    setNotice('');
  }
  const errors = () => (
    <Show when={error()}>
      <p role="alert">{error()}</p>
    </Show>
  );
  const privateToken = () => (
    <label>
      一次性访问令牌（私有仓库可填）
      <input
        type="password"
        name="cfg_repo_token"
        autocomplete="off"
        data-1p-ignore="true"
        data-lpignore="true"
        data-bwignore="true"
        value={token()}
        onInput={(e) => setToken(e.currentTarget.value)}
      />
    </label>
  );
  return (
    <div class="market">
      <div class="market-bar">
        <div class="tabs" role="tablist">
          <For each={['插件市场', '已安装', '来源'] as Tab[]}>
            {(name) => (
              <button
                role="tab"
                aria-selected={tab() === name}
                classList={{ active: tab() === name }}
                onClick={() => {
                  setTab(name);
                  setFilter('');
                  setActiveTag('');
                  setNotice('');
                  setError('');
                }}
              >
                {name}
                <Show when={name === '已安装'}>
                  <b>{apps().length}</b>
                </Show>
              </button>
            )}
          </For>
        </div>
        <button
          class="secondary"
          disabled={busy() || checking()}
          onClick={() => void refresh(true)}
        >
          <RefreshCw classList={{ spin: checking() }} />
          {checking() ? '正在检查' : '检查更新'}
        </button>
      </div>
      <Show when={!install() && !remove() && !forget() && !privateSource() && !purge()}>
        {errors()}
      </Show>
      <Show when={notice()}>
        <p class="notice">
          <Check />
          {notice()}
        </p>
      </Show>
      <For each={sources().filter((s) => s.error)}>
        {(s) => (
          <div class="warning source-warning" role="status">
            <CircleAlert />
            <span>
              {shortSource(s.url)} · {s.error}
              {s.checked ? '。显示上次同步的目录 · ' + new Date(s.checked * 1000).toLocaleString('zh-CN') : ''}
            </span>
            <button disabled={busy() || checking()} onClick={() => void refresh(true, s.url)}>
              重试
            </button>
          </div>
        )}
      </For>
      <Show when={tab() !== '来源'}>
        <div class="market-sub">
          <label class="search">
            <Search />
            <input
              type="search"
              aria-label="搜索插件"
              placeholder="搜索插件"
              autocomplete="off"
              data-1p-ignore="true"
              data-lpignore="true"
              data-bwignore="true"
              value={filter()}
              onInput={(e) => setFilter(e.currentTarget.value)}
            />
          </label>
          <small>
            {tab() === '已安装' ? apps().length + ' 个已安装' : all().length + ' 个可用插件'}
            {updates() ? ' · ' + updates() + ' 个可更新' : ''}
          </small>
        </div>
        <Show when={officialTags().length > 0}>
          <div class="tag-bar" role="group" aria-label="按标签筛选插件">
            <button
              type="button"
              classList={{ active: activeTag() === '' }}
              onClick={() => setActiveTag('')}
            >
              全部
            </button>
            <For each={officialTags()}>
              {(tag) => (
                <button
                  type="button"
                  classList={{ active: activeTag() === tag.id }}
                  onClick={() => setActiveTag(activeTag() === tag.id ? '' : tag.id)}
                >
                  {tag.label}
                </button>
              )}
            </For>
          </div>
        </Show>
      </Show>
      <Show when={tab() === '插件市场'}>
        <div class="market-grid">
          <For
            each={all().filter(match)}
            fallback={<p class="empty">{checking() ? '正在读取目录…' : '没有匹配的插件'}</p>}
          >
            {(p) => {
              const own = () => installed(p.id);
              return (
                <article class="market-card">
                  <div class="app-heading">
                    <AppIcon app={p} />
                    <div>
                      <h3>{p.name}</h3>
                      <small>
                        {shortSource(p.source)} · v{p.version}
                      </small>
                    </div>
                  </div>
                  <p>{p.description}</p>
                  <div class="card-actions">
                    <div class="plugin-tags">
                      <For
                        each={p.tags || []}
                        fallback={
                          <Show when={p.provider || p.preview?.length || p.page || !p.search}>
                            <span class="plugin-tag">
                              {p.provider
                                ? '远程存储'
                                : p.preview?.length
                                  ? '预览'
                                  : p.page
                                    ? '页面'
                                    : '文件工具'}
                            </span>
                          </Show>
                        }
                      >
                        {(t) => (
                          <button
                            type="button"
                            class="plugin-tag"
                            onClick={() => setActiveTag(activeTag() === t ? '' : t)}
                          >
                            {tagLabel(t)}
                          </button>
                        )}
                      </For>
                      <Show when={p.search}>
                        <span class="plugin-tag capability">⌘K 搜索</span>
                      </Show>
                    </div>
                    <Show
                      when={own()?.source === p.source && !p.update && !own()?.damaged}
                      fallback={
                        <button
                          class={p.update || own()?.damaged ? 'update' : 'primary'}
                          disabled={busy() || p.conflict || (!!own() && own()?.source !== p.source)}
                          onClick={() => confirmItem(p)}
                        >
                          <Show when={p.update || own()?.damaged} fallback={<Download />}>
                            <ArrowUpCircle />
                          </Show>
                          {p.conflict && !own()
                            ? '需先清除原来源数据'
                            : own()?.source !== p.source && own()
                              ? '其他来源已安装'
                              : own()?.damaged
                                ? '修复'
                                : p.update
                                  ? '更新'
                                  : '安装'}
                        </button>
                      }
                    >
                      <Show
                        when={own()?.enabled && own()?.provider && isConfigurable(p.id)}
                        fallback={
                          <button
                            class="secondary"
                            onClick={() => setTab('已安装')}
                          >
                            <Show when={own()?.enabled} fallback="已停用">
                              <Check />
                              已安装
                            </Show>
                          </button>
                        }
                      >
                        <button class="secondary" onClick={() => props.configure(p.id)}>
                          <Settings2 />
                          设置
                        </button>
                      </Show>
                    </Show>
                  </div>
                </article>
              );
            }}
          </For>
        </div>
      </Show>
      <Show when={tab() === '已安装'}>
        <div class="installed-list">
          <For
            each={apps().filter(match)}
            fallback={
              <div class="empty">
                <p>{filter() ? '没有匹配的插件' : '还没有安装插件'}</p>
                <button onClick={() => setTab('插件市场')}>浏览插件市场</button>
              </div>
            }
          >
            {(a) => (
              <article class="installed-card">
                <div class="app-heading">
                  <AppIcon app={a} />
                  <div>
                    <h3>{a.name}</h3>
                    <Show when={a.permissions?.includes('services')}>
                      <details>
                        <summary>服务授权标识</summary>
                        <code>{a.revision}</code>
                      </details>
                    </Show>
                    <small>
                      v{a.version} · {shortSource(a.source)} ·{' '}
                      {a.damaged ? '文件损坏' : a.enabled ? '已启用' : '已停用'}
                    </small>
                  </div>
                </div>
                <div class="actions">
                  <Show when={available(a)?.update && available(a)}>
                    {(p) => (
                      <button disabled={busy()} class="update" onClick={() => confirmItem(p())}>
                        <ArrowUpCircle />
                        {a.damaged
                          ? '修复'
                          : p().version === a.version
                            ? '更新'
                            : '更新至 ' + p().version}
                      </button>
                    )}
                  </Show>
                  <Show when={a.enabled && isConfigurable(a.id)}>
                    <button onClick={() => props.configure(a.id)}>
                      <Settings2 />
                      设置
                    </button>
                  </Show>
                  <button
                    class="secondary"
                    disabled={busy() || a.damaged}
                    onClick={() =>
                      void mutate(
                        'enable',
                        { id: a.id, revision: a.revision, enabled: !a.enabled },
                        a.name + (a.enabled ? ' 已停用' : ' 已启用'),
                      )
                    }
                  >
                    {a.enabled ? '停用' : '启用'}
                  </button>
                  <button
                    title="卸载"
                    aria-label={'卸载 ' + a.name}
                    disabled={busy()}
                    onClick={() => setRemove(a)}
                  >
                    <Trash2 />
                  </button>
                </div>
              </article>
            )}
          </For>
        </div>
      </Show>
      <Show when={tab() === '已安装' && retained().length}>
        <div class="stack">
          <h3>已卸载插件保留的数据</h3>
          <For each={retained().filter((r) => r.id.includes(filter().trim()))}>
            {(r) => (
              <article class="installed-card">
                <div>
                  <strong>{r.id}</strong>
                  <small>{shortSource(r.source)} · 从原来源重新安装可继续使用</small>
                </div>
                <button class="subtle-danger" disabled={busy()} onClick={() => setPurge(r)}>
                  清除数据
                </button>
              </article>
            )}
          </For>
        </div>
      </Show>
      <Show when={purge()}>
        {(r) => (
          <Modal title="永久清除插件数据" onClose={close}>
            <div class="stack">
              <p>将永久删除 {r().id} 的设置、连接、已保存的凭据和插件记录。此操作无法撤销。</p>
              <code>{r().source}</code>
              {errors()}
              <div class="actions">
                <button onClick={close}>取消</button>
                <button
                  class="danger"
                  disabled={busy()}
                  onClick={() => void mutate('erase-retained', r(), '已清除保留的数据')}
                >
                  永久清除
                </button>
              </div>
            </div>
          </Modal>
        )}
      </Show>
      <Show when={tab() === '来源'}>
        <form
          class="source-form"
          onSubmit={(e) => {
            e.preventDefault();
            void mutate('add-source', { source: newSource().trim() }, '已添加来源');
          }}
        >
          <label>
            添加 GitHub / Gitea 插件仓库或受信任的目录地址
            <input
              required
              placeholder="owner/repo 或 https://git.example.com/owner/repo"
              value={newSource()}
              onInput={(e) => setNewSource(e.currentTarget.value)}
            />
          </label>
          <button class="primary" disabled={busy() || checking()}>
            <Plus />
            添加来源
          </button>
        </form>
        <For each={sources()}>
          {(s) => (
            <article class="source-line">
              <Globe />
              <div>
                <h3>
                  {s.url === 'local://dev'
                    ? '本地开发目录'
                    : s.official
                      ? '官方源'
                      : shortSource(s.url)}
                </h3>
                <code>{s.url}</code>
                <small>
                  {s.packages?.length ?? 0} 个插件 ·{' '}
                  {s.checked ? new Date(s.checked * 1000).toLocaleString() : '尚未同步'}
                </small>
              </div>
              <Show when={!s.official}>
                <div class="actions">
                  <button disabled={checking() || busy()} onClick={() => setPrivateSource(s)}>
                    凭令牌刷新
                  </button>
                  <button disabled={busy()} onClick={() => setForget(s)}>
                    移除
                  </button>
                </div>
              </Show>
            </article>
          )}
        </For>
      </Show>
      <Show when={install()}>
        {(p) => (
          <Modal title={(p().installed ? '更新' : '安装') + ' ' + p().name} onClose={close}>
            <div class="stack">
              <p>{p().description}</p>
              <div class="commit-box">
                <div class="commit-box-head">
                  <span>
                    <GitCommitHorizontal />
                    {p().installed && (commitsLoading() || commitLog()?.sinceLast)
                      ? '上次更新后的提交'
                      : '相关提交记录'}
                  </span>
                  <small>
                    {commitLog()?.sinceLast && commitLog()?.baseCommit
                      ? `自 ${commitLog()!.baseCommit} · `
                      : ''}
                    {p().installed && p().installed !== p().version
                      ? `v${p().installed} → v${p().version}`
                      : `v${p().version}`}
                    {' · '}
                    {shortSource(p().source)}
                  </small>
                </div>
                <Show when={commitsLoading()}>
                  <div class="commit-state">
                    <RefreshCw class="spin" />
                    <span>正在加载提交记录…</span>
                  </div>
                </Show>
                <Show when={!commitsLoading() && commitsError()}>
                  <div class="commit-state">
                    <span>暂无法获取提交记录（{commitsError()}）</span>
                    <button
                      type="button"
                      class="secondary"
                      onClick={() => loadCommits(p(), token())}
                    >
                      重试
                    </button>
                  </div>
                </Show>
                <Show when={!commitsLoading() && !commitsError() && commitLog()}>
                  {(log) => (
                    <Show
                      when={log().commits.length > 0}
                      fallback={
                        <div class="commit-state">
                          <span>
                            {!log().supported
                              ? '当前来源暂未提供提交记录'
                              : log().sinceLast
                                ? `上次更新${log().baseCommit ? `（${log().baseCommit}）` : ''}后插件代码无新提交（可能仅更新了清单或目录信息）`
                                : '暂无相关提交记录'}
                          </span>
                        </div>
                      }
                    >
                      <ul class="commit-list">
                        <For each={log().commits}>
                          {(c) => (
                            <li class="commit-row">
                              <Show
                                when={c.url}
                                fallback={<code class="commit-sha">{c.sha}</code>}
                              >
                                {(href) => (
                                  <a
                                    class="commit-sha"
                                    href={href()}
                                    target="_blank"
                                    rel="noopener noreferrer"
                                  >
                                    {c.sha}
                                  </a>
                                )}
                              </Show>
                              <div class="commit-main">
                                <span class="commit-msg" title={c.message}>
                                  {c.message}
                                </span>
                                <Show when={c.author || c.date}>
                                  <small class="commit-meta">
                                    {c.author}
                                    {c.author && c.date ? ' · ' : ''}
                                    {formatCommitDate(c.date)}
                                  </small>
                                </Show>
                              </div>
                            </li>
                          )}
                        </For>
                      </ul>
                    </Show>
                  )}
                </Show>
              </div>
              <div>
                <small>申请的权限</small>
                <div class="badges">
                  <For each={p().permissions} fallback={<span>无额外权限</span>}>
                    {(v) => (
                      <span classList={{ elevated: isElevatedGrant(v) }}>
                        {installed(p().id) && !installed(p().id)?.permissions?.includes(v)
                          ? '新增 · '
                          : ''}
                        {grantLabel(v)}
                      </span>
                    )}
                  </For>
                </div>
              </div>
              <Show when={!sources().find((s) => s.url === p().source)?.official}>
                {privateToken()}
              </Show>
              <small>请只安装信任的来源。</small>
              {errors()}
              <div class="actions">
                <button disabled={busy()} onClick={close}>
                  取消
                </button>
                <button
                  class="primary"
                  disabled={busy()}
                  onClick={() =>
                    void mutate(
                      'install',
                      { id: p().id, source: p().source, revision: p().revision, token: token() },
                      p().name + ' 已安装 · v' + p().version,
                    )
                  }
                >
                  <Download />
                  {busy() ? '正在更新…' : p().installed ? '确认更新' : '下载并安装'}
                </button>
              </div>
            </div>
          </Modal>
        )}
      </Show>
      <Show when={remove()}>
        {(a) => (
          <Modal title={'卸载 ' + a().name} onClose={close}>
            <div class="stack">
              <p>将停止插件任务，移除代码和全部入口。默认保留数据，供同一来源重新安装时使用。</p>
              <label class="inline">
                <input
                  type="checkbox"
                  checked={erase()}
                  onChange={(e) => setErase(e.currentTarget.checked)}
                />
                同时永久清除该插件的设置、连接和数据
              </label>
              {errors()}
              <div class="actions">
                <button onClick={close}>取消</button>
                <button
                  class="danger"
                  disabled={busy()}
                  onClick={() =>
                    void mutate(
                      'remove',
                      { id: a().id, revision: a().revision, erase: erase() },
                      a().name + ' 已卸载',
                    )
                  }
                >
                  确认卸载
                </button>
              </div>
            </div>
          </Modal>
        )}
      </Show>
      <Show when={forget()}>
        {(s) => (
          <Modal title="移除插件来源" onClose={close}>
            <div class="stack">
              <p>已安装的插件将保留，重新添加此来源后可继续检查更新。</p>
              <code>{s().url}</code>
              {errors()}
              <div class="actions">
                <button onClick={close}>取消</button>
                <button
                  class="danger"
                  disabled={busy()}
                  onClick={() => void mutate('remove-source', { source: s().url }, '已移除来源')}
                >
                  确认移除
                </button>
              </div>
            </div>
          </Modal>
        )}
      </Show>
      <Show when={privateSource()}>
        {(s) => (
          <Modal title="凭令牌刷新" onClose={close}>
            <div class="stack">
              <code>{s().url}</code>
              {privateToken()}
              <div class="actions">
                <button onClick={close}>取消</button>
                <button
                  class="primary"
                  disabled={checking()}
                  onClick={() => {
                    void refresh(true, s().url, token());
                    close();
                  }}
                >
                  刷新目录
                </button>
              </div>
            </div>
          </Modal>
        )}
      </Show>
    </div>
  );
}
