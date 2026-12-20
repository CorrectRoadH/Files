import { For, Show, createSignal, onCleanup, onMount } from 'solid-js';
import { json, request, type Session, type Entry } from '../api';
import './sharing.css';

type Rights = { download: boolean; upload: boolean; expires: number; owner: string };
type Link = Rights & { id: string; recipient: string; name: string; protected: boolean };
type View = Rights & { item: Entry; entries: Entry[] };
const expiry = (v: number) =>
  v ? new Date(v * 1000).toLocaleString() + (v * 1000 <= Date.now() ? ' 已过期' : ' 到期') : '长期有效';
const message = (e: unknown) => (e instanceof Error ? e.message : '操作失败，请重试');

function task() {
  const [busy, setBusy] = createSignal(false),
    [error, setError] = createSignal('');
  const ctrl = new AbortController();
  onCleanup(() => ctrl.abort());
  async function run(fn: () => Promise<void>) {
    if (busy()) return;
    setBusy(true);
    setError('');
    try {
      await fn();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  return {
    busy,
    run,
    signal: ctrl.signal,
    notice: () => (
      <div aria-live="polite">
        <Show when={error()}>
          <p class="sh-error">{error()}</p>
        </Show>
        <Show when={busy()}>处理中…</Show>
      </div>
    ),
  };
}

export function CreateShare(props: { path: string[]; directory?: boolean; onClose: () => void }) {
  const t = task();
  const [url, setUrl] = createSignal(''),
    [copied, setCopied] = createSignal(false);
  function create(form: HTMLFormElement) {
    const data = new FormData(form);
    const date = data.get('expires') as string;
    void t.run(async () => {
      const result = await json<{ url: string }>(
        'shares/create',
        {
          path: props.path,
          recipient: String(data.get('recipient')).trim(),
          password: data.get('password'),
          expires: date ? Math.floor(new Date(date).getTime() / 1000) : 0,
          download: data.has('download'),
          upload: data.has('upload'),
        },
        t.signal,
      );
      setUrl(result.url);
    });
  }
  return (
    <section role="dialog" aria-modal="true" aria-label="创建分享" class="sh sh-dialog">
      <div class="sh-row">
        <h2>分享 {props.path.at(-1)}</h2>
        <button onClick={props.onClose} disabled={t.busy()}>
          关闭
        </button>
      </div>
      <Show
        when={url()}
        fallback={
          <form
            onSubmit={(e) => {
              e.preventDefault();
              create(e.currentTarget);
            }}
          >
            <label>
              接收账号
              <input
                name="recipient"
                placeholder="留空则所有持链接者均可访问"
                autocomplete="off"
                data-1p-ignore="true"
                data-lpignore="true"
                data-bwignore="true"
              />
            </label>
            <label>
              分享密码
              <input
                name="password"
                type="password"
                autocomplete="off"
                data-1p-ignore="true"
                data-lpignore="true"
                data-bwignore="true"
                placeholder="可选，最多 72 字节"
              />
            </label>
            <label>
              到期时间
              <input name="expires" type="datetime-local" />
            </label>
            <small>留空长期有效。默认仅可浏览目录、查看文本摘录和图片缩略图。</small>
            <label>
              <input type="checkbox" name="download" />
              允许下载原文件
            </label>
            <Show when={props.directory !== false}>
              <label>
                <input type="checkbox" name="upload" />
                允许上传新文件（仅文件夹）
              </label>
            </Show>
            <button class="primary" disabled={t.busy()}>
              创建链接
            </button>
          </form>
        }
      >
        <p>链接仅显示一次，请在关闭前复制保存。</p>
        <input readonly aria-label="分享链接" value={url()} onFocus={(e) => e.currentTarget.select()} />
        <button
          class="primary"
          disabled={t.busy()}
          onClick={() =>
            t.run(async () => {
              if (!navigator.clipboard) throw Error('请手动复制链接');
              await navigator.clipboard.writeText(url());
              setCopied(true);
            })
          }
        >
          {copied() ? '已复制' : '复制链接'}
        </button>
      </Show>
      {t.notice()}
    </section>
  );
}

export function Shares(props: { session: Session }) {
  const t = task();
  const [data, setData] = createSignal<{ sent: Link[]; received: Link[] }>(),
    [selected, setSelected] = createSignal('');
  async function refresh() {
    setData(await json('shares/list', {}, t.signal));
  }
  onMount(() => void t.run(refresh));
  function group(title: string, links: Link[], sent: boolean) {
    return (
      <div class="sh-group">
        <h3>
          {title} · {links.length}
        </h3>
        <For each={links} fallback={<small>暂无分享</small>}>
          {(link) => (
            <div class="sh-row">
              <div>
                <strong>{link.name}</strong>
                <p>
                  {sent ? link.recipient || '公开链接' : '来自 ' + link.owner} ·{' '}
                  {link.download ? '可下载' : '仅预览'}
                  {link.upload ? ' · 可上传' : ''}
                  {link.protected ? ' · 需要密码' : ''}
                </p>
                <small>{expiry(link.expires)}</small>
              </div>
              <Show when={sent} fallback={<button onClick={() => setSelected(link.id)}>打开</button>}>
                <button
                  disabled={t.busy()}
                  onClick={() => {
                    if (confirm('撤销此分享后，原链接将失效。确定撤销？'))
                      void t.run(async () => {
                        await json('shares/revoke', { id: link.id }, t.signal);
                        await refresh();
                      });
                  }}
                >
                  撤销
                </button>
              </Show>
            </div>
          )}
        </For>
      </div>
    );
  }
  return (
    <div class="sh sh-list">
      <Show
        when={selected()}
        keyed
        fallback={
          <>
            <div class="sh-row">
              <h2>分享管理 · {props.session.user}</h2>
              <button disabled={t.busy()} onClick={() => t.run(refresh)}>
                刷新
              </button>
            </div>
            {t.notice()}
            <Show when={data()}>
              {(d) => (
                <>
                  {group('收到的分享', d().received, false)}
                  {group('我发出的分享', d().sent, true)}
                </>
              )}
            </Show>
          </>
        }
      >
        {(id) => (
          <>
            <button onClick={() => setSelected('')}>返回分享管理</button>
            <Browser access={{ id }} />
          </>
        )}
      </Show>
    </div>
  );
}

export function Shared(props: { token: string; session?: Session; onLogin: () => void }) {
  return (
    <div class="sh sh-page">
      <div class="sh-card">
        <div class="sh-row">
          <strong>Files · 文件分享</strong>
          <Show when={props.session} fallback={<button onClick={props.onLogin}>登录接收账号</button>}>
            {(s) => <span>{s().user}</span>}
          </Show>
        </div>
        <Show when={JSON.stringify([props.token, props.session?.user])} keyed>
          {(_key) => <Browser access={{ token: props.token }} />}
        </Show>
      </div>
    </div>
  );
}

function Browser(props: { access: { token: string } | { id: string } }) {
  const t = task();
  const [view, setView] = createSignal<View>(),
    [path, setPath] = createSignal<string[]>([]),
    [password, setPassword] = createSignal('');
  const [excerpt, setExcerpt] = createSignal(''),
    [image, setImage] = createSignal('');
  function clear() {
    if (image()) URL.revokeObjectURL(image());
    setImage('');
    setExcerpt('');
  }
  onCleanup(clear);
  const body = (path: string[]) => ({ ...props.access, path, password: password() });
  async function open(next: string[]) {
    const result = await json<View>('shared/open', body(next), t.signal);
    clear();
    setPath(next);
    setView(result);
  }
  onMount(() => void t.run(() => open([])));
  async function file(item: Entry, download: boolean) {
    clear();
    const target = view()?.item.directory ? [...path(), item.name] : path();
    const response = await request(
      download ? 'shared/download' : 'shared/preview',
      body(target),
      t.signal,
    );
    if (!download && response.headers.get('Content-Type') === 'application/json') {
      setExcerpt((await response.json()).text);
      return;
    }
    const blob = await response.blob();
    if (t.signal.aborted) return;
    const url = URL.createObjectURL(blob);
    if (download) {
      const a = document.createElement('a');
      a.href = url;
      a.download = item.name;
      a.click();
      setTimeout(() => URL.revokeObjectURL(url), 60000);
    } else setImage(url);
  }
  async function upload(file: File) {
    const raw = new TextEncoder().encode(JSON.stringify({ ...body(path()), name: file.name }));
    const metadata = btoa(String.fromCharCode(...raw))
      .replaceAll('+', '-')
      .replaceAll('/', '_')
      .replace(/=+$/, '');
    const response = await fetch('/api/shared/upload', {
      method: 'POST',
      redirect: 'error',
      headers: {
        'Content-Type': 'application/octet-stream',
        'X-Requested-With': 'XMLHttpRequest',
        'X-Files-Share': metadata,
      },
      body: file,
      signal: t.signal,
    });
    if (!response.ok) {
      const payload = (await response.json().catch(() => null)) as { error?: string } | null;
      throw Error(payload?.error || '上传失败，请稍后重试');
    }
    await open(path());
  }
  return (
    <div class="sh-browser">
      <Show
        when={view()}
        fallback={
          <form
            onSubmit={(e) => {
              e.preventDefault();
              void t.run(() => open([]));
            }}
          >
            <label>
              分享密码
              <input
                type="password"
                autocomplete="off"
                placeholder="未设置可留空"
                onInput={(e) => setPassword(e.currentTarget.value)}
              />
            </label>
            <button class="primary" disabled={t.busy()}>
              访问分享
            </button>
          </form>
        }
      >
        {(v) => (
          <>
            <div class="sh-row">
              <h2>{v().item.name}</h2>
              <Show when={path().length}>
                <button disabled={t.busy()} onClick={() => t.run(() => open(path().slice(0, -1)))}>
                  上一级
                </button>
              </Show>
            </div>
            <small>
              来自 {v().owner} · {expiry(v().expires)}
            </small>
            <Show when={v().upload}>
              <label>
                上传新文件（最大 1 GiB，同名不覆盖）
                <input
                  type="file"
                  disabled={t.busy()}
                  onChange={(e) => {
                    const input = e.currentTarget,
                      f = input.files?.[0];
                    input.value = '';
                    if (f) void t.run(() => upload(f));
                  }}
                />
              </label>
            </Show>
            <For each={v().item.directory ? v().entries : [v().item]} fallback={<small>空文件夹</small>}>
              {(item) => (
                <div class="sh-row">
                  <div>
                    <strong>{item.name}</strong>
                    <p>
                      <small>{item.directory ? '文件夹' : item.size.toLocaleString() + ' 字节'}</small>
                    </p>
                  </div>
                  <button
                    disabled={t.busy()}
                    onClick={() =>
                      t.run(() => (item.directory ? open([...path(), item.name]) : file(item, false)))
                    }
                  >
                    {item.directory ? '打开' : '预览'}
                  </button>
                  <Show when={!item.directory && v().download}>
                    <button disabled={t.busy()} onClick={() => t.run(() => file(item, true))}>
                      下载
                    </button>
                  </Show>
                </div>
              )}
            </For>
            <Show when={excerpt() || image()}>
              <div class="sh-preview">
                <button onClick={clear}>关闭预览</button>
                <Show when={image()} fallback={<pre>{excerpt()}</pre>}>
                  <img src={image()} alt="图片缩略图" />
                </Show>
              </div>
            </Show>
          </>
        )}
      </Show>
      {t.notice()}
    </div>
  );
}
