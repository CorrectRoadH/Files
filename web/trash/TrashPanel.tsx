import { createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import {
  ArrowLeft,
  Eye,
  File,
  Folder,
  FolderOutput,
  Trash2,
  Undo2,
  X,
} from 'lucide-solid';
import { json } from '../api';
import './trash.css';

export type TrashRecord = {
  id: string;
  path: string[];
  deleted: string;
  directory?: boolean;
  size?: number;
};

type TrashEntry = {
  name: string;
  directory: boolean;
  size: number;
};

function formatSize(bytes = 0) {
  if (bytes < 1024) return bytes + ' B';
  if (bytes < 1048576) return (bytes / 1024).toFixed(1) + ' KB';
  if (bytes < 1073741824) return (bytes / 1048576).toFixed(1) + ' MB';
  return (bytes / 1073741824).toFixed(2) + ' GB';
}

export default function TrashPanel(props: { onChanged?: () => void; canDownload?: boolean }) {
  const canDownload = () => props.canDownload !== false;
  const [items, setItems] = createSignal<TrashRecord[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [confirmEmpty, setConfirmEmpty] = createSignal(false);
  const [confirmPurge, setConfirmPurge] = createSignal('');
  const [inspecting, setInspecting] = createSignal<{
    record: TrashRecord;
    relPath: string[];
    entries: TrashEntry[];
  }>();
  const [preview, setPreview] = createSignal<{ title: string; text: string }>();
  const [restoreTarget, setRestoreTarget] = createSignal<{
    record: TrashRecord;
    destination: string;
    newName: string;
  }>();

  let controller: AbortController | undefined;
  function onKeyDown(e: KeyboardEvent) {
    if (e.key !== 'Escape' || e.isComposing) return;
    if (preview()) {
      e.preventDefault();
      e.stopPropagation();
      setPreview(undefined);
    } else if (restoreTarget()) {
      e.preventDefault();
      e.stopPropagation();
      setRestoreTarget(undefined);
    } else if (inspecting()) {
      e.preventDefault();
      e.stopPropagation();
      setInspecting(undefined);
    }
  }
  onMount(() => window.addEventListener('keydown', onKeyDown));
  onCleanup(() => {
    window.removeEventListener('keydown', onKeyDown);
    controller?.abort();
  });

  async function run<T>(fn: (signal: AbortSignal) => Promise<T>, onDone?: (v: T) => void) {
    controller?.abort();
    const current = (controller = new AbortController());
    setBusy(true);
    setError('');
    setNotice('');
    try {
      const value = await fn(current.signal);
      if (!current.signal.aborted) onDone?.(value);
    } catch (e) {
      if (!current.signal.aborted) setError(e instanceof Error ? e.message : '操作失败');
    } finally {
      if (controller === current) setBusy(false);
    }
  }

  function load() {
    return run(
      (signal) => json<TrashRecord[]>('providers/local/trash-list', {}, signal),
      (rows) => setItems(rows),
    );
  }

  function restoreOriginal(id: string) {
    return run(async (signal) => {
      await json('providers/local/restore', { id }, signal);
      const rows = await json<TrashRecord[]>('providers/local/trash-list', {}, signal);
      setItems(rows);
      setNotice('已恢复到原位置。');
      props.onChanged?.();
    });
  }

  function restoreToChosen(event: SubmitEvent) {
    event.preventDefault();
    const target = restoreTarget();
    if (!target || busy()) return;
    const destParts = target.destination
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);
    return run(async (signal) => {
      await json(
        'providers/local/trash-restore-to',
        {
          id: target.record.id,
          destination: destParts,
          name: target.newName.trim(),
        },
        signal,
      );
      setRestoreTarget(undefined);
      const rows = await json<TrashRecord[]>('providers/local/trash-list', {}, signal);
      setItems(rows);
      setNotice('已恢复到指定目录。');
      props.onChanged?.();
    });
  }

  function purgeItem(id: string) {
    return run(async (signal) => {
      await json('providers/local/trash-purge', { id }, signal);
      setConfirmPurge('');
      if (inspecting()?.record.id === id) setInspecting(undefined);
      const rows = await json<TrashRecord[]>('providers/local/trash-list', {}, signal);
      setItems(rows);
      setNotice('已永久删除。');
      props.onChanged?.();
    });
  }

  function emptyAll() {
    return run(async (signal) => {
      const res = await json<{ deleted: number; skipped: number }>(
        'providers/local/trash-empty',
        {},
        signal,
      );
      setConfirmEmpty(false);
      setInspecting(undefined);
      if (res.skipped > 0) {
        const rows = await json<TrashRecord[]>('providers/local/trash-list', {}, signal);
        setItems(rows);
        setNotice(`已删除 ${res.deleted} 项，另有 ${res.skipped} 项未能删除。`);
      } else {
        setItems([]);
        setNotice(`已清空回收站（共删除 ${res.deleted} 项）。`);
      }
      props.onChanged?.();
    });
  }

  function browseFolder(record: TrashRecord, relPath: string[]) {
    return run(
      (signal) =>
        json<TrashEntry[]>(
          'providers/local/trash-entries',
          { id: record.id, path: relPath },
          signal,
        ),
      (entries) => setInspecting({ record, relPath, entries }),
    );
  }

  function previewText(record: TrashRecord, relPath: string[], title: string) {
    return run(
      (signal) =>
        json<{ text: string }>(
          'providers/local/trash-text',
          { id: record.id, path: relPath },
          signal,
        ),
      (data) => setPreview({ title, text: data.text }),
    );
  }

  onMount(() => void load());

  return (
    <div class="tr-panel">
      <div class="tr-toolbar">
        <span>共 {items().length} 项</span>
        <div class="tr-actions">
          <button class="secondary" disabled={busy()} onClick={() => void load()}>
            刷新
          </button>
          <Show when={items().length > 0}>
            <Show
              when={confirmEmpty()}
              fallback={
                <button
                  class="subtle-danger"
                  disabled={busy()}
                  onClick={() => setConfirmEmpty(true)}
                >
                  <Trash2 size={15} />
                  清空回收站
                </button>
              }
            >
              <button class="danger" disabled={busy()} onClick={() => void emptyAll()}>
                确认彻底清空
              </button>
              <button class="secondary" disabled={busy()} onClick={() => setConfirmEmpty(false)}>
                取消
              </button>
            </Show>
          </Show>
        </div>
      </div>

      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <Show when={notice()}>
        <p role="status" class="tr-notice">
          {notice()}
        </p>
      </Show>

      <For
        each={items()}
        fallback={
          <div class="empty">
            <Trash2 />
            <strong>{busy() ? '正在读取…' : '回收站为空'}</strong>
            <Show when={!busy()}>
              <p>删除的文件会先移到这里，可随时恢复或彻底清除。</p>
            </Show>
          </div>
        }
      >
        {(item) => (
          <div class="tr-row">
            <div class="tr-meta">
              <strong>
                {item.directory ? <Folder size={16} /> : <File size={16} />}
                {item.path.join(' / ')}
              </strong>
              <small>
                {new Date(item.deleted).toLocaleString('zh-CN')}
                {!item.directory && item.size !== undefined ? ' · ' + formatSize(item.size) : ''}
              </small>
            </div>
            <div class="tr-actions">
              <Show when={canDownload()}>
                <Show
                  when={item.directory}
                  fallback={
                    <button
                      disabled={busy()}
                      title="预览文本"
                      onClick={() =>
                        void previewText(item, [], item.path[item.path.length - 1] || '文件')
                      }
                    >
                      <Eye size={15} />
                      预览
                    </button>
                  }
                >
                  <button disabled={busy()} onClick={() => void browseFolder(item, [])}>
                    <Folder size={15} />
                    查看内容
                  </button>
                </Show>
              </Show>
              <button disabled={busy()} onClick={() => void restoreOriginal(item.id)}>
                <Undo2 size={15} />
                恢复
              </button>
              <Show when={canDownload()}>
                <button
                  disabled={busy()}
                  onClick={() => {
                    setError('');
                    setRestoreTarget({
                      record: item,
                      destination: item.path.slice(0, -1).join('/'),
                      newName: item.path[item.path.length - 1] || '',
                    });
                  }}
                >
                  <FolderOutput size={15} />
                  恢复到…
                </button>
              </Show>
              <Show
                when={confirmPurge() === item.id}
                fallback={
                  <button
                    class="subtle-danger"
                    disabled={busy()}
                    onClick={() => setConfirmPurge(item.id)}
                  >
                    <Trash2 size={15} />
                    永久删除
                  </button>
                }
              >
                <button class="danger" disabled={busy()} onClick={() => void purgeItem(item.id)}>
                  确认永久删除
                </button>
                <button disabled={busy()} onClick={() => setConfirmPurge('')}>
                  取消
                </button>
              </Show>
            </div>
          </div>
        )}
      </For>

      <Show when={inspecting()}>
        {(state) => (
          <div
            class="overlay"
            onClick={(e) => {
              if (e.target === e.currentTarget) setInspecting(undefined);
            }}
          >
            <section class="panel tr-dialog" role="dialog" aria-modal="true" aria-label="浏览回收站文件夹">
              <h3>
                {state().record.path.join(' / ')}
                {state().relPath.length ? ' / ' + state().relPath.join(' / ') : ''}
                <button aria-label="关闭" onClick={() => setInspecting(undefined)}>
                  <X size={18} />
                </button>
              </h3>
              <Show when={error()}>
                <p role="alert">{error()}</p>
              </Show>
              <Show when={state().relPath.length > 0}>
                <button
                  disabled={busy()}
                  onClick={() =>
                    void browseFolder(state().record, state().relPath.slice(0, -1))
                  }
                >
                  <ArrowLeft size={15} />
                  上一级
                </button>
              </Show>
              <div class="tr-list">
                <For each={state().entries} fallback={<p>目录为空</p>}>
                  {(entry) => (
                    <button
                      class="tr-entry"
                      disabled={busy()}
                      onClick={() => {
                        const next = [...state().relPath, entry.name];
                        if (entry.directory) void browseFolder(state().record, next);
                        else void previewText(state().record, next, entry.name);
                      }}
                    >
                      {entry.directory ? <Folder size={15} /> : <File size={15} />}
                      <span>{entry.name}</span>
                      <small>{entry.directory ? '文件夹' : formatSize(entry.size)}</small>
                    </button>
                  )}
                </For>
              </div>
            </section>
          </div>
        )}
      </Show>

      <Show when={restoreTarget()}>
        {(target) => (
          <div
            class="overlay"
            onClick={(e) => {
              if (e.target === e.currentTarget) setRestoreTarget(undefined);
            }}
          >
            <section class="panel tr-dialog" role="dialog" aria-modal="true" aria-label="恢复到指定目录">
              <h3>
                恢复到指定目录
                <button aria-label="关闭" onClick={() => setRestoreTarget(undefined)}>
                  <X size={18} />
                </button>
              </h3>
              <Show when={error()}>
                <p role="alert">{error()}</p>
              </Show>
              <form class="tr-form" onSubmit={(e) => void restoreToChosen(e)}>
                <label>
                  目标目录（留空恢复到根目录）
                  <input
                    value={target().destination}
                    placeholder="例如 文档/已恢复"
                    onInput={(e) =>
                      setRestoreTarget({ ...target(), destination: e.currentTarget.value })
                    }
                  />
                </label>
                <label>
                  恢复后名称
                  <input
                    required
                    value={target().newName}
                    onInput={(e) =>
                      setRestoreTarget({ ...target(), newName: e.currentTarget.value })
                    }
                  />
                </label>
                <button class="primary" disabled={busy() || !target().newName.trim()}>
                  确认恢复
                </button>
              </form>
            </section>
          </div>
        )}
      </Show>

      <Show when={preview()}>
        {(doc) => (
          <div
            class="overlay"
            onClick={(e) => {
              if (e.target === e.currentTarget) setPreview(undefined);
            }}
          >
            <section class="panel tr-dialog" role="dialog" aria-modal="true" aria-label="回收站文本预览">
              <h3>
                {doc().title}
                <button aria-label="关闭" onClick={() => setPreview(undefined)}>
                  <X size={18} />
                </button>
              </h3>
              <Show when={error()}>
                <p role="alert">{error()}</p>
              </Show>
              <pre class="tr-pre">{doc().text}</pre>
            </section>
          </div>
        )}
      </Show>
    </div>
  );
}
