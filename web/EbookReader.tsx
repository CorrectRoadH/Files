import { createEffect, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import { ChevronLeft, ChevronRight, Download, List, Search, SlidersHorizontal } from 'lucide-solid';
import type { EbookPosition, EbookPreferences, EbookView } from './api';
import { createAppHotkey, createHotkeyScope } from './hotkeys';
import type { Book, FoliateView, Location, Navigation, SearchMatch, TocItem } from 'foliate-js/view.js';
import './ebook/reader.css';

const defaults: EbookPreferences = {
  flow: 'paginated', theme: 'system', font: 'serif', fontSize: 18, lineHeight: 1.6, lineWidth: 620,
};

const palettes = {
  light: { background: '#fcfbf8', text: '#272622', link: '#28538d', code: '#efede8', border: '#d6d3cb' },
  sepia: { background: '#f3e7cd', text: '#3d2c1b', link: '#764111', code: '#e6d8bc', border: '#cbb898' },
  dark: { background: '#202126', text: '#e4e3df', link: '#9ec7ff', code: '#2b2d34', border: '#51535d' },
};

function chapterStyles(prefs: EbookPreferences, palette: typeof palettes.light) {
  return `
    :root { --theme-bg-color: ${palette.background}; color: ${palette.text}; }
    :root, body { color: ${palette.text} !important; }
    body { font: ${prefs.fontSize}px/${prefs.lineHeight} ${prefs.font} !important; }
    :where(p, li, blockquote, td) { line-height: ${prefs.lineHeight} !important; }
    :any-link { color: ${palette.link}; }
    pre, code, kbd { font-family: monospace !important; }
    pre { white-space: pre-wrap; overflow-wrap: anywhere; padding: 0.75em; }
    pre, code { background: ${palette.code}; }
    td, th, blockquote { border-color: ${palette.border}; }
    table { max-inline-size: 100%; }
    img, video { object-fit: contain; }
  `;
}

type TocEntry = Omit<TocItem, 'href' | 'subitems'> & {
  href: Navigation;
  subitems?: TocEntry[];
};

function TocList(props: { items: TocEntry[]; current: Navigation | undefined; go: (target: Navigation) => void }) {
  return (
    <ul>
      <For each={props.items}>
        {(item) => (
          <li>
            <button type="button" aria-current={props.current === item.href ? 'location' : undefined}
              onClick={() => props.go(item.href)}>{item.label}</button>
            <Show when={item.subitems?.length}>
              <TocList items={item.subitems!} current={props.current} go={props.go} />
            </Show>
          </li>
        )}
      </For>
    </ul>
  );
}

export default function EbookReader(props: {
  name: string;
  source: string;
  initial: EbookView;
  save: (update: EbookView, signal: AbortSignal) => Promise<void>;
  beforeClose: (flush?: () => Promise<void>) => void;
  close: () => void;
}) {
  const controller = new AbortController();
  const systemTheme = matchMedia('(prefers-color-scheme: dark)');
  const [darkSystem, setDarkSystem] = createSignal(systemTheme.matches);
  const [preferences, setPreferences] = createSignal({ ...defaults, ...props.initial.preferences });
  const theme = () => {
    const selected = preferences().theme;
    return selected === 'system' ? (darkSystem() ? 'dark' : 'light') : selected;
  };
  const palette = () => palettes[theme()];
  const [reader, setReader] = createSignal<FoliateView>();
  const [ready, setReady] = createSignal(false);
  const [error, setError] = createSignal('');
  const [saveError, setSaveError] = createSignal(false);
  const [location, setLocation] = createSignal<Location>();
  const [toc, setToc] = createSignal<TocEntry[]>([]);
  const [panel, setPanel] = createSignal<'toc' | 'search' | 'settings'>();
  const [chapterDocs, setChapterDocs] = createSignal<Document[]>([]);
  const [query, setQuery] = createSignal('');
  const [matches, setMatches] = createSignal<(SearchMatch & { label: string })[]>([]);
  const [searchStatus, setSearchStatus] = createSignal('');
  const [seeking, setSeeking] = createSignal<number>();
  let stage!: HTMLDivElement;
  let searchInput!: HTMLInputElement;
  let searchRun = 0;
  let searchTask = Promise.resolve();
  let saveTimer: number | undefined;
  let saving: Promise<void> | undefined;
  let pending: EbookView = {};
  let navigating = false;
  let closing = false;
  let book: Book | undefined;
  let view: FoliateView | undefined;
  let opening: Promise<void> | undefined;

  function queueSave(update: EbookView) {
    pending = { ...pending, ...update };
    clearTimeout(saveTimer);
    saveTimer = window.setTimeout(() => void flush(), 600);
  }

  async function flush() {
    clearTimeout(saveTimer);
    if (saving) await saving;
    while (!controller.signal.aborted && (pending.position || pending.preferences)) {
      if (saving) {
        await saving;
        continue;
      }
      const update = pending;
      pending = {};
      let failed = false;
      saving = props.save(update, controller.signal).then(() => { setSaveError(false); }, () => {
        if (!controller.signal.aborted) {
          setSaveError(true);
          pending = { ...update, ...pending };
          failed = true;
        }
      });
      try {
        await saving;
      } finally {
        saving = undefined;
      }
      if (failed) return;
    }
  }

  function change<K extends keyof EbookPreferences>(key: K, value: EbookPreferences[K]) {
    const next = { ...preferences(), [key]: value };
    setPreferences(next);
    queueSave({ preferences: next });
  }

  function relocate(detail: Location) {
    setLocation(detail);
    const chapter = detail.section?.current;
    if (chapter === undefined || !Number.isFinite(detail.fraction)) return;
    const position: EbookPosition = {
      chapter,
      cfi: detail.cfi,
      fraction: Math.max(0, Math.min(1, detail.fraction!)),
    };
    if (ready() && !closing) queueSave({ position });
  }

  function layout(v: FoliateView, doc?: Document) {
    const p = preferences();
    if (v.isFixedLayout) {
      for (const d of doc ? [doc] : v.renderer.getContents().map((item) => item.doc)) {
        if (d) d.documentElement.style.backgroundColor = palette().background;
      }
      return;
    }
    for (const [key, value] of Object.entries({
      flow: p.flow,
      'max-inline-size': p.lineWidth + 'px',
      'max-column-count': stage.clientWidth >= 1024 ? '2' : '1',
    })) {
      if (v.renderer.getAttribute(key) !== value) v.renderer.setAttribute(key, value);
    }
    v.renderer.setStyles?.(chapterStyles(p, palette()));
  }

  function loadError(e: unknown) {
    if (controller.signal.aborted) return;
    setError(e instanceof Error && e.message === 'MOBI DRM'
      ? '这本电子书受 DRM 保护，无法在浏览器中打开。'
      : '无法读取这本电子书。文件可能损坏、受保护或格式不受支持。');
    setReady(false);
  }

  async function open() {
    const { signal } = controller;
    try {
      const downloading = fetch(props.source, { signal, redirect: 'error', credentials: 'same-origin' });
      const [response, { makeBook }] = await Promise.all([downloading, import('foliate-js/view.js')]);
      if (response.status === 401) window.dispatchEvent(new Event('expired'));
      if (!response.ok) {
        setError('无法读取文件，请检查下载权限和存储连接。');
        return;
      }
      const blob = await response.blob();
      if (signal.aborted) return;
      book = await makeBook(new File([blob], props.name.toLowerCase()));
      if (signal.aborted) return;
      if (!book.sections.length) throw Error('Empty book');
      const v = view = document.createElement('foliate-view') as FoliateView;
      stage.append(v);
      v.addEventListener('relocate', (e) => relocate((e as CustomEvent<Location>).detail));
      v.addEventListener('load', (e) => {
        const { doc } = (e as CustomEvent<{ doc: Document }>).detail;
        setChapterDocs((docs) => [...docs.filter((d) => d.defaultView?.frameElement?.isConnected), doc]);
        if (v.isFixedLayout) layout(v, doc);
      });
      await v.open(book);
      if (signal.aborted) return;
      setReader(v);
      layout(v);
      setToc(book.toc?.length ? book.toc : book.sections.flatMap((section, index) =>
        section.linear === 'no' ? [] : [{ label: '第 ' + (index + 1) + ' 节', href: index }]));

      const saved = props.initial.position;
      const first = Math.max(0, book.sections.findIndex((section) => section.linear !== 'no'));
      const target = saved?.cfi ? v.resolveNavigation(saved.cfi) : undefined;
      if (target && target.index >= 0 && target.index < book.sections.length) {
        try {
          await v.renderer.goTo(target);
        } catch {
          await v.renderer.goTo({ index: Math.min(saved!.chapter, book.sections.length - 1) });
        }
      } else {
        await v.renderer.goTo({
          index: saved ? Math.min(saved.chapter, book.sections.length - 1) : first,
        });
        if (saved?.fraction && !v.isFixedLayout) {
          const approx = v.resolveNavigation({ fraction: saved.fraction });
          if (approx && approx.index === saved.chapter) await v.renderer.goTo(approx);
        }
      }
      if (!signal.aborted && !v.lastLocation) throw Error('No chapter loaded');
      if (!signal.aborted) {
        setReady(true);
        stage.focus({ preventScroll: true });
      }
    } catch (e) {
      loadError(e);
    }
  }

  async function navigate(run: (v: FoliateView) => Promise<unknown>) {
    const v = reader();
    if (!v || !ready() || closing || navigating) return;
    navigating = true;
    try {
      await run(v);
    } catch (e) {
      loadError(e);
    } finally {
      navigating = false;
    }
  }

  function togglePanel(next: 'toc' | 'search' | 'settings') {
    setPanel((current) => current === next ? undefined : next);
  }

  function showSearch() {
    setPanel('search');
    queueMicrotask(() => searchInput?.focus());
  }

  function escape() {
    if (panel()) setPanel();
    else props.close();
  }

  function find() {
    const term = query().trim();
    const run = ++searchRun;
    setMatches([]);
    setSearchStatus(term ? '正在搜索…' : '');
    searchTask = searchTask.catch(() => {}).then(async () => {
      const v = reader();
      if (run !== searchRun || !v) return;
      if (!term) {
        v.clearSearch();
        return;
      }
      for await (const result of v.search({ query: term })) {
        if (run !== searchRun || controller.signal.aborted) return;
        if (result === 'done') {
          setSearchStatus(matches().length ? '找到 ' + matches().length + ' 处匹配' : '没有找到匹配内容');
        } else if ('subitems' in result) {
          const label = result.label || '第 ' + (result.index + 1) + ' 节';
          setMatches((old) => [...old, ...result.subitems.slice(0, 500 - old.length).map((m) => ({ ...m, label }))]);
          if (matches().length >= 500) {
            setSearchStatus('显示前 500 处匹配');
            return;
          }
        }
      }
    }).catch(() => {
      if (run === searchRun && !controller.signal.aborted) setSearchStatus('无法完成搜索');
    });
  }

  createHotkeyScope('ebook', () => true, { exclusive: true });
  function keys(target?: Document) {
    const options = { target, capture: true, scope: 'ebook' };
    createAppHotkey('viewer.prev', () => void navigate((v) => v.goLeft()), options);
    createAppHotkey('viewer.next', () => void navigate((v) => v.goRight()), options);
    createAppHotkey('ebook.forward', () => void navigate((v) => v.next()), options);
    createAppHotkey('ebook.backward', () => void navigate((v) => v.prev()), options);
    createAppHotkey('ebook.forwardLetter', () => void navigate((v) => v.next()), options);
    createAppHotkey('ebook.backwardLetter', () => void navigate((v) => v.prev()), options);
    createAppHotkey('ebook.toc', () => togglePanel('toc'), options);
    createAppHotkey('ebook.search', showSearch, options);
    createAppHotkey('ebook.find', showSearch, options);
    createAppHotkey('ebook.close', escape, options);
  }
  keys();
  createEffect(() => {
    for (const doc of chapterDocs()) keys(doc);
  });

  createEffect(() => {
    const v = reader();
    if (v) layout(v);
  });

  onMount(() => {
    const systemChanged = (e: MediaQueryListEvent) => setDarkSystem(e.matches);
    systemTheme.addEventListener('change', systemChanged);
    const resize = new ResizeObserver(() => {
      const v = reader();
      if (v && !v.isFixedLayout) {
        const columns = stage.clientWidth >= 1024 ? '2' : '1';
        if (v.renderer.getAttribute('max-column-count') !== columns) v.renderer.setAttribute('max-column-count', columns);
      }
    });
    resize.observe(stage);
    onCleanup(() => {
      resize.disconnect();
      systemTheme.removeEventListener('change', systemChanged);
    });
    opening = open();
    props.beforeClose(async () => {
      reader()?.renderer.reportPosition?.();
      closing = true;
      if (!ready()) controller.abort();
      const timeout = window.setTimeout(() => controller.abort(), 1800);
      try {
        await flush();
      } finally {
        clearTimeout(timeout);
      }
    });
  });

  onCleanup(() => {
    controller.abort();
    ++searchRun;
    clearTimeout(saveTimer);
    props.beforeClose();
    void Promise.allSettled([opening, searchTask]).then(() => {
      try {
        if (view?.renderer) view.close();
      } finally {
        book?.destroy?.();
        view?.remove();
      }
    });
  });

  const progress = () => Math.round(Math.max(0, Math.min(1, location()?.fraction || 0)) * 1000);
  const section = () => location()?.section;
  const current = () => location()?.tocItem?.href ?? section()?.current;
  const jump = (target: Navigation) => void navigate((v) => v.goTo(target));

  return (
    <section class="ebook" data-theme={theme()} style={{
      '--ebook-bg': palette().background, '--ebook-fg': palette().text, '--ebook-edge': palette().border,
    }}>
      <div class="ebook-toolbar" aria-label="阅读工具">
        <button type="button" aria-label="目录" aria-expanded={panel() === 'toc'} disabled={!ready()}
          onClick={() => togglePanel('toc')}><List /><span>目录</span></button>
        <button type="button" aria-label="书内搜索" aria-expanded={panel() === 'search'} disabled={!ready()}
          onClick={showSearch}><Search /><span>搜索</span></button>
        <button type="button" aria-label="排版设置" aria-expanded={panel() === 'settings'} disabled={!ready()}
          onClick={() => togglePanel('settings')}><SlidersHorizontal /><span>排版</span></button>
        <a href={props.source} download={props.name} aria-label="下载电子书"><Download /><span>下载</span></a>
      </div>
      <div class="ebook-content">
        <Show when={ready() && panel()}>
          <aside class="ebook-panel" aria-label={panel() === 'toc' ? '书籍目录' : panel() === 'search' ? '书内搜索' : '排版设置'}>
            <Show when={panel() === 'toc'}>
              <TocList items={toc()} current={current()} go={jump} />
            </Show>
            <Show when={panel() === 'search'}>
              <form onSubmit={(e) => { e.preventDefault(); find(); }}>
                <input ref={searchInput} type="search" aria-label="搜索书中内容" placeholder="搜索书中内容"
                  value={query()} onInput={(e) => setQuery(e.currentTarget.value)} />
                <button type="submit">搜索</button>
              </form>
              <p role="status">{searchStatus()}</p>
              <ul>
                <For each={matches()}>
                  {(m) => <li><button type="button" onClick={() => jump(m.cfi)}>
                    <small>{m.label}</small>
                    <span>{m.excerpt.pre}<mark>{m.excerpt.match}</mark>{m.excerpt.post}</span>
                  </button></li>}
                </For>
              </ul>
            </Show>
            <Show when={panel() === 'settings'}>
              <fieldset disabled={reader()?.isFixedLayout}>
                <label>阅读模式<select value={preferences().flow}
                  onChange={(e) => change('flow', e.currentTarget.value as EbookPreferences['flow'])}>
                  <option value="paginated">分页</option><option value="scrolled">连续滚动</option>
                </select></label>
                <label>字体<select value={preferences().font}
                  onChange={(e) => change('font', e.currentTarget.value as EbookPreferences['font'])}>
                  <option value="serif">系统衬线</option><option value="sans-serif">无衬线</option>
                  <option value="monospace">等宽</option>
                </select></label>
                <label>字号 <output>{preferences().fontSize} px</output><input aria-label="字号"
                  type="range" min="12" max="36" value={preferences().fontSize}
                  onInput={(e) => change('fontSize', e.currentTarget.valueAsNumber)} /></label>
                <label>行距 <output>{preferences().lineHeight}</output><input aria-label="行距"
                  type="range" min="1.2" max="2.4" step="0.1" value={preferences().lineHeight}
                  onInput={(e) => change('lineHeight', e.currentTarget.valueAsNumber)} /></label>
                <label>最大行宽 <output>{preferences().lineWidth} px</output><input aria-label="最大行宽"
                  type="range" min="320" max="900" step="20" value={preferences().lineWidth}
                  onInput={(e) => change('lineWidth', e.currentTarget.valueAsNumber)} /></label>
              </fieldset>
              <label>主题<select value={preferences().theme}
                onChange={(e) => change('theme', e.currentTarget.value as EbookPreferences['theme'])}>
                <option value="system">跟随系统</option><option value="light">浅色</option>
                <option value="sepia">护眼暖色</option><option value="dark">深色</option>
              </select></label>
            </Show>
          </aside>
        </Show>
        <div class="ebook-stage" ref={stage} tabIndex={-1} aria-hidden={!ready()} />
        <Show when={!ready()}>
          <div class="ebook-status">
            <Show when={error()} fallback={<p role="status">正在加载电子书…</p>}>
              <p role="alert">{error()}</p>
            </Show>
            <button type="button" onClick={props.close}>{error() ? '关闭阅读器' : '取消加载'}</button>
          </div>
        </Show>
      </div>
      <Show when={ready()}>
        <footer class="ebook-progress">
          <button type="button" aria-label="上一页" onClick={() => void navigate((v) => v.prev())}><ChevronLeft /></button>
          <div>
            <div class="ebook-location" aria-live="polite">
              <span>{location()?.tocItem?.label || (section() ? '第 ' + (section()!.current + 1) + ' 节' : '')}</span>
              <span>{location()?.pageItem?.label ? location()!.pageItem!.label + ' · ' : ''}{((seeking() ?? progress()) / 10).toFixed(1)}%</span>
            </div>
            <input type="range" min="0" max="1000" value={seeking() ?? progress()} aria-label="阅读进度"
              onInput={(e) => setSeeking(e.currentTarget.valueAsNumber)}
              onChange={(e) => {
                const fraction = e.currentTarget.valueAsNumber / 1000;
                setSeeking();
                jump({ fraction });
              }} />
            <Show when={saveError()}><small role="status">暂时无法保存阅读进度</small></Show>
          </div>
          <button type="button" aria-label="下一页" onClick={() => void navigate((v) => v.next())}><ChevronRight /></button>
        </footer>
      </Show>
    </section>
  );
}
