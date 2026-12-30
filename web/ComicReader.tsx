import { createEffect, createSignal, For, Show, onCleanup, onMount } from 'solid-js';
import { ChevronLeft, ChevronRight } from 'lucide-solid';
import type { ComicPreferences, UIMediaView } from './api';
import { createHotkeyScope } from './hotkeys';

type ReaderProps = {
  media: UIMediaView;
  load: (index: number, signal: AbortSignal) => Promise<string>;
  beforeClose: (flush?: () => Promise<void>) => void;
};

type ComicUpdate = { page: number; preferences?: Partial<ComicPreferences> };

export default function ComicReader(props: ReaderProps & {
  save: (update: ComicUpdate, signal: AbortSignal) => Promise<void>;
}) {
  const preferences = props.media.comicPreferences;
  if (!preferences) return <ContinuousComic {...props} />;
  const [prefs, setPrefs] = createSignal(preferences);
  const [page, setPage] = createSignal(props.media.current ?? 0);
  const [error, setError] = createSignal('');
  const ctrl = new AbortController();
  let pendingSave = Promise.resolve();
  let paged: HTMLDivElement | undefined;
  const total = props.media.total!;
  const step = () => prefs().mode === 'spread' ? 2 : 1;
  const scroll = () => prefs().mode === 'scroll';
  const visiblePages = () => Array.from({ length: Math.min(step(), total - page()) }, (_, offset) => page() + offset);
  const turn = (delta: number) =>
    setPage((current) => Math.max(0, Math.min(total - 1, current + delta * step())));

  function save(update: ComicUpdate) {
    pendingSave = pendingSave.then(async () => {
      if (ctrl.signal.aborted) return;
      try {
        await props.save(update, ctrl.signal);
        setError('');
      } catch {
        if (!ctrl.signal.aborted) setError('未能保存阅读设置');
      }
    });
    return pendingSave;
  }

  function change<K extends keyof ComicPreferences>(key: K, value: ComicPreferences[K]) {
    const next = { ...prefs(), [key]: value };
    setPrefs(next);
    void save({ page: page(), preferences: next });
  }

  onMount(() => {
    paged?.focus({ preventScroll: true });
    props.beforeClose(() => save({ page: page() }));
  });
  onCleanup(() => {
    ctrl.abort();
    props.beforeClose();
  });

  return (
    <>
      <div class="comic-controls">
        <label>
          <select aria-label="阅读模式" value={prefs().mode} onChange={(e) => change('mode', e.currentTarget.value as ComicPreferences['mode'])}>
            <option value="scroll">条漫连续</option>
            <option value="single">单页</option>
            <option value="spread">双页</option>
          </select>
        </label>
        <label>
          <select aria-label="翻页方向" value={prefs().direction} onChange={(e) => change('direction', e.currentTarget.value as ComicPreferences['direction'])}>
            <option value="ltr">从左至右</option>
            <option value="rtl">从右至左</option>
          </select>
        </label>
        <label>
          <select aria-label="缩放" value={prefs().fit} onChange={(e) => change('fit', e.currentTarget.value as ComicPreferences['fit'])}>
            <option value="page">适应页面</option>
            <option value="width">适应宽度</option>
            <option value="height">适应高度</option>
          </select>
        </label>
        <Show when={error()}><span role="status">{error()}</span></Show>
      </div>
      <Show when={scroll()} fallback={
        <>
          <div class="comic-paged" data-fit={prefs().fit} tabIndex={0} aria-label="漫画翻页" ref={paged} on:keydown={(e) => {
            if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
            e.preventDefault();
            turn(e.key === (prefs().direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight') ? 1 : -1);
          }}>
            <div class="comic-spread" dir={prefs().direction}>
              <For each={visiblePages()}>
                {(index) => <ComicPage index={index} media={props.media} load={props.load} />}
              </For>
            </div>
          </div>
          <div class="comic-progress">
            <button type="button" aria-label="上一页" disabled={page() === 0} onClick={() => turn(-1)}>
              <Show when={prefs().direction === 'ltr'} fallback={<ChevronRight />}><ChevronLeft /></Show>
            </button>
            <Position total={total} page={page()} jump={setPage} />
            <button type="button" aria-label="下一页" disabled={page() + step() >= total} onClick={() => turn(1)}>
              <Show when={prefs().direction === 'ltr'} fallback={<ChevronLeft />}><ChevronRight /></Show>
            </button>
          </div>
        </>
      }>
        <ContinuousComic
          {...props}
          initialPage={page()}
          onPage={setPage}
          direction={prefs().direction}
          fit={prefs().fit}
        />
      </Show>
    </>
  );
}

function ComicPage(props: { index: number; media: UIMediaView; load: ReaderProps['load'] }) {
  const [image, setImage] = createSignal<string>();
  const [retry, setRetry] = createSignal(0);
  createEffect(() => {
    retry();
    if (props.index === (props.media.current ?? 0) && props.media.src) {
      setImage(props.media.src);
      return;
    }
    const ctrl = new AbortController();
    void props.load(props.index, ctrl.signal).then((src) => {
      if (!ctrl.signal.aborted) setImage(src);
    }).catch(() => {
      if (!ctrl.signal.aborted) setImage('');
    });
    onCleanup(() => ctrl.abort());
  });
  return (
    <div class="comic-panel">
      <Show when={image()} fallback={
        <Show when={image() === ''} fallback={<span>正在加载第 {props.index + 1} 页…</span>}>
          <button type="button" onClick={() => { setImage(undefined); setRetry((n) => n + 1); }}>
            第 {props.index + 1} 页加载失败，重试
          </button>
        </Show>
      }>
        {(src) => <img src={src()} alt={'第 ' + (props.index + 1) + ' 页'} />}
      </Show>
    </div>
  );
}

function Position(props: { total: number; page: number; jump: (page: number) => void }) {
  return (
    <>
      <input
        class="comic-position"
        type="range"
        min="1"
        max={props.total}
        value={props.page + 1}
        aria-label="阅读位置"
        aria-valuetext={props.page + 1 + ' / ' + props.total}
        onInput={(e) => props.jump(e.currentTarget.valueAsNumber - 1)}
      />
      <span>{props.page + 1} / {props.total}</span>
    </>
  );
}

function ContinuousComic(props: ReaderProps & {
  initialPage?: number;
  onPage?: (page: number) => void;
  direction?: ComicPreferences['direction'];
  fit?: ComicPreferences['fit'];
}) {
  const total = props.media.total!;
  const initial = props.initialPage ?? props.media.current ?? 0;
  const cover = props.media.current ?? 0;
  const [page, setPage] = createSignal(initial);
  const pages = Array.from({ length: total }, (_, index) => index);
  const images = pages.map((i) =>
    createSignal<string | undefined>(i === cover ? props.media.src : undefined),
  );
  const cached = new Set([cover]);
  const ctrl = new AbortController();
  let viewport!: HTMLDivElement;
  let bookmark = initial;
  let pending: Promise<void> | undefined;
  let observer: IntersectionObserver;
  let frame = 0;
  let closing = false;
  const visible = new Set<number>();
  createHotkeyScope('viewer', () => true, { exclusive: true });

  function jump(index: number) {
    const el = viewport.children[Math.max(0, Math.min(total - 1, index))] as HTMLElement;
    viewport.scrollTop = el.offsetTop;
    update();
  }

  function update() {
    const y = viewport.scrollTop + viewport.clientHeight * 0.4;
    let lo = 0,
      hi = total;
    while (lo + 1 < hi) {
      const mid = (lo + hi) >> 1;
      if ((viewport.children[mid] as HTMLElement).offsetTop <= y) lo = mid;
      else hi = mid;
    }
    setPage(
      viewport.scrollTop + viewport.clientHeight >= viewport.scrollHeight - 1 ? total - 1 : lo,
    );
    props.onPage?.(page());
    pump();
  }

  function pump() {
    if (pending || closing || ctrl.signal.aborted) return;
    const index = [...visible]
      .sort((a, b) => Math.abs(a - page()) - Math.abs(b - page()))
      .find((i) => images[i][0]() === undefined);
    if (index === undefined) return;
    pending = props
      .load(index, ctrl.signal)
      .then((src) => {
        if (ctrl.signal.aborted) return;
        bookmark = index;
        images[index][1](src);
        cached.add(index);
        for (const i of cached) {
          if (!visible.has(i) && Math.abs(i - page()) > 3) {
            images[i][1](undefined);
            cached.delete(i);
          }
        }
      })
      .catch(() => {
        if (!ctrl.signal.aborted) images[index][1]('');
      })
      .finally(() => {
        pending = undefined;
        pump();
      });
  }

  onMount(() => {
    observer = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const i = Number((e.target as HTMLElement).dataset.index);
          if (e.isIntersecting) visible.add(i);
          else visible.delete(i);
        }
        update();
      },
      { root: viewport, rootMargin: '300px 0px' },
    );
    jump(initial);
    for (const el of Array.from(viewport.children)) observer.observe(el);
    viewport.focus({ preventScroll: true });
    if (!props.onPage) props.beforeClose(async () => {
      closing = true;
      update();
      const timeout = window.setTimeout(() => ctrl.abort(), 1800);
      try {
        await pending;
        if (bookmark !== page() && cached.has(page())) await props.load(page(), ctrl.signal);
      } finally {
        clearTimeout(timeout);
      }
    });
  });
  onCleanup(() => {
    ctrl.abort();
    observer?.disconnect();
    cancelAnimationFrame(frame);
    if (!props.onPage) props.beforeClose();
  });

  return (
    <>
      <div
        class="comic-strip"
        data-fit={props.fit}
        ref={viewport}
        tabIndex={0}
        aria-label="连续阅读"
        onScroll={() => {
          if (!frame)
            frame = requestAnimationFrame(() => {
              frame = 0;
              update();
            });
        }}
        on:keydown={(e) => {
          if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
          e.preventDefault();
          jump(page() + (e.key === (props.direction === 'rtl' ? 'ArrowLeft' : 'ArrowRight') ? 1 : -1));
        }}
      >
        <For each={pages}>
          {(i) => (
            <div class="comic-sheet" data-index={i}>
              <Show
                when={images[i][0]()}
                fallback={
                  <Show when={images[i][0]() === ''} fallback={<span>{i + 1}</span>}>
                    <button
                      onClick={() => {
                        images[i][1](undefined);
                        pump();
                      }}
                    >
                      第 {i + 1} 页加载失败，重试
                    </button>
                  </Show>
                }
              >
                {(src) => (
                  <img
                    alt={'第 ' + (i + 1) + ' 页'}
                    src={src()}
                    onError={() => images[i][1]('')}
                    onLoad={(e) => {
                      const img = e.currentTarget;
                      img.parentElement!.style.aspectRatio =
                        img.naturalWidth + '/' + img.naturalHeight;
                    }}
                  />
                )}
              </Show>
            </div>
          )}
        </For>
      </div>
      <div class="comic-progress">
        <Position total={total} page={page()} jump={jump} />
      </div>
    </>
  );
}
