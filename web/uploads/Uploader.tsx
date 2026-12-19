import { createEffect, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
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

export default function Uploader(props: {
  dir: string[];
  disabled?: boolean;
  initial?: Upload[];
  onComplete: () => void;
  onBusyChange?: (busy: boolean) => void;
}) {
  let filePicker!: HTMLInputElement;
  let folderPicker!: HTMLInputElement;
  const [tasks, setTasks] = createSignal<UploadTask[]>([]);
  const controllers = new Map<string, AbortController>();

  let disposed = false;
  let sequence = 0;
  let refreshTimer: number | undefined;
  createEffect(() => {
    props.onBusyChange?.(
      tasks().some((t) => t.status === 'uploading' || t.status === 'queued' || t.status === 'paused'),
    );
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
    for (const task of tasks())
      if (task.sessionId && task.status !== 'done')
        void json('uploads/cancel', { id: task.sessionId }).catch(() => {});
    for (const c of controllers.values()) c.abort();
    controllers.clear();
  });

  function updateTask(key: string, patch: Partial<UploadTask>) {
    setTasks((prev) => prev.map((t) => (t.key === key ? { ...t, ...patch } : t)));
  }

  function enqueue(files: Upload[]) {
    const incoming: UploadTask[] = files.map((f) => ({
      ...f,
      key: String(++sequence),
      offset: 0,
      status: 'queued',
    }));
    setTasks((prev) => [...prev, ...incoming]);
    pump();
  }
  function pick(list: FileList | null) {
    if (list) enqueue(Array.from(list, (file) => ({ file, relPath: parseRelPath(file) })));
  }
  function pump() {
    if (disposed) return;
    for (const task of tasks()) {
      if (controllers.size >= 3) return;
      if (task.status === 'queued' && !controllers.has(task.key)) void uploadTask(task.key);
    }
  }
  function resumeTask(key: string) {
    updateTask(key, { status: 'queued', error: undefined });
    pump();
  }
  async function uploadTask(key: string) {
    const current = tasks().find((t) => t.key === key);
    if (!current || current.status === 'uploading' || current.status === 'done') return;

    const controller = new AbortController();
    controllers.set(key, controller);
    updateTask(key, { status: 'uploading', error: undefined });

    try {
      let sessionId = current.sessionId;
      let offset = current.offset;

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
            relPath: current.relPath,
            size: current.file.size,
          },
          controller.signal,
        );
        sessionId = created.id;
        offset = created.offset;
        updateTask(key, { sessionId, offset });
      }

      while (offset < current.file.size) {
        if (controller.signal.aborted) return;
        const end = Math.min(offset + CHUNK_BYTES, current.file.size);
        const chunk = current.file.slice(offset, end);
        const params = new URLSearchParams({ id: sessionId, offset: String(offset) });
        const resp = await request('uploads/chunk?' + params, chunk, controller.signal);
        const next = (await resp.json()) as SessionState;
        offset = next.offset;
        updateTask(key, { offset });
      }

      await json('uploads/complete', { id: sessionId }, controller.signal);
      updateTask(key, { offset: current.file.size, status: 'done' });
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
    controllers.get(key)?.abort();
    updateTask(key, { status: 'paused' });
  }

  async function cancelTask(task: UploadTask) {
    controllers.get(task.key)?.abort();
    if (task.sessionId && task.status !== 'done') {
      await json('uploads/cancel', { id: task.sessionId }).catch(() => {});
    }
    setTasks((prev) => prev.filter((t) => t.key !== task.key));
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

      <Show when={tasks().length > 0}>
        <small>
          {tasks().filter((t) => t.status === 'done').length} / {tasks().length}{' '}
          已完成。关闭窗口会取消尚未完成的上传。
        </small>
        <div class="up-queue" aria-live="polite">
          <For each={tasks()}>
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
                      <button aria-label="移除" onClick={() => void cancelTask(task)}>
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
