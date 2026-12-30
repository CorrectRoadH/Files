import {
  createEffect,
  createMemo,
  createSelector,
  createSignal,
  For,
  Match,
  onCleanup,
  Show,
  Switch,
} from 'solid-js';
import {
  Archive,
  BookOpen,
  CheckCircle2,
  CircleAlert,
  Clock,
  Code2,
  Copy,
  File,
  Film,
  Folder,
  FolderOpen,
  Image,
  Info,
  KeyRound,
  Layers,
  Link2,
  Maximize2,
  Palette,
  Search,
  Server,
  Tag,
  ZoomIn,
  ZoomOut,
} from 'lucide-solid';
import { json, message } from './api';
import type {
  CustomViewSpec,
  PickPathSpec,
  Entry,
  UIAction,
  UIDetailView,
  UIFormView,
  UIGridView,
  UIListItem,
  UIListSection,
  UIListView,
  UIMediaView,
  UITag,
  UIView,
} from './api';
import { createAppHotkey, createHotkey, createHotkeyScope } from './hotkeys';
import './plugin-ui.css';

type Handlers = {
  back?: () => void;
  cancel?: () => void;
  pick?: (paths: string[][]) => void;
  busy?: boolean;
  choose?: (input: string) => void;
  visit?: (entry: Entry) => void;
  navigate?: (dir: string[]) => void;
  notify?: (text: string) => void;
};

function ViewIcon(props: { name?: string }) {
  switch (props.name) {
    case 'folder':
      return <Folder class="pui-icon folder" />;
    case 'book':
    case 'book-open':
      return <BookOpen class="pui-icon" />;
    case 'image':
      return <Image class="pui-icon" />;
    case 'film':
      return <Film class="pui-icon" />;
    case 'layers':
      return <Layers class="pui-icon" />;
    case 'palette':
      return <Palette class="pui-icon" />;
    case 'archive':
      return <Archive class="pui-icon" />;
    case 'clock':
      return <Clock class="pui-icon" />;
    case 'tag':
      return <Tag class="pui-icon" />;
    case 'key':
      return <KeyRound class="pui-icon" />;
    case 'link':
      return <Link2 class="pui-icon" />;
    case 'check':
      return <CheckCircle2 class="pui-icon success" />;
    case 'alert':
      return <CircleAlert class="pui-icon danger" />;
    case 'code':
      return <Code2 class="pui-icon" />;
    case 'server':
      return <Server class="pui-icon" />;
    case 'search':
      return <Search class="pui-icon" />;
    case 'info':
      return <Info class="pui-icon" />;
    case 'file':
      return <File class="pui-icon" />;
    default:
      return null;
  }
}

function Tags(props: { tags?: UITag[] }) {
  return (
    <Show when={props.tags?.length}>
      <span class="pui-tags">
        <For each={props.tags}>
          {(t) => <span class={'pui-tag tone-' + (t.tone || 'neutral')}>{t.text}</span>}
        </For>
      </span>
    </Show>
  );
}

function runAction(action: UIAction, h: Handlers) {
  if (h.busy) return;
  if (action.confirm && !confirm(action.confirm)) return;
  if (action.back) {
    h.back?.();
    return;
  }
  if (action.copy !== undefined && action.copy !== '') {
    if (navigator.clipboard) {
      void navigator.clipboard.writeText(action.copy).then(
        () => h.notify?.('已复制到剪贴板'),
        () => h.notify?.('复制失败，请手动复制'),
      );
    } else {
      h.notify?.('当前环境不支持自动复制');
    }
    return;
  }
  if (action.browse) {
    h.visit?.({ name: action.browse, directory: true, size: 0 });
    return;
  }
  if (Array.isArray(action.navigate)) {
    h.navigate?.(action.navigate);
    return;
  }
  if (action.value !== undefined && action.value !== '') {
    h.choose?.(action.value);
  }
}

function ActionBar(props: { actions?: UIAction[]; handlers: Handlers }) {
  return (
    <Show when={props.actions?.length}>
      <div class="actions pui-actions">
        <For each={props.actions}>
          {(act) => (
            <button
              type="button"
              class={act.primary ? 'primary' : act.danger ? 'danger' : 'secondary'}
              disabled={props.handlers.busy || (act.back && !props.handlers.back)}
              onClick={() => runAction(act, props.handlers)}
            >
              <Show when={act.copy}>
                <Copy />
              </Show>
              <Show when={Array.isArray(act.navigate)}>
                <FolderOpen />
              </Show>
              {act.label}
            </button>
          )}
        </For>
      </div>
    </Show>
  );
}

