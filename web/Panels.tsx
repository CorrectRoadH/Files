import { createSignal, For, onCleanup, Show } from 'solid-js';
import {
  ArrowUp,
  Check,
  CircleAlert,
  ClipboardCheck,
  Copy,
  Folder,
  Monitor,
  Moon,
  RefreshCw,
  Sun,
  X,
} from 'lucide-solid';
import { json, message, type App, type Entry, type Job, type PluginResult } from './api';
import { HotkeysPanel } from './HotkeysModal';
import type { ThemeMode } from './theme';
import { Modal } from './ui';

export type Preferences = {
  view: 'grid' | 'list' | 'columns';
  sort: 'name' | 'size' | 'modified';
  descending: boolean;
  favorites: string[][];
  newTab: boolean;
  separate: boolean;
  hidden: boolean;
  hideVersions: boolean;
  theme?: ThemeMode;
  locationIcons?: Record<string, string>;
};
export const defaults: Preferences = {
  view: 'list',
  sort: 'name',
  descending: false,
  favorites: [],
  newTab: false,
  separate: false,
  hidden: false,
  hideVersions: false,
  theme: 'system',
};
export function PreferencesPanel(props: {
  prefs: Preferences;
  apps?: App[];
  save: (changes: Partial<Preferences>) => void;
}) {
  const toggles = [
    ['hidden', '显示隐藏项目', '列出名称以点开头的文件和文件夹'],
    ['newTab', '在新标签页打开文件', '文档、媒体和扩展预览都有独立地址'],
    ['separate', '逐个下载多个文件', '选择文件夹时仍会打包为 ZIP'],
    ['hideVersions', '隐藏历史版本标记', '仍可从文件菜单打开版本记录'],
  ] as const;
  const themes: { value: ThemeMode; label: string }[] = [
    { value: 'system', label: '跟随系统' },
    { value: 'light', label: '浅色' },
    { value: 'dark', label: '深色' },
  ];
  const currentTheme = () => props.prefs.theme || 'system';
  return (
    <div class="prefs">
      <div class="prefs-row">
        <div>
          <strong>外观主题</strong>
          <p>选择浅色、深色或自动跟随系统外观</p>
        </div>
        <div class="theme-switch" role="radiogroup" aria-label="外观主题">
          <For each={themes}>
            {(item) => (
              <button
                type="button"
                role="radio"
                aria-checked={currentTheme() === item.value}
                classList={{ active: currentTheme() === item.value }}
                onClick={() => props.save({ theme: item.value })}
              >
                {item.value === 'system' ? (
                  <Monitor />
                ) : item.value === 'light' ? (
                  <Sun />
                ) : (
                  <Moon />
                )}
                <span>{item.label}</span>
              </button>
            )}
          </For>
        </div>
      </div>
      <For each={toggles}>
        {([key, label, hint]) => (
          <label>
            <div>
              <strong>{label}</strong>
              <p>{hint}</p>
            </div>
            <input
              type="checkbox"
              role="switch"
              checked={props.prefs[key]}
              onChange={(e) => props.save({ [key]: e.currentTarget.checked })}
            />
          </label>
        )}
      </For>
      <section class="prefs-hotkeys">
        <div class="prefs-hotkeys-head">
          <h3>快捷键</h3>
          <p>点击任意按键录制新绑定，支持双键跳转序列与插件快捷键</p>
        </div>
        <HotkeysPanel apps={props.apps || []} compact />
      </section>
    </div>
  );
}

