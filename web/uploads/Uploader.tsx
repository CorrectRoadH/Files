import { batch, createEffect, For, onCleanup, onMount, Show } from 'solid-js';
import { createStore, produce } from 'solid-js/store';
import { FolderUp, Pause, Play, Upload, X } from 'lucide-solid';
import { json, request } from '../api';
import './uploads.css';

const CHUNK_BYTES = 4 * 1024 * 1024; // 4 MiB per resumable chunk

export type Upload = { file: File; relPath: string[] };

// Read dataTransfer synchronously before the browser clears it after drop.
export async function droppedFiles(data: DataTransfer, signal: AbortSignal): Promise<Upload[]> {
  const entries = Array.from(data.items)
    .filter((i) => i.kind === 'file')
    .map((i) => i.webkitGetAsEntry?.());
  if (!entries.some(Boolean))
    return Array.from(data.files, (file) => ({ file, relPath: parseRelPath(file) }));
  if (entries.some((e) => !e)) throw Error('浏览器无法读取部分项目，请使用上传按钮选择文件夹');
  const result: Upload[] = [];
  async function walk(entry: FileSystemEntry, parents: string[]) {
    signal.throwIfAborted();
    const relPath = [...parents, entry.name];
    if (relPath.length > 64 || result.length >= 10000)
      throw Error('单次拖入最多 10000 个文件，目录深度最多 64 层');
    if (entry.isFile) {
      const file = await new Promise<File>((resolve, reject) =>
        (entry as FileSystemFileEntry).file(resolve, reject),
      );
      result.push({ file, relPath });
    } else if (entry.isDirectory) {
      const reader = (entry as FileSystemDirectoryEntry).createReader();
      for (;;) {
        const batch = await new Promise<FileSystemEntry[]>((resolve, reject) =>
          reader.readEntries(resolve, reject),
        );
        if (!batch.length) break;
        for (const child of batch) await walk(child, relPath);
      }
    }
  }
  for (const entry of entries) if (entry) await walk(entry, []);
  return result;
}

type UploadTask = {
  key: string;
  file: File;
  relPath: string[];
  sessionId?: string;
  offset: number;
  status: 'queued' | 'uploading' | 'paused' | 'done' | 'error';
  error?: string;
};

type SessionState = {
  id: string;
  offset: number;
  size: number;
};

function parseRelPath(file: File): string[] {
  const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath;
  if (rel) {
    const parts = rel.split('/').filter(Boolean);
    if (parts.length > 0) return parts;
  }
  return [file.name];
}

const isBusyStatus = (status: UploadTask['status']) =>
  status === 'uploading' || status === 'queued' || status === 'paused';