function DetailRenderer(props: { spec: UIDetailView; handlers: Handlers; embedded?: boolean }) {
  return (
    <div class="pui-detail" classList={{ embedded: !!props.embedded }}>
      <Show when={props.embedded && props.spec.title}>
        <div class="pui-detail-head">
          <h4>{props.spec.title}</h4>
          <Show when={props.spec.subtitle}>
            <small>{props.spec.subtitle}</small>
          </Show>
        </div>
      </Show>
      <Show when={!props.embedded && props.spec.subtitle}>
        <p class="pui-subtitle">{props.spec.subtitle}</p>
      </Show>
      <Show when={props.spec.metadata?.length}>
        <dl class="pui-meta">
          <For each={props.spec.metadata}>
            {(m) => (
              <div class="pui-meta-row">
                <dt>{m.label}</dt>
                <dd>
                  <Show when={m.progress !== undefined}>
                    <div class="pui-meter">
                      <div class="pui-meter-track">
                        <div
                          class="pui-meter-fill"
                          style={{ width: Math.max(0, Math.min(100, m.progress!)) + '%' }}
                        />
                      </div>
                      <small>{m.value || m.progress!.toFixed(1) + '%'}</small>
                    </div>
                  </Show>
                  <Show when={m.progress === undefined && m.value}>
                    <span class="pui-meta-val">
                      <span>{m.value}</span>
                      <Show when={m.copy}>
                        <button
                          type="button"
                          class="pui-copy-inline"
                          title={'复制 ' + m.label}
                          aria-label={'复制 ' + m.label}
                          onClick={() =>
                            runAction({ label: m.label, copy: m.value }, props.handlers)
                          }
                        >
                          <Copy />
                        </button>
                      </Show>
                    </span>
                  </Show>
                  <Tags tags={m.tags} />
                </dd>
              </div>
            )}
          </For>
        </dl>
      </Show>
      <Show when={props.spec.body}>
        <pre class="pui-body" classList={{ code: !!props.spec.code }}>
          {props.spec.body}
        </pre>
      </Show>
      <ActionBar actions={props.spec.actions} handlers={props.handlers} />
    </div>
  );
}

