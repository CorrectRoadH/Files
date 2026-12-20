import { createMemo, createSignal, For, Show, onCleanup } from 'solid-js';
import { Music2 } from 'lucide-solid';
import type { Entry } from '../api';

type Stream = {
  index: number;
  codec_type: string;
  codec_name: string;
  width?: number;
  height?: number;
  channels?: number;
  tags?: { title?: string; language?: string };
  disposition: { default: number; attached_pic: number };
};
export type Info = { duration: number; format: string; streams: Stream[] };
type AudioList = ArrayLike<{ enabled: boolean; label: string; language: string }>;
const NON_WEB_CONTAINERS = /\.(mkv|avi|wmv|flv|ts|m2ts|mpeg|mpg|3gp|mov)$/i;
const NATIVE_VIDEO_CODECS = new Set(['h264', 'vp8', 'vp9', 'av1']);
const NATIVE_AUDIO_CODECS = new Set([
  'aac',
  'mp3',
  'opus',
  'vorbis',
  'flac',
  'pcm_s16le',
  'pcm_s24le',
  'pcm_f32le',
]);
function label(stream: Stream) {
  return [
    stream.tags?.title,
    stream.tags?.language,
    stream.codec_name,
    stream.channels && stream.channels + ' 声道',
  ]
    .filter(Boolean)
    .join(' · ');
}

export default function Player(props: {
  src: string;
  transcodeSrc?: string;
  audio: boolean;
  name?: string;
  entries: Entry[];
  info?: Info;
  subtitle: (track: number, file?: string) => string;
}) {
  let player: (HTMLMediaElement & { audioTracks?: AudioList }) | undefined;
  const [native, setNative] = createSignal<AudioList>();
  const [selected, setSelected] = createSignal(0);
  const [subtitle, setSubtitle] = createSignal('');
  const [captionError, setCaptionError] = createSignal(false);
  const [problem, setProblem] = createSignal('');
  const [transcoding, setTranscoding] = createSignal(false);
  const activeSrc = () => (transcoding() && props.transcodeSrc ? props.transcodeSrc : props.src);
  const needsTranscodeHint = createMemo(() => {
    if (NON_WEB_CONTAINERS.test(props.name || '')) return true;
    if (!props.info) return false;
    for (const s of props.info.streams || []) {
      const codec = (s.codec_name || '').toLowerCase();
      if (s.codec_type === 'video' && !s.disposition?.attached_pic) {
        if (!NATIVE_VIDEO_CODECS.has(codec)) return true;
      } else if (s.codec_type === 'audio') {
        if (!NATIVE_AUDIO_CODECS.has(codec)) return true;
      }
    }
    return false;
  });
  const audioStreams = () => props.info?.streams.filter((s) => s.codec_type === 'audio') ?? [];
  const tracks = createMemo(() => {
    const list = native();
    if (list && list.length > 1)
      return Array.from(
        list,
        (t, i) =>
          t.label ||
          t.language ||
          (audioStreams()[i] ? label(audioStreams()[i]) : '音轨 ' + (i + 1)),
      );
    return audioStreams().map(label);
  });
  const captions = createMemo(() => {
    const stem = props.name ? props.name.replace(/\.[^.]+$/, '').toLowerCase() : '';
    const external = props.entries
      .filter((e) => !e.directory && /\.(srt|ass|ssa|vtt)$/i.test(e.name))
      .sort((a, b) => {
        const aMatch = stem && a.name.toLowerCase().startsWith(stem) ? 0 : 1;
        const bMatch = stem && b.name.toLowerCase().startsWith(stem) ? 0 : 1;
        return aMatch - bMatch || a.name.localeCompare(b.name, 'zh', { numeric: true });
      })
      .map((e) => ({ src: props.subtitle(-1, e.name), name: e.name }));
    return [
      ...(props.info?.streams ?? [])
        .filter((s) => s.codec_type === 'subtitle')
        .map((s) => ({ src: props.subtitle(s.index), name: '内嵌 · ' + label(s) })),
      ...external,
    ];
  });
  function ready() {
    if (!player) return;
    const list = player.audioTracks;
    setNative(list);
    setSelected(
      Math.max(
        0,
        list
          ? Array.from(list).findIndex((t) => t.enabled)
          : audioStreams().findIndex((s) => s.disposition.default),
      ),
    );
  }
  function choose(index: number) {
    const list = player?.audioTracks;
    if (!list?.[index]) return;
    Array.from(list).forEach((track, i) => (track.enabled = i === index));
    setSelected(index);
  }
  onCleanup(() => {
    if (!player) return;
    player.pause();
    player.removeAttribute('src');
    player.load();
  });
  function handleError() {
    if (!props.audio && props.transcodeSrc && !transcoding()) {
      setProblem('');
      setTranscoding(true);
      return;
    }
    setProblem('播放失败，请检查访问权限或换用支持该编码的播放器。');
  }
  function toggleTranscode() {
    setProblem('');
    setTranscoding((v) => !v);
  }
  const settings = {
    controls: true,
    preload: 'metadata' as const,
    onLoadedMetadata: ready,
    onError: handleError,
  };
  return (
    <div class="mv-player">
      <Show
        when={!props.audio}
        fallback={
          <div class="mv-record">
            <Music2 />
            <audio
              ref={(el) => {
                player = el;
              }}
              src={activeSrc()}
              {...settings}
            />
          </div>
        }
      >
        <video
          ref={(el) => {
            player = el;
          }}
          src={activeSrc()}
          {...settings}
          playsinline
        >
          <Show when={subtitle()} keyed>
            {(src) => (
              <track
                kind="subtitles"
                label="字幕"
                src={src}
                default
                ref={(track) =>
                  queueMicrotask(() => {
                    if (track.isConnected) track.track.mode = 'showing';
                  })
                }
                onLoad={(e) => (e.currentTarget.track.mode = 'showing')}
                onError={(e) => {
                  e.stopPropagation();
                  setCaptionError(true);
                }}
              />
            )}
          </Show>
        </video>
      </Show>
      <div class="mv-controls">
        <Show when={tracks().length > 1}>
          <label>
            音轨
            <select
              disabled={(native()?.length ?? 0) < 2}
              value={String(selected())}
              onChange={(e) => choose(Number(e.currentTarget.value))}
            >
              <For each={tracks()}>
                {(name, i) => (
                  <option value={String(i())}>
                    {i() + 1} · {name}
                  </option>
                )}
              </For>
            </select>
          </label>
          <Show when={(native()?.length ?? 0) < 2}>此浏览器无法切换音轨</Show>
        </Show>
        <Show when={!props.audio && captions().length}>
          <label>
            字幕
            <select
              onChange={(e) => {
                setCaptionError(false);
                setSubtitle(e.currentTarget.value);
              }}
            >
              <option value="">关闭</option>
              <For each={captions()}>
                {(c) => (
                  <option selected={subtitle() === c.src} value={c.src}>
                    {c.name}
                  </option>
                )}
              </For>
            </select>
          </label>
        </Show>
        <Show when={!props.audio && props.transcodeSrc && (transcoding() || needsTranscodeHint())}>
          <button type="button" class="mv-mode" onClick={toggleTranscode}>
            {transcoding() ? '兼容转码中 · 切回原画' : '兼容转码播放'}
          </button>
        </Show>
        <Show when={captionError()}>
          <span role="alert">字幕不可用，请选择其他文字字幕。</span>
        </Show>
        <Show when={problem()}>
          <span role="alert">{problem()}</span>
        </Show>
      </div>
    </div>
  );
}
