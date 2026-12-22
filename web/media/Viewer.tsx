import {
  For,
  Show,
  Match,
  Switch,
  createMemo,
  createSignal,
  onMount,
  onCleanup,
  type JSX,
} from 'solid-js';
import {
  ChevronLeft,
  ChevronRight,
  FileText,
  Film,
  Image as Picture,
  Music2,
  X,
} from 'lucide-solid';
import type { Entry } from '../api';
import {
  createAppHotkey,
  createHotkeyScope,
  formatKey,
  getEffectiveAppBinding,
} from '../hotkeys';
import Photo from './Photo';
import Player, { type Info } from './Player';
import './viewer.css';

function kind(name: string) {
  if (/\.(png|jpe?g|bmp|gif|webp|avif)$/i.test(name)) return 'image';
  if (/\.pdf$/i.test(name)) return 'pdf';
  if (/\.(aac|flac|m4a|mp3|oga|ogg|opus|wav|wma|mka)$/i.test(name)) return 'audio';
  if (/\.(avi|flv|m2ts|m4v|mkv|mov|mp4|mpeg|mpg|ogv|ts|webm|wmv|3gp)$/i.test(name)) return 'video';
}
export function supportsMedia(name: string): boolean {
  return !!kind(name);
}
type Props = {
  entry: Entry;
  directory: string[];
  entries: Entry[];
  onOpen: (entry: Entry) => void;
  onClose: () => void;
  actions?: JSX.Element;
  mediaQuery?: { provider: string; location: string };
};
function source(
  route: string,
  directory: string[],
  name: string,
  track?: number,
  mediaQuery?: { provider: string; location: string },
  version?: string,
) {
  const query = new URLSearchParams({ path: JSON.stringify([...directory, name]) });
  if (track !== undefined) query.set('track', String(track));
  if (mediaQuery?.provider) query.set('provider', mediaQuery.provider);
  if (mediaQuery?.location) query.set('location', mediaQuery.location);
  if (version) query.set('v', version);
  return '/api/media/' + route + '?' + query;
}
function size(bytes: number) {
  const i = Math.max(0, Math.min(4, Math.floor(Math.log(bytes || 1) / Math.log(1024))));
  return (bytes / 1024 ** i).toFixed(i ? 1 : 0) + ' ' + ['B', 'KB', 'MB', 'GB', 'TB'][i];
}
function formatDuration(totalSeconds: number) {
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor((totalSeconds % 3600) / 60);
  const seconds = totalSeconds % 60;
  if (hours > 0) {
    return hours + ':' + String(minutes).padStart(2, '0') + ':' + String(seconds).padStart(2, '0');
  }
  return minutes + ':' + String(seconds).padStart(2, '0');
}
function describe(info: Info) {
  const video = info.streams.find((s) => s.width && !s.disposition.attached_pic);
  const codecs = info.streams
    .filter((s) => ['audio', 'video'].includes(s.codec_type) && !s.disposition.attached_pic)
    .map((s) => s.codec_name);
  const seconds = Math.floor(info.duration);
  return [
    video && video.width + ' × ' + video.height,
    ...new Set(codecs),
    seconds > 0 && formatDuration(seconds),
  ]
    .filter(Boolean)
    .join(' · ');
}
function Preview(props: Props & { src: string; move: (delta: number) => void }) {
  const type = kind(props.entry.name);
  const [info, setInfo] = createSignal<Info>();
  const [dimensions, setDimensions] = createSignal<{ width: number; height: number }>();
  const [notice, setNotice] = createSignal('');
  onMount(() => {
    if (!type || type === 'pdf' || type === 'image' || props.mediaQuery?.provider) return;
    const controller = new AbortController();
    onCleanup(() => controller.abort());
    fetch(source('info', props.directory, props.entry.name, undefined, props.mediaQuery), {
      credentials: 'same-origin',
      redirect: 'error',
      signal: controller.signal,
    })
      .then((response) => {
        if (response.status === 401) window.dispatchEvent(new Event('expired'));
        if (!response.ok) throw Error();
        return response.json();
      })
      .then(setInfo)
      .catch(() => {
        if (!controller.signal.aborted) setNotice('无法获取媒体信息');
      });
  });
  return (
    <>
      <div class="mv-stage">
        <Switch fallback={<p>不支持此格式</p>}>
          <Match when={type === 'image'}>
            <Photo
              name={props.entry.name}
              src={props.src}
              move={props.move}
              onDimensions={(width, height) => setDimensions({ width, height })}
            />
          </Match>
          <Match when={type === 'pdf'}>
            <iframe
              title={props.entry.name}
              referrerpolicy="no-referrer"
              src={props.src}
            />
          </Match>
          <Match when={type === 'audio' || type === 'video'}>
            <Player
              audio={type === 'audio'}
              name={props.entry.name}
              entries={props.entries}
              info={info()}
              src={props.src}
              transcodeSrc={
                type === 'video' && !props.mediaQuery?.provider
                  ? source('transcode', props.directory, props.entry.name)
                  : undefined
              }
              subtitle={(track, file) =>
                source(
                  'subtitle',
                  props.directory,
                  file ?? props.entry.name,
                  track,
                  props.mediaQuery,
                )
              }
            />
          </Match>
        </Switch>
      </div>
      <div class="mv-details" aria-live="polite">
        {size(props.entry.size)}
        <Show when={dimensions()}>{(d) => ` · ${d().width} × ${d().height}`}</Show>
        <Show when={info()}>{(data) => ' · ' + describe(data())}</Show>
        {notice() && ' · ' + notice()}
        {type === 'pdf' && ' · 如浏览器无法显示安全预览，请下载后阅读'}
      </div>
    </>
  );
}
function Thumbnail(props: {
  item: Entry;
  directory: string[];
  mediaQuery?: { provider: string; location: string };
}) {
  const type = kind(props.item.name);
  const [failed, setFailed] = createSignal(false);
  return (
    <Show
      when={
        !props.mediaQuery?.provider &&
        (type === 'image' || type === 'video' || type === 'pdf') &&
        !failed()
      }
      fallback={
        type === 'audio' ? (
          <Music2 />
        ) : type === 'pdf' ? (
          <FileText />
        ) : type === 'video' ? (
          <Film />
        ) : (
          <Picture />
        )
      }
    >
      <img
        loading="lazy"
        decoding="async"
        alt=""
        src={source(
          'thumbnail',
          props.directory,
          props.item.name,
          undefined,
          props.mediaQuery,
          props.item.version,
        )}
        onError={() => setFailed(true)}
      />
    </Show>
  );
}