function ListRenderer(props: { spec: UIListView; handlers: Handlers }) {
  const [query, setQuery] = createSignal('');
  const [activeIndex, setActiveIndex] = createSignal(0);

  const normalizedSections = createMemo<UIListSection[]>(() => {
    if (props.spec.sections?.length) return props.spec.sections;
    if (props.spec.items?.length) return [{ items: props.spec.items }];
    return [];
  });

  const filteredSections = createMemo<UIListSection[]>(() => {
    const q = query().trim().toLowerCase();
    if (!q) return normalizedSections();
    return normalizedSections()
      .map((sec) => ({
        ...sec,
        items: sec.items.filter((it) =>
          [it.title, it.subtitle || '', ...(it.tags || []).map((t) => t.text)]
            .join(' ')
            .toLowerCase()
            .includes(q),
        ),
      }))
      .filter((sec) => sec.items.length > 0);
  });

  const flatItems = createMemo<UIListItem[]>(() =>
    filteredSections().flatMap((sec) => sec.items),
  );

  const itemIndex = createMemo(() => {
    const map = new Map<UIListItem, number>();
    const items = flatItems();
    for (let i = 0; i < items.length; i++) map.set(items[i], i);
    return map;
  });

  const isActiveIndex = createSelector(activeIndex);

  const hasDetail = createMemo(() => flatItems().some((it) => !!it.detail));
  const showSearch = createMemo(
    () => !!props.spec.searchPlaceholder || normalizedSections().reduce((n, s) => n + s.items.length, 0) > 6,
  );

  createEffect(() => {
    void props.spec;
    setQuery('');
    setActiveIndex(0);
  });

  createEffect(() => {
    const count = flatItems().length;
    if (activeIndex() >= count) setActiveIndex(Math.max(0, count - 1));
  });

  const activeItem = createMemo(() => flatItems()[activeIndex()]);

  function onKeyDown(e: KeyboardEvent) {
    const count = flatItems().length;
    if (!count || e.isComposing) return;
    if (e.key === 'ArrowDown') {
      e.preventDefault();
      setActiveIndex((i) => Math.min(count - 1, i + 1));
    } else if (e.key === 'ArrowUp') {
      e.preventDefault();
      setActiveIndex((i) => Math.max(0, i - 1));
    } else if (e.key === 'Enter' && !(e.target instanceof HTMLButtonElement)) {
      const item = activeItem();
      if (item?.action) {
        e.preventDefault();
        runAction(item.action, props.handlers);
      }
    }
  }

  return (
    <div class="pui-list-wrap" onKeyDown={onKeyDown}>
      <Show when={showSearch()}>
        <label class="pui-search">
          <Search />
          <input
            type="search"
            placeholder={props.spec.searchPlaceholder || '搜索列表…'}
            aria-label={props.spec.searchPlaceholder || '搜索列表'}
            value={query()}
            onInput={(e) => {
              setQuery(e.currentTarget.value);
              setActiveIndex(0);
            }}
          />
        </label>
      </Show>
      <div class="pui-list-layout" classList={{ split: hasDetail() }}>
        <div class="pui-list-pane" role="listbox">
          <Show
            when={flatItems().length > 0}
            fallback={
              <div class="pui-empty">
                <strong>
                  {query()
                    ? '没有匹配的结果'
                    : props.spec.empty?.title || '暂无内容'}
                </strong>
                <Show when={!query() && props.spec.empty?.description}>
                  <small>{props.spec.empty!.description}</small>
                </Show>
              </div>
            }
          >
            <For each={filteredSections()}>
              {(sec) => (
                <div class="pui-section">
                  <Show when={sec.title}>
                    <div class="pui-section-head">
                      <span>{sec.title}</span>
                      <Show when={sec.subtitle}>
                        <small>{sec.subtitle}</small>
                      </Show>
                    </div>
                  </Show>
                  <For each={sec.items}>
                    {(item) => {
                      const idx = () => itemIndex().get(item) ?? -1;
                      const isActive = () => isActiveIndex(idx());
                      return (
                        <div
                          class="pui-row"
                          classList={{ active: isActive(), clickable: !!item.action || !!item.detail }}
                          role="option"
                          aria-selected={isActive()}
                          onClick={() => {
                            const i = idx();
                            if (i >= 0) setActiveIndex(i);
                            if (item.action && !item.detail) {
                              runAction(item.action, props.handlers);
                            }
                          }}
                          onDblClick={() => {
                            if (item.action) runAction(item.action, props.handlers);
                          }}
                        >
                          <ViewIcon name={item.icon} />
                          <div class="pui-row-main">
                            <strong>{item.title}</strong>
                            <Show when={item.subtitle}>
                              <small>{item.subtitle}</small>
                            </Show>
                          </div>
                          <Tags tags={item.tags} />
                          <Show when={!hasDetail() && (item.action || item.actions?.length)}>
                            <div class="pui-row-actions" onClick={(e) => e.stopPropagation()}>
                              <Show when={item.action && !item.actions?.length}>
                                <button
                                  type="button"
                                  class={item.action!.primary ? 'primary' : 'secondary'}
                                  disabled={props.handlers.busy}
                                  onClick={() => runAction(item.action!, props.handlers)}
                                >
                                  <Show when={Array.isArray(item.action!.navigate)}>
                                    <FolderOpen />
                                  </Show>
                                  {item.action!.label}
                                </button>
                              </Show>
                              <For each={item.actions}>
                                {(act) => (
                                  <button
                                    type="button"
                                    class={act.primary ? 'primary' : act.danger ? 'danger' : 'secondary'}
                                    disabled={props.handlers.busy}
                                    onClick={() => runAction(act, props.handlers)}
                                  >
                                    <Show when={Array.isArray(act.navigate)}>
                                      <FolderOpen />
                                    </Show>
                                    {act.label}
                                  </button>
                                )}
                              </For>
                            </div>
                          </Show>
                        </div>
                      );
                    }}
                  </For>
                </div>
              )}
            </For>
          </Show>
        </div>
        <Show when={hasDetail() && activeItem()}>
          {(current) => (
            <div class="pui-detail-pane">
              <Show when={current().detail}>
                {(d) => <DetailRenderer spec={d()} handlers={props.handlers} embedded />}
              </Show>
              <ActionBar
                actions={[
                  ...(current().action ? [current().action!] : []),
                  ...(current().actions || []),
                ]}
                handlers={props.handlers}
              />
            </div>
          )}
        </Show>
      </div>
      <ActionBar actions={props.spec.actions} handlers={props.handlers} />
    </div>
  );
}

