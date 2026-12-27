import { createMemo, createSignal, For, onCleanup, Show } from 'solid-js';
import {
  Check,
  ChevronDown,
  CircleAlert,
  ClipboardCheck,
  Clock,
  Folder,
  RefreshCw,
  RotateCcw,
  X,
} from 'lucide-solid';
import { json, message, type Entry, type Job, type PluginResult } from './api';

const statuses: Record<string, string> = {
  running: '进行中',
  queued: '排队中',
  failed: '失败',
  cancelled: '已取消',
  interrupted: '已中断',
  done: '已完成',
};
export default function Tasks(props: {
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
  const groups = ['running', 'queued', 'failed', 'interrupted', 'cancelled', 'done'];
  const [filter, setFilter] = createSignal('all');
  const [selected, setSelected] = createSignal(new Set<string>());
  const [collapsed, setCollapsed] = createSignal(false);
  const [notice, setNotice] = createSignal('');
  const byID = createMemo(() => new Map(props.items.map((j) => [j.id, j])));
  const matching = (state: string) =>
    props.items.filter((j) => state === 'all' || j.status === state);
  const done = createMemo(() => matching('done'));
  const retryable = createMemo(() => matching(filter()).filter((j) => j.retry));
  const chosen = createMemo(() => retryable().filter((j) => selected().has(j.id)));
  const date = new Intl.DateTimeFormat('zh-CN', {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hour12: false,
  });
  function select(id: string, checked: boolean) {
    const next = new Set(selected());
    if (checked) next.add(id);
    else next.delete(id);
    setSelected(next);
  }
  async function command(jobs: Job[], action: 'retry' | 'cancel' | 'dismiss', bulk = false) {
    if (busy() || !jobs.length) return;
    if (
      bulk &&
      !confirm(
        action === 'dismiss'
          ? '清除 ' + jobs.length + ' 条已完成记录及其任务结果？不会删除文件。'
          : '重新提交选中的 ' + jobs.length + ' 个任务？请先核对已完成的项目，避免重复操作。',
      )
    )
      return;
    setBusy(true);
    setError('');
    setNotice('');
    const errors: string[] = [];
    try {
      if (bulk && action === 'dismiss') {
        await json('jobs/dismiss', { ids: jobs.map((j) => j.id) }, ctrl.signal);
        setNotice('已清除 ' + jobs.length + ' 条完成记录');
      } else {
        for (const job of jobs) {
          if (ctrl.signal.aborted) return;
          try {
            await json('jobs/' + action, { id: job.id }, ctrl.signal);
            select(job.id, false);
          } catch (err) {
            errors.push(job.label + ' · ' + message(err));
          }
        }
        if (action === 'retry' && jobs.length > errors.length)
          setNotice('已重新提交 ' + (jobs.length - errors.length) + ' 个任务');
        setError(errors.join('\n'));
      }
    } catch (err) {
      if (!ctrl.signal.aborted) setError(message(err));
    } finally {
      if (!ctrl.signal.aborted) props.reload();
      setBusy(false);
    }
  }

  function row(id: string) {
    const job = () => byID().get(id)!;
    const active = () => job().status === 'running' || job().status === 'queued';
    const problem = () => job().status === 'failed' || job().status === 'interrupted';
    const path = (parts: string[], remote: boolean) =>
      (remote ? (job().plugin || '远程') + ' · ' : '') + '/' + parts.join('/');
    const route = () => {
      const j = job();
      if (!j.source) return '';
      const src = path(j.source, j.operation === 'remote-to-local');
      const dest =
        j.operation === 'trash'
          ? '回收站'
          : j.target
            ? path(j.target, j.operation === 'local-to-remote')
            : '';
      return dest ? src + ' → ' + dest : src;
    };
    return (
      <article class="task" data-state={job().status}>
        <div class="task-head">
          <Show when={job().retry}>
            <input
              type="checkbox"
              aria-label={'选择重试 ' + job().label}
              disabled={busy()}
              checked={selected().has(id)}
              onChange={(e) => select(id, e.currentTarget.checked)}
            />
          </Show>
          <div class="task-icon" data-state={job().status}>
            {job().status === 'running' ? (
              <RefreshCw class="spin" />
            ) : job().status === 'queued' ? (
              <Clock />
            ) : job().status === 'done' ? (
              <Check />
            ) : problem() ? (
              <CircleAlert />
            ) : (
              <X />
            )}
          </div>
          <div class="grow">
            <div class="task-title">
              <strong title={job().label}>{job().label}</strong>
              <Show when={job().status === 'running'}>
                <span>{job().progress}%</span>
              </Show>
              <Show when={(job().total || 0) > 1}>
                <small>
                  {job().completed || 0} / {job().total} 项
                </small>
              </Show>
              <time title={new Date(job().created).toLocaleString('zh-CN')}>
                {date.format(job().created)}
              </time>
            </div>
            <Show when={job().status === 'running'}>
              <progress aria-label={job().label} max="100" value={job().progress} />
            </Show>
            <Show when={job().status !== 'done' && job().message}>
              <div class="task-message" classList={{ problem: problem() }}>
                {job().message}
              </div>
            </Show>
            <Show when={route() && job().status !== 'done'}>
              <small class="task-path" title={route()}>
                {route()}
              </small>
            </Show>
          </div>
          <div class="actions">
            <Show when={job().hasResult || job().result}>
              <button class="secondary" disabled={busy()} onClick={() => void show(job())}>
                查看结果
              </button>
            </Show>
            <Show when={job().output}>
              <button
                title={'/' + job().output!.join('/')}
                onClick={() => props.open(job().output!)}
              >
                <Folder />
                打开位置
              </button>
            </Show>
            <Show when={job().retry}>
              <button
                class="secondary"
                disabled={busy()}
                onClick={() => void command([job()], 'retry')}
              >
                <RotateCcw />
                重试
              </button>
            </Show>
            <Show
              when={active()}
              fallback={
                <button
                  title="移除记录"
                  aria-label={'移除记录 ' + job().label}
                  disabled={busy()}
                  onClick={() => void command([job()], 'dismiss')}
                >
                  <X />
                </button>
              }
            >
              <button disabled={busy()} onClick={() => void command([job()], 'cancel')}>
                取消
              </button>
            </Show>
          </div>
        </div>
      </article>
    );
  }

  return (
    <div class="tasks">
      <div class="task-tools">
        <div class="tag-bar" role="group" aria-label="筛选任务">
          <For each={['all', ...groups]}>
            {(state) => (
              <Show when={state === 'all' || matching(state).length || filter() === state}>
                <button
                  aria-pressed={filter() === state}
                  classList={{ active: filter() === state }}
                  onClick={() => {
                    setFilter(state);
                    setSelected(new Set<string>());
                    setCollapsed(false);
                  }}
                >
                  {statuses[state] || '全部'} <span>{matching(state).length}</span>
                </button>
              </Show>
            )}
          </For>
        </div>
        <Show when={done().length && (filter() === 'all' || filter() === 'done')}>
          <button disabled={busy()} onClick={() => void command(done(), 'dismiss', true)}>
            清除已完成
          </button>
        </Show>
      </div>
      <Show when={retryable().length > 1 || chosen().length}>
        <div class="retry-tools">
          <label>
            <input
              type="checkbox"
              disabled={busy()}
              checked={chosen().length === retryable().length}
              onChange={(e) =>
                setSelected(new Set(e.currentTarget.checked ? retryable().map((j) => j.id) : []))
              }
            />
            全选可重试任务
          </label>
          <button
            class="secondary"
            disabled={busy() || !chosen().length}
            onClick={() => void command(chosen(), 'retry', true)}
          >
            <RotateCcw />
            重试所选 ({chosen().length})
          </button>
        </div>
      </Show>
      <Show when={notice()}>
        <div role="status" class="notice">
          {notice()}
        </div>
      </Show>
      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <Show when={!matching(filter()).length}>
        <div class="empty">
          <ClipboardCheck />
          <strong>
            {filter() === 'all' ? '暂无后台任务' : '暂无' + statuses[filter()] + '任务'}
          </strong>
        </div>
      </Show>
      <For each={groups}>
        {(state) => {
          const ids = createMemo(() => matching(state).map((j) => j.id));
          return (
            <Show when={ids().length && (filter() === 'all' || filter() === state)}>
              <section class="task-group" aria-label={statuses[state]}>
                <Show
                  when={state === 'done'}
                  fallback={
                    <h3>
                      {statuses[state]} · {ids().length}
                    </h3>
                  }
                >
                  <button
                    class="done-toggle"
                    aria-expanded={!collapsed()}
                    onClick={() => setCollapsed((v) => !v)}
                  >
                    <ChevronDown />
                    已完成 · {ids().length}
                  </button>
                </Show>
                <Show when={state !== 'done' || !collapsed()}>
                  <div class="task-list">
                    <For each={ids()}>{row}</For>
                  </div>
                </Show>
              </section>
            </Show>
          );
        }}
      </For>
    </div>
  );
}
