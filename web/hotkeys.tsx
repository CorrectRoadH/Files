import { createEffect, createSignal, For, onCleanup, Show, type Accessor } from 'solid-js';
import {
  defineAppHotkeys,
  detectPlatform,
  findAppHotkeyConflicts,
  formatForAria,
  formatForDisplay,
  getAppHotkeyRegistrationOptions,
  getHotkeyManager,
  getKeyStateTracker,
  HotkeyRecorder,
  isHotkeySequence,
  provideAppHotkeys,
  resolveAppHotkey,
  validateHotkey,
  type AppHotkey,
  type AppHotkeyBinding,
  type AppHotkeyConflictInput,
  type CustomHotkeys,
  type Hotkey,
  type HotkeyCallback,
  type HotkeyCallbackContext,
  type HotkeyCommonOptions,
  type HotkeyOptions,
  type HotkeyPlatform,
  type HotkeyRecorderOptions,
  type HotkeyRecorderState,
  type HotkeyRegistrationHandle,
  type RecordedKeyPresses,
  type RecorderRejection,
  type RegisterableHotkey,
} from '@tanstack/hotkeys';
import type { Action, App } from './api';

export type HotkeyGroup = 'global' | 'navigation' | 'files' | 'overlay' | 'plugin';

export const HOTKEY_GROUP_LABELS: Record<HotkeyGroup, string> = {
  global: '全局与搜索',
  navigation: '快速跳转（双键序列）',
  files: '文件浏览与操作',
  overlay: '预览与编辑器',
  plugin: '插件快捷键',
};

