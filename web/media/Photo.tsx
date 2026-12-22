import { createSignal, onCleanup, onMount, Show } from 'solid-js';
import { ZoomIn, ZoomOut, Maximize } from 'lucide-solid';

type Point = { x: number; y: number };
const distance = (a: Point, b: Point) => Math.hypot(a.x - b.x, a.y - b.y);
const center = (a: Point, b: Point) => ({ x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 });
const clamp = (value: number, max: number) => Math.max(-max, Math.min(value, max));

export default function Photo(props: {
  src: string;
  name: string;
  move: (delta: number) => void;
  onDimensions?: (width: number, height: number) => void;
}) {
  let canvas!: HTMLDivElement;
  let image: HTMLImageElement | undefined;
  const [failed, setFailed] = createSignal(false);
  const [scale, setScale] = createSignal(1);
  const [offset, setOffset] = createSignal({ x: 0, y: 0 });
  const points = new Map<number, Point>();
  let start: Point | undefined;
  function pan(x: number, y: number) {
    if (failed() || !image) return;
    const boundX = Math.max(0, (image.clientWidth * scale() - canvas.clientWidth) / 2);
    const boundY = Math.max(0, (image.clientHeight * scale() - canvas.clientHeight) / 2);
    setOffset({ x: clamp(x, boundX), y: clamp(y, boundY) });
  }
  function zoom(target: number, anchor?: Point, to = anchor) {
    if (failed() || !image) return;
    const rect = canvas.getBoundingClientRect();
    const next = Math.min(12, Math.max(1, target));
    const ratio = next / scale();
    const x = rect.left + rect.width / 2;
    const y = rect.top + rect.height / 2;
    setScale(next);
    pan(
      (to?.x ?? x) - x + (offset().x - ((anchor?.x ?? x) - x)) * ratio,
      (to?.y ?? y) - y + (offset().y - ((anchor?.y ?? y) - y)) * ratio,
    );
  }
  function drag(e: PointerEvent) {
    const prev = points.get(e.pointerId);
    if (!prev) return;
    const other = [...points.entries()].find(([id]) => id !== e.pointerId)?.[1];
    points.set(e.pointerId, e);
    if (other) {
      zoom(
        (scale() * distance(e, other)) / Math.max(1, distance(prev, other)),
        center(prev, other),
        center(e, other),
      );
    } else if (scale() > 1) pan(offset().x + e.x - prev.x, offset().y + e.y - prev.y);
  }
  function release(e: PointerEvent) {
    if (!points.delete(e.pointerId)) return;
    if (start && scale() === 1 && e.type === 'pointerup') {
      const dx = e.x - start.x;
      if (Math.abs(dx) > 60 && Math.abs(dx) > Math.abs(e.y - start.y) * 2)
        props.move(dx < 0 ? 1 : -1);
    }
    start = undefined;
  }
  onMount(() => {
    const resize = new ResizeObserver(() => pan(offset().x, offset().y));
    resize.observe(canvas);
    const key = (e: KeyboardEvent) => {
      if (e.ctrlKey || e.metaKey || e.altKey) return;
      if (e.key === '+' || e.key === '=') zoom(scale() * 1.25);
      else if (e.key === '-') zoom(scale() / 1.25);
      else if (e.key === '0') zoom(1);
      else return;
      e.preventDefault();
    };
    const dialog = canvas.closest('dialog')!;
    dialog.addEventListener('keydown', key);
    onCleanup(() => {
      resize.disconnect();
      dialog.removeEventListener('keydown', key);
    });
  });
  return (
    <div class="mv-photo">
      <div
        class="mv-canvas"
        ref={canvas}
        classList={{ 'mv-zoomed': scale() > 1 }}
        on:pointerdown={(e) => {
          if (e.button !== 0 || points.size >= 2) return;
          canvas.setPointerCapture(e.pointerId);
          start = points.size === 0 && scale() === 1 ? e : undefined;
          points.set(e.pointerId, e);
        }}
        on:pointermove={drag}
        on:pointerup={release}
        on:pointercancel={release}
        on:lostpointercapture={release}
        on:dblclick={(e) => zoom(scale() > 1 ? 1 : 2, e)}
        on:wheel={(e) => {
          e.preventDefault();
          zoom(scale() * Math.exp(-e.deltaY * 0.002), e);
        }}
      >
        <Show
          when={!failed()}
          fallback={<p role="alert">图片载入失败，请检查文件格式或访问权限。</p>}
        >
          <img
            ref={image}
            src={props.src}
            alt={props.name}
            draggable={false}
            onLoad={(e) => {
              const img = e.currentTarget;
              if (img.naturalWidth && img.naturalHeight) {
                props.onDimensions?.(img.naturalWidth, img.naturalHeight);
              }
            }}
            onError={() => setFailed(true)}
            style={{
              transform:
                'translate(' + offset().x + 'px,' + offset().y + 'px) scale(' + scale() + ')',
            }}
          />
        </Show>
      </div>
      <Show when={!failed()}>
        <div class="mv-zoom">
          <button title="缩小 (-)" disabled={scale() <= 1} onClick={() => zoom(scale() / 1.25)}>
            <ZoomOut />
          </button>
          <button title="适应窗口 (0)" onClick={() => zoom(1)}>
            <Maximize />
            {Math.round(scale() * 100)}%
          </button>
          <button title="放大 (+)" disabled={scale() >= 12} onClick={() => zoom(scale() * 1.25)}>
            <ZoomIn />
          </button>
        </div>
      </Show>
    </div>
  );
}
