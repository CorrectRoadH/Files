import { createEffect, createMemo, createSignal, For, onCleanup, Show, untrack } from 'solid-js';
import { ArrowLeft, Clipboard, File, Folder, Plug, RefreshCw, Shield, X } from 'lucide-solid';
import {
  json,
  mediaURL,
  message,
  request,
  size,
  type Action,
  type App,
  type Entry,
  type PluginResult,
  type Session,
  type Slot,
} from './api';
import { CopyButton, Modal } from './ui';
import PluginUI from './PluginUI';
import ComicReader from './ComicReader';
import EbookReader from './EbookReader';
import { buildMenuTree, RecursiveMenuItems } from './Submenu';
import { formatKey, getEffectivePluginHotkey } from './hotkeys';
import type { AppHotkeyBinding } from '@tanstack/hotkeys';

export type ActionLocation = {
  provider: string;
  locationId: string;
  locality: 'local' | 'remote' | 'virtual';
};
export type PaletteCommand = {
  id: string;
  label: string;
  pluginName: string;
  subtitle?: string;
  keywords?: string[];
  group?: string;
  icon?: string;
  builtin?: boolean;
  hotkey?: AppHotkeyBinding | string | null;
  run: () => void;
};
type Target = {
  app: App;
  items: Entry[];
  directory: string[];
  action?: Action;
  location?: ActionLocation;
};
type Flow = { sessionId?: string; pickerId?: string };
type Call = Target & Flow & {
  hook: string;
  input?: string;
  browse?: string[];
  pickedPaths?: string[][];
};
type Output = Flow & { job?: string; result: PluginResult };
type Selection = { items: Entry[]; directory: string[] };
type Active = Flow & {
  history?: Active[];
  selection?: Selection;
  target?: Target;
  result: PluginResult;
  title: string;
  preview?: boolean;
  browse?: string[];
};

function ext(name: string, extensions?: string[]) {
  return (
    !extensions?.length ||
    extensions.some((x) => name.toLowerCase().endsWith('.' + x.toLowerCase().replace(/^\./, '')))
  );
}
function applies(action: Action, items: Entry[], locality: 'local' | 'remote' | 'virtual' = 'local') {
  const allowed = action.localities?.length ? action.localities : ['local'];
  if (!allowed.includes(locality)) return false;
  if (action.kind === 'background') return !items.length;
  return (
    items.length > 0 &&
    (items.length === 1 || action.multiple) &&
    items.every(
      (x) =>
        (action.kind === 'any' || (x.directory ? 'directory' : 'file') === action.kind) &&
        ext(x.name, action.extensions),
    )
  );
}
function invoke(c: Call, signal?: AbortSignal) {
  const loc = c.location;
  const isRemote = !!loc && loc.locality !== 'local';
  return json<Output>(
    'plugins/invoke',
    {
      plugin: c.app.id,
      revision: c.app.revision,
      hook: c.hook,
      action: c.action?.id || '',
      provider: isRemote ? loc.provider : undefined,
      locationId: isRemote ? loc.locationId : undefined,
      directory: c.directory,
      paths: c.items.map((i) => [...c.directory, i.name]),
      versions: isRemote ? [] : c.items.map((i) => i.version || ''),
      remoteItems: isRemote ? c.items : undefined,
      input: c.input || '',
      browse: c.browse || [],
      sessionId: c.sessionId,
      pickerId: c.pickerId,
      pickedPaths: c.pickedPaths,
    },
    signal,
  );
}
function releaseSession(app: App, sessionId?: string) {
  if (sessionId) {
    void request('plugins/session-close', { plugin: app.id, revision: app.revision, sessionId }).catch(() => {});
  }
}