export default function Viewer(props: Props) {
  let dialog!: HTMLDialogElement;
  const items = createMemo(() => {
    const list = props.entries.filter((e) => !e.directory && supportsMedia(e.name));
    return list.some((e) => e.name === props.entry.name) ? list : [props.entry];
  });
  const index = () => items().findIndex((e) => e.name === props.entry.name);
  function move(delta: number) {
    if (items().length > 1)
      props.onOpen(items()[(index() + delta + items().length) % items().length]);
  }
  const canStep = (e: KeyboardEvent) =>
    !(e.target instanceof Element && e.target.closest('select,input,video,audio,textarea'));
  createHotkeyScope('viewer', () => true, { exclusive: true });
  createAppHotkey(
    'viewer.prev',
    (e) => {
      if (canStep(e)) move(-1);
    },
    { capture: true, preventDefault: false, stopPropagation: false },
  );
  createAppHotkey(
    'viewer.next',
    (e) => {
      if (canStep(e)) move(1);
    },
    { capture: true, preventDefault: false, stopPropagation: false },
  );
  onMount(() => {
    dialog.showModal();
    onCleanup(() => dialog.close());
  });
  return (
    <dialog
      ref={dialog}
      class="mv-viewer"
      aria-label="文件预览"
      onClick={(e) => {
        if (e.target === dialog) props.onClose();
      }}
      on:cancel={(e) => {
        e.preventDefault();
        props.onClose();
      }}
      on:keydown={(e) => {
        e.stopPropagation();
      }}
    >
      <div class="mv-bar">
        <strong title={props.entry.name}>{props.entry.name}</strong>
        <Show when={items().length > 1}>
          <button
            title={`上一个 (${formatKey(getEffectiveAppBinding('viewer.prev')) || '←'})`}
            onClick={() => move(-1)}
          >
            <ChevronLeft />
          </button>
          <span>
            {index() + 1} / {items().length}
          </span>
          <button
            title={`下一个 (${formatKey(getEffectiveAppBinding('viewer.next')) || '→'})`}
            onClick={() => move(1)}
          >
            <ChevronRight />
          </button>
        </Show>
        {props.actions}
        <button title="关闭 (Esc)" onClick={props.onClose}>
          <X />
        </button>
      </div>
      <Show when={source('stream', props.directory, props.entry.name, undefined, props.mediaQuery)} keyed>
        {(src) => <Preview {...props} src={src} move={move} />}
      </Show>
      <Show when={items().length > 1}>
        <div class="mv-strip">
          <For each={items().slice(Math.max(0, index() - 4), index() + 5)}>
            {(item) => (
              <button
                title={item.name}
                aria-label={item.name}
                aria-current={item.name === props.entry.name}
                onClick={() => props.onOpen(item)}
              >
                <Thumbnail item={item} directory={props.directory} mediaQuery={props.mediaQuery} />
              </button>
            )}
          </For>
        </div>
      </Show>
    </dialog>
  );
}