function FormRenderer(props: { spec: UIFormView; handlers: Handlers }) {
  const initialValues = () =>
    Object.fromEntries(
      props.spec.fields.map((f) => [
        f.id,
        f.type === 'checkbox' ? f.defaultValue === 'true' : f.defaultValue ?? '',
      ]),
    );
  const [values, setValues] = createSignal<Record<string, string | boolean>>(initialValues());

  createEffect(() => {
    void props.spec;
    setValues(initialValues());
  });

  function setValue(id: string, val: string | boolean) {
    setValues((prev) => ({ ...prev, [id]: val }));
  }

  function submit(e: SubmitEvent) {
    e.preventDefault();
    if (props.handlers.busy) return;
    props.handlers.choose?.(JSON.stringify(values()));
  }

  return (
    <form class="pui-form stack" onSubmit={submit}>
      <Show when={props.spec.description}>
        <p class="pui-subtitle">{props.spec.description}</p>
      </Show>
      <For each={props.spec.fields}>
        {(f) => (
          <label classList={{ inline: f.type === 'checkbox' }}>
            <span>{f.label}</span>
            <Switch
              fallback={
                <input
                  type={f.type}
                  name={f.id}
                  required={f.required}
                  placeholder={f.placeholder}
                  autocomplete="off"
                  data-1p-ignore="true"
                  data-lpignore="true"
                  data-bwignore="true"
                  value={String(values()[f.id] ?? '')}
                  disabled={props.handlers.busy}
                  onInput={(e) => setValue(f.id, e.currentTarget.value)}
                />
              }
            >
              <Match when={f.type === 'textarea'}>
                <textarea
                  name={f.id}
                  rows={4}
                  required={f.required}
                  placeholder={f.placeholder}
                  value={String(values()[f.id] ?? '')}
                  disabled={props.handlers.busy}
                  onInput={(e) => setValue(f.id, e.currentTarget.value)}
                />
              </Match>
              <Match when={f.type === 'checkbox'}>
                <input
                  type="checkbox"
                  name={f.id}
                  checked={Boolean(values()[f.id])}
                  disabled={props.handlers.busy}
                  onChange={(e) => setValue(f.id, e.currentTarget.checked)}
                />
              </Match>
              <Match when={f.type === 'select'}>
                <select
                  name={f.id}
                  required={f.required}
                  value={String(values()[f.id] ?? '')}
                  disabled={props.handlers.busy}
                  onChange={(e) => setValue(f.id, e.currentTarget.value)}
                >
                  <For each={f.options}>
                    {(o) => <option value={o.value}>{o.label}</option>}
                  </For>
                </select>
              </Match>
            </Switch>
            <Show when={f.hint}>
              <small>{f.hint}</small>
            </Show>
          </label>
        )}
      </For>
      <div class="actions pui-actions">
        <ActionBar actions={props.spec.actions} handlers={props.handlers} />
        <button class="primary" disabled={props.handlers.busy}>
          {props.spec.submitLabel || '提交'}
        </button>
      </div>
    </form>
  );
}

function GridRenderer(props: { spec: UIGridView; handlers: Handlers }) {
  const [query, setQuery] = createSignal('');
  const filtered = createMemo(() => {
    const q = query().trim().toLowerCase();
    if (!q) return props.spec.items;
    return props.spec.items.filter((it) =>
      [it.title, it.value || '', it.subtitle || '', ...(it.tags || []).map((t) => t.text)]
        .join(' ')
        .toLowerCase()
        .includes(q),
    );
  });

  return (
    <div class="pui-grid-wrap stack">
      <Show when={props.spec.searchPlaceholder}>
        <label class="pui-search">
          <Search />
          <input
            type="search"
            placeholder={props.spec.searchPlaceholder}
            value={query()}
            onInput={(e) => setQuery(e.currentTarget.value)}
          />
        </label>
      </Show>
      <div
        class="pui-grid"
        style={{ '--pui-cols': String(props.spec.columns || 3) }}
      >
        <For each={filtered()}>
          {(it) => (
            <div
              class="pui-card"
              classList={{ clickable: !!it.action }}
              onClick={() => {
                if (it.action) runAction(it.action, props.handlers);
              }}
            >
              <div class="pui-card-head">
                <ViewIcon name={it.icon} />
                <span class="pui-card-title">{it.title}</span>
              </div>
              <Show when={it.value}>
                <strong class="pui-card-value">{it.value}</strong>
              </Show>
              <Show when={it.progress !== undefined}>
                <div class="pui-meter-track">
                  <div
                    class="pui-meter-fill"
                    style={{ width: Math.max(0, Math.min(100, it.progress!)) + '%' }}
                  />
                </div>
              </Show>
              <Show when={it.subtitle}>
                <small>{it.subtitle}</small>
              </Show>
              <Tags tags={it.tags} />
            </div>
          )}
        </For>
      </div>
      <ActionBar actions={props.spec.actions} handlers={props.handlers} />
    </div>
  );
}