export function ResultContent(props: {
  result: PluginResult;
  back?: () => void;
  cancel?: () => void;
  pick?: (paths: string[][]) => void;
  choose?: (input: string) => void;
  visit?: (entry: Entry) => void;
  navigate?: (dir: string[]) => void;
  notify?: (text: string) => void;
  busy?: boolean;
}) {
  const [answer, setAnswer] = createSignal('');
  let preRef: HTMLPreElement | undefined;
  createEffect(() => {
    void props.result;
    setAnswer('');
    if (preRef) preRef.scrollTop = 0;
  });
  onCleanup(() => setAnswer(''));
  return (
    <div class="plugin-result stack">
      <Show when={props.result.view}>
        {(view) => (
          <PluginUI
            view={view()}
            busy={props.busy}
            back={props.back}
            cancel={props.cancel}
            pick={props.pick}
            choose={props.choose}
            visit={props.visit}
            navigate={props.navigate}
            notify={props.notify}
          />
        )}
      </Show>
      <Show when={!props.result.view && props.result.text}>
        <pre ref={preRef}>{props.result.text}</pre>
      </Show>
      <Show when={props.result.copy}>
        {(v) => (
          <div class="stack">
            <pre>{v()}</pre>
            <CopyButton value={v()} label="复制到剪贴板" />
          </div>
        )}
      </Show>
      <Show when={props.result.columns?.length}>
        <div class="data-scroll">
          <table>
            <thead>
              <tr>
                <For each={props.result.columns}>{(col) => <th>{col}</th>}</For>
              </tr>
            </thead>
            <tbody>
              <For
                each={props.result.rows}
                fallback={
                  <tr>
                    <td colspan={props.result.columns?.length}>暂无记录</td>
                  </tr>
                }
              >
                {(row) => (
                  <tr>
                    <For each={row}>{(cell) => <td>{cell}</td>}</For>
                  </tr>
                )}
              </For>
            </tbody>
          </table>
        </div>
        <Show when={props.result.rows?.length}>
          <div class="actions">
            <Clipboard />
            <CopyButton
              value={props.result.rows!.map((row) => row.join('\t')).join('\n')}
              label="复制结果"
            />
          </div>
        </Show>
      </Show>
      <Show when={props.choose && props.result.prompt}>
        <form
          class="stack"
          onSubmit={(e) => {
            e.preventDefault();
            if (props.busy) return;
            props.choose?.(answer());
          }}
        >
          <label>
            {props.result.prompt}
            <input
              required
              autofocus
              autocomplete="off"
              type={props.result.password ? 'password' : 'text'}
              value={answer()}
              onInput={(e) => setAnswer(e.currentTarget.value)}
            />
          </label>
          <div class="actions">
            <button class="primary" disabled={props.busy}>
              继续
            </button>
          </div>
        </form>
      </Show>
      <Show when={props.choose && props.result.choices?.length}>
        <div class="actions">
          <For each={props.result.choices}>
            {(c) => (
              <button
                class="secondary"
                disabled={props.busy}
                onClick={() => props.choose?.(c.value)}
              >
                {c.label}
              </button>
            )}
          </For>
        </div>
      </Show>
      <For each={props.result.entries}>
        {(item) => (
          <button disabled={!props.visit || props.busy} onClick={() => props.visit?.(item)}>
            {item.directory ? <Folder /> : <File />}
            <span>{item.name}</span>
            <small>{item.directory ? '' : size(item.size)}</small>
          </button>
        )}
      </For>
    </div>
  );
}

// Avoid flooding the host when many extensions contribute to one menu.
const probes: (() => void)[] = [];
let probing = 0;
async function probe(call: Call, signal: AbortSignal) {
  if (probing >= 3) await new Promise<void>((resume) => probes.push(resume));
  probing++;
  try {
    signal.throwIfAborted();
    return await invoke(call, signal);
  } finally {
    probing--;
    probes.shift()?.();
  }
}

