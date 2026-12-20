import { createEffect, createMemo, createSignal, For, onCleanup, Show, type JSX } from 'solid-js';
import {
  ArrowDownToLine,
  Check,
  Copy,
  FileEdit,
  FolderOpen,
  History,
  Layers,
  Pencil,
  Trash2,
  X,
} from 'lucide-solid';
import { json, size, type Entry, type FileTypeBadge } from './api';
import { EntryIcon } from './Browser';
import { canEditAsText, isText } from './documents/Editor';

type StatDetails = {
  size: number;
  modified: string;
  mode: string;
  owner: string;
  files: number;
  folders: number;
  free: number;
  total: number;
  kind: 'file' | 'directory' | 'volume';
};

export default function Inspector(props: {
  selected: Entry[];
  allRows: Entry[];
  path: string[];
  rootLabel: string;
  local: boolean;
  restricted?: boolean;
  writable: boolean;
  removable: boolean;
  extraThumbExts?: Set<string>;
  fileTypes?: Map<string, FileTypeBadge>;
  actions?: JSX.Element;
  onClose: () => void;
  onOpen: (entry: Entry) => void;
  onEdit?: (entry: Entry) => void;
  onDownload: (entry: Entry) => void;
  onRename?: (entry: Entry) => void;
  onHistory?: (entry: Entry) => void;
  onDelete?: (entry: Entry) => void;
  onNotify?: (text: string) => void;
}) {
  const [stat, setStat] = createSignal<StatDetails>();
  const [statBusy, setStatBusy] = createSignal(false);
  const [counted, setCounted] = createSignal(false);
  const [copied, setCopied] = createSignal(false);

  const single = () => (props.selected.length === 1 ? props.selected[0] : undefined);
  const multiple = () => props.selected.length > 1;
  const targetPath = createMemo(() => {
    const item = single();
    return item ? [...props.path, item.name] : props.path;
  });

  const fullPathLabel = createMemo(() => {
    const segs = targetPath();
    return props.local
      ? '/' + segs.join('/')
      : [props.rootLabel, ...segs].filter(Boolean).join(' / ');
  });

  const multiStats = createMemo(() => {
    let folders = 0;
    let files = 0;
    let totalBytes = 0;
    for (const item of props.selected) {
      if (item.directory) folders++;
      else {
        files++;
        totalBytes += item.size || 0;
      }
    }
    return { folders, files, totalBytes };
  });

  const dirStats = createMemo(() => {
    let folders = 0;
    let files = 0;
    for (const item of props.allRows) {
      if (item.directory) folders++;
      else files++;
    }
    return { folders, files };
  });

  let ctrl: AbortController | undefined;
  let copyTimer: number | undefined;

  function loadStat(path: string[], recursive = false) {
    ctrl?.abort();
    ctrl = new AbortController();
    const { signal } = ctrl;
    setStatBusy(true);
    void json<StatDetails>('library/stat', { path, recursive }, signal)
      .then((data) => {
        if (!signal.aborted) {
          setStat(data);
          setCounted(recursive);
        }
      })
      .catch(() => {
        if (!signal.aborted) setStat(undefined);
      })
      .finally(() => {
        if (!signal.aborted) setStatBusy(false);
      });
  }

  createEffect(() => {
    const isLocal = props.local;
    const isMulti = multiple();
    const path = targetPath();
    setStat(undefined);
    setCounted(false);
    if (!isLocal || isMulti) {
      ctrl?.abort();
      setStatBusy(false);
      return;
    }
    loadStat(path, false);
  });

  onCleanup(() => {
    ctrl?.abort();
    clearTimeout(copyTimer);
  });

  function copyPath() {
    const text = fullPathLabel();
    void navigator.clipboard?.writeText(text).then(() => {
      setCopied(true);
      props.onNotify?.('已复制路径');
      clearTimeout(copyTimer);
      copyTimer = window.setTimeout(() => setCopied(false), 1600);
    });
  }

  const canDownload = (e: Entry) =>
    !e.directory && (props.local ? !!e.rights?.includes('download') : true);
  const canEdit = (e: Entry) =>
    !e.directory && canDownload(e) && canEditAsText(e.name, e.size) && !!props.onEdit;
  const canRename = (e: Entry) =>
    props.local ? !!e.rights?.includes('delete') && props.writable : props.writable;
  const canDelete = (e: Entry) =>
    props.local ? !!e.rights?.includes('delete') && props.removable : props.writable;

  const formatTime = (ms?: number | string) => {
    if (!ms) return '—';
    const d = new Date(ms);
    return Number.isNaN(d.getTime()) ? '—' : d.toLocaleString('zh-CN');
  };

  const extLabel = (e: Entry) =>
    e.directory ? '文件夹' : e.name.includes('.') ? e.name.split('.').pop()!.toUpperCase() + ' 文件' : '文件';

  return (
    <aside class="inspector-drawer" aria-label="属性与预览">
      <div class="inspector-head">
        <span>{multiple() ? '已选汇总' : single() ? '项目详情' : '目录概览'}</span>
        <button type="button" class="inspector-close" title="关闭详情面板 (I)" aria-label="关闭详情面板" onClick={props.onClose}>
          <X />
        </button>
      </div>

      <div class="inspector-body">
        <Show when={multiple()}>
          <div class="inspector-hero">
            <div class="inspector-multi-badge">
              <Layers />
            </div>
            <strong>已选择 {props.selected.length} 项</strong>
            <small>
              {multiStats().folders ? `${multiStats().folders} 个文件夹` : ''}
              {multiStats().folders && multiStats().files ? ' · ' : ''}
              {multiStats().files ? `${multiStats().files} 个文件` : ''}
            </small>
          </div>
          <dl class="inspector-meta">
            <div>
              <dt>当前位置</dt>
              <dd>{props.local ? '/' + props.path.join('/') : [props.rootLabel, ...props.path].join(' / ')}</dd>
            </div>
            <Show when={multiStats().files > 0}>
              <div>
                <dt>文件总大小</dt>
                <dd>{size(multiStats().totalBytes)}</dd>
              </div>
            </Show>
          </dl>
          <div class="inspector-section">
            <span class="inspector-section-title">选中清单</span>
            <ul class="inspector-list">
              <For each={props.selected.slice(0, 8)}>
                {(item) => (
                  <li>
                    <EntryIcon
                      entry={item}
                      path={props.path}
                      thumbnails={false}
                      fileTypes={props.fileTypes}
                    />
                    <span>{item.name}</span>
                  </li>
                )}
              </For>
              <Show when={props.selected.length > 8}>
                <li class="inspector-more">以及其他 {props.selected.length - 8} 项…</li>
              </Show>
            </ul>
          </div>
        </Show>

        <Show when={!multiple() && single()}>
          {(item) => (
            <>
              <div class="inspector-hero">
                <div class="inspector-preview">
                  <EntryIcon
                    entry={item()}
                    path={props.path}
                    thumbnails={props.local && !!item().rights?.includes('download')}
                    large
                    extraThumbExts={props.extraThumbExts}
                    fileTypes={props.fileTypes}
                  />
                </div>
                <strong title={item().name}>{item().name}</strong>
                <small>{extLabel(item())}{!item().directory ? ' · ' + size(item().size) : ''}</small>
              </div>

              <div class="inspector-quick-actions">
                <button type="button" class="secondary" onClick={() => props.onOpen(item())}>
                  <FolderOpen />
                  <span>打开</span>
                </button>
                <Show when={canEdit(item())}>
                  <button type="button" class="secondary" onClick={() => props.onEdit?.(item())}>
                    <FileEdit />
                    <span>编辑</span>
                  </button>
                </Show>
                <Show when={canDownload(item())}>
                  <button type="button" class="secondary" onClick={() => props.onDownload(item())}>
                    <ArrowDownToLine />
                    <span>下载</span>
                  </button>
                </Show>
                <Show when={canRename(item()) && props.onRename}>
                  <button type="button" class="secondary" onClick={() => props.onRename?.(item())}>
                    <Pencil />
                    <span>重命名</span>
                  </button>
                </Show>
                <Show when={props.local && !item().directory && canDownload(item()) && isText(item().name) && props.onHistory}>
                  <button type="button" class="secondary" onClick={() => props.onHistory?.(item())}>
                    <History />
                    <span>版本</span>
                  </button>
                </Show>
                <Show when={canDelete(item()) && props.onDelete}>
                  <button type="button" class="secondary subtle-danger" onClick={() => props.onDelete?.(item())}>
                    <Trash2 />
                    <span>删除</span>
                  </button>
                </Show>
              </div>

              <dl class="inspector-meta">
                <div>
                  <dt>路径</dt>
                  <dd class="inspector-path-val">
                    <span>{fullPathLabel()}</span>
                    <button
                      type="button"
                      class="inspector-copy"
                      title="复制路径"
                      aria-label="复制路径"
                      onClick={copyPath}
                    >
                      <Show when={copied()} fallback={<Copy />}>
                        <Check />
                      </Show>
                    </button>
                  </dd>
                </div>
                <div>
                  <dt>类型</dt>
                  <dd>{extLabel(item())}</dd>
                </div>
                <Show when={!item().directory || counted()}>
                  <div>
                    <dt>大小</dt>
                    <dd>
                      {stat() && counted()
                        ? `${size(stat()!.size)}（${stat()!.size.toLocaleString('zh-CN')} B）`
                        : size(item().size)}
                    </dd>
                  </div>
                </Show>
                <Show when={counted() && stat()}>
                  <div>
                    <dt>包含</dt>
                    <dd>
                      {stat()!.files} 文件，{stat()!.folders} 文件夹
                    </dd>
                  </div>
                </Show>
                <div>
                  <dt>修改时间</dt>
                  <dd>{formatTime(stat()?.modified || item().modified)}</dd>
                </div>
                <Show when={stat()?.mode}>
                  <div>
                    <dt>权限</dt>
                    <dd>
                      <code>{stat()!.mode}</code>
                    </dd>
                  </div>
                </Show>
                <Show when={stat()?.owner}>
                  <div>
                    <dt>所有者</dt>
                    <dd>{stat()!.owner}</dd>
                  </div>
                </Show>
              </dl>

              <Show when={props.local && item().directory && !props.restricted && !counted()}>
                <button
                  type="button"
                  class="secondary inspector-stat-btn"
                  disabled={statBusy()}
                  onClick={() => loadStat(targetPath(), true)}
                >
                  {statBusy() ? '正在统计…' : '统计文件夹大小'}
                </button>
              </Show>
            </>
          )}
        </Show>

        <Show when={!multiple() && !single()}>
          <div class="inspector-hero">
            <div class="inspector-preview">
              <EntryIcon
                entry={{ name: props.path.at(-1) || props.rootLabel, directory: true, size: 0 }}
                path={props.path.slice(0, -1)}
                thumbnails={false}
                large
              />
            </div>
            <strong>{props.path.at(-1) || props.rootLabel}</strong>
            <small>
              {dirStats().folders} 个文件夹 · {dirStats().files} 个文件
            </small>
          </div>

          <dl class="inspector-meta">
            <div>
              <dt>路径</dt>
              <dd class="inspector-path-val">
                <span>{fullPathLabel()}</span>
                <button
                  type="button"
                  class="inspector-copy"
                  title="复制路径"
                  aria-label="复制路径"
                  onClick={copyPath}
                >
                  <Show when={copied()} fallback={<Copy />}>
                    <Check />
                  </Show>
                </button>
              </dd>
            </div>
            <div>
              <dt>可见项目</dt>
              <dd>{props.allRows.length} 项</dd>
            </div>
            <Show when={counted() && stat()}>
              <div>
                <dt>目录总大小</dt>
                <dd>{size(stat()!.size)}</dd>
              </div>
              <div>
                <dt>递归统计</dt>
                <dd>
                  {stat()!.files} 文件，{stat()!.folders} 文件夹
                </dd>
              </div>
            </Show>
            <Show when={stat()?.modified}>
              <div>
                <dt>修改时间</dt>
                <dd>{formatTime(stat()!.modified)}</dd>
              </div>
            </Show>
            <Show when={stat()?.mode}>
              <div>
                <dt>权限</dt>
                <dd>
                  <code>{stat()!.mode}</code>
                </dd>
              </div>
            </Show>
            <Show when={stat() && stat()!.total > 0}>
              <div>
                <dt>卷可用空间</dt>
                <dd>
                  {size(stat()!.free)} / {size(stat()!.total)}
                </dd>
              </div>
            </Show>
          </dl>

          <Show when={props.local && !props.restricted && !counted()}>
            <button
              type="button"
              class="secondary inspector-stat-btn"
              disabled={statBusy()}
              onClick={() => loadStat(targetPath(), true)}
            >
              {statBusy() ? '正在统计…' : '统计目录大小'}
            </button>
          </Show>
        </Show>

        <Show when={props.actions}>
          <div class="inspector-ext">{props.actions}</div>
        </Show>
      </div>
    </aside>
  );
}
