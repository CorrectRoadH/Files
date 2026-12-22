import {
  For,
  Show,
  createEffect,
  createMemo,
  createSignal,
  onCleanup,
  onMount,
  untrack,
  type JSX,
} from 'solid-js';
import {
  Bold,
  CheckSquare,
  Code,
  Code2,
  Columns2,
  Eye,
  Heading1,
  Heading2,
  Heading3,
  History,
  Italic,
  Link,
  List,
  Pencil,
  Quote,
  RotateCcw,
  Save,
  Strikethrough,
  Table,
  WrapText,
  X,
} from 'lucide-solid';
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

export type EditorViewMode = 'preview' | 'split' | 'code';

type Props = {
  path: string[];
  writable: boolean;
  onClose: () => void;
  onRefresh: () => void;
  actions?: JSX.Element;
  history?: boolean;
  initialMode?: EditorViewMode;
  remote?: RemoteEditorTarget;
};
type DocumentData = { text: string; version: string };
type Revision = { id: string; size: number; modified: string };

const MD_MODE_KEY = 'files.mdViewMode';

export function isMarkdown(name: string): boolean {
  return /\.(?:mdx?|markdown)$/i.test(name);
}

export function isText(name: string): boolean {
  return (
    /^(?:dockerfile|containerfile|makefile|caddyfile|justfile|vagrantfile|procfile|brewfile|gemfile|rakefile|cmakelists\.txt|hosts|license|readme|changelog|\.(?:env|gitignore|gitattributes|editorconfig|npmrc|yarnrc|prettierrc|eslintrc|bashrc|zshrc|profile|vimrc|tmux\.conf)(?:\..*)?)$/i.test(
      name,
    ) ||
    /\.(?:txt|mdx?|markdown|log|csv|tsv|srt|vtt|ass|lrc|ini|cfg|conf|properties|env|gitignore|gitattributes|editorconfig|json[cl5]?|ndjson|ya?ml|toml|xml|svg|html?|css|scss|less|vue|svelte|astro|[cm]?[jt]sx?|py|go|mod|sum|rs|rb|php|java|kt|swift|lua|sql|sh|bash|zsh|fish|ps1|c|cc|cpp|h|hpp|cs|r|pl|dart|scala|tex|diff|patch|nix|service|timer|socket|mount|target|hcl|tfvars?|proto|graphql|gql|prisma|org|rst|adoc|lock)$/i.test(
      name,
    )
  );
}

const OBVIOUS_BINARY_RE =
  /\.(?:png|jpe?g|gif|webp|avif|bmp|ico|heic|heif|tiff?|psd|psb|ai|indd|mp4|m4v|mkv|webm|mov|avi|wmv|flv|ts|m2ts|mp3|flac|wav|ogg|m4a|aac|opus|wma|zip|tar|gz|tgz|bz2|xz|zst|7z|rar|cbz|cbr|cbt|pdf|epub|mobi|azw3?|docx?|xlsx?|pptx?|odt|ods|odp|hc|tc|vc|iso|img|dmg|exe|dll|so|dylib|bin|wasm|class|jar|pyc|o|a|deb|rpm|apk|ipa|ttf|otf|woff2?|sqlite3?|db)$/i;

