import { createMemo, createSignal, For, Show } from 'solid-js';
import { AlertTriangle, Keyboard, Plug, RotateCcw, Search, X } from 'lucide-solid';
import type { Hotkey } from '@tanstack/hotkeys';
import type { App } from './api';
import { Modal } from './ui';
import {
  APP_HOTKEYS,
  collectPluginHotkeys,
  createHeldKeys,
  createHotkeyRecorder,
  createHotkeyScope,
  findAllActiveConflicts,
  findBindingConflicts,
  formatKey,
  getEffectiveAppHotkey,
  hasAnyCustomHotkey,
  HOTKEY_GROUP_LABELS,
  isAppHotkeyCustomized,
  isCharacterKeysSuspended,
  Kbd,
  resetAllHotkeys,
  resetAppCustomHotkey,
  resetPluginCustomHotkey,
  setAppCustomHotkey,
  setCharacterKeysSuspended,
  setPluginCustomHotkey,
  type FilesHotkeyId,
  type HotkeyGroup,
} from './hotkeys';

type EditableItem = {
  id: string;
  kind: 'app' | 'plugin';
  group: HotkeyGroup;
  name: string;
  description: string;
  scope: string;
  pluginId?: string;
  pluginName?: string;
  actionId?: string;
  defaultHotkey?: string;
  isSequence?: boolean;
  effectiveHotkey: () => Hotkey | null;
  customized: () => boolean;
  reset: () => void;
};

function RecorderPill(props: {
  item: EditableItem;
  apps: App[];
  active: boolean;
  onStart: () => void;
  onDone: () => void;
  onMessage: (msg: string) => void;
}) {
  const heldKeys = createHeldKeys();
  const recorder = createHotkeyRecorder({
    maxSteps: props.item.isSequence ? 2 : 1,
    validate: (hk, ctx) => {
      const conflicts = findBindingConflicts(
        props.item.id,
        hk,
        props.apps,
        props.item.scope,
        ctx,
      );
      if (conflicts.length > 0) {
        return `与「${conflicts.map((c) => c.name).join('、')}」冲突`;
      }
      return true;
    },
    onRecord: (hk, ctx) => {
      if (props.item.kind === 'app') {
        setAppCustomHotkey(props.item.id as FilesHotkeyId, hk, ctx);
      } else if (props.item.pluginId && props.item.actionId) {
        setPluginCustomHotkey(
          props.item.pluginId,
          props.item.actionId,
          props.item.defaultHotkey,
          hk,
        );
      }
      props.onMessage('');
      props.onDone();
    },
    onClear: () => {
      if (props.item.kind === 'app') {
        setAppCustomHotkey(props.item.id as FilesHotkeyId, null);
      } else if (props.item.pluginId && props.item.actionId) {
        setPluginCustomHotkey(
          props.item.pluginId,
          props.item.actionId,
          props.item.defaultHotkey,
          null,
        );
      }
      props.onMessage('');
      props.onDone();
    },
    onCancel: () => {
      props.onMessage('');
      props.onDone();
    },
    onReject: (rej) => {
      props.onMessage(rej.message || '该按键组合不可用，请换一个组合');
    },
  });

  function begin() {
    props.onMessage('');
    props.onStart();
    recorder.start();
  }

  function cancel() {
    recorder.cancel();
    props.onMessage('');
    props.onDone();
  }

  return (
    <Show
      when={props.active && recorder.isRecording()}
      fallback={
        <button
          type="button"
          class="hk-bind-btn"
          classList={{ unbound: !props.item.effectiveHotkey() }}
          title="点击录制新快捷键（录制时按 Esc 取消，按 Backspace 解除绑定）"
          onClick={begin}
        >
          <Show when={props.item.effectiveHotkey()} fallback={<span class="hk-unbound">未绑定</span>}>
            {(hk) => <Kbd hotkey={hk()} />}
          </Show>
        </button>
      }
    >
      <div class="hk-recording-pill" role="status" aria-live="polite">
        <span class="hk-rec-dot" />
        <span>
          <Show
            when={recorder.steps().length > 0}
            fallback={
              heldKeys().length > 0
                ? heldKeys().map((k) => formatKey(k)).join(' + ')
                : props.item.isSequence
                  ? '请按 1–2 个键（Enter 确认）'
                  : '请按下新快捷键…'
            }
          >
            {formatKey(recorder.steps())} …
          </Show>
        </span>
        <button
          type="button"
          class="hk-rec-cancel"
          title="取消录制 (Esc)"
          onClick={cancel}
        >
          <X />
        </button>
      </div>
    </Show>
  );
}