function MediaRenderer(props: { spec: UIMediaView; handlers: Handlers }) {
  const [zoom, setZoom] = createSignal(1);
  const [fit, setFit] = createSignal<'contain' | 'width' | 'height'>('contain');
  const [natSize, setNatSize] = createSignal<{ w: number; h: number }>();
  const [panning, setPanning] = createSignal(false);

  let stageRef: HTMLDivElement | undefined;
  let scrollRef: HTMLDivElement | undefined;
  let panOrigin = { x: 0, y: 0, left: 0, top: 0 };

  const kind = () => props.spec.kind || 'image';
  const isScrollComic = () =>
    kind() === 'comic' && props.spec.mode === 'scroll' && !!props.spec.slides?.length;
  const isSingleVisual = () =>
    !isScrollComic() && kind() !== 'video' && kind() !== 'audio';
  const activeSrc = () => props.spec.src || props.spec.slides?.[0]?.dataUrl || '';
  const activeAlt = () => props.spec.slides?.[0]?.title || props.spec.title || '';
  const pageBadge = () =>
    props.spec.current !== undefined && props.spec.total !== undefined && props.spec.total > 0
      ? `第 ${props.spec.current + 1} / ${props.spec.total} 页`
      : '';

  createEffect(() => {
    const src = activeSrc();
    const slide = props.spec.slides?.[0];
    void src;
    setZoom(1);
    setNatSize(
      slide?.width && slide?.height ? { w: slide.width, h: slide.height } : undefined,
    );
    if (stageRef) {
      stageRef.scrollTop = 0;
      stageRef.scrollLeft = 0;
    }
    if (scrollRef) {
      scrollRef.scrollTop = 0;
    }
  });

  createHotkeyScope('viewer', () => kind() === 'comic', { exclusive: true });
  createAppHotkey(
    'viewer.prev',
    () => {
      if (kind() !== 'comic' || props.handlers.busy) return;
      const prev = (props.spec.actions || []).find((a) => /上一页|prev/i.test(a.label));
      if (prev) runAction(prev, props.handlers);
    },
    { capture: true, enabled: () => kind() === 'comic' && !props.handlers.busy },
  );
  createAppHotkey(
    'viewer.next',
    () => {
      if (kind() !== 'comic' || props.handlers.busy) return;
      const next = (props.spec.actions || []).find((a) => /下一页|next/i.test(a.label));
      if (next) runAction(next, props.handlers);
    },
    { capture: true, enabled: () => kind() === 'comic' && !props.handlers.busy },
  );
  createHotkey(
    () => (kind() === 'comic' && !isScrollComic() ? 'Space' : null),
    (e) => {
      if (props.handlers.busy) return;
      if (e.target instanceof Element && e.target.closest('button, a')) return;
      const next = (props.spec.actions || []).find((a) => /下一页|next/i.test(a.label));
      if (next) runAction(next, props.handlers);
    },
    { capture: true, scope: 'viewer', ignoreInputs: true },
  );

  function stepZoom(delta: number) {
    setFit('contain');
    setZoom((z) => Math.max(0.25, Math.min(4, Math.round((z + delta) * 100) / 100)));
  }

  function resetFit() {
    setZoom(1);
    setFit('contain');
  }

  function toggleDoubleClickZoom() {
    if (zoom() !== 1 || fit() !== 'contain') {
      resetFit();
    } else {
      setFit('contain');
      setZoom(2);
    }
  }

  function setComicFit(mode: 'width' | 'height') {
    setZoom(1);
    setFit((prev) => (prev === mode ? 'contain' : mode));
  }

  function imgStyle() {
    const z = zoom();
    if (z === 1) return undefined;
    const nat = natSize();
    if (nat && stageRef) {
      const pad = 24;
      const availW = Math.max(200, stageRef.clientWidth - pad);
      const availH = Math.max(200, stageRef.clientHeight - pad);
      const baseScale = Math.min(availW / nat.w, availH / nat.h, 1);
      return {
        width: `${Math.round(nat.w * baseScale * z)}px`,
        height: `${Math.round(nat.h * baseScale * z)}px`,
      };
    }
    return { width: `${Math.round(z * 100)}%`, height: 'auto' };
  }

  function onStagePointerDown(e: PointerEvent) {
    if (e.button !== 0 || !stageRef) return;
    if (
      stageRef.scrollWidth <= stageRef.clientWidth + 2 &&
      stageRef.scrollHeight <= stageRef.clientHeight + 2
    ) {
      return;
    }
    panOrigin = {
      x: e.clientX,
      y: e.clientY,
      left: stageRef.scrollLeft,
      top: stageRef.scrollTop,
    };
    setPanning(true);
    stageRef.setPointerCapture(e.pointerId);
  }

  function onStagePointerMove(e: PointerEvent) {
    if (!panning() || !stageRef) return;
    stageRef.scrollLeft = panOrigin.left - (e.clientX - panOrigin.x);
    stageRef.scrollTop = panOrigin.top - (e.clientY - panOrigin.y);
  }

  function onStagePointerEnd(e: PointerEvent) {
    if (!panning()) return;
    setPanning(false);
    if (stageRef?.hasPointerCapture(e.pointerId)) {
      stageRef.releasePointerCapture(e.pointerId);
    }
  }

  return (
    <div class="pui-media">
      <Show when={props.spec.subtitle || pageBadge() || isSingleVisual()}>
        <div class="pui-media-bar">
          <div class="pui-media-info">
            <Show when={pageBadge()}>
              <span class="pui-media-badge">{pageBadge()}</span>
            </Show>
            <Show when={props.spec.subtitle && props.spec.subtitle !== pageBadge()}>
              <span class="pui-media-sub">{props.spec.subtitle}</span>
            </Show>
          </div>
          <Show when={isSingleVisual()}>
            <div class="pui-media-controls">
              <div class="pui-zoom-group" role="group" aria-label="缩放控制">
                <button
                  type="button"
                  title="缩小"
                  aria-label="缩小"
                  disabled={zoom() <= 0.25}
                  onClick={() => stepZoom(-0.25)}
                >
                  <ZoomOut />
                </button>
                <button
                  type="button"
                  class="pui-zoom-readout"
                  title="重置为 100%"
                  onClick={() => setZoom(1)}
                >
                  {Math.round(zoom() * 100)}%
                </button>
                <button
                  type="button"
                  title="放大"
                  aria-label="放大"
                  disabled={zoom() >= 4}
                  onClick={() => stepZoom(0.25)}
                >
                  <ZoomIn />
                </button>
                <button
                  type="button"
                  classList={{ active: zoom() === 1 && fit() === 'contain' }}
                  title="适应窗口"
                  onClick={resetFit}
                >
                  <Maximize2 />
                  <span>适应</span>
                </button>
              </div>
              <Show when={kind() === 'comic'}>
                <div class="pui-zoom-group" role="group" aria-label="阅读适应模式">
                  <button
                    type="button"
                    classList={{ active: zoom() === 1 && fit() === 'width' }}
                    title="适应宽度"
                    onClick={() => setComicFit('width')}
                  >
                    适宽
                  </button>
                  <button
                    type="button"
                    classList={{ active: zoom() === 1 && fit() === 'height' }}
                    title="适应高度"
                    onClick={() => setComicFit('height')}
                  >
                    适高
                  </button>
                </div>
              </Show>
            </div>
          </Show>
        </div>
      </Show>

      <Switch
        fallback={
          <div
            ref={stageRef}
            class="pui-media-stage checkered"
            classList={{
              zoomed: zoom() !== 1,
              'fit-width': zoom() === 1 && fit() === 'width',
              'fit-height': zoom() === 1 && fit() === 'height',
              panning: panning(),
            }}
            onPointerDown={onStagePointerDown}
            onPointerMove={onStagePointerMove}
            onPointerUp={onStagePointerEnd}
            onPointerCancel={onStagePointerEnd}
          >
            <Show
              when={activeSrc()}
              fallback={
                <div class="pui-empty">
                  <strong>暂无可预览的图像</strong>
                </div>
              }
            >
              {(src) => (
                <img
                  src={src()}
                  alt={activeAlt()}
                  draggable={false}
                  style={imgStyle()}
                  onDblClick={toggleDoubleClickZoom}
                  onLoad={(e) => {
                    const img = e.currentTarget;
                    if (img.naturalWidth && img.naturalHeight) {
                      setNatSize({ w: img.naturalWidth, h: img.naturalHeight });
                    }
                  }}
                />
              )}
            </Show>
          </div>
        }
      >
        <Match when={isScrollComic()}>
          <div ref={scrollRef} class="pui-media-scroll">
            <For each={props.spec.slides}>
              {(slide) => (
                <Show when={slide.dataUrl}>
                  <figure class="pui-media-slide">
                    <img src={slide.dataUrl} alt={slide.title || ''} loading="lazy" />
                    <Show when={slide.subtitle}>
                      <figcaption>{slide.subtitle}</figcaption>
                    </Show>
                  </figure>
                </Show>
              )}
            </For>
          </div>
        </Match>
        <Match when={kind() === 'video' && props.spec.src}>
          <div class="pui-media-stage media-av">
            <video controls playsinline src={props.spec.src} />
          </div>
        </Match>
        <Match when={kind() === 'audio' && props.spec.src}>
          <div class="pui-media-stage media-av">
            <audio controls src={props.spec.src} />
          </div>
        </Match>
      </Switch>

      <Show when={props.spec.caption}>
        <p class="pui-media-caption">{props.spec.caption}</p>
      </Show>

      <Show when={props.spec.metadata?.length}>
        <div class="pui-media-meta">
          <For each={props.spec.metadata}>
            {(m) => (
              <div class="pui-media-chip">
                <span class="pui-media-chip-label">{m.label}</span>
                <Show when={m.value}>
                  <strong class="pui-media-chip-val">{m.value}</strong>
                </Show>
                <Show when={m.copy && m.value}>
                  <button
                    type="button"
                    class="pui-copy-inline"
                    title={'复制 ' + m.label}
                    aria-label={'复制 ' + m.label}
                    onClick={() => runAction({ label: m.label, copy: m.value }, props.handlers)}
                  >
                    <Copy />
                  </button>
                </Show>
                <Tags tags={m.tags} />
              </div>
            )}
          </For>
        </div>
      </Show>

      <ActionBar actions={props.spec.actions} handlers={props.handlers} />
    </div>
  );
}