const APP_HOTKEY_DEFS = {
  'search.open': {
    hotkey: 'Mod+K' as Hotkey,
    scope: 'global',
    meta: { name: '搜索与命令面板', description: '搜索文件、插件内容与快捷命令', group: 'global' },
    options: { ignoreInputs: false },
  },
  'search.slash': {
    hotkey: '/' as Hotkey,
    scope: 'files',
    meta: { name: '快速搜索', description: '在文件列表中打开搜索面板', group: 'global' },
    options: { ignoreInputs: true },
  },
  'hotkeys.help': {
    hotkey: '?' as Hotkey,
    scope: 'global',
    meta: { name: '快捷键速查表', description: '查看并自定义所有快捷键', group: 'global' },
    options: { ignoreInputs: true },
  },
  'theme.cycle': {
    hotkey: 'Alt+Shift+T' as Hotkey,
    scope: 'global',
    meta: { name: '切换外观主题', description: '在浅色、深色与跟随系统之间切换', group: 'global' },
    options: { ignoreInputs: true },
  },
  'ui.sidebar': {
    hotkey: '[' as Hotkey,
    scope: 'global',
    meta: { name: '收起 / 展开侧栏', description: '切换左侧导航栏显隐以获得更大画布空间', group: 'global' },
    options: { ignoreInputs: true },
  },
  'ui.inspector': {
    hotkey: 'I' as Hotkey,
    scope: 'files',
    meta: { name: '显示 / 隐藏详情面板', description: '切换右侧属性与预览抽屉', group: 'files' },
    options: { ignoreInputs: true },
  },

  'nav.local': {
    hotkey: ['G', 'H'] as Hotkey,
    scope: 'global',
    meta: { name: '前往本地文件', description: '按 G 再按 H 回到本地文件', group: 'navigation' },
    options: { ignoreInputs: true, timeout: 1000 },
  },
  'nav.jobs': {
    hotkey: ['G', 'J'] as Hotkey,
    scope: 'global',
    meta: { name: '前往后台任务', description: '按 G 再按 J 查看后台任务进度', group: 'navigation' },
    options: { ignoreInputs: true, timeout: 1000 },
  },
  'nav.trash': {
    hotkey: ['G', 'T'] as Hotkey,
    scope: 'global',
    meta: { name: '前往回收站', description: '按 G 再按 T 打开回收站', group: 'navigation' },
    options: { ignoreInputs: true, timeout: 1000 },
  },
  'nav.plugins': {
    hotkey: ['G', 'P'] as Hotkey,
    scope: 'global',
    meta: { name: '前往插件市场', description: '按 G 再按 P 管理插件（管理员）', group: 'navigation' },
    options: { ignoreInputs: true, timeout: 1000 },
  },
  'nav.prefs': {
    hotkey: ['G', ','] as Hotkey,
    scope: 'global',
    meta: { name: '前往偏好设置', description: '按 G 再按 , 打开偏好设置', group: 'navigation' },
    options: { ignoreInputs: true, timeout: 1000 },
  },

  'files.selectAll': {
    hotkey: 'Mod+A' as Hotkey,
    scope: 'files',
    meta: { name: '全选 / 取消全选', description: '选中当前目录全部可见项目', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.copy': {
    hotkey: 'Mod+C' as Hotkey,
    scope: 'files',
    meta: { name: '复制选中项', description: '复制所选文件或文件夹', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.copyPath': {
    hotkey: 'Mod+Shift+C' as Hotkey,
    scope: 'files',
    meta: { name: '复制路径', description: '将选中项目或当前目录的完整路径复制到剪贴板', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.cut': {
    hotkey: 'Mod+X' as Hotkey,
    scope: 'files',
    meta: { name: '剪切选中项', description: '剪切所选文件或文件夹以便移动', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.paste': {
    hotkey: 'Mod+V' as Hotkey,
    scope: 'files',
    meta: { name: '粘贴到当前目录', description: '将剪贴板项目粘贴到此处', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.rename': {
    hotkey: 'F2' as Hotkey,
    scope: 'files',
    meta: { name: '重命名', description: '重命名当前选中的单个项目', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.delete': {
    hotkey: 'Delete' as Hotkey,
    scope: 'files',
    meta: { name: '移入回收站 / 删除', description: '删除当前选中的项目', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.open': {
    hotkey: 'Enter' as Hotkey,
    scope: 'files',
    meta: { name: '打开选中项', description: '进入文件夹或预览选中的文件', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.parent': {
    hotkey: 'Backspace' as Hotkey,
    scope: 'files',
    meta: { name: '返回上一级', description: '返回当前目录的父目录', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.mkdir': {
    hotkey: 'Shift+N' as Hotkey,
    scope: 'files',
    meta: { name: '新建文件夹', description: '在当前目录创建新文件夹', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.newFile': {
    hotkey: 'Alt+N' as Hotkey,
    scope: 'files',
    meta: { name: '新建文件', description: '在当前目录创建空白文本文件', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.upload': {
    hotkey: 'Shift+U' as Hotkey,
    scope: 'files',
    meta: { name: '上传文件', description: '打开上传窗口向当前目录传文件', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.refresh': {
    hotkey: 'Alt+R' as Hotkey,
    scope: 'files',
    meta: { name: '刷新目录', description: '重新加载当前目录的文件列表', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.toggleHidden': {
    hotkey: 'Mod+.' as Hotkey,
    scope: 'files',
    meta: { name: '切换隐藏文件', description: '显示或隐藏以点开头的文件', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.viewList': {
    hotkey: 'Alt+1' as Hotkey,
    scope: 'files',
    meta: { name: '列表视图', description: '切换到列表视图', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.viewGrid': {
    hotkey: 'Alt+2' as Hotkey,
    scope: 'files',
    meta: { name: '网格视图', description: '切换到缩略图网格视图', group: 'files' },
    options: { ignoreInputs: true },
  },
  'files.viewColumns': {
    hotkey: 'Alt+3' as Hotkey,
    scope: 'files',
    meta: { name: '分栏视图', description: '切换到紧凑分栏视图', group: 'files' },
    options: { ignoreInputs: true },
  },

  'editor.save': {
    hotkey: 'Mod+S' as Hotkey,
    scope: 'editor',
    meta: { name: '保存文件', description: '在文本编辑器中保存当前更改', group: 'overlay' },
    options: { ignoreInputs: false },
  },
  'viewer.prev': {
    hotkey: 'ArrowLeft' as Hotkey,
    scope: 'viewer',
    meta: { name: '上一个 / 上一页', description: '在媒体预览或漫画阅读器中切到上一项', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'viewer.next': {
    hotkey: 'ArrowRight' as Hotkey,
    scope: 'viewer',
    meta: { name: '下一个 / 下一页', description: '在媒体预览或漫画阅读器中切到下一项', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.forward': {
    hotkey: 'Space' as Hotkey,
    scope: 'ebook',
    meta: { name: '电子书向后翻页', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.backward': {
    hotkey: 'Shift+Space' as Hotkey,
    scope: 'ebook',
    meta: { name: '电子书向前翻页', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.forwardLetter': {
    hotkey: 'J' as Hotkey,
    scope: 'ebook',
    meta: { name: '电子书向后翻页（J）', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.backwardLetter': {
    hotkey: 'K' as Hotkey,
    scope: 'ebook',
    meta: { name: '电子书向前翻页（K）', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.toc': {
    hotkey: 'T' as Hotkey,
    scope: 'ebook',
    meta: { name: '切换电子书目录', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.search': {
    hotkey: 'F' as Hotkey,
    scope: 'ebook',
    meta: { name: '打开书内搜索', group: 'overlay' },
    options: { ignoreInputs: true },
  },
  'ebook.find': {
    hotkey: 'Mod+F' as Hotkey,
    scope: 'ebook',
    meta: { name: '打开书内搜索（浏览器快捷键）', group: 'overlay' },
    options: { ignoreInputs: false },
  },
  'ebook.close': {
    hotkey: 'Escape' as Hotkey,
    scope: 'ebook',
    meta: { name: '关闭电子书面板或阅读器', group: 'overlay' },
    options: { ignoreInputs: false },
  },
} as const;

export type FilesHotkeyId = keyof typeof APP_HOTKEY_DEFS;

export const APP_HOTKEYS = defineAppHotkeys(APP_HOTKEY_DEFS as never) as Readonly<
  Record<FilesHotkeyId, AppHotkey<FilesHotkeyId>>
>;

const STORAGE_APP_KEY = 'files_hotkeys_v1';
const STORAGE_PLUGIN_KEY = 'files_plugin_hotkeys_v1';
const STORAGE_SUSPEND_CHARS_KEY = 'files_suspend_char_hotkeys_v1';

function readJSON<T>(key: string, fallback: T): T {
  try {
    const raw = localStorage.getItem(key);
    if (!raw) return fallback;
    const parsed = JSON.parse(raw);
    return parsed && typeof parsed === 'object' ? (parsed as T) : fallback;
  } catch {
    return fallback;
  }
}

function writeJSON(key: string, value: unknown) {
  try {
    localStorage.setItem(key, JSON.stringify(value));
  } catch {
    /* Storage may be unavailable in private mode */
  }
}

function readBool(key: string, fallback = false): boolean {
  try {
    const raw = localStorage.getItem(key);
    if (raw === null) return fallback;
    return raw === 'true';
  } catch {
    return fallback;
  }
}

export const platform: HotkeyPlatform = detectPlatform();

const initialCustom = readJSON<CustomHotkeys<typeof APP_HOTKEYS>>(STORAGE_APP_KEY, {});
const provided = provideAppHotkeys(APP_HOTKEYS, {
  platform,
  customHotkeys: initialCustom,
  onCustomHotkeysChange: (next) => {
    writeJSON(STORAGE_APP_KEY, next);
    setAppVersion((n) => n + 1);
  },
});

export const appHotkeysStore = provided.store;

const [appVersion, setAppVersion] = createSignal(0);
const [pluginOverrides, setPluginOverrides] = createSignal<Record<string, Hotkey | null>>(
  readJSON<Record<string, Hotkey | null>>(STORAGE_PLUGIN_KEY, {}),
);
const [characterKeysSuspended, setCharacterKeysSuspendedSignal] = createSignal<boolean>(
  readBool(STORAGE_SUSPEND_CHARS_KEY, false),
);

if (characterKeysSuspended()) {
  getHotkeyManager().setSuspendCharacterKeys(true);
}

export function isCharacterKeysSuspended(): boolean {
  return characterKeysSuspended();
}

export function setCharacterKeysSuspended(next: boolean) {
  setCharacterKeysSuspendedSignal(next);
  getHotkeyManager().setSuspendCharacterKeys(next);
  try {
    localStorage.setItem(STORAGE_SUSPEND_CHARS_KEY, String(next));
  } catch {
    /* ignore */
  }
}

export function pluginHotkeyKey(pluginId: string, actionId: string): string {
  return `plugin:${pluginId}:${actionId}`;
}

export function getEffectiveAppHotkey(id: FilesHotkeyId): AppHotkey {
  appVersion();
  return resolveAppHotkey(APP_HOTKEYS[id], appHotkeysStore);
}

export function getEffectiveAppBinding(id: FilesHotkeyId): AppHotkeyBinding {
  return getEffectiveAppHotkey(id).hotkey;
}

export function isAppHotkeyCustomized(id: FilesHotkeyId): boolean {
  appVersion();
  return Object.prototype.hasOwnProperty.call(appHotkeysStore.customHotkeys, id);
}

export function getEffectivePluginHotkey(
  pluginId: string,
  actionId: string,
  defaultHotkey?: string,
): Hotkey | null {
  const key = pluginHotkeyKey(pluginId, actionId);
  const overrides = pluginOverrides();
  if (Object.prototype.hasOwnProperty.call(overrides, key)) {
    return overrides[key] ?? null;
  }
  const clean = defaultHotkey?.trim();
  if (!clean) return null;
  const check = validateHotkey(clean);
  if (!check.valid) return null;
  return clean as Hotkey;
}

export function isPluginHotkeyCustomized(pluginId: string, actionId: string): boolean {
  return Object.prototype.hasOwnProperty.call(pluginOverrides(), pluginHotkeyKey(pluginId, actionId));
}

export function setPluginCustomHotkey(
  pluginId: string,
  actionId: string,
  defaultHotkey: string | undefined,
  next: Hotkey | null,
) {
  const key = pluginHotkeyKey(pluginId, actionId);
  const cleanDefault = defaultHotkey?.trim() || null;
  const updated = { ...pluginOverrides() };
  if (next === cleanDefault) {
    delete updated[key];
  } else {
    updated[key] = next;
  }
  setPluginOverrides(updated);
  writeJSON(STORAGE_PLUGIN_KEY, updated);
}

export function resetPluginCustomHotkey(pluginId: string, actionId: string) {
  const key = pluginHotkeyKey(pluginId, actionId);
  const current = pluginOverrides();
  if (!Object.prototype.hasOwnProperty.call(current, key)) return;
  const updated = { ...current };
  delete updated[key];
  setPluginOverrides(updated);
  writeJSON(STORAGE_PLUGIN_KEY, updated);
}

export function resetAllHotkeys() {
  appHotkeysStore.resetCustomHotkeys();
  setPluginOverrides({});
  writeJSON(STORAGE_PLUGIN_KEY, {});
  setAppVersion((n) => n + 1);
}

export function hasAnyCustomHotkey(): boolean {
  appVersion();
  return (
    Object.keys(appHotkeysStore.customHotkeys).length > 0 ||
    Object.keys(pluginOverrides()).length > 0
  );
}

export type PluginHotkeyEntry = {
  key: string;
  pluginId: string;
  pluginName: string;
  actionId: string;
  label: string;
  defaultHotkey?: string;
  effectiveHotkey: Hotkey | null;
  customized: boolean;
  app: App;
  action: Action;
};

export function collectPluginHotkeys(apps: App[]): PluginHotkeyEntry[] {
  const out: PluginHotkeyEntry[] = [];
  for (const app of apps) {
    if (!app.enabled || app.damaged) continue;
    for (const action of app.actions || []) {
      const key = pluginHotkeyKey(app.id, action.id);
      const hasOverride = Object.prototype.hasOwnProperty.call(pluginOverrides(), key);
      if (!action.hotkey && !hasOverride) continue;
      out.push({
        key,
        pluginId: app.id,
        pluginName: app.name,
        actionId: action.id,
        label: action.label,
        defaultHotkey: action.hotkey,
        effectiveHotkey: getEffectivePluginHotkey(app.id, action.id, action.hotkey),
        customized: hasOverride,
        app,
        action,
      });
    }
  }
  return out;
}

export type ConflictInfo = {
  id: string;
  name: string;
  hotkey: Hotkey;
};

/**
 * Checks whether assigning `candidate` to `targetId` (either a built-in FilesHotkeyId
 * or a `plugin:<appId>:<actionId>` key) conflicts with any built-in or enabled plugin hotkey.
 */
export function findBindingConflicts(
  targetId: string,
  candidate: Hotkey,
  apps: App[],
  scope: string = 'global',
  recordedWith?: RecordedKeyPresses,
): ConflictInfo[] {
  appVersion();
  const seen = new Map<string, ConflictInfo>();

  // 1. If target is a built-in app hotkey, also leverage AppHotkeysStore's layout-aware check.
  if (Object.prototype.hasOwnProperty.call(APP_HOTKEYS, targetId)) {
    const storeConflicts = appHotkeysStore.findConflicts(
      targetId as FilesHotkeyId,
      candidate,
      recordedWith,
    );
    for (const item of storeConflicts) {
      if (item.hotkey && typeof item.hotkey === 'string') {
        seen.set(item.id, {
          id: item.id,
          name: item.meta?.name || item.id,
          hotkey: item.hotkey,
        });
      } else if (Array.isArray(item.hotkey)) {
        seen.set(item.id, {
          id: item.id,
          name: item.meta?.name || item.id,
          hotkey: item.hotkey as Hotkey,
        });
      }
    }
  }

  // 2. Unified conflict check across all built-in app hotkeys + enabled plugin hotkeys.
  const all: Record<string, AppHotkeyConflictInput> = {};
  const names = new Map<string, string>();
  for (const id of Object.keys(APP_HOTKEYS) as FilesHotkeyId[]) {
    const resolved = getEffectiveAppHotkey(id);
    all[id] = {
      hotkey: id === targetId ? candidate : (resolved.hotkey as RegisterableHotkey | null),
      scope: resolved.scope || 'global',
    };
    names.set(id, resolved.meta?.name || id);
  }
  for (const entry of collectPluginHotkeys(apps)) {
    all[entry.key] = {
      hotkey: entry.key === targetId ? candidate : (entry.effectiveHotkey as RegisterableHotkey | null),
      scope: 'files',
    };
    names.set(entry.key, `${entry.pluginName} · ${entry.label}`);
  }
  if (!Object.prototype.hasOwnProperty.call(all, targetId)) {
    all[targetId] = { hotkey: candidate, scope };
  }

  const pairs = findAppHotkeyConflicts(all, { platforms: [platform] });
  for (const pair of pairs) {
    const [a, b] = pair.ids;
    if (a === targetId && b !== targetId && !seen.has(b)) {
      seen.set(b, { id: b, name: names.get(b) || b, hotkey: pair.hotkeys[1] });
    } else if (b === targetId && a !== targetId && !seen.has(a)) {
      seen.set(a, { id: a, name: names.get(a) || a, hotkey: pair.hotkeys[0] });
    }
  }
  return Array.from(seen.values());
}

/**
 * Computes every active conflict across all built-in + enabled plugin hotkeys (for overview warnings).
 */
export function findAllActiveConflicts(apps: App[]): Map<string, ConflictInfo[]> {
  appVersion();
  const all: Record<string, AppHotkeyConflictInput> = {};
  const names = new Map<string, string>();
  for (const id of Object.keys(APP_HOTKEYS) as FilesHotkeyId[]) {
    const resolved = getEffectiveAppHotkey(id);
    all[id] = {
      hotkey: resolved.hotkey as RegisterableHotkey | null,
      scope: resolved.scope || 'global',
    };
    names.set(id, resolved.meta?.name || id);
  }
  for (const entry of collectPluginHotkeys(apps)) {
    all[entry.key] = {
      hotkey: entry.effectiveHotkey as RegisterableHotkey | null,
      scope: 'files',
    };
    names.set(entry.key, `${entry.pluginName} · ${entry.label}`);
  }
  const map = new Map<string, ConflictInfo[]>();
  for (const pair of findAppHotkeyConflicts(all, { platforms: [platform] })) {
    const [a, b] = pair.ids;
    const listA = map.get(a) || [];
    listA.push({ id: b, name: names.get(b) || b, hotkey: pair.hotkeys[1] });
    map.set(a, listA);
    const listB = map.get(b) || [];
    listB.push({ id: a, name: names.get(a) || a, hotkey: pair.hotkeys[0] });
    map.set(b, listB);
  }
  return map;
}

export function setAppCustomHotkey(
  id: FilesHotkeyId,
  hotkey: Hotkey | null,
  recordedWith?: RecordedKeyPresses,
) {
  return appHotkeysStore.setCustomHotkey(id, hotkey, recordedWith);
}

export function resetAppCustomHotkey(id: FilesHotkeyId) {
  appHotkeysStore.resetCustomHotkey(id);
}

/**
 * Formats a chord or sequence for human-readable display on the current OS.
 */
export function formatKey(binding: AppHotkeyBinding | string | undefined | null): string {
  if (!binding) return '';
  try {
    return formatForDisplay(binding as never, { platform });
  } catch {
    return typeof binding === 'string' ? binding : '';
  }
}

export function formatAriaKey(binding: AppHotkeyBinding | string | undefined | null): string | undefined {
  if (!binding) return undefined;
  try {
    return formatForAria(binding as never, { platform });
  } catch {
    return undefined;
  }
}

/**
 * SolidJS reactive primitive: registers a raw chord or sequence with TanStack HotkeyManager.
 */
export function createHotkey(
  hotkey: Accessor<RegisterableHotkey | null | undefined>,
  callback: HotkeyCallback<HotkeyCallbackContext>,
  options?: Accessor<HotkeyCommonOptions> | HotkeyCommonOptions,
) {
  const manager = getHotkeyManager();
  let currentHandle: HotkeyRegistrationHandle | undefined;

  createEffect(() => {
    const binding = hotkey();
    const opts = typeof options === 'function' ? options() : options;
    currentHandle?.unregister();
    currentHandle = undefined;
    if (!binding) return;
    currentHandle = manager.register(binding as never, callback as never, {
      platform,
      ...opts,
    } as HotkeyOptions);
    onCleanup(() => {
      currentHandle?.unregister();
      currentHandle = undefined;
    });
  });
}

/**
 * SolidJS reactive primitive: registers a declared APP_HOTKEYS action by id.
 * Automatically re-registers whenever the user customizes or resets its binding.
 */
export function createAppHotkey(
  id: FilesHotkeyId,
  callback: HotkeyCallback<HotkeyCallbackContext>,
  options?: Accessor<HotkeyCommonOptions> | HotkeyCommonOptions,
) {
  const manager = getHotkeyManager();
  createEffect(() => {
    const resolved = getEffectiveAppHotkey(id);
    if (!resolved.hotkey) return;
    const baseOpts = getAppHotkeyRegistrationOptions(resolved);
    const extraOpts = typeof options === 'function' ? options() : options;
    const handle = manager.register(resolved.hotkey as never, callback as never, {
      platform,
      ...baseOpts,
      ...extraOpts,
    } as HotkeyOptions);
    onCleanup(() => handle.unregister());
  });
}

/**
 * SolidJS reactive primitive: activates a HotkeyManager scope while active() is true.
 */
export function createHotkeyScope(
  scope: string,
  active: Accessor<boolean> = () => true,
  options?: { exclusive?: boolean | { allow: ReadonlyArray<string> }; parent?: string },
) {
  const manager = getHotkeyManager();
  createEffect(() => {
    if (!active()) return;
    const release = manager.activateScope(scope, options);
    onCleanup(release);
  });
}

/**
 * SolidJS reactive wrapper around TanStack HotkeyRecorder.
 */
export function createHotkeyRecorder(options: {
  maxSteps?: number;
  onRecord: (hotkey: Hotkey, context: RecordedKeyPresses) => void;
  onCancel?: () => void;
  onClear?: () => void;
  onReject?: (rejection: RecorderRejection) => void;
  validate?: (hotkey: Hotkey, context: RecordedKeyPresses) => boolean | string;
}) {
  const recorderOpts: HotkeyRecorderOptions =
    options.maxSteps && options.maxSteps > 1
      ? {
          maxSteps: options.maxSteps,
          platform,
          ignoreInputs: false,
          onRecord: (hk: Hotkey, ctx: RecordedKeyPresses) => options.onRecord(hk, ctx),
          onCancel: options.onCancel,
          onClear: options.onClear,
          onReject: options.onReject,
          validate: options.validate
            ? (hk: Hotkey, ctx: RecordedKeyPresses) => options.validate!(hk, ctx)
            : undefined,
        }
      : {
          maxSteps: 1,
          platform,
          ignoreInputs: false,
          onRecord: (hk: Hotkey, ctx: RecordedKeyPresses) => options.onRecord(hk, ctx),
          onCancel: options.onCancel,
          onClear: options.onClear,
          onReject: options.onReject,
          validate: options.validate
            ? (hk: Hotkey, ctx: RecordedKeyPresses) => options.validate!(hk, ctx)
            : undefined,
        };

  const recorder = new HotkeyRecorder(recorderOpts as never);
  const [state, setState] = createSignal<HotkeyRecorderState>(recorder.store.state);
  const sub = recorder.store.subscribe(() => {
    setState({ ...recorder.store.state });
  });
  onCleanup(() => {
    sub.unsubscribe();
    recorder.destroy();
  });

  return {
    isRecording: () => state().isRecording,
    steps: () => state().steps,
    recordedHotkey: () => state().recordedHotkey,
    start: () => recorder.start(),
    stop: () => recorder.stop(),
    cancel: () => recorder.cancel(),
    commit: () => recorder.commit(),
  };
}

/**
 * SolidJS reactive wrapper around TanStack KeyStateTracker for live held keys.
 */
export function createHeldKeys(): Accessor<string[]> {
  const tracker = getKeyStateTracker();
  const [keys, setKeys] = createSignal<string[]>(tracker.getHeldKeys());
  const sub = tracker.store.subscribe(() => {
    setKeys([...tracker.store.state.heldKeys]);
  });
  onCleanup(() => sub.unsubscribe());
  return keys;
}

/**
 * Renders OS-native keycaps for a chord (`Mod+Shift+C`) or sequence (`['G', 'H']`).
 */
export function Kbd(props: {
  hotkey?: AppHotkeyBinding | string | null;
  class?: string;
}) {
  const steps = (): string[][] => {
    const h = props.hotkey;
    if (!h) return [];
    try {
      if (isHotkeySequence(h as never)) {
        const res = formatForDisplay(h as never, { platform, parts: true });
        if (Array.isArray(res) && res.length && Array.isArray(res[0])) {
          return res as string[][];
        }
      }
      const res = formatForDisplay(h as never, { platform, parts: true });
      if (Array.isArray(res)) {
        if (res.length && Array.isArray(res[0])) return res as string[][];
        return [res as unknown as string[]];
      }
      return res ? [[String(res)]] : [];
    } catch {
      return typeof h === 'string' && h.trim() ? [[h.trim()]] : [];
    }
  };

  return (
    <Show when={steps().length > 0}>
      <span class={'hk-group' + (props.class ? ' ' + props.class : '')} dir="ltr" aria-hidden="true">
        <For each={steps()}>
          {(parts, stepIdx) => (
            <>
              <Show when={stepIdx() > 0}>
                <span class="hk-seq-sep" aria-hidden="true">
                  →
                </span>
              </Show>
              <span class="hk-chord">
                <For each={parts}>
                  {(token) => <kbd class="hk-key">{token}</kbd>}
                </For>
              </span>
            </>
          )}
        </For>
      </span>
    </Show>
  );
}
