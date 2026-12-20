import { For, Show, createMemo, createSignal, onCleanup, onMount, type JSX } from 'solid-js';
import { Code2, Columns2, Eye, History, RotateCcw, Save, X } from 'lucide-solid';
import { formatKey, getEffectiveAppBinding, createAppHotkey, createHotkeyScope } from '../hotkeys';
import { json } from '../api';
import MarkdownPreview from './MarkdownPreview';
import './editor.css';

export type RemoteEditorTarget = {
  providerId: string;
  locationId: string;
  revision?: string;
  label: string;
};

type Props = {
  path: string[];
  writable: boolean;
  onClose: () => void;
  onRefresh: () => void;
  actions?: JSX.Element;
  history?: boolean;
  remote?: RemoteEditorTarget;
};
type DocumentData = { text: string; version: string };
type Revision = { id: string; size: number; modified: string };

export function isMarkdown(name: string): boolean {
  return /\.(?:mdx?|markdown)$/i.test(name);
}

export function isText(name: string): boolean {
  return /^(?:dockerfile|makefile|license|readme|changelog|\.env(?:\..*)?)$/i.test(name) ||
    /\.(?:txt|mdx?|markdown|log|csv|tsv|srt|vtt|ass|lrc|ini|cfg|conf|properties|env|gitignore|gitattributes|editorconfig|json[cl5]?|ya?ml|toml|xml|svg|html?|css|scss|less|vue|svelte|[cm]?[jt]sx?|py|go|mod|sum|rs|rb|php|java|kt|swift|lua|sql|sh|bash|zsh|fish|ps1|c|cc|cpp|h|hpp|cs|r|pl|dart|scala|tex|diff|patch)$/i.test(name);
}

const normalize = (text: string) => text.replace(/\r\n?/g, '\n');
// Textareas expose LF. Retain each original separator when editing a file
// with mixed endings, and use the first separator for additional lines.
function encodeLines(text: string, original: string): string {
  const eol = original.match(/\r\n?|\n/)?.[0] ?? '\n';
  if (!original.includes('\r')) return text;
  const separators = /\r\n?|\n/g;
  let exhausted = false;
  return text.replace(/\n/g, () => {
    if (exhausted) return eol;
    const next = separators.exec(original);
    exhausted = !next;
    return next?.[0] ?? eol;
  });
}
const lineHeight = 22;
const keywords = new Set(('const var let func function def fn type interface class struct enum extends public private static export import from package include return yield break continue switch case default for while do range in of if else elif then fi end try catch except finally throw async await go defer new this self true false null nil None True False int string bool void select where insert update delete create table as and or not').split(' '));