export default function Uploader(props: {
  dir: string[];
  disabled?: boolean;
  initial?: Upload[];
  onComplete: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  let filePicker!: HTMLInputElement;
  let folderPicker!: HTMLInputElement;
  const [state, setState] = createStore<{
    tasks: UploadTask[];
    doneCount: number;
    activeCount: number;
  }>({
    tasks: [],
    doneCount: 0,
    activeCount: 0,
  });
  const indexByKey = new Map<string, number>();
  const queuedKeys: string[] = [];
  let queuedHead = 0;
  const controllers = new Map<string, AbortController>();

  let disposed = false;
  let sequence = 0;
  let refreshTimer: number | undefined;
  createEffect(() => {
    props.onBusyChange?.(state.activeCount > 0);
  });
  onMount(() => {
    if (props.initial?.length) enqueue(props.initial);
  });
  onCleanup(() => {
    disposed = true;
    props.onBusyChange?.(false);
    if (refreshTimer !== undefined) {
      clearTimeout(refreshTimer);
      props.onComplete();
    }
    for (const task of state.tasks)
      if (task.sessionId && task.status !== 'done')
        void json('uploads/cancel', { id: task.sessionId }).catch(() => {});
    for (const c of controllers.values()) c.abort();
    controllers.clear();
  });

  function updateTask(key: string, patch: Partial<UploadTask>) {
    const idx = indexByKey.get(key);
    if (idx === undefined) return;
    const prevStatus = state.tasks[idx].status;
    const nextStatus = patch.status;
    if (nextStatus !== undefined && nextStatus !== prevStatus) {
      const doneDelta = (nextStatus === 'done' ? 1 : 0) - (prevStatus === 'done' ? 1 : 0);
      const activeDelta =
        (isBusyStatus(nextStatus) ? 1 : 0) - (isBusyStatus(prevStatus) ? 1 : 0);
      batch(() => {
        setState('tasks', idx, patch);
        if (doneDelta !== 0) setState('doneCount', (n) => n + doneDelta);
        if (activeDelta !== 0) setState('activeCount', (n) => n + activeDelta);
      });
    } else {
      setState('tasks', idx, patch);
    }
  }

  function enqueue(files: Upload[]) {
    if (!files.length) return;
    const base = state.tasks.length;
    const incoming: UploadTask[] = files.map((f, i) => {
      const key = String(++sequence);
      indexByKey.set(key, base + i);
      queuedKeys.push(key);
      return {
        ...f,
        key,
        offset: 0,
        status: 'queued',
      };
    });
    setState(
      produce((draft) => {
        for (let i = 0; i < incoming.length; i++) draft.tasks.push(incoming[i]);
        draft.activeCount += incoming.length;
      }),
    );
    pump();
  }
  function pick(list: FileList | null) {
    if (list) enqueue(Array.from(list, (file) => ({ file, relPath: parseRelPath(file) })));
  }
  function pump() {
    if (disposed) return;
    while (controllers.size < 3 && queuedHead < queuedKeys.length) {
      const key = queuedKeys[queuedHead++];
      if (controllers.has(key)) continue;
      const idx = indexByKey.get(key);
      if (idx === undefined) continue;
      if (state.tasks[idx].status !== 'queued') continue;
      void uploadTask(key);
    }
    if (queuedHead > 0 && (queuedHead === queuedKeys.length || queuedHead > 1024)) {
      queuedKeys.splice(0, queuedHead);
      queuedHead = 0;
    }
  }
  function resumeTask(key: string) {
    const idx = indexByKey.get(key);
    if (idx === undefined) return;
    updateTask(key, { status: 'queued', error: undefined });
    queuedKeys.push(key);
    pump();
  }
  async function uploadTask(key: string) {
    const idx = indexByKey.get(key);
    if (idx === undefined) return;
    const current = state.tasks[idx];
    if (!current || current.status === 'uploading' || current.status === 'done') return;

    const file = current.file;
    const relPath = [...current.relPath];
    let sessionId = current.sessionId;
    let offset = current.offset;

    const controller = new AbortController();
    controllers.set(key, controller);
    updateTask(key, { status: 'uploading', error: undefined });

    try {
      if (sessionId) {
        try {
          const status = await json<SessionState>(
            'uploads/status',
            { id: sessionId },
            controller.signal,
          );
          offset = status.offset;
          updateTask(key, { offset });
        } catch (err) {
          if (controller.signal.aborted) return;
          // If the server restarted or the session expired, start a fresh upload session.
          if (err instanceof Error && (err.message.includes('不存在') || err.message.includes('过期'))) {
            sessionId = undefined;
            offset = 0;
            updateTask(key, { sessionId: undefined, offset: 0 });
          } else {
            throw err;
          }
        }
      }
      if (!sessionId) {
        const created = await json<SessionState>(
          'uploads/create',
          {
            dir: props.dir,
            relPath,
            size: file.size,
          },
          controller.signal,
        );
        sessionId = created.id;
        offset = created.offset;
        updateTask(key, { sessionId, offset });
      }

      while (offset < file.size) {
        if (controller.signal.aborted) return;
        const end = Math.min(offset + CHUNK_BYTES, file.size);
        const chunk = file.slice(offset, end);
        const params = new URLSearchParams({ id: sessionId, offset: String(offset) });
        const resp = await request('uploads/chunk?' + params, chunk, controller.signal);
        const next = (await resp.json()) as SessionState;
        offset = next.offset;
        updateTask(key, { offset });
      }

      await json('uploads/complete', { id: sessionId }, controller.signal);
      updateTask(key, { offset: file.size, status: 'done' });
      clearTimeout(refreshTimer);
      refreshTimer = window.setTimeout(() => {
        refreshTimer = undefined;
        props.onComplete();
      }, 250);
    } catch (e) {
      if (controller.signal.aborted) return;
      updateTask(key, {
        status: 'error',
        error: e instanceof Error ? e.message : '上传失败，可点击重试续传',
      });
    } finally {
      if (controllers.get(key) === controller) controllers.delete(key);
      if (!disposed) pump();
    }
  }

  function pauseTask(key: string) {
    const controller = controllers.get(key);
    controllers.delete(key);
    controller?.abort();
    updateTask(key, { status: 'paused' });
    if (!disposed) pump();
  }

  async function cancelTask(key: string) {
    const initialIdx = indexByKey.get(key);
    if (initialIdx === undefined) return;
    const { sessionId, status } = state.tasks[initialIdx];
    const controller = controllers.get(key);
    controllers.delete(key);
    controller?.abort();
    if (sessionId && status !== 'done') {
      await json('uploads/cancel', { id: sessionId }).catch(() => {});
    }
    const idx = indexByKey.get(key);
    if (idx === undefined) return;
    const finalStatus = state.tasks[idx].status;
    const doneDelta = finalStatus === 'done' ? -1 : 0;
    const activeDelta = isBusyStatus(finalStatus) ? -1 : 0;
    setState(
      produce((draft) => {
        draft.tasks.splice(idx, 1);
        draft.doneCount += doneDelta;
        draft.activeCount += activeDelta;
      }),
    );
    indexByKey.delete(key);
    for (let i = idx; i < state.tasks.length; i++) {
      indexByKey.set(state.tasks[i].key, i);
    }
    if (!disposed) pump();
  }

  return (
    <div class="up-wrap">
      <div class="up-buttons">
        <input
          hidden
          multiple
          type="file"
          ref={filePicker}
          onChange={() => {
            pick(filePicker.files);
            filePicker.value = '';
          }}
        />
        <input
          hidden
          multiple
          type="file"
          ref={(el) => {
            folderPicker = el;
            el.setAttribute('webkitdirectory', '');
            el.setAttribute('directory', '');
          }}
          onChange={() => {
            pick(folderPicker.files);
            folderPicker.value = '';
          }}
        />
        <button class="primary" disabled={props.disabled} onClick={() => filePicker.click()}>
          <Upload size={16} />
          上传文件
        </button>
        <button disabled={props.disabled} onClick={() => folderPicker.click()}>
          <FolderUp size={16} />
          上传文件夹
        </button>
      </div>

      <Show when={state.tasks.length > 0}>
        <small>
          {state.doneCount} / {state.tasks.length}{' '}
          已完成。关闭窗口会取消尚未完成的上传。
        </small>
        <div class="up-queue" aria-live="polite">
          <For each={state.tasks}>
            {(task) => {
              const pct = () =>
                task.file.size === 0
                  ? task.status === 'done'
                    ? 100
                    : 0
                  : Math.min(100, Math.round((task.offset / task.file.size) * 100));
              return (
                <div class="up-item">
                  <div class="up-head">
                    <span title={task.relPath.join('/')}>{task.relPath.join(' / ')}</span>
                    <div class="up-controls">
                      <small>
                        {task.status === 'done'
                          ? '已完成'
                          : task.status === 'paused'
                            ? `已暂停 (${pct()}%)`
                            : task.status === 'error'
                              ? '出错'
                              : task.status === 'queued'
                                ? '等待中'
                                : `${pct()}%`}
                      </small>
                      <Show when={task.status === 'uploading'}>
                        <button aria-label="暂停" onClick={() => pauseTask(task.key)}>
                          <Pause size={14} />
                        </button>
                      </Show>
                      <Show when={task.status === 'paused' || task.status === 'error'}>
                        <button aria-label="继续上传" onClick={() => resumeTask(task.key)}>
                          <Play size={14} />
                        </button>
                      </Show>
                      <button aria-label="移除" onClick={() => void cancelTask(task.key)}>
                        <X size={14} />
                      </button>
                    </div>
                  </div>
                  <progress max="100" value={pct()} />
                  <Show when={task.error}>
                    <small role="alert">{task.error}</small>
                  </Show>
                </div>
              );
            }}
          </For>
        </div>
      </Show>
    </div>
  );
}
