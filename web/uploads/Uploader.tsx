import { createSignal, For, onCleanup, Show } from 'solid-js';
import { FolderUp, Pause, Play, Upload, X } from 'lucide-solid';
import { json, request } from '../api';
import './uploads.css';

const CHUNK_BYTES = 4 * 1024 * 1024; // 4 MiB per resumable chunk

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
  onComplete: () => void;
}) {
  let filePicker!: HTMLInputElement;
  let folderPicker!: HTMLInputElement;
  const [tasks, setTasks] = createSignal<UploadTask[]>([]);
  const controllers = new Map<string, AbortController>();

  onCleanup(() => {
    for (const c of controllers.values()) c.abort();
    controllers.clear();
  });

  function updateTask(key: string, patch: Partial<UploadTask>) {
    setTasks((prev) => prev.map((t) => (t.key === key ? { ...t, ...patch } : t)));
  }

  function enqueue(fileList: FileList | null) {
    if (!fileList || !fileList.length) return;
    const incoming: UploadTask[] = Array.from(fileList).map((file, idx) => ({
      key: `${Date.now()}-${idx}-${file.name}`,
      file,
      relPath: parseRelPath(file),
      offset: 0,
      status: 'queued',
    }));
    setTasks((prev) => [...incoming, ...prev]);
    for (const task of incoming) {
      void uploadTask(task.key);
    }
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
      } else {
        const status = await json<SessionState>(
          'uploads/status',
          { id: sessionId },
          controller.signal,
        );
        offset = status.offset;
        updateTask(key, { offset });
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
      props.onComplete();
    } catch (e) {
      if (controller.signal.aborted) return;
      updateTask(key, {
        status: 'error',
        error: e instanceof Error ? e.message : '上传失败，可点击重试续传',
      });
    } finally {
      controllers.delete(key);
    }
  }

  function pauseTask(key: string) {
    controllers.get(key)?.abort();
    controllers.delete(key);
    updateTask(key, { status: 'paused' });
  }

  async function cancelTask(task: UploadTask) {
    controllers.get(task.key)?.abort();
    controllers.delete(task.key);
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
            enqueue(filePicker.files);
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
            enqueue(folderPicker.files);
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
                              : `${pct()}%`}
                      </small>
                      <Show when={task.status === 'uploading'}>
                        <button aria-label="暂停" onClick={() => pauseTask(task.key)}>
                          <Pause size={14} />
                        </button>
                      </Show>
                      <Show when={task.status === 'paused' || task.status === 'error'}>
                        <button aria-label="继续上传" onClick={() => void uploadTask(task.key)}>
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