export function HotkeysPanel(props: { apps: App[]; compact?: boolean }) {
  const [query, setQuery] = createSignal('');
  const [recordingId, setRecordingId] = createSignal('');
  const [notice, setNotice] = createSignal('');

  // Suspend global hotkeys while actively recording a new binding
  createHotkeyScope('hotkey-recording', () => recordingId().length > 0, { exclusive: true });

  const allItems = createMemo<EditableItem[]>(() => {
    const out: EditableItem[] = [];
    for (const id of Object.keys(APP_HOTKEYS) as FilesHotkeyId[]) {
      const def = APP_HOTKEYS[id];
      const meta = (def.meta || {}) as { name?: string; description?: string; group?: HotkeyGroup };
      const group: HotkeyGroup = meta.group || 'global';
      out.push({
        id,
        kind: 'app',
        group,
        name: meta.name || id,
        description: meta.description || '',
        scope: def.scope || 'global',
        isSequence: Array.isArray(def.defaultHotkey),
        effectiveHotkey: () => {
          const hk = getEffectiveAppHotkey(id).hotkey;
          return (hk as Hotkey | null) ?? null;
        },
        customized: () => isAppHotkeyCustomized(id),
        reset: () => resetAppCustomHotkey(id),
      });
    }
    for (const p of collectPluginHotkeys(props.apps)) {
      out.push({
        id: p.key,
        kind: 'plugin',
        group: 'plugin',
        name: p.label,
        description: p.pluginName,
        scope: 'files',
        pluginId: p.pluginId,
        pluginName: p.pluginName,
        actionId: p.actionId,
        defaultHotkey: p.defaultHotkey,
        effectiveHotkey: () => p.effectiveHotkey,
        customized: () => p.customized,
        reset: () => resetPluginCustomHotkey(p.pluginId, p.actionId),
      });
    }
    return out;
  });

  const conflicts = createMemo(() => findAllActiveConflicts(props.apps));

  const grouped = createMemo(() => {
    const q = query().trim().toLowerCase();
    const order: HotkeyGroup[] = ['global', 'navigation', 'files', 'overlay', 'plugin'];
    const buckets = new Map<HotkeyGroup, EditableItem[]>();
    for (const g of order) buckets.set(g, []);
    for (const item of allItems()) {
      if (q) {
        const hkLabel = formatKey(item.effectiveHotkey()).toLowerCase();
        const hay = `${item.name} ${item.description} ${item.pluginName || ''} ${hkLabel}`.toLowerCase();
        if (!hay.includes(q)) continue;
      }
      buckets.get(item.group)?.push(item);
    }
    return order
      .map((group) => ({ group, label: HOTKEY_GROUP_LABELS[group], items: buckets.get(group) || [] }))
      .filter((b) => b.items.length > 0);
  });

  return (
    <div class="hk-panel" classList={{ compact: !!props.compact }}>
      <div class="hk-toolbar">
        <div class="hk-search">
          <Search />
          <input
            type="search"
            placeholder="搜索快捷键名称、按键或插件…"
            value={query()}
            onInput={(e) => setQuery(e.currentTarget.value)}
          />
        </div>
        <Show when={hasAnyCustomHotkey()}>
          <button
            type="button"
            class="secondary hk-reset-all"
            onClick={() => {
              resetAllHotkeys();
              setNotice('');
            }}
          >
            <RotateCcw />
            恢复默认
          </button>
        </Show>
      </div>

      <label class="hk-a11y-toggle">
        <div>
          <strong>暂停单键与序列快捷键</strong>
          <p>关闭 /、?、G→H 等单字符快捷键，保留 ⌘/Ctrl 组合键与功能键（符合 WCAG 2.1.4）</p>
        </div>
        <input
          type="checkbox"
          role="switch"
          checked={isCharacterKeysSuspended()}
          onChange={(e) => setCharacterKeysSuspended(e.currentTarget.checked)}
        />
      </label>

      <Show when={notice()}>
        <p class="hk-notice" role="alert">
          <AlertTriangle />
          <span>{notice()}</span>
        </p>
      </Show>

      <Show when={conflicts().size > 0}>
        <p class="hk-notice" role="status">
          <AlertTriangle />
          <span>检测到快捷键冲突，请点击高亮按键重新录制以消除冲突。</span>
        </p>
      </Show>

      <div class="hk-groups">
        <For
          each={grouped()}
          fallback={
            <div class="hk-empty">
              <Keyboard />
              <strong>没有匹配的快捷键</strong>
            </div>
          }
        >
          {(section) => (
            <section class="hk-section">
              <h4>{section.label}</h4>
              <div class="hk-list">
                <For each={section.items}>
                  {(item) => {
                    const itemConflicts = () => conflicts().get(item.id) || [];
                    return (
                      <div
                        class="hk-row"
                        classList={{
                          conflicted: itemConflicts().length > 0,
                          recording: recordingId() === item.id,
                        }}
                      >
                        <div class="hk-info">
                          <div class="hk-title">
                            <strong>{item.name}</strong>
                            <Show when={item.pluginName}>
                              <span class="hk-plugin-badge">
                                <Plug />
                                {item.pluginName}
                              </span>
                            </Show>
                            <Show when={itemConflicts().length > 0}>
                              <span
                                class="hk-conflict-badge"
                                title={`与 ${itemConflicts().map((c) => c.name).join('、')} 冲突`}
                              >
                                <AlertTriangle />
                                冲突
                              </span>
                            </Show>
                          </div>
                          <Show when={item.description && item.kind === 'app'}>
                            <small>{item.description}</small>
                          </Show>
                        </div>
                        <div class="hk-controls">
                          <Show when={item.customized() && recordingId() !== item.id}>
                            <button
                              type="button"
                              class="hk-reset-one"
                              title="恢复默认快捷键"
                              onClick={() => {
                                item.reset();
                                setNotice('');
                              }}
                            >
                              <RotateCcw />
                            </button>
                          </Show>
                          <RecorderPill
                            item={item}
                            apps={props.apps}
                            active={recordingId() === item.id}
                            onStart={() => setRecordingId(item.id)}
                            onDone={() => setRecordingId('')}
                            onMessage={setNotice}
                          />
                        </div>
                      </div>
                    );
                  }}
                </For>
              </div>
            </section>
          )}
        </For>
      </div>
      <p class="hk-tip">提示：点击任意快捷键即可重新录制；录制时按 Backspace 解除绑定，按 Esc 取消。</p>
    </div>
  );
}

export default function HotkeysModal(props: { apps: App[]; onClose: () => void }) {
  createHotkeyScope('hotkeys-modal', () => true, { exclusive: true });
  return (
    <Modal title="快捷键" onClose={props.onClose} class="hk-modal">
      <HotkeysPanel apps={props.apps} />
    </Modal>
  );
}