const statuses: Record<string, string> = {
  running: '进行中',
  queued: '排队中',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '已中断',
  done: '已完成',
};
export function Tasks(props: {
  items: Job[];
  reload: () => void;
  open: (path: string[]) => void;
  result: (
    title: string,
    result: PluginResult,
    selection?: { items: Entry[]; directory: string[] },
  ) => void;
}) {
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(false);
  const ctrl = new AbortController();
  onCleanup(() => ctrl.abort());
  async function show(job: Job) {
    setBusy(true);
    setError('');
    try {
      const data = await json<{ result: PluginResult; items: Entry[] | null; directory: string[] }>(
        'jobs/result',
        { id: job.id },
        ctrl.signal,
      );
      if (!ctrl.signal.aborted)
        props.result(
          job.label,
          data.result,
          data.items?.length ? { items: data.items, directory: data.directory } : undefined,
        );
    } catch (e) {
      if (!ctrl.signal.aborted) setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  async function command(job: Job, action: string) {
    setBusy(true);
    setError('');
    try {
      await json('jobs/' + action, { id: job.id });
      props.reload();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <div class="tasks">
      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <For
        each={props.items}
        fallback={
          <div class="empty">
            <ClipboardCheck />
            <strong>暂无后台任务</strong>
            <p>移动、复制和耗时的插件操作会在这里显示。</p>
          </div>
        }
      >
        {(j) => {
          const active = () => ['queued', 'running'].includes(j.status);
          return (
            <article class="task">
              <div class="task-head">
                <div class="task-icon" data-state={j.status}>
                  <Show when={!active()} fallback={<RefreshCw class="spin" />}>
                    {j.status === 'done' ? <Check /> : <CircleAlert />}
                  </Show>
                </div>
                <div class="grow">
                  <strong>{j.label}</strong>
                  <small>
                    {new Date(j.created).toLocaleString()} · {statuses[j.status]} · {j.progress}%
                  </small>
                </div>
                <div class="actions">
                  <Show when={j.hasResult || j.result}>
                    <button class="secondary" disabled={busy()} onClick={() => void show(j)}>
                      查看结果
                    </button>
                  </Show>
                  <Show when={j.output}>
                    <button onClick={() => props.open(j.output!)}>
                      <Folder />
                      打开位置
                    </button>
                  </Show>
                  <Show when={j.retry}>
                    <button disabled={busy()} onClick={() => void command(j, 'retry')}>
                      重试
                    </button>
                  </Show>
                  <Show
                    when={active()}
                    fallback={
                      <button
                        title="移除记录"
                        disabled={busy()}
                        onClick={() => void command(j, 'dismiss')}
                      >
                        <X />
                      </button>
                    }
                  >
                    <button disabled={busy()} onClick={() => void command(j, 'cancel')}>
                      取消
                    </button>
                  </Show>
                </div>
              </div>
              <Show when={active()}>
                <progress max="100" value={j.progress} />
              </Show>
              <p>{j.message}</p>
            </article>
          );
        }}
      </For>
    </div>
  );
}

export type CopyTarget = {
  id: string;
  label: string;
  providerId?: string;
  locationId?: string;
  revision?: string;
  needSubdir?: boolean;
};

export function Destination(props: {
  title: string;
  initial: string[];
  targets?: CopyTarget[];
  fixedTarget?: CopyTarget;
  onChoose: (path: string[], target?: CopyTarget) => Promise<void>;
  close: () => void;
}) {
  const localTarget: CopyTarget = { id: 'local', label: '本地文件' };
  const initialTarget = props.fixedTarget || localTarget;
  const allTargets = () => (props.fixedTarget ? [props.fixedTarget] : [localTarget, ...(props.targets || [])]);
  const [target, setTarget] = createSignal<CopyTarget>(initialTarget);
  const [path, setPath] = createSignal<string[]>(props.initial);
  const [folders, setFolders] = createSignal<Entry[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const ctrl = new AbortController();
  onCleanup(() => ctrl.abort());
  async function load(next: string[], nextTarget = target()) {
    setBusy(true);
    setError('');
    try {
      let rows: Entry[];
      if (nextTarget.providerId && nextTarget.locationId) {
        rows = await json<Entry[]>(
          'providers/' + nextTarget.providerId + '/list',
          { id: nextTarget.locationId, revision: nextTarget.revision, path: next },
          ctrl.signal,
        );
        setFolders(rows.filter((r) => r.directory));
      } else {
        rows = await json<Entry[]>('providers/local/list', { path: next }, ctrl.signal);
        setFolders(rows.filter((r) => r.directory && r.rights?.includes('write')));
      }
      setTarget(nextTarget);
      setPath(next);
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  void load(props.initial, initialTarget);
  const blockedAtShareRoot = () => !!target().needSubdir && path().length === 0;
  async function choose() {
    if (blockedAtShareRoot()) return;
    setBusy(true);
    setError('');
    try {
      const t = target();
      await props.onChoose(path(), t.providerId ? t : undefined);
      props.close();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={props.title} onClose={props.close}>
      <div class="stack">
        <Show when={(props.targets?.length || 0) > 0}>
          <div class="target-tabs" role="tablist">
            <For each={allTargets()}>
              {(t) => (
                <button
                  type="button"
                  role="tab"
                  aria-selected={target().id === t.id}
                  classList={{ active: target().id === t.id }}
                  disabled={busy()}
                  onClick={() => void load([], t)}
                >
                  {t.label}
                </button>
              )}
            </For>
          </div>
        </Show>
        <nav>
          <button
            disabled={busy() || !path().length}
            onClick={() => void load(path().slice(0, -1))}
          >
            <ArrowUp />
          </button>
          <button disabled={busy()} onClick={() => void load([])}>
            {target().label}
          </button>
          <For each={path()}>
            {(part, i) => (
              <button disabled={busy()} onClick={() => void load(path().slice(0, i() + 1))}>
                / {part}
              </button>
            )}
          </For>
        </nav>
        <div class="folder-picker">
          <For each={folders()} fallback={<small>{busy() ? '正在加载目录…' : '没有可选子文件夹'}</small>}>
            {(f) => (
              <button disabled={busy()} onClick={() => void load([...path(), f.name])}>
                <Folder class="folder" />
                {f.name}
              </button>
            )}
          </For>
        </div>
        <Show when={blockedAtShareRoot()}>
          <small>请先点击进入一个共享目录，再选择目标位置。</small>
        </Show>
        <Show when={error()}>
          <p role="alert">{error()}</p>
        </Show>
        <div class="actions">
          <button onClick={props.close}>取消</button>
          <button
            class="primary"
            disabled={busy() || blockedAtShareRoot()}
            onClick={() => void choose()}
          >
            <Copy />
            选择此位置
          </button>
        </div>
      </div>
    </Modal>
  );
}

export function NameInput(props: {
  title: string;
  initial?: string;
  allowUnchanged?: boolean;
  submit: (name: string) => Promise<void>;
  close: () => void;
}) {
  const [name, setName] = createSignal(props.initial || '');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const invalid = () =>
    busy() || !name().trim() || (!props.allowUnchanged && props.initial === name());
  async function apply(e: SubmitEvent) {
    e.preventDefault();
    if (invalid()) return;
    setBusy(true);
    setError('');
    try {
      await props.submit(name());
      props.close();
    } catch (e) {
      setError(message(e));
    } finally {
      setBusy(false);
    }
  }
  return (
    <Modal title={props.title} onClose={props.close}>
      <form class="stack" onSubmit={apply}>
        <label>
          名称
          <input
            autofocus
            required
            maxlength="255"
            autocomplete="off"
            value={name()}
            onFocus={(e) => {
              const v = e.currentTarget.value;
              const dot = v.lastIndexOf('.');
              if (dot > 0 && dot < v.length - 1) e.currentTarget.setSelectionRange(0, dot);
              else e.currentTarget.select();
            }}
            onInput={(e) => setName(e.currentTarget.value)}
          />
        </label>
        <Show when={error()}>
          <p role="alert">{error()}</p>
        </Show>
        <div class="actions">
          <button type="button" onClick={props.close}>
            取消
          </button>
          <button class="primary" disabled={invalid()}>
            确认
          </button>
        </div>
      </form>
    </Modal>
  );
}