export function contributions(
  session: () => Session,
  onJob: (id: string) => void,
  notify: (s: string) => void,
  onMountVault?: (entry: Entry) => void,
  onRefresh?: () => void,
  onNavigate?: (dir: string[]) => void,
  onOpenPage?: (appId: string) => void,
) {
  const [active, setActive] = createSignal<Active>();
  const [pending, setPending] = createSignal(false);
  const [error, setError] = createSignal('');
  const [revision, setRevision] = createSignal(0);
  const apps = () => session().apps.filter((p) => p.enabled && !p.damaged);
  let controller: AbortController | undefined;
  let secret = '';
  let expiry: number | undefined;
  let underlying: Active | undefined;
  function forget() {
    secret = '';
    clearTimeout(expiry);
  }
  function release(view?: Active, cleanupPreview = true) {
    if (!view?.target) return;
    const { target, sessionId } = view;
    if (view.preview && cleanupPreview) {
      void invoke({ ...target, hook: 'onClose', sessionId })
        .catch(() => {})
        .finally(() => releaseSession(target.app, sessionId));
    } else {
      releaseSession(target.app, sessionId);
    }
  }
  function clear() {
    controller?.abort();
    release(active());
    release(underlying);
    underlying = undefined;
    forget();
    setPending(false);
    setActive();
    setError('');
  }
  onCleanup(clear);
  createEffect(() => {
    const list = apps();
    const view = active();
    if (view?.target && !list.some((a) => a.revision === view.target?.app.revision)) untrack(clear);
  });
  let flushReader: (() => Promise<void>) | undefined;
  async function close() {
    const view = active();
    if (view?.preview && view.target && !pending()) {
      try {
        await flushReader?.();
        if (active() !== view) return;
        const r = await invoke({ ...view.target, hook: 'onBeforeClose', sessionId: view.sessionId });
        if (active() !== view) return;
        if (r.result.preventClose) {
          setError(r.result.text || '请先完成当前操作');
          return;
        }
      } catch {
        /* An unavailable plugin must not trap the user. */
      }
    }
    if (active() !== view) return;
    dismiss(view);
  }
  function dismiss(view?: Active, cleanupPreview = true) {
    controller?.abort();
    release(view, cleanupPreview);
    forget();
    setPending(false);
    setActive(underlying);
    underlying = undefined;
    setError('');
  }
  async function present(
    target: Target,
    preview = false,
    input = '',
    browse: string[] = [],
    prior?: Active,
    pickedPaths?: string[][],
  ) {
    controller?.abort();
    controller = new AbortController();
    const { signal } = controller;
    const title = target.action?.label || target.items[0]?.name || target.app.name;
    if (!prior) {
      forget();
      if (active()?.preview) underlying = active();
      else release(active());
      setActive({ target, title, result: {}, preview });
    }
    if (prior?.result.password) {
      secret = input;
      clearTimeout(expiry);
      expiry = window.setTimeout(() => {
        if (secret) clear();
      }, 300000);
    }
    setPending(true);
    setError('');
    try {
      const comicOpen = preview && target.app.id === 'comic' && !input && !pickedPaths;
      const call = {
        ...target,
        hook: preview ? 'onOpen' : 'run',
        browse,
        sessionId: prior?.sessionId,
        pickerId: pickedPaths ? prior?.pickerId : undefined,
        pickedPaths,
      };
      let out = await invoke({ ...call, input: comicOpen ? 'reader' : input || secret }, signal);
      if (comicOpen && out.result.view?.media?.mode === 'scroll' && !out.result.view.media.src) {
        out = await invoke({ ...call, sessionId: out.sessionId, input: 'mode:single' }, signal);
      }
      if (signal.aborted) {
        if (!prior) releaseSession(target.app, out.sessionId);
        return;
      }
      const sessionId = out.sessionId || prior?.sessionId;
      if (out.job) {
        releaseSession(target.app, sessionId);
        setActive(underlying);
        underlying = undefined;
        forget();
        onJob(out.job);
        return;
      }
      if (!out.result.entries?.length && !out.result.view?.list && !browse.length) forget();
      if (out.result.navigate?.length) {
        if (sessionId !== active()?.sessionId) releaseSession(target.app, sessionId);
        clear();
        onNavigate?.(out.result.navigate);
        if (out.result.toast?.title) notify(out.result.toast.title);
        return true;
      }
      if (out.result.refresh) onRefresh?.();
      if (out.result.toast?.title) notify(out.result.toast.title);
      const hasBody = Boolean(
        out.result.view ||
          out.result.text ||
          out.result.copy ||
          out.result.prompt ||
          out.result.choices?.length ||
          out.result.columns?.length ||
          out.result.entries?.length,
      );
      if (out.result.refresh && !hasBody) {
        releaseSession(target.app, sessionId);
        setActive(underlying);
        underlying = undefined;
        setRevision((n) => n + 1);
        return true;
      }
      const history = prior ? [...(prior.history || []), { ...prior, history: undefined }].slice(-31) : [];
      setActive({
        target,
        sessionId,
        pickerId: out.pickerId,
        history,
        title: out.result.title || title,
        result: out.result,
        preview,
        browse,
        selection:
          !preview && target.items.length
            ? { items: target.items, directory: target.directory }
            : undefined,
      });
      setRevision((n) => n + 1);
      return true;
    } catch (e) {
      if (signal.aborted) return;
      if (prior?.result.password) forget();
      if (preview && !prior) {
        clear();
        notify(target.app.name + ' 无法打开文件，使用系统预览');
        return false;
      }
      setError(message(e));
    } finally {
      if (!signal.aborted) setPending(false);
    }
  }
  async function open(
    entry: Entry,
    directory: string[],
    signal: AbortSignal,
    location?: ActionLocation,
  ) {
    for (const app of apps()) {
      if (!app.preview?.length || !ext(entry.name, app.preview)) continue;
      const target: Target = { app, items: [entry], directory, location };
      try {
        const result = await invoke({ ...target, hook: 'match' }, signal);
        if (signal.aborted) return true;
        if (result.result.matched) {
          if ((await present(target, true)) !== false) return true;
          if (signal.aborted) return true;
        }
      } catch {
        if (!signal.aborted) notify(app.name + ' 无法加载，使用系统预览');
      }
    }
    return signal.aborted;
  }
  function previewersFor(entry: Entry): App[] {
    if (entry.directory) return [];
    return apps().filter((app) => !!app.preview?.length && ext(entry.name, app.preview));
  }
  function openWith(app: App, entry: Entry, directory: string[], location?: ActionLocation) {
    return present({ app, items: [entry], directory, location }, true);
  }
  function triggerAction(target: Target, done?: () => void) {
    done?.();
    if (
      onMountVault &&
      target.app.provider &&
      target.app.permissions.includes('storage.vault') &&
      target.action?.id === 'mount' &&
      target.items[0]
    ) {
      onMountVault(target.items[0]);
      return;
    }
    void present(target);
  }
  function Command(props: { target: Target; done?: () => void; appearance?: string }) {
    const [visible, setVisible] = createSignal(props.target.app.probe === false);
    createEffect(() => {
      const target = props.target;
      if (target.app.probe === false) {
        setVisible(true);
        return;
      }
      const ctrl = new AbortController();

      void probe({ ...target, hook: 'matches' }, ctrl.signal)
        .then((r) => {
          if (!ctrl.signal.aborted) setVisible(!!r.result.matched);
        })
        .catch(() => {
          if (!ctrl.signal.aborted) setVisible(false);
        });
      onCleanup(() => ctrl.abort());
    });
    return (
      <Show when={visible()}>
        {(() => {
          const hk = () =>
            getEffectivePluginHotkey(
              props.target.app.id,
              props.target.action!.id,
              props.target.action!.hotkey,
            );
          return (
            <button
              type="button"
              class={props.appearance || 'contribution'}
              title={
                hk()
                  ? `${props.target.app.name} (${formatKey(hk())})`
                  : props.target.app.name
              }
              onClick={() => triggerAction(props.target, props.done)}
            >
              {props.target.app.permissions.includes('storage.vault') ? <Shield /> : <Plug />}
              <span>{props.target.action!.label}</span>
            </button>
          );
        })()}
      </Show>
    );
  }
  function NestedActions(props: { targets: Target[]; done?: () => void }) {
    const [vis, setVis] = createSignal<Record<string, boolean>>({});
    createEffect(() => {
      const list = props.targets;
      const initial: Record<string, boolean> = {};
      const toProbe: { key: string; target: Target }[] = [];
      for (const t of list) {
        const key = t.app.id + ':' + t.action!.id;
        if (t.app.probe === false) {
          initial[key] = true;
        } else {
          toProbe.push({ key, target: t });
        }
      }
      setVis(initial);
      if (!toProbe.length) return;
      const ctrl = new AbortController();
      for (const { key, target } of toProbe) {
        void probe({ ...target, hook: 'matches' }, ctrl.signal)
          .then((r) => {
            if (!ctrl.signal.aborted && r.result.matched) {
              setVis((prev) => ({ ...prev, [key]: true }));
            }
          })
          .catch(() => {});
      }
      onCleanup(() => ctrl.abort());
    });
    const tree = createMemo(() => {
      const map = vis();
      return buildMenuTree(
        props.targets
          .filter((t) => map[t.app.id + ':' + t.action!.id])
          .map((t) => {
            const hk = getEffectivePluginHotkey(t.app.id, t.action!.id, t.action!.hotkey);
            return {
              key: t.app.id + ':' + t.action!.id,
              label: t.action!.label,
              title: t.app.name,
              hotkey: typeof hk === 'string' ? hk : null,
              submenu: t.action!.submenu,
              icon: t.app.permissions.includes('storage.vault') ? <Shield /> : <Plug />,
              onClick: () => triggerAction(t, props.done),
            };
          }),
      );
    });
    return <RecursiveMenuItems nodes={tree()} />;
  }
  function Actions(props: {
    slot: Slot | Slot[];
    items: Entry[];
    directory: string[];
    location?: ActionLocation;
    plugin?: string;
    nested?: boolean;
    done?: () => void;
  }) {
    const locality = () => props.location?.locality || 'local';
    const targets = createMemo(() =>
      apps()
        .filter((a) => !props.plugin || props.plugin === a.id)
        .flatMap((app) =>
          (app.actions || [])
            .filter(
              (act) =>
                act.slots.some((s) =>
                  Array.isArray(props.slot) ? props.slot.includes(s) : props.slot === s,
                ) && applies(act, props.items, locality()),
            )
            .map((action) => ({
              app,
              action,
              items: props.items,
              directory: props.directory,
              location: props.location,
            })),
        ),
    );
    return (
      <Show
        when={props.nested}
        fallback={
          <For each={targets()}>
            {(t, i) => (
              <Command
                target={t}
                done={props.done}
                appearance={props.slot === 'settings' ? (i() === 0 ? 'primary' : 'secondary') : undefined}
              />
            )}
          </For>
        }
      >
        <NestedActions targets={targets()} done={props.done} />
      </Show>
    );
  }
  function Page(props: {
    app: App;
    initialInput?: string;
    onConsumedInitial?: () => void;
  }) {
    type PageView = { result: PluginResult; browse: string[]; pickerId?: string };
    const [data, setData] = createSignal<PageView>();
    const [history, setHistory] = createSignal<PageView[]>([]);
    let sessionId: string | undefined;
    const [problem, setProblem] = createSignal('');
    const [pageBusy, setPageBusy] = createSignal(false);
    const [browse, setBrowse] = createSignal<string[]>([]);
    let pageCtrl: AbortController | undefined;

    function backPage() {
      const last = history().at(-1);
      if (!last) return;
      setBrowse(last.browse);
      setData(last);
      setHistory((views) => views.slice(0, -1));
      setProblem('');
    }

    async function loadPage(app: App, nextInput = '', nextBrowse: string[] = [], pickedPaths?: string[][]) {
      pageCtrl?.abort();
      pageCtrl = new AbortController();
      const { signal } = pageCtrl;
      setPageBusy(true);
      setProblem('');
      try {
        const out = await invoke(
          {
            app, hook: 'page', items: [], directory: [], input: nextInput, browse: nextBrowse,
            sessionId, pickerId: pickedPaths ? data()?.pickerId : undefined, pickedPaths,
          },
          signal,
        );
        if (signal.aborted) {
          if (out.sessionId !== sessionId) releaseSession(app, out.sessionId);
          return;
        }
        sessionId = out.sessionId || sessionId;
        if (out.job) {
          onJob(out.job);
          return;
        }
        if (out.result.navigate?.length) {
          clear();
          onNavigate?.(out.result.navigate);
          if (out.result.toast?.title) notify(out.result.toast.title);
          return;
        }
        if (out.result.refresh) onRefresh?.();
        if (out.result.toast?.title) notify(out.result.toast.title);
        const hasBody = Boolean(
          out.result.view ||
            out.result.text ||
            out.result.copy ||
            out.result.prompt ||
            out.result.choices?.length ||
            out.result.columns?.length ||
            out.result.entries?.length,
        );
        setBrowse(nextBrowse);
        if (hasBody) {
          const current = data();
          if (current) setHistory((views) => [...views, current].slice(-31));
          setData({ result: out.result, browse: nextBrowse, pickerId: out.pickerId });
        } else if (nextInput !== '' || pickedPaths) {
          // Action returned toast/refresh only: reload current page view cleanly.
          void loadPage(app, '', nextBrowse);
        }
      } catch (e) {
        if (!signal.aborted) setProblem(message(e));
      } finally {
        if (!signal.aborted) setPageBusy(false);
      }
    }

    createEffect(() => {
      const app = props.app;
      const seed = props.initialInput || '';
      revision();
      setBrowse([]);
      setData();
      setHistory([]);
      if (seed) props.onConsumedInitial?.();
      void loadPage(app, seed, []);
      onCleanup(() => {
        pageCtrl?.abort();
        releaseSession(app, sessionId);
        sessionId = undefined;
      });
    });
    return (
      <div class="stack">
        <div class="actions">
          <button
            class="secondary"
            disabled={pageBusy()}
            onClick={() => void loadPage(props.app, '', browse())}
          >
            <RefreshCw />
            刷新
          </button>
          <Show when={browse().length > 0}>
            <button
              class="secondary"
              disabled={pageBusy()}
              onClick={() => void loadPage(props.app, '', browse().slice(0, -1))}
            >
              <ArrowLeft />
              上一级
            </button>
          </Show>
          <Actions slot="page" items={[]} directory={[]} plugin={props.app.id} />
        </div>
        <Show when={pageBusy()}>
          <div class="progress-hint" role="status">
            <span class="progress-hint-label">
              <RefreshCw class="spin" />
              正在处理…
            </span>
          </div>
        </Show>
        <Show when={problem()}>
          <p role="alert">{problem()}</p>
        </Show>
        <Show when={data()}>
          {(d) => (
            <ResultContent
              result={d().result}
              back={history().length ? backPage : undefined}
              cancel={history().length ? backPage : () => setData()}
              pick={d().pickerId ? (paths) => void loadPage(props.app, '', browse(), paths) : undefined}
              busy={pageBusy()}
              notify={notify}
              navigate={(dir) => {
                clear();
                onNavigate?.(dir);
              }}
              choose={(value) => void loadPage(props.app, value, browse())}
              visit={(entry) => void loadPage(props.app, '', [...browse(), entry.name])}
            />
          )}
        </Show>
      </div>
    );
  }
  function backDialog(view: Active) {
    const prior = view.history?.at(-1);
    if (!prior) {
      dismiss(view, false);
      return;
    }
    forget();
    setActive({ ...prior, sessionId: view.sessionId, history: view.history?.slice(0, -1) });
    setError('');
  }

  function Dialog() {
    return (
      <Show when={active()}>
        {(v) => {
          const comic = () => {
            const media = v().result.view?.media;
            return v().preview &&
              v().target?.app.id === 'comic' &&
              media?.kind === 'comic' &&
              media.src &&
              media.total &&
              media.total <= 5000 &&
              (media.current ?? 0) < media.total
              ? media
              : undefined;
          };
          const ebookPreview = () => v().preview && v().target?.app.id === 'ebook';
          const book = () =>
            ebookPreview() && v().result.view?.kind === 'ebook' ? v().result.view?.ebook : undefined;
          const hasBody = () =>
            Boolean(
              v().result.view ||
              v().result.text ||
              v().result.copy ||
              v().result.prompt ||
              v().result.choices?.length ||
              v().result.columns?.length ||
              v().result.entries?.length,
            );
          return (
            <Modal
              title={v().title}
              onClose={() => void close()}
              class={
                comic()
                  ? 'full-reader comic-reader'
                  : book()
                    ? 'full-reader book-reader'
                    : ebookPreview()
                      ? 'full-reader reading book-reader'
                      : v().result.view?.kind === 'media'
                        ? 'pui-modal pui-media-modal'
                        : v().preview
                          ? 'reading'
                          : v().result.view
                            ? 'pui-modal'
                            : ''
              }
            >
              <Show when={pending()}>
                <Show
                  when={hasBody()}
                  fallback={
                    <div class="modal-loading" role="status">
                      <RefreshCw class="spin" />
                      <span>正在加载…</span>
                    </div>
                  }
                >
                  <div class="progress-hint" role="status">
                    <span class="progress-hint-label">
                      <RefreshCw class="spin" />
                      正在处理…
                    </span>
                    <button type="button" onClick={() => void close()}>
                      <X />
                      取消
                    </button>
                  </div>
                </Show>
              </Show>
              <Show when={error()}>
                <p role="alert">{error()}</p>
              </Show>
              <Show when={v().browse?.length}>
                <button
                  onClick={() =>
                    void present(v().target!, !!v().preview, '', v().browse!.slice(0, -1), v())
                  }
                >
                  <ArrowLeft />
                  上一级
                </button>
              </Show>
              <Show when={comic()} keyed>
                {(media) => {
                  const target = v().target!;
                  return (
                    <ComicReader
                      media={media}
                      beforeClose={(flush) => {
                        flushReader = flush;
                      }}
                      load={async (index, signal) => {
                        const out = await invoke(
                          { ...target, hook: 'onOpen', sessionId: v().sessionId, input: (media.comicPreferences ? 'image:' : 'p:') + index },
                          signal,
                        );
                        const image = out.result.view?.media;
                        if (!image?.src || (image.current ?? 0) !== index)
                          throw Error('无法读取漫画页');
                        return image.src;
                      }}
                      save={async (update, signal) => {
                        await invoke({ ...target, hook: 'onOpen', sessionId: v().sessionId, input: JSON.stringify(update) }, signal);
                      }}
                    />
                  );
                }}
              </Show>
              <Show when={book()} keyed>
                {(initial) => {
                  const target = v().target!;
                  const item = target.items[0];
                  const loc = target.location;
                  const source = mediaURL('download', [...target.directory, item.name], {
                    provider: loc?.locality !== 'local' ? loc?.provider : undefined,
                    location: loc?.locality !== 'local' ? loc?.locationId : undefined,
                  });
                  return (
                    <EbookReader
                      name={item.name}
                      source={source}
                      initial={initial}
                      close={() => void close()}
                      beforeClose={(flush) => {
                        flushReader = flush;
                      }}
                      save={async (update, signal) => {
                        await invoke({ ...target, hook: 'onOpen', sessionId: v().sessionId, input: JSON.stringify(update) }, signal);
                      }}
                    />
                  );
                }}
              </Show>
              <Show when={hasBody() && !comic() && !book()}>
                <ResultContent
                  result={v().result}
                  back={v().history?.length ? () => backDialog(v()) : undefined}
                  cancel={() => backDialog(v())}
                  pick={v().pickerId && v().target
                    ? (paths) => void present(v().target!, !!v().preview, '', v().browse || [], v(), paths)
                    : undefined}
                  busy={pending()}
                  notify={notify}
                  navigate={(dir) => {
                    clear();
                    onNavigate?.(dir);
                  }}
                  choose={
                    v().target
                      ? (value) => void present(v().target!, !!v().preview, value, [], v())
                      : undefined
                  }
                  visit={
                    v().target
                      ? (entry) =>
                          void present(
                            v().target!,
                            !!v().preview,
                            '',
                            [...(v().browse || []), entry.name],
                            v(),
                          )
                      : undefined
                  }
                />
              </Show>
              <Show
                when={
                  !pending() &&
                  !error() &&
                  !v().result.prompt &&
                  !v().result.choices?.length &&
                  v().selection
                }
              >
                {(selected) => (
                  <div class="actions result-actions">
                    <Actions
                      slot="result"
                      items={selected().items}
                      directory={selected().directory}
                    />
                  </div>
                )}
              </Show>
              <Show when={v().target && v().preview && !comic() && !book()}>
                <div class="actions">
                  <Actions
                    slot="preview"
                    items={v().target!.items}
                    directory={v().target!.directory}
                    location={v().target!.location}
                  />
                </div>
              </Show>
            </Modal>
          );
        }}
      </Show>
    );
  }
  function commands(directory: string[], location?: ActionLocation): PaletteCommand[] {
    const locality = location?.locality || 'local';
    const out: PaletteCommand[] = [];
    for (const app of apps()) {
      for (const action of app.actions || []) {
        if (!action.slots.includes('command')) continue;
        const allowed = action.localities?.length ? action.localities : ['local'];
        if (!allowed.includes(locality)) continue;
        if (action.kind !== 'background') continue;
        const hk = getEffectivePluginHotkey(app.id, action.id, action.hotkey);
        out.push({
          id: app.id + ':' + action.id,
          label: action.label,
          pluginName: app.name,
          subtitle: app.description,
          hotkey: typeof hk === 'string' ? hk : null,
          run: () => void present({ app, action, items: [], directory, location }),
        });
      }
      if (app.page && onOpenPage) {
        out.push({
          id: 'page:' + app.id,
          label: app.page,
          pluginName: app.name,
          subtitle: '打开插件页面',
          run: () => onOpenPage(app.id),
        });
      }
    }
    return out;
  }
  function runHotkeyAction(
    app: App,
    action: Action,
    items: Entry[],
    directory: string[],
    location?: ActionLocation,
  ): boolean {
    const locality = location?.locality || 'local';
    const targetItems = action.kind === 'background' ? [] : items;
    if (!applies(action, targetItems, locality)) return false;
    triggerAction({ app, action, items: targetItems, directory, location });
    return true;
  }
  function hasSearchPlugins() {
    return apps().some((a) => !!a.search);
  }
  function showResult(title: string, result: PluginResult, selection?: Selection) {
    clear();
    setActive({ title, result, selection });
  }
  return {
    open,
    openWith,
    previewersFor,
    clear,
    showResult,
    commands,
    hasSearchPlugins,
    runHotkeyAction,
    revision,
    Actions,
    Dialog,
    Page,
  };
}