function PickPathRenderer(props: { spec: PickPathSpec; handlers: Handlers }) {
  const [directory, setDirectory] = createSignal(props.spec.initialPath || []);
  const [entries, setEntries] = createSignal<Entry[]>([]);
  const [selected, setSelected] = createSignal<string[][]>([]);
  const [problem, setProblem] = createSignal('');
  const [loading, setLoading] = createSignal(true);
  const samePath = (a: string[], b: string[]) => a.length === b.length && a.every((v, i) => v === b[i]);
  const isSelected = (path: string[]) => selected().some((p) => samePath(p, path));
  const blocked = () => props.handlers.busy || loading();
  const selectable = (dir: boolean) => props.spec.mode === 'any' || dir === (props.spec.mode === 'directory');
  function select(path: string[]) {
    if (isSelected(path)) {
      setSelected((paths) => paths.filter((p) => !samePath(p, path)));
    } else if (!props.spec.multiple) {
      setSelected([path]);
    } else if (selected().length < 128) {
      setSelected((paths) => [...paths, path]);
    }
  }
  createEffect(() => {
    const path = directory();
    const controller = new AbortController();
    setProblem('');
    setLoading(true);
    setEntries([]);
    void json<Entry[]>('providers/local/list', { path }, controller.signal)
      .then((entries) => {
        if (!controller.signal.aborted) setEntries(entries);
      })
      .catch((error) => {
        if (!controller.signal.aborted) setProblem(message(error));
      })
      .finally(() => {
        if (!controller.signal.aborted) setLoading(false);
      });
    onCleanup(() => controller.abort());
  });
  return (
    <section class="stack" aria-label={props.spec.title}>
      <Show when={props.spec.description}><p>{props.spec.description}</p></Show>
      <nav class="actions" aria-label="路径">
        <button type="button" disabled={props.handlers.busy} onClick={() => setDirectory([])}>根目录</button>
        <For each={directory()}>
          {(name, index) => (
            <button type="button" disabled={props.handlers.busy}
              onClick={() => setDirectory(directory().slice(0, index() + 1))}>{name}</button>
          )}
        </For>
      </nav>
      <Show when={problem()}><p role="alert">{problem()}</p></Show>
      <Show when={loading()}><p role="status">正在加载…</p></Show>
      <Show when={selectable(true) && !problem() && !loading()}>
        <label class="pui-path-row">
          <input type="checkbox" checked={isSelected(directory())} disabled={blocked()}
            onChange={() => select(directory())} />
          选择当前目录
        </label>
      </Show>
      <div class="stack pui-path-entries">
        <For each={entries()}>
          {(entry) => {
            const path = () => [...directory(), entry.name];
            return (
              <div class="pui-path-row">
                <Show when={selectable(entry.directory)}>
                  <input type="checkbox" aria-label={'选择 ' + entry.name} checked={isSelected(path())}
                    disabled={blocked()} onChange={() => select(path())} />
                </Show>
                <Show when={entry.directory} fallback={<span><File /> {entry.name}</span>}>
                  <button type="button" disabled={blocked()} onClick={() => setDirectory(path())}>
                    <Folder /> {entry.name}
                  </button>
                </Show>
              </div>
            );
          }}
        </For>
      </div>
      <Show when={selected().length > 0}>
        <ul aria-label="已选择">
          <For each={selected()}>
            {(path) => <li><button type="button" disabled={props.handlers.busy}
              aria-label={'取消选择 ' + (path.join('/') || '根目录')} onClick={() => select(path)}>
              {path.join('/') || '根目录'} <span aria-hidden="true">×</span>
            </button></li>}
          </For>
        </ul>
      </Show>
      <div class="actions">
        <button type="button" class="secondary" disabled={!props.handlers.cancel || props.handlers.busy}
          onClick={() => props.handlers.cancel?.()}>{props.spec.cancelLabel || '取消'}</button>
        <button type="button" class="primary" disabled={blocked() || !props.handlers.pick || !selected().length}
          onClick={() => props.handlers.pick?.(selected())}>{props.spec.submitLabel || '确认选择'}</button>
      </div>
    </section>
  );
}

