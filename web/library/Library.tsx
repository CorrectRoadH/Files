import { createEffect, createSignal, For, onCleanup, onMount, Show, type JSX } from 'solid-js';
import { File, Folder, Search, X } from 'lucide-solid';
import { json, request } from '../api';
import './library.css';

type Props = {
  path: string[];
  onClose: () => void;
  onOpen: (path: string[], directory: boolean) => void;
  onRefresh: () => void;
  actions?: JSX.Element;
  writable: boolean;
  restricted?: boolean;
};
type Entry = { name: string; size: number; directory: boolean; symlink?: boolean };
type Hit = Entry & { path: string[]; snippet: string };
type Details = {
  size: number; modified: string; mode: string; owner: string;
  files: number; folders: number; free: number; total: number;
  kind: 'file' | 'directory' | 'volume';
};

function size(bytes: number) {
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let i = 0;
  while (bytes >= 1024 && i < units.length - 1) {
    bytes /= 1024;
    i++;
  }
  return bytes.toLocaleString('zh-CN', { maximumFractionDigits: 2 }) + ' ' + units[i];
}

function operation() {
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  let controller: AbortController | undefined;
  function cancel() {
    controller?.abort();
    setBusy(false);
  }
  onCleanup(cancel);
  async function run<T>(load: (signal: AbortSignal) => Promise<T>, done: (value: T) => void) {
    controller?.abort();
    controller = new AbortController();
    const { signal } = controller;
    setBusy(true);
    setError('');
    try {
      const value = await load(signal);
      if (!signal.aborted) done(value);
    } catch (e) {
      if (!signal.aborted) setError(e instanceof Error ? e.message : '操作失败');
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }
  return { busy, error, run, cancel };
}

function Title(props: { title: string; panel: Props }) {
  return <>
    <h3>{props.title}
      <button aria-label="关闭" onClick={props.panel.onClose}><X size={18}/></button>
    </h3>
    <div class="library-path">/{props.panel.path.join('/')}</div>
  </>;
}

function Row(props: { entry: Entry }) {
  return <>
    <Show when={props.entry.directory} fallback={<File size={17}/>}><Folder size={17}/></Show>
    <span>{props.entry.name}</span>
    <small>{props.entry.symlink ? '符号链接' : props.entry.directory ? '文件夹' : size(props.entry.size)}</small>
  </>;
}

function handleEscape(e: KeyboardEvent, onClose: () => void) {
  if (e.key === 'Escape' && !e.isComposing) {
    e.stopPropagation();
    onClose();
  }
}

export function SearchPanel(props: Props) {
  let input!: HTMLInputElement;
  const [query, setQuery] = createSignal('');
  const [content, setContent] = createSignal(false);
  const [hits, setHits] = createSignal<Hit[]>();
  const op = operation();
  onMount(() => input.focus());
  function submit(e: SubmitEvent) {
    e.preventDefault();
    if (!query().trim() || op.busy()) return;
    setHits(undefined);
    void op.run(signal => json<Hit[]>('library/search', {
      path: props.path, query: query().trim(), content: content(),
    }, signal), rows => setHits(rows));
  }
  return <section class="panel library" role="dialog" aria-modal="true" aria-label="搜索"
    onKeyDown={e => handleEscape(e, props.onClose)}>
    <Title title="搜索" panel={props}/>
    <form onSubmit={submit}>
      <input ref={input} type="search" aria-label="搜索词" placeholder="文件名或通配符，如 *.pdf"
        value={query()} onInput={e => setQuery(e.currentTarget.value)}/>
      <Show when={!op.busy()} fallback={<button type="button" onClick={op.cancel}>取消搜索</button>}>
        <button class="primary" disabled={!query().trim()}><Search size={16}/>搜索</button>
      </Show>
      <label><input type="checkbox" checked={content()} onChange={e => setContent(e.currentTarget.checked)}/>同时搜索文件内容</label>
    </form>
    <Show when={content()}><small>正文按字面匹配。每个文件最多读取 4 MiB 文本，办公文档和 PDF 最大 32 MiB。每次最多检索 64 个 PDF，需服务器支持。正文读取总预算为 256 MiB，超出后仅匹配文件名。</small></Show>
    <Show when={op.error()}><p role="alert">{op.error()}</p></Show>
    <Show when={hits()}>{rows => <>
      <p role="status">{rows().length === 500 ? '仅显示前 500 项' : '找到 ' + rows().length + ' 项'}</p>
      <div class="library-list"><For each={rows()}>{hit =>
        <button class="library-row" onClick={() => props.onOpen(hit.path, hit.directory)}>
          <Row entry={hit}/>
          <small class="library-context">/{hit.path.slice(0, -1).join('/')}</small>
          <Show when={hit.snippet}><span class="library-context">{hit.snippet}</span></Show>
        </button>
      }</For></div>
    </>}</Show>
    {props.actions}
  </section>;
}

export function InfoPanel(props: Props) {
  const [details, setDetails] = createSignal<Details>();
  const [counted, setCounted] = createSignal(false);
  const op = operation();
  function load(recursive: boolean) {
    const path = props.path;
    void op.run(signal => json<Details>('library/stat', { path, recursive }, signal), data => {
      setDetails(data);
      setCounted(recursive);
    });
  }
  createEffect(() => { setDetails(undefined); load(false); });
  return <section class="panel library" role="dialog" aria-modal="true" aria-label="详细信息"
    onKeyDown={e => handleEscape(e, props.onClose)}>
    <Title title="详细信息" panel={props}/>
    <Show when={details()}>{data => <>
      <dl>
        <dt>类型</dt><dd>{{ file: '文件', directory: '文件夹', volume: '存储卷' }[data().kind]}</dd>
        <Show when={data().kind === 'file' || counted()}>
          <dt>大小</dt><dd>{size(data().size)}（{data().size.toLocaleString('zh-CN')} 字节）</dd>
        </Show>
        <Show when={counted()}><dt>包含</dt><dd>{data().files} 个文件，{data().folders} 个文件夹</dd></Show>
        <dt>修改时间</dt><dd>{new Date(data().modified).toLocaleString('zh-CN')}</dd>
        <Show when={data().owner}><dt>所有者 UID:GID</dt><dd>{data().owner}</dd></Show>
        <dt>权限</dt><dd><code>{data().mode}</code></dd>
        <Show when={data().total > 0}><dt>卷可用空间</dt><dd>{size(data().free)} / {size(data().total)}</dd></Show>
      </dl>
      <Show when={data().kind !== 'file' && !props.restricted && !counted() && !op.busy()}>
        <button class="primary" onClick={() => load(true)}>统计文件夹大小</button>
      </Show>
    </>}</Show>
    <Show when={op.busy()}><p role="status">正在读取…</p></Show>
    <Show when={op.error()}><p role="alert">{op.error()}</p></Show>
    {props.actions}
  </section>;
}

export function ArchivePanel(props: Props) {
  const [entries, setEntries] = createSignal<Entry[]>();
  const [name, setName] = createSignal('');
  const [password, setPassword] = createSignal('');
  const [needsPassword, setNeedsPassword] = createSignal(false);
  const [limit, setLimit] = createSignal(200);
  const validName = () => {
    const value = name();
    return !!value.trim() && value === value.trim() && !value.startsWith('.') &&
      !/[\\/\x00-\x1f\x7f]/.test(value) && new TextEncoder().encode(value).length <= 255;
  };
  const op = operation();
  function inspect(path: string[], pw = '') {
    setEntries(undefined);
    void op.run(
      signal => json<Entry[]>('library/archive', pw ? { path, password: pw } : { path }, signal),
      rows => {
        setNeedsPassword(false);
        setEntries(rows);
      },
    );
  }
  createEffect(() => {
    const path = props.path;
    setName(path.at(-1)?.replace(/\.(tar\.gz|zip|tgz|tar|7z|rar)$/i, '') || '已解压');
    setPassword('');
    setNeedsPassword(false);
    setLimit(200);
    inspect(path);
  });
  createEffect(() => {
    if (op.error().includes('加密') || op.error().includes('密码')) {
      setNeedsPassword(true);
    }
  });
  function unlock(event: SubmitEvent) {
    event.preventDefault();
    if (op.busy() || !password()) return;
    inspect(props.path, password());
  }
  function extract(event: SubmitEvent) {
    event.preventDefault();
    if (!props.writable || op.busy() || !entries() || !validName()) return;
    const path = props.path;
    const destination = [...path.slice(0, -1), name()];
    const pw = password();
    void op.run(
      signal => request('library/extract', pw ? { path, destination, password: pw } : { path, destination }, signal),
      () => {
        setPassword('');
        props.onRefresh();
        props.onClose();
      },
    );
  }
  return <section class="panel library" role="dialog" aria-modal="true" aria-label="压缩包预览"
    onKeyDown={e => handleEscape(e, props.onClose)}>
    <Title title="压缩包预览" panel={props}/>
    <Show when={needsPassword() && !entries()}>
      <form onSubmit={unlock}>
        <input
          required
          type="password"
          autocomplete="off"
          data-1p-ignore="true"
          data-lpignore="true"
          data-bwignore="true"
          aria-label="压缩包密码"
          placeholder="输入压缩包密码" value={password()}
          onInput={e => setPassword(e.currentTarget.value)} disabled={op.busy()}/>
        <button class="primary" disabled={op.busy() || !password()}>解锁预览</button>
      </form>
    </Show>
    <Show when={entries()}>{rows => <>
      <p>{rows().length} 项 · 展开后 {size(rows().reduce((n, entry) => n + entry.size, 0))}</p>
      <div class="library-list">
        <For each={rows().slice(0, limit())}>{entry =>
          <div class="library-row"><Row entry={entry}/></div>
        }</For>
        <Show when={limit() < rows().length}>
          <button onClick={() => setLimit(n => n + 200)}>显示更多（已显示 {limit()} 项）</button>
        </Show>
      </div>
      <Show when={props.writable}>
        <form onSubmit={extract}>
          <Show when={needsPassword()}>
            <input
          required
          type="password"
          autocomplete="off"
          data-1p-ignore="true"
          data-lpignore="true"
          data-bwignore="true"
          aria-label="压缩包密码"
              placeholder="输入压缩包密码以解压" value={password()}
              onInput={e => setPassword(e.currentTarget.value)} disabled={op.busy()}/>
          </Show>
          <input required aria-label="新文件夹名称" value={name()} onInput={e => setName(e.currentTarget.value)}
            disabled={op.busy()} placeholder="新文件夹名称"/>
          <button class="primary" disabled={op.busy() || !validName() || (needsPassword() && !password())}>解压到新文件夹</button>
          <small>{validName() ? '在压缩包所在目录创建，不覆盖已有文件或文件夹。' : '请填写有效的文件夹名称，不含斜杠或开头的点，最长 255 字节。'}</small>
        </form>
      </Show>
    </>}</Show>
    <Show when={op.busy()}><p role="status">{entries() ? '正在解压…' : '正在读取…'}</p></Show>
    <Show when={op.error()}><p role="alert">{op.error()}</p></Show>
    {props.actions}
  </section>;
}
