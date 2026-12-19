import { createSignal, For, onMount, onCleanup, Show } from 'solid-js';
import { Cloud, RefreshCw } from 'lucide-solid';
import { json, type Provider } from './api';
type Listing = {
  id: string;
  name: string;
  description: string;
  version: string;
  installed: string;
  update: boolean;
};
export default function Catalog(props: {
  providers: Provider[];
  busy: boolean;
  toggle: () => void;
  configure: () => void;
}) {
  const [items, setItems] = createSignal<Listing[]>([]);
  const [checking, setChecking] = createSignal(false);
  const [status, setStatus] = createSignal('');
  const controller = new AbortController();
  onCleanup(() => controller.abort());
  async function load(refresh = false) {
    setChecking(true);
    setStatus('');
    try {
      const result = await json<Listing[]>(
        refresh ? 'check-updates' : 'catalog',
        {},
        controller.signal
      );
      setItems(result);
      if (refresh)
        setStatus(
          result.some((p) => p.update || !p.installed)
            ? '有新版本可用，请更新 Files。'
            : '已检查，插件均为最新版本。'
        );
    } catch (e) {
      if (!controller.signal.aborted) setStatus((e as Error).message);
    } finally {
      setChecking(false);
    }
  }
  onMount(() => void load());
  return (
    <>
      <div class="toolbar">
        <a
          href="https://github.com/CorrectRoadH/Files/tree/main/plugins"
          target="_blank"
          rel="noreferrer"
        >
          Files 官方目录 ↗
        </a>
        <button disabled={checking()} onClick={() => load(true)}>
          <RefreshCw />
          {checking() ? '检查中…' : '检查更新'}
        </button>
      </div>
      <p role="status">{status()}</p>
      <For each={items()}>
        {(item) => {
          const provider = () => props.providers.find((p) => p.id === item.id);
          return (
            <div class="panel">
              <h3>
                <Cloud />
                {item.name}
                <em>
                  {provider() ? (provider()?.enabled ? '已启用' : '已停用') : '需要新版 Files'}
                </em>
              </h3>
              <p>{item.description}</p>
              <span>
                v{item.installed || item.version} {item.update ? ' → v' + item.version : ''}
              </span>
              <Show when={provider()?.configurable}>
                <div class="actions">
                  <button disabled={props.busy} onClick={props.toggle}>
                    {provider()?.enabled ? '停用' : '启用'}
                  </button>
                  <Show when={provider()?.enabled}>
                    <button class="primary" onClick={props.configure}>
                      配置连接
                    </button>
                  </Show>
                </div>
              </Show>
            </div>
          );
        }}
      </For>
      <p>内置插件随 Files 更新。检查更新只获取版本和说明。</p>
    </>
  );
}