function CustomRenderer(props: { spec: CustomViewSpec; handlers: Handlers }) {
  let frame!: HTMLIFrameElement;
  let initialized = false;
  const title = () => props.spec.title || '插件自定义视图';
  const initialize = () => {
    if (initialized) return;
    initialized = true;
    // The relay has an opaque origin. Its URL is fixed by the host.
    frame.contentWindow?.postMessage({
      type: 'files:render', title: title(), html: props.spec.html, data: props.spec.data ?? null,
    }, '*');
  };
  const receive = (event: MessageEvent) => {
    if (event.source !== frame?.contentWindow || event.origin !== 'null') return;
    const payload = event.data;
    if (payload?.type !== 'action' || typeof payload.value !== 'string' ||
        !payload.value || payload.value.length > 4096 || event.ports.length) return;
    const action = props.spec.actions?.find((a) => a.value === payload.value);
    if (action) runAction(action, props.handlers);
  };
  window.addEventListener('message', receive);
  onCleanup(() => window.removeEventListener('message', receive));
  return (
    <section class="stack">
      <Show when={props.spec.subtitle}><p>{props.spec.subtitle}</p></Show>
      <iframe ref={frame} class="pui-custom-frame" title={title()}
        sandbox="allow-scripts" referrerpolicy="no-referrer" src="/plugin-custom-frame" onLoad={initialize}
        height={props.spec.height ?? 480} />
      <ActionBar actions={props.spec.actions} handlers={props.handlers} />
    </section>
  );
}