// Tokenize only visible lines. Solid renders matched text as text nodes.
function highlight(line: string, name: string): JSX.Element {
  if (line.length > 2048 || /\.(txt|log|csv|tsv)$/i.test(name)) return line;
  const hash = /\.(py|rb|sh|bash|zsh|ya?ml|toml|conf|env|ini)$/i.test(name);
  const sql = /\.sql$/i.test(name);
  const tokens = /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|\x60(?:\\.|[^\x60\\])*\x60|\/\/|--|#|\/\*.*?\*\/|<!--.*?-->|\b(?:0x[\da-fA-F]+|\d+(?:\.\d+)?)\b|[A-Za-z_$][\w$]*/g;
  const nodes: JSX.Element[] = [];
  let start = 0;
  for (const match of line.matchAll(tokens)) {
    const word = match[0];
    const i = match.index!;
    const rest = (hash && word === '#') || (sql && word === '--') || (!hash && !sql && word === '//');
    const kind = rest || word.startsWith('/*') || word.startsWith('<!--') ? 'comment'
      : /^['"\x60]/.test(word) ? 'string' : /^\d/.test(word) ? 'number'
      : keywords.has(sql ? word.toLowerCase() : word) ? 'keyword'
      : line[i + word.length] === '(' || line[i - 1] === '<' ? 'function' : '';
    if (!kind) continue;
    nodes.push(line.slice(start, i), <span class={'doc-' + kind}>{rest ? line.slice(i) : word}</span>);
    if (rest) return nodes;
    start = i + word.length;
  }
  nodes.push(line.slice(start));
  return nodes;
}

export default function Editor(props: Props) {
  const [current, setCurrent] = createSignal<DocumentData>();
  const [draft, setDraft] = createSignal('');
  const [history, setHistory] = createSignal(!!props.history);
  const [items, setItems] = createSignal<Revision[]>([]);
  const [preview, setPreview] = createSignal<DocumentData>();
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [scroll, setScroll] = createSignal({ x: 0, y: 0 });
  const [height, setHeight] = createSignal(600);
  const [cursor, setCursor] = createSignal(0);
  const controller = new AbortController();
  const path = [...props.path];
  const name = path[path.length - 1];
  const md = isMarkdown(name);
  const [viewMode, setViewMode] = createSignal<'preview' | 'split' | 'code'>(
    md && !props.history ? 'preview' : 'code',
  );
  const original = createMemo(() => normalize(current()?.text ?? ''));
  const dirty = () => draft() !== original();
  const content = createMemo(() => preview() ? normalize(preview()!.text) : draft());
  const readonly = () => !props.writable || !!preview() || !current() || busy();
  let input: HTMLTextAreaElement | undefined;
  let dialog!: HTMLDialogElement;
  const api = <T,>(action: string, body: object = {}) =>
    json<T>('documents/' + action, { path, ...body }, controller.signal);

  async function readDoc(): Promise<DocumentData> {
    if (props.remote) {
      const r = props.remote;
      const res = await json<{ text: string }>(
        'providers/' + r.providerId + '/text-read',
        { id: r.locationId, revision: r.revision, path },
        controller.signal,
      );
      return { text: res.text, version: 'remote' };
    }
    return api<DocumentData>('read');
  }

  async function saveDoc(text: string, version: string): Promise<DocumentData> {
    if (props.remote) {
      const r = props.remote;
      await json(
        'providers/' + r.providerId + '/text-save',
        { id: r.locationId, revision: r.revision, path, text, overwrite: true },
        controller.signal,
      );
      return { text, version: 'remote' };
    }
    return api<DocumentData>('save', { text, version });
  }

  async function run(task: () => Promise<void>) {
    if (busy()) return;
    setBusy(true);
    setError('');
    try { await task(); }
    catch (e) { if (!controller.signal.aborted) setError(e instanceof Error ? e.message : '操作失败'); }
    finally { setBusy(false); }
  }
  function resetView() {
    if (input) {
      input.scrollTop = input.scrollLeft = 0;
      input.setSelectionRange(0, 0);
    }
    setCursor(0);
    setScroll({ x: 0, y: 0 });
  }
  function accept(data: DocumentData) {
    setCurrent(data);
    setDraft(normalize(data.text));
    setPreview(undefined);
    resetView();
  }
  const list = async () => setItems(await api<Revision[]>('list'));
  function reload() {
    if (dirty() && !confirm('重新加载将丢弃未保存的编辑，继续吗？')) return;
    void run(async () => {
      accept(await readDoc());
      setItems([]);
      if (history() && !props.remote) await list();
    });
  }
  function save() {
    if (readonly() || !dirty()) return;
    void run(async () => {
      const doc = current()!;
      const text = encodeLines(draft(), doc.text);
      if (new TextEncoder().encode(text).length > 4 * 1024 * 1024) throw Error('文件超过 4 MiB，无法保存');
      setCurrent(await saveDoc(text, doc.version));
      if (!controller.signal.aborted) props.onRefresh();
      if (history() && !props.remote) await list();
    });
  }
  function restore() {
    if (!props.writable || !preview() || busy() ||
        !confirm(dirty() ? '恢复将丢弃未保存的编辑，当前磁盘版本会保留。继续吗？' : '恢复此版本？当前文件会保存为历史版本。')) return;
    void run(async () => {
      accept(await api<DocumentData>('restore', { id: preview()!.version, version: current()!.version }));
      if (!controller.signal.aborted) props.onRefresh();
      await list();
    });
  }
  function back() {
    setPreview(undefined);
    resetView();
  }
  function close() {
    if (!busy() && (!dirty() || confirm('有未保存的编辑，确定要放弃并关闭吗？'))) props.onClose();
  }
  createHotkeyScope('editor', () => true, { exclusive: true });
  createAppHotkey(
    'editor.save',
    () => {
      save();
    },
    { capture: true, ignoreInputs: false },
  );

  function keydown(e: KeyboardEvent) {
    e.stopPropagation();
    if (e.isComposing) return;
    if (e.key === 'Escape') {
      e.preventDefault();
      if (!busy() && preview()) back();
      else close();
    }
  }
  function beforeUnload(e: BeforeUnloadEvent) {
    if (dirty()) { e.preventDefault(); e.returnValue = true; }
  }
  onMount(() => {
    dialog.showModal();
    const observer = new ResizeObserver(() => {
      if (input) setHeight(input.clientHeight || 600);
    });
    if (input) observer.observe(input);
    window.addEventListener('beforeunload', beforeUnload);
    onCleanup(() => {
      controller.abort();
      observer.disconnect();
      window.removeEventListener('beforeunload', beforeUnload);
      dialog.close();
    });
    reload();
    if (viewMode() !== 'preview') input?.focus();
  });

  // Keep a compact offset table instead of building DOM nodes for the whole file.
  const offsets = createMemo(() => {
    const text = content();
    let count = 1;
    for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) count++;
    const starts = new Uint32Array(count);
    let row = 1;
    for (let i = text.indexOf('\n'); i >= 0; i = text.indexOf('\n', i + 1)) starts[row++] = i + 1;
    return starts;
  });
  const first = createMemo(() => Math.max(0, Math.floor(scroll().y / lineHeight) - 1));
  const rows = createMemo(() => {
    const starts = offsets();
    const end = Math.min(starts.length, first() + Math.ceil(height() / lineHeight) + 3);
    const rows = [];
    for (let i = first(); i < end; i++) {
      rows.push({ number: i + 1, text: content().slice(starts[i], i + 1 < starts.length ? starts[i + 1] - 1 : undefined) });
    }
    return rows;
  });
  const position = createMemo(() => {
    const starts = offsets();
    let lo = 0, hi = starts.length;
    while (lo + 1 < hi) {
      const mid = (lo + hi) >>> 1;
      if (starts[mid] <= cursor()) lo = mid;
      else hi = mid;
    }
    return '行 ' + (lo + 1) + '，列 ' + (cursor() - starts[lo] + 1);
  });
  const track = () => {
    if (input) setCursor(input.selectionStart);
  };
  const top = () => first() * lineHeight - scroll().y + 12 + 'px';

  return <dialog class="files-editor" ref={dialog} aria-label={'文本编辑器 ' + name}
    on:cancel={e => { e.preventDefault(); close(); }} on:keydown={keydown}>
    <div class="doc-bar">
      <strong title={name}>{dirty() ? '● ' : ''}{name}</strong>
      <Show when={props.remote}>
        {(r) => <span class="doc-remote-pill">{r().label}</span>}
      </Show>
      <Show when={md}>
        <div class="doc-mode-switch" role="group" aria-label="视图模式">
          <button
            type="button"
            classList={{ active: viewMode() === 'preview' }}
            aria-pressed={viewMode() === 'preview'}
            onClick={() => setViewMode('preview')}
          >
            <Eye />预览
          </button>
          <button
            type="button"
            classList={{ active: viewMode() === 'split' }}
            aria-pressed={viewMode() === 'split'}
            onClick={() => setViewMode('split')}
          >
            <Columns2 />分屏
          </button>
          <button
            type="button"
            classList={{ active: viewMode() === 'code' }}
            aria-pressed={viewMode() === 'code'}
            onClick={() => setViewMode('code')}
          >
            <Code2 />源码
          </button>
        </div>
      </Show>
      {props.actions}
      <Show when={!props.remote}>
        <button disabled={busy() || !current()} aria-pressed={history()} onClick={() => {
          if (history()) { back(); setHistory(false); }
          else { setHistory(true); void run(async () => { await list(); }); }
        }}><History/>历史</button>
      </Show>
      <Show when={props.writable}>
        <Show when={preview()} fallback={<button class="primary" title={formatKey(getEffectiveAppBinding('editor.save')) || 'Ctrl / ⌘ + S'} disabled={readonly() || !dirty()} onClick={save}><Save/>保存</button>}>
          <button class="primary" disabled={busy()} onClick={restore}><RotateCcw/>恢复</button>
        </Show>
      </Show>
      <button aria-label="关闭" disabled={busy()} onClick={close}><X/></button>
    </div>
    <Show when={error()}><div class="doc-error" role="alert">{error()}<button onClick={reload}>重新加载</button></div></Show>
    <div class="doc-body" classList={{ 'is-split': md && viewMode() === 'split' }}>
      <Show when={history() && !props.remote}>
        <div class="doc-history">
          <button disabled={busy()} aria-pressed={!preview()} onClick={back}>当前文件{dirty() ? '（有草稿）' : ''}</button>
          <For each={items()} fallback={<Show when={!busy() && !error()}>暂无历史版本</Show>}>{item =>
            <button disabled={busy()} aria-pressed={item.id === preview()?.version} onClick={() => void run(async () => {
              setPreview(await api<DocumentData>('snapshot', { id: item.id }));
              resetView();
            })}>
              {new Date(item.modified).toLocaleString('zh-CN')}<small>{item.size.toLocaleString()} 字节</small>
            </button>
          }</For>
        </div>
      </Show>
      <Show when={!md || viewMode() !== 'preview'}>
        <div class="doc-code" style={{'--gutter': Math.max(4, String(offsets().length).length + 2) + 'ch'}}>
          <div class="doc-lines" aria-hidden="true" style={{top: top()}}>
            <For each={rows()}>{row => <div>{row.number}</div>}</For>
          </div>
          <div class="doc-window" aria-hidden="true">
            <div class="doc-paint" style={{top: top(), left: 12 - scroll().x + 'px'}}>
              <For each={rows()}>{row => <div>{highlight(row.text, name)}</div>}</For>
            </div>
          </div>
          <textarea ref={input} aria-label="文件内容" value={content()} readOnly={readonly()} wrap="off"
            spellcheck={false} autocapitalize="off" autocomplete="off"
            onInput={e => { setDraft(e.currentTarget.value); track(); }}
            onSelect={track} onKeyUp={track} onClick={track}
            onScroll={() => { if (input) setScroll({ x: input.scrollLeft, y: input.scrollTop }); }}/>
        </div>
      </Show>
      <Show when={md && viewMode() !== 'code'}>
        <div class="doc-md-pane">
          <MarkdownPreview text={content()} />
        </div>
      </Show>
    </div>
    <div class="doc-status" role="status">
      <span>{busy() ? '处理中…' : preview() ? '历史预览 · 只读' : !props.writable ? '只读' : dirty() ? '尚未保存' : props.remote ? '已连接 · ' + props.remote.label : '当前版本'}</span>
      <span>{position()} · 共 {offsets().length} 行</span>
    </div>
  </dialog>;
}
