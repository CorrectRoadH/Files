import { createEffect, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import {
  Clock,
  CornerDownLeft,
  FileText,
  Folder,
  RefreshCw,
  Search,
  Trash2,
  X,
} from 'lucide-solid';
import { json, message, size, type Entry, type FileTypeBadge } from './api';
import { EntryIcon } from './Browser';

const HISTORY_KEY = 'files_search_history';
const MAX_HISTORY = 8;

type Hit = Entry & { path: string[]; snippet?: string };
type Scope = 'all' | 'current';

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
  onClose: () => void;
  onOpen: (path: string[], directory: boolean) => void;
}) {
  let input!: HTMLInputElement;
  let listEl: HTMLDivElement | undefined;
  const [query, setQuery] = createSignal('');
  const [scope, setScope] = createSignal<Scope>('all');
  const [content, setContent] = createSignal(false);
  const [hits, setHits] = createSignal<Hit[]>();
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [history, setHistory] = createSignal<string[]>(readHistory());
  const [activeIndex, setActiveIndex] = createSignal(0);
  const [lastKey, setLastKey] = createSignal('');

  let controller: AbortController | undefined;
  let debounceTimer: number | undefined;

  const currentDirName = () => props.currentPath.at(-1) || '';
  const hasSubfolder = () => props.currentPath.length > 0;
  const targetPath = () => (scope() === 'current' && hasSubfolder() ? props.currentPath : []);
  const searchKey = () =>
    JSON.stringify([query().trim(), scope() === 'current' ? props.currentPath : [], content()]);
  const showHistory = () => !query().trim() && history().length > 0;

  function cancelPending() {
    clearTimeout(debounceTimer);
    controller?.abort();
    controller = undefined;
    setBusy(false);
  }

  onMount(() => {
    input.focus();
  });

  onCleanup(() => {
    cancelPending();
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

  async function executeSearch(saveTerm = false) {
    const q = query().trim();
    clearTimeout(debounceTimer);
    if (!q) {
      cancelPending();
      setHits(undefined);
      setError('');
      setLastKey('');
      setActiveIndex(0);
      return;
    }
    if (saveTerm) recordHistory(q);
    controller?.abort();
    controller = new AbortController();
    const { signal } = controller;
    const key = searchKey();
    setBusy(true);
    setError('');
    try {
      const rows = await json<Hit[]>(
        'library/search',
        { path: targetPath(), query: q, content: content() },
        signal,
      );
      if (signal.aborted) return;
      setHits(rows);
      setLastKey(key);
      setActiveIndex(0);
    } catch (e) {
      if (!signal.aborted) setError(message(e));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }

  function scheduleSearch() {
    clearTimeout(debounceTimer);
    const q = query().trim();
    if (!q) {
      cancelPending();
      setHits(undefined);
      setError('');
      setLastKey('');
      setActiveIndex(0);
      return;
    }
    if (content()) return;
    debounceTimer = window.setTimeout(() => {
      void executeSearch(false);
    }, 250);
  }

  function onInput(value: string) {
    setQuery(value);
    setActiveIndex(0);
    scheduleSearch();
  }

  function clearQuery() {
    setQuery('');
    cancelPending();
    setHits(undefined);
    setError('');
    setLastKey('');
    setActiveIndex(0);
    input.focus();
  }

  function switchScope(next: Scope) {
    if (scope() === next) return;
    setScope(next);
    setHits(undefined);
    setActiveIndex(0);
    if (query().trim() && !content()) {
      void executeSearch(false);
    } else if (query().trim() && content()) {
      setLastKey('');
    }
  }

  function toggleContent() {
    const next = !content();
    setContent(next);
    setLastKey('');
    if (!next && query().trim()) {
      void executeSearch(false);
    }
  }

  function pickHistory(term: string) {
    setQuery(term);
    setActiveIndex(0);
    input.focus();
    void executeSearch(true);
  }

  function openHit(hit: Hit) {
    recordHistory(query());
    props.onOpen(hit.path, hit.directory);
  }

  createEffect(() => {
    const idx = activeIndex();
    const row = listEl?.querySelector<HTMLElement>(`[data-idx="${idx}"]`);
    row?.scrollIntoView({ block: 'nearest' });
  });

  function onKeyDown(e: KeyboardEvent) {
    if (e.isComposing) return;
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
      const count = showHistory() ? history().length : hits()?.length || 0;
      if (!count) return;
      e.preventDefault();
      const delta = e.key === 'ArrowDown' ? 1 : -1;
      setActiveIndex((cur) => (cur + delta + count) % count);
      return;
    }
    if (e.key === 'Enter') {
      e.preventDefault();
      if (showHistory()) {
        const term = history()[activeIndex()];
        if (term) pickHistory(term);
        return;
      }
      if (!query().trim()) return;
      if (lastKey() !== searchKey() || hits() === undefined) {
        void executeSearch(true);
        return;
      }
      const list = hits();
      if (list && list.length > 0) {
        const hit = list[Math.min(activeIndex(), list.length - 1)];
        if (hit) openHit(hit);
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
            placeholder="搜索文件名或通配符，如 *.pdf"
            value={query()}
            onInput={(e) => onInput(e.currentTarget.value)}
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
          <Show when={content()}>
            <Show
              when={!busy()}
              fallback={
                <button type="button" class="secondary search-submit" onClick={cancelPending}>
                  取消
                </button>
              }
            >
              <button
                type="button"
                class="primary search-submit"
                disabled={!query().trim()}
                onClick={() => void executeSearch(true)}
              >
                搜索
              </button>
            </Show>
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
            <button
              type="button"
              class="search-pill"
              classList={{ active: scope() === 'all' }}
              onClick={() => switchScope('all')}
            >
              全部位置
            </button>
            <Show when={hasSubfolder()}>
              <span class="search-divider" aria-hidden="true" />
              <button
                type="button"
                class="search-pill"
                classList={{ active: scope() === 'current' }}
                title={'在当前文件夹中搜索：/' + props.currentPath.join('/')}
                onClick={() => switchScope('current')}
              >
                <Folder />
                <span>当前文件夹 (&apos;{currentDirName()}&apos;)</span>
              </button>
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
          <Show when={hits()}>
            {(rows) => (
              <span class="search-count" role="status">
                {rows().length === 500 ? '仅显示前 500 项' : '找到 ' + rows().length + ' 项'}
              </span>
            )}
          </Show>
        </div>

        <Show when={content()}>
          <div class="search-hint">
            正文按字面匹配，按 Enter 或点击搜索执行。单文件上限 4 MiB（办公文档/PDF 32 MiB），总读取预算 256 MiB。
          </div>
        </Show>

        <Show when={error()}>
          <div class="search-error" role="alert">
            {error()}
          </div>
        </Show>

        <div class="search-dialog-body" ref={listEl}>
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

          <Show when={!showHistory() && !query().trim()}>
            <div class="search-empty">
              <Search />
              <strong>快速定位文件和文件夹</strong>
              <p>输入关键词或通配符（如 *.pdf），即时匹配全部本地位置。</p>
            </div>
          </Show>

          <Show when={query().trim() && !busy() && hits() && hits()!.length === 0}>
            <div class="search-empty">
              <Search />
              <strong>
                {scope() === 'current'
                  ? `在“${currentDirName()}”中未找到“${query().trim()}”`
                  : `未找到与“${query().trim()}”匹配的项目`}
              </strong>
              <Show when={scope() === 'current'}>
                <button
                  type="button"
                  class="secondary"
                  onClick={() => {
                    setScope('all');
                    void executeSearch(false);
                  }}
                >
                  在全部位置搜索
                </button>
              </Show>
            </div>
          </Show>

          <Show when={query().trim() && content() && hits() === undefined && !busy() && !error()}>
            <div class="search-empty">
              <FileText />
              <strong>按 Enter 开始正文检索</strong>
              <p>为避免频繁扫描磁盘，正文搜索不会在输入时自动触发。</p>
            </div>
          </Show>

          <Show when={hits() && hits()!.length > 0}>
            <div class="search-results" role="listbox" aria-label="搜索结果">
              <For each={hits()}>
                {(hit, i) => (
                  <button
                    type="button"
                    role="option"
                    aria-selected={activeIndex() === i()}
                    class="search-hit"
                    classList={{ active: activeIndex() === i() }}
                    data-idx={i()}
                    onMouseEnter={() => setActiveIndex(i())}
                    onClick={() => openHit(hit)}
                  >
                    <EntryIcon
                      entry={hit}
                      path={hit.path.slice(0, -1)}
                      thumbnails={false}
                      fileTypes={props.fileTypes}
                    />
                    <div class="search-hit-main">
                      <div class="search-hit-top">
                        <strong>{hit.name}</strong>
                        <small>{hit.directory ? '文件夹' : size(hit.size)}</small>
                      </div>
                      <small class="search-hit-path">
                        /{hit.path.slice(0, -1).join('/')}
                      </small>
                      <Show when={hit.snippet}>
                        <span class="search-hit-snippet">{hit.snippet}</span>
                      </Show>
                    </div>
                  </button>
                )}
              </For>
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