export default function PluginUI(props: {
  back?: () => void;
  cancel?: () => void;
  pick?: (paths: string[][]) => void;
  view: UIView;
  busy?: boolean;
  choose?: (input: string) => void;
  visit?: (entry: Entry) => void;
  navigate?: (dir: string[]) => void;
  notify?: (text: string) => void;
}) {
  const handlers: Handlers = {
    get back() { return props.back; },
    get cancel() { return props.cancel; },
    get pick() { return props.pick; },
    get busy() {
      return props.busy;
    },
    get choose() {
      return props.choose;
    },
    get visit() {
      return props.visit;
    },
    get navigate() {
      return props.navigate;
    },
    get notify() {
      return props.notify;
    },
  };
  return (
    <Switch>
      <Match when={props.view.kind === 'pickPath' && props.view.pickPath} keyed>
        {(spec) => <PickPathRenderer spec={spec} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'custom' && props.view.custom} keyed>
        {(spec) => <CustomRenderer spec={spec} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'list' && props.view.list}>
        {(spec) => <ListRenderer spec={spec()} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'detail' && props.view.detail}>
        {(spec) => <DetailRenderer spec={spec()} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'form' && props.view.form}>
        {(spec) => <FormRenderer spec={spec()} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'grid' && props.view.grid}>
        {(spec) => <GridRenderer spec={spec()} handlers={handlers} />}
      </Match>
      <Match when={props.view.kind === 'media' && props.view.media}>
        {(spec) => <MediaRenderer spec={spec()} handlers={handlers} />}
      </Match>
    </Switch>
  );
}
