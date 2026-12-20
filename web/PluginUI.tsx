import { createEffect, createMemo, createSignal, For, Match, Show, Switch } from 'solid-js';
import {
  Archive,
  BookOpen,
  CheckCircle2,
  CircleAlert,
  Clock,
  Code2,
  Copy,
  File,
  Folder,
  Info,
  KeyRound,
  Link2,
  Search,
  Server,
  Tag,
} from 'lucide-solid';
import type {
  Entry,
  UIAction,
  UIDetailView,
  UIFormView,
  UIGridView,
  UIListItem,
  UIListSection,
  UIListView,
  UITag,
  UIView,
} from './api';
import './plugin-ui.css';

type Handlers = {
  busy?: boolean;
  choose?: (input: string) => void;
  visit?: (entry: Entry) => void;
  notify?: (text: string) => void;
};

function ViewIcon(props: { name?: string }) {
  switch (props.name) {
    case 'folder':
      return <Folder class="pui-icon folder" />;
    case 'book':
      return <BookOpen class="pui-icon" />;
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
              disabled={props.handlers.busy}
              onClick={() => runAction(act, props.handlers)}
            >
              <Show when={act.copy}>
                <Copy />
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
                      const idx = () => flatItems().indexOf(item);
                      const isActive = () => idx() === activeIndex();
                      return (
                        <div
                          class="pui-row"
                          classList={{ active: isActive(), clickable: !!item.action || !!item.detail }}
                          role="option"
                          aria-selected={isActive()}
                          onClick={() => {
                            setActiveIndex(idx());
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

export default function PluginUI(props: {
  view: UIView;
  busy?: boolean;
  choose?: (input: string) => void;
  visit?: (entry: Entry) => void;
  notify?: (text: string) => void;
}) {
  const handlers: Handlers = {
    get busy() {
      return props.busy;
    },
    get choose() {
      return props.choose;
    },
    get visit() {
      return props.visit;
    },
    get notify() {
      return props.notify;
    },
  };
  return (
    <Switch>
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
    </Switch>
  );
}
