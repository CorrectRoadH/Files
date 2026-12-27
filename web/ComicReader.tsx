import { createSignal, For, Show, onCleanup, onMount } from 'solid-js';
import type { UIMediaView } from './api';
import { createHotkeyScope } from './hotkeys';

// The comic plugin's existing p:N action returns one page and bookmarks it.
// Keep requests serial so a slow earlier page cannot overwrite a later bookmark.
export default function ComicReader(props: {
  media: UIMediaView;
  load: (index: number, signal: AbortSignal) => Promise<string>;
  beforeClose: (flush?: () => Promise<void>) => void;
}) {
  const total = props.media.total!;
  const initial = props.media.current ?? 0;
  const [page, setPage] = createSignal(initial);
  const pages = Array.from({ length: total }, (_, index) => index);
  const images = pages.map((i) =>
    createSignal<string | undefined>(i === initial ? props.media.src : undefined),
  );
  const cached = new Set([initial]);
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
    props.beforeClose(async () => {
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
    props.beforeClose();
  });

  return (
    <>
      <div
        class="comic-strip"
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
        onKeyDown={(e) => {
          if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
          e.preventDefault();
          jump(page() + (e.key === 'ArrowRight' ? 1 : -1));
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
        <input
          class="comic-position"
          type="range"
          min="1"
          max={total}
          value={page() + 1}
          aria-label="阅读位置"
          aria-valuetext={page() + 1 + ' / ' + total}
          onInput={(e) => jump(e.currentTarget.valueAsNumber - 1)}
        />
        <span>
          {page() + 1} / {total}
        </span>
      </div>
    </>
  );
}