export function canEditAsText(name: string, size: number): boolean {
  if (size > 4 * 1024 * 1024) return false;
  if (isText(name)) return true;
  return !OBVIOUS_BINARY_RE.test(name);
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
const keywords = new Set(
  'const var let func function def fn type interface class struct enum extends public private static export import from package include return yield break continue switch case default for while do range in of if else elif then fi end try catch except finally throw async await go defer new this self true false null nil None True False int string bool void select where insert update delete create table as and or not'.split(
    ' ',
  ),
);

// Tokenize only visible lines. Solid renders matched text as text nodes.
function highlight(line: string, name: string): JSX.Element {
  if (line.length > 2048 || /\.(txt|log|csv|tsv)$/i.test(name)) return line;
  const hash = /\.(py|rb|sh|bash|zsh|ya?ml|toml|conf|env|ini|nix|service|timer)$/i.test(name);
  const sql = /\.sql$/i.test(name);
  const tokens =
    /"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|`(?:\\.|[^`\\])*`|\/\/|--|#|\/\*.*?\*\/|<!--.*?-->|\b(?:0x[\da-fA-F]+|\d+(?:\.\d+)?)\b|[A-Za-z_$][\w$]*/g;
  const nodes: JSX.Element[] = [];
  let start = 0;
  for (const match of line.matchAll(tokens)) {
    const word = match[0];
    const i = match.index!;
    const rest =
      (hash && word === '#') || (sql && word === '--') || (!hash && !sql && word === '//');
    const kind =
      rest || word.startsWith('/*') || word.startsWith('<!--')
        ? 'comment'
        : /^['"`]/.test(word)
          ? 'string'
          : /^\d/.test(word)
            ? 'number'
            : keywords.has(sql ? word.toLowerCase() : word)
              ? 'keyword'
              : line[i + word.length] === '(' || line[i - 1] === '<'
                ? 'function'
                : '';
    if (!kind) continue;
    nodes.push(
      line.slice(start, i),
      <span class={'doc-' + kind}>{rest ? line.slice(i) : word}</span>,
    );
    if (rest) return nodes;
    start = i + word.length;
  }
  nodes.push(line.slice(start));
  return nodes;
}

function readStoredMdMode(): EditorViewMode | null {
  try {
    const v = localStorage.getItem(MD_MODE_KEY);
    if (v === 'preview' || v === 'split' || v === 'code') return v;
  } catch {
    // ignore storage failures
  }
  return null;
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
  const [textareaEl, setTextareaEl] = createSignal<HTMLTextAreaElement | undefined>();
  const controller = new AbortController();
  const path = [...props.path];
  const name = path[path.length - 1];
  const md = isMarkdown(name);
  const defaultMdMode = (): EditorViewMode => {
    if (!md) return 'code';
    if (props.history) return 'code';
    if (props.initialMode) return props.initialMode;
    if (!props.writable) return 'preview';
    const stored = readStoredMdMode();
    if (stored) return stored;
    return typeof window !== 'undefined' && window.innerWidth >= 920 ? 'split' : 'preview';
  };
  const [viewMode, setViewModeSignal] = createSignal<EditorViewMode>(defaultMdMode());
  const [softWrap, setSoftWrap] = createSignal<boolean>(md || /\.txt$/i.test(name));
  const original = createMemo(() => normalize(current()?.text ?? ''));
  const dirty = () => draft() !== original();
  const content = createMemo(() => (preview() ? normalize(preview()!.text) : draft()));
  const readonly = () => !props.writable || !!preview() || !current() || busy();
  const showEditorPane = () => !md || viewMode() !== 'preview';
  const [previewText, setPreviewText] = createSignal('');
  let previewTimer: number | undefined;
  let lastPreviewSource: DocumentData | undefined;
  let lastPreviewMode: EditorViewMode | undefined;
  createEffect(() => {
    if (!md) return;
    const mode = viewMode();
    if (mode === 'code') {
      clearTimeout(previewTimer);
      lastPreviewMode = mode;
      return;
    }
    const next = content();
    const docSource = preview() ?? current();
    const modeChanged = lastPreviewMode !== mode;
    const sourceChanged = lastPreviewSource !== docSource;
    lastPreviewMode = mode;
    lastPreviewSource = docSource;
    clearTimeout(previewTimer);
    if (modeChanged || sourceChanged || mode === 'preview') {
      setPreviewText(next);
      return;
    }
    if (next === untrack(previewText)) return;
    previewTimer = window.setTimeout(() => {
      setPreviewText(next);
    }, 120);
  });
  onCleanup(() => clearTimeout(previewTimer));
  let dialog!: HTMLDialogElement;
  const api = <T,>(action: string, body: object = {}) =>
    json<T>('documents/' + action, { path, ...body }, controller.signal);

  function setViewMode(mode: EditorViewMode) {
    setViewModeSignal(mode);
    if (md && props.writable) {
      try {
        localStorage.setItem(MD_MODE_KEY, mode);
      } catch {
        // ignore storage failures
      }
    }
    if (mode !== 'preview') {
      queueMicrotask(() => textareaEl()?.focus());
    }
  }

  function enterEditMode() {
    if (!props.writable) return;
    if (md) {
      setViewMode(typeof window !== 'undefined' && window.innerWidth >= 920 ? 'split' : 'code');
    } else {
      queueMicrotask(() => textareaEl()?.focus());
    }
  }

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
    try {
      await task();
    } catch (e) {
      if (!controller.signal.aborted) setError(e instanceof Error ? e.message : '操作失败');
    } finally {
      setBusy(false);
    }
  }
  function resetView() {
    const el = textareaEl();
    if (el) {
      el.scrollTop = el.scrollLeft = 0;
      el.setSelectionRange(0, 0);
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
      if (new TextEncoder().encode(text).length > 4 * 1024 * 1024)
        throw Error('文件超过 4 MiB，无法保存');
      setCurrent(await saveDoc(text, doc.version));
      if (!controller.signal.aborted) props.onRefresh();
      if (history() && !props.remote) await list();
    });
  }
  function restore() {
    if (
      !props.writable ||
      !preview() ||
      busy() ||
      !confirm(
        dirty()
          ? '恢复将丢弃未保存的编辑，当前磁盘版本会保留。继续吗？'
          : '恢复此版本？当前文件会保存为历史版本。',
      )
    )
      return;
    void run(async () => {
      accept(
        await api<DocumentData>('restore', { id: preview()!.version, version: current()!.version }),
      );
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

  function applyEdit(
    transform: (
      text: string,
      start: number,
      end: number,
    ) => { text: string; selectStart: number; selectEnd: number },
  ) {
    if (readonly()) return;
    const el = textareaEl();
    const text = draft();
    const start = el ? el.selectionStart : text.length;
    const end = el ? el.selectionEnd : text.length;
    const next = transform(text, start, end);
    setDraft(next.text);
    setCursor(next.selectEnd);
    queueMicrotask(() => {
      const target = textareaEl();
      if (!target) return;
      target.focus();
      target.setSelectionRange(next.selectStart, next.selectEnd);
    });
  }

  function wrapSelection(before: string, after: string, placeholder: string) {
    applyEdit((text, start, end) => {
      const selected = text.slice(start, end);
      const inner = selected || placeholder;
      const inserted = before + inner + after;
      const nextText = text.slice(0, start) + inserted + text.slice(end);
      return {
        text: nextText,
        selectStart: start + before.length,
        selectEnd: start + before.length + inner.length,
      };
    });
  }

  function prefixLine(prefix: string, placeholder: string) {
    applyEdit((text, start, end) => {
      const lineStart = text.lastIndexOf('\n', Math.max(0, start - 1)) + 1;
      const selected = text.slice(start, end);
      if (!selected && start === lineStart) {
        const inserted = prefix + placeholder;
        return {
          text: text.slice(0, start) + inserted + text.slice(end),
          selectStart: start + prefix.length,
          selectEnd: start + inserted.length,
        };
      }
      const nextText = text.slice(0, lineStart) + prefix + text.slice(lineStart);
      return {
        text: nextText,
        selectStart: start + prefix.length,
        selectEnd: end + prefix.length,
      };
    });
  }

  function insertBlock(snippet: string) {
    applyEdit((text, start, end) => {
      const needLead = start > 0 && text[start - 1] !== '\n' ? '\n\n' : '';
      const needTrail = end < text.length && text[end] !== '\n' ? '\n' : '';
      const inserted = needLead + snippet + needTrail;
      return {
        text: text.slice(0, start) + inserted + text.slice(end),
        selectStart: start + inserted.length,
        selectEnd: start + inserted.length,
      };
    });
  }

  function toggleTaskLine(lineIndex: number, checked: boolean) {
    if (readonly()) return;
    const lines = draft().split('\n');
    if (lineIndex < 0 || lineIndex >= lines.length) return;
    lines[lineIndex] = lines[lineIndex].replace(
      /^(\s*[-*+]\s+)\[[ xX]\]/,
      `$1[${checked ? 'x' : ' '}]`,
    );
    const nextText = lines.join('\n');
    setDraft(nextText);
    clearTimeout(previewTimer);
    setPreviewText(nextText);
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

  function onTextareaKeyDown(e: KeyboardEvent) {
    if (e.isComposing || readonly()) return;
    if (e.key === 'Tab') {
      e.preventDefault();
      applyEdit((text, start, end) => ({
        text: text.slice(0, start) + '  ' + text.slice(end),
        selectStart: start + 2,
        selectEnd: start + 2,
      }));
      return;
    }
    if (md && (e.metaKey || e.ctrlKey) && !e.altKey) {
      const k = e.key.toLowerCase();
      if (k === 'b') {
        e.preventDefault();
        wrapSelection('**', '**', '加粗文字');
      } else if (k === 'i') {
        e.preventDefault();
        wrapSelection('*', '*', '斜体文字');
      }
    }
  }

  function beforeUnload(e: BeforeUnloadEvent) {
    if (dirty()) {
      e.preventDefault();
      e.returnValue = true;
    }
  }

  createEffect(() => {
    const el = textareaEl();
    if (!el || softWrap()) return;
    setHeight(el.clientHeight || 600);
    const observer = new ResizeObserver(() => {
      setHeight(el.clientHeight || 600);
    });
    observer.observe(el);
    onCleanup(() => observer.disconnect());
  });

  onMount(() => {
    dialog.showModal();
    window.addEventListener('beforeunload', beforeUnload);
    onCleanup(() => {
      controller.abort();
      window.removeEventListener('beforeunload', beforeUnload);
      dialog.close();
    });
    reload();
    if (showEditorPane()) queueMicrotask(() => textareaEl()?.focus());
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
    const listRows = [];
    for (let i = first(); i < end; i++) {
      listRows.push({
        number: i + 1,
        text: content().slice(starts[i], i + 1 < starts.length ? starts[i + 1] - 1 : undefined),
      });
    }
    return listRows;
  });
  const position = createMemo(() => {
    const starts = offsets();
    let lo = 0,
      hi = starts.length;
    while (lo + 1 < hi) {
      const mid = (lo + hi) >>> 1;
      if (starts[mid] <= cursor()) lo = mid;
      else hi = mid;
    }
    return '行 ' + (lo + 1) + '，列 ' + (cursor() - starts[lo] + 1);
  });
  const track = () => {
    const el = textareaEl();
    if (el) setCursor(el.selectionStart);
  };
  const top = () => first() * lineHeight - scroll().y + 12 + 'px';

  return (
    <dialog
      class="files-editor"
      ref={dialog}
      aria-label={'文本编辑器 ' + name}
      on:cancel={(e) => {
        e.preventDefault();
        close();
      }}
      on:keydown={keydown}
    >
      <div class="doc-bar">
        <strong title={name}>
          {dirty() ? '● ' : ''}
          {name}
        </strong>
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
              <Eye />
              预览
            </button>
            <button
              type="button"
              classList={{ active: viewMode() === 'split' }}
              aria-pressed={viewMode() === 'split'}
              onClick={() => setViewMode('split')}
            >
              <Columns2 />
              分屏
            </button>
            <button
              type="button"
              classList={{ active: viewMode() === 'code' }}
              aria-pressed={viewMode() === 'code'}
              onClick={() => setViewMode('code')}
            >
              <Pencil />
              编辑
            </button>
          </div>
        </Show>
        <Show when={showEditorPane()}>
          <button
            type="button"
            aria-pressed={softWrap()}
            title={softWrap() ? '切换为等宽代码模式（带行号高亮）' : '切换为自动换行模式'}
            onClick={() => setSoftWrap((v) => !v)}
          >
            <WrapText />
            换行
          </button>
        </Show>
        {props.actions}
        <Show when={!props.remote}>
          <button
            disabled={busy() || !current()}
            aria-pressed={history()}
            onClick={() => {
              if (history()) {
                back();
                setHistory(false);
              } else {
                setHistory(true);
                void run(async () => {
                  await list();
                });
              }
            }}
          >
            <History />
            历史
          </button>
        </Show>
        <Show when={md && viewMode() === 'preview' && props.writable && !dirty()}>
          <button type="button" class="primary" onClick={enterEditMode}>
            <Pencil />
            编辑
          </button>
        </Show>
        <Show when={props.writable && (!md || viewMode() !== 'preview' || dirty() || !!preview())}>
          <Show
            when={preview()}
            fallback={
              <button
                class="primary"
                title={formatKey(getEffectiveAppBinding('editor.save')) || 'Ctrl / ⌘ + S'}
                disabled={readonly() || !dirty()}
                onClick={save}
              >
                <Save />
                保存
              </button>
            }
          >
            <button class="primary" disabled={busy()} onClick={restore}>
              <RotateCcw />
              恢复
            </button>
          </Show>
        </Show>
        <button aria-label="关闭" disabled={busy()} onClick={close}>
          <X />
        </button>
      </div>
      <Show when={md && showEditorPane() && props.writable && !preview()}>
        <div class="doc-md-toolbar" role="toolbar" aria-label="Markdown 格式工具栏">
          <button type="button" title="一级标题" onClick={() => prefixLine('# ', '标题')}>
            <Heading1 />
          </button>
          <button type="button" title="二级标题" onClick={() => prefixLine('## ', '二级标题')}>
            <Heading2 />
          </button>
          <button type="button" title="三级标题" onClick={() => prefixLine('### ', '三级标题')}>
            <Heading3 />
          </button>
          <span class="doc-tb-sep" aria-hidden="true" />
          <button
            type="button"
            title="加粗 (⌘B)"
            onClick={() => wrapSelection('**', '**', '加粗文字')}
          >
            <Bold />
          </button>
          <button
            type="button"
            title="斜体 (⌘I)"
            onClick={() => wrapSelection('*', '*', '斜体文字')}
          >
            <Italic />
          </button>
          <button
            type="button"
            title="删除线"
            onClick={() => wrapSelection('~~', '~~', '删除文字')}
          >
            <Strikethrough />
          </button>
          <button
            type="button"
            title="行内代码"
            onClick={() => wrapSelection('`', '`', 'code')}
          >
            <Code />
          </button>
          <span class="doc-tb-sep" aria-hidden="true" />
          <button type="button" title="无序列表" onClick={() => prefixLine('- ', '列表项')}>
            <List />
          </button>
          <button type="button" title="任务清单" onClick={() => prefixLine('- [ ] ', '待办事项')}>
            <CheckSquare />
          </button>
          <button type="button" title="引用" onClick={() => prefixLine('> ', '引用内容')}>
            <Quote />
          </button>
          <button
            type="button"
            title="链接"
            onClick={() => wrapSelection('[', '](https://)', '链接文字')}
          >
            <Link />
          </button>
          <button
            type="button"
            title="代码块"
            onClick={() => insertBlock('```\n\n```')}
          >
            <Code2 />
          </button>
          <button
            type="button"
            title="表格"
            onClick={() => insertBlock('| 列 1 | 列 2 |\n| --- | --- |\n| 内容 | 内容 |')}
          >
            <Table />
          </button>
        </div>
      </Show>
      <Show when={error()}>
        <div class="doc-error" role="alert">
          {error()}
          <button onClick={reload}>重新加载</button>
        </div>
      </Show>
      <div class="doc-body" classList={{ 'is-split': md && viewMode() === 'split' }}>
        <Show when={history() && !props.remote}>
          <div class="doc-history">
            <button disabled={busy()} aria-pressed={!preview()} onClick={back}>
              当前文件{dirty() ? '（有草稿）' : ''}
            </button>
            <For
              each={items()}
              fallback={<Show when={!busy() && !error()}>暂无历史版本</Show>}
            >
              {(item) => (
                <button
                  disabled={busy()}
                  aria-pressed={item.id === preview()?.version}
                  onClick={() =>
                    void run(async () => {
                      setPreview(await api<DocumentData>('snapshot', { id: item.id }));
                      resetView();
                    })
                  }
                >
                  {new Date(item.modified).toLocaleString('zh-CN')}
                  <small>{item.size.toLocaleString()} 字节</small>
                </button>
              )}
            </For>
          </div>
        </Show>
        <Show when={showEditorPane()}>
          <Show
            when={!softWrap()}
            fallback={
              <textarea
                ref={setTextareaEl}
                class="doc-prose"
                aria-label="文件内容"
                value={content()}
                readOnly={readonly()}
                spellcheck={md}
                autocomplete="off"
                placeholder={md ? '输入 Markdown 内容…' : '输入文件内容…'}
                onKeyDown={onTextareaKeyDown}
                onInput={(e) => {
                  setDraft(e.currentTarget.value);
                  track();
                }}
                onSelect={track}
                onKeyUp={track}
                onClick={track}
              />
            }
          >
            <div
              class="doc-code"
              style={{ '--gutter': Math.max(4, String(offsets().length).length + 2) + 'ch' }}
            >
              <div class="doc-lines" aria-hidden="true" style={{ top: top() }}>
                <For each={rows()}>{(row) => <div>{row.number}</div>}</For>
              </div>
              <div class="doc-window" aria-hidden="true">
                <div class="doc-paint" style={{ top: top(), left: 12 - scroll().x + 'px' }}>
                  <For each={rows()}>{(row) => <div>{highlight(row.text, name)}</div>}</For>
                </div>
              </div>
              <textarea
                ref={setTextareaEl}
                aria-label="文件内容"
                value={content()}
                readOnly={readonly()}
                wrap="off"
                spellcheck={false}
                autocapitalize="off"
                autocomplete="off"
                onKeyDown={onTextareaKeyDown}
                onInput={(e) => {
                  setDraft(e.currentTarget.value);
                  track();
                }}
                onSelect={track}
                onKeyUp={track}
                onClick={track}
                onScroll={() => {
                  const el = textareaEl();
                  if (el) setScroll({ x: el.scrollLeft, y: el.scrollTop });
                }}
              />
            </div>
          </Show>
        </Show>
        <Show when={md && viewMode() !== 'code'}>
          <div class="doc-md-pane">
            <MarkdownPreview
              text={previewText()}
              onToggleTask={!readonly() ? toggleTaskLine : undefined}
              onRequestEdit={viewMode() === 'preview' && props.writable ? enterEditMode : undefined}
            />
          </div>
        </Show>
      </div>
      <div class="doc-status" role="status">
        <span>
          {busy()
            ? '处理中…'
            : preview()
              ? '历史预览 · 只读'
              : !props.writable
                ? '只读'
                : dirty()
                  ? '尚未保存'
                  : props.remote
                    ? '已连接 · ' + props.remote.label
                    : '当前版本'}
        </span>
        <span>
          {position()} · 共 {offsets().length} 行
        </span>
      </div>
    </dialog>
  );
}
