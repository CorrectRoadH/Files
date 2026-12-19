import { createSignal, Show, For, onMount, onCleanup } from 'solid-js';
import {
  FolderPlus,
  Upload,
  Trash2,
  Undo2,
  MoreHorizontal,
  X,
  Move,
  Copy,
  Pencil,
} from 'lucide-solid';
import { json, request, type Entry } from './api';
type Props = {
  path: string[];
  busy: boolean;
  reload: () => Promise<void>;
  run: (fn: (signal: AbortSignal) => Promise<void>) => Promise<void>;
};
export function LocalActions(props: Props) {
  let picker!: HTMLInputElement;
  const [creating, setCreating] = createSignal(false);
  const [name, setName] = createSignal('');
  async function upload() {
    const files = Array.from(picker.files || []);
    picker.value = '';
    if (!files.length) return;
    await props.run(async (signal) => {
      const params = new URLSearchParams();
      props.path.forEach((part) => params.append('dir', part));
      let uploaded = 0;
      try {
        for (const file of files) {
          params.set('name', file.name);
          await request('providers/local/upload?' + params, file, signal);
          uploaded++;
        }
        if (!signal.aborted) await props.reload();
      } catch (e) {
        if (!signal.aborted) throw Error('已上传 ' + uploaded + ' 个文件。' + (e as Error).message);
      }
    });
  }
  return (
    <div class="actions">
      <input hidden multiple type="file" ref={picker} onChange={upload} />
      <button
        disabled={props.busy}
        onClick={() => {
          setCreating(!creating());
          setName('');
        }}
      >
        <FolderPlus />
        新建文件夹
      </button>
      <button class="primary" disabled={props.busy} onClick={() => picker.click()}>
        <Upload />
        上传
      </button>
      <Show when={creating()}>
        <form
          class="actions"
          onSubmit={(e) => {
            e.preventDefault();
            void props.run(async (signal) => {
              await json('providers/local/mkdir', { path: [...props.path, name()] }, signal);
              if (!signal.aborted) {
                setCreating(false);
                await props.reload();
              }
            });
          }}
        >
          <input
            placeholder="文件夹名称"
            value={name()}
            required
            onInput={(e) => setName(e.currentTarget.value)}
          />
          <button disabled={props.busy}>创建</button>
        </form>
      </Show>
    </div>
  );
}
export function ItemActions(
  props: Props & { entry: Entry; choose: (mode: 'move' | 'copy') => void }
) {
  const [open, setOpen] = createSignal(false);
  const [next, setNext] = createSignal('');
  const [mode, setMode] = createSignal<'menu' | 'rename' | 'trash'>('menu');
  function apply() {
    return props.run(async (signal) => {
      const path = [...props.path, props.entry.name];
      if (mode() === 'trash') await json('providers/local/trash', { path }, signal);
      else
        await json('providers/local/move', { path, destination: [...props.path, next()] }, signal);
      if (!signal.aborted) {
        setOpen(false);
        await props.reload();
      }
    });
  }
  return (
    <>
      <button
        disabled={props.busy}
        aria-label={'操作 ' + props.entry.name}
        onClick={() => {
          setOpen(true);
          setNext(props.entry.name);
          setMode('menu');
        }}
      >
        <MoreHorizontal />
      </button>
      <Show when={open()}>
        <div
          class="overlay"
          onClick={(e) => {
            if (e.target === e.currentTarget) setOpen(false);
          }}
        >
          <section
            class="menu"
            role="dialog"
            onKeyDown={(e) => {
              if (e.key === 'Escape') setOpen(false);
            }}
          >
            <h3>
              {props.entry.name}
              <button aria-label="关闭" onClick={() => setOpen(false)}>
                <X />
              </button>
            </h3>
            <Show when={mode() === 'menu'}>
              <button onClick={() => setMode('rename')}>
                <Pencil />
                重命名
              </button>
              <button
                onClick={() => {
                  setOpen(false);
                  props.choose('move');
                }}
              >
                <Move />
                移动到
              </button>
              <Show when={!props.entry.directory && props.entry.size <= 32 * 1024 * 1024}>
                <button
                  onClick={() => {
                    setOpen(false);
                    props.choose('copy');
                  }}
                >
                  <Copy />
                  复制到
                </button>
              </Show>
              <button onClick={() => setMode('trash')}>
                <Trash2 />
                移到回收站
              </button>
            </Show>
            <Show when={mode() === 'rename'}>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void apply();
                }}
              >
                <input
                  aria-label="新名称"
                  required
                  value={next()}
                  onInput={(e) => setNext(e.currentTarget.value)}
                />
                <button class="primary" disabled={props.busy || next() === props.entry.name}>
                  确认重命名
                </button>
              </form>
            </Show>
            <Show when={mode() === 'trash'}>
              <p>可以从回收站恢复到原位置。</p>
              <button class="primary" disabled={props.busy} onClick={apply}>
                确认移入回收站
              </button>
            </Show>
          </section>
        </div>
      </Show>
    </>
  );
}
type Record = { id: string; path: string[]; deleted: string };
export function Trash() {
  const [items, setItems] = createSignal<Record[]>([]);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const controller = new AbortController();
  async function load(id?: string) {
    setBusy(true);
    setError('');
    try {
      if (id) await json('providers/local/restore', { id }, controller.signal);
      setItems(await json<Record[]>('providers/local/trash-list', {}, controller.signal));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  onMount(() => void load());
  onCleanup(() => controller.abort());
  return (
    <>
      <Show when={error()}>
        <p role="alert">{error()}</p>
      </Show>
      <For each={items()} fallback={<p>{busy() ? '正在读取…' : '回收站为空'}</p>}>
        {(item) => (
          <div class="trash">
            <div>
              <strong>{item.path.join(' / ')}</strong>
              <br />
              <small>{new Date(item.deleted).toLocaleString()}</small>
            </div>
            <button disabled={busy()} onClick={() => load(item.id)}>
              <Undo2 />
              恢复
            </button>
          </div>
        )}
      </For>
    </>
  );
}
