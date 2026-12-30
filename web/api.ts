export type Profile = Record<string, string>;
export type Right = 'read' | 'write' | 'download' | 'delete';
export type Entry = {
  name: string;
  directory: boolean;
  size: number;
  modified?: number;
  version?: string;
  versions?: number;
  rights?: Right[];
};
export type Choice = { label: string; value: string };
export type Field = {
  key: string;
  type: 'text' | 'password' | 'number' | 'url' | 'select' | 'checkbox';
  label: string;
  required?: boolean;
  default?: string;
  hint?: string;
  options?: Choice[];
};
export type Slot =
  | 'toolbar'
  | 'background'
  | 'menu'
  | 'selection'
  | 'inspector'
  | 'preview'
  | 'result'
  | 'page'
  | 'settings'
  | 'command';
export type Action = {
  id: string;
  label: string;
  submenu?: string[];
  hotkey?: string;
  slots: Slot[];
  kind: 'file' | 'directory' | 'any' | 'background';
  localities?: ('local' | 'remote' | 'virtual')[];
  extensions?: string[];
  multiple?: boolean;
  background?: boolean;
  threshold?: number;
};
export type FileTypeBadge = {
  extensions: string[];
  label: string;
  tone: 'blue' | 'indigo' | 'purple' | 'orange' | 'amber' | 'green' | 'teal' | 'red' | 'pink' | 'slate';
};
export type Schedule = { id: string; label: string; description?: string; defaultCron: string };
export type ScheduleConfig = Schedule & { enabled: boolean; cron: string };
export type Manifest = {
  schedules?: Schedule[];
  id: string;
  name: string;
  version: string;
  description: string;
  icon?: string;
  mountIcon?: string;
  mountedIcon?: string;
  tags?: string[];
  permissions: string[];
  provider?: boolean;
  fields?: Field[];
  labelKey?: string;
  page?: string;
  preview?: string[];
  thumbnails?: string[];
  fileTypes?: FileTypeBadge[];
  events?: string[];
  search?: boolean;
  actions?: Action[];
};
export type Package = Manifest & {
  api: number;
  file: string;
  sha256: string;
  source: string;
  revision: string;
};
export type App = Package & { enabled: boolean; damaged?: boolean; probe?: boolean };
export type Connection = {
  id: string;
  label: string;
  profile: Profile;
  savedSecret: boolean;
  mounted?: boolean;
};
export type Provider = {
  id: string;
  label: string;
  configurable: boolean;
  enabled: boolean;
  importable: boolean;
  writable: boolean;
  mountable?: boolean;
  manifest?: Manifest;
  revision?: string;
  locations?: Connection[];
};
export type PluginTag = { id: string; label: string };
export type McpSettings = {
  enabled: boolean;
  allowWrite: boolean;
  allowDelete: boolean;
  allowedRoots: string[];
  allowedOrigins: string[];
};
export type McpSettingsView = McpSettings & { endpoint: string };
export type McpToken = { id: string; label: string; expires: number };

export type Session = {
  user: string;
  admin: boolean;
  providers: Provider[];
  apps: App[];
  pluginTags?: PluginTag[];
  locale?: string;
  canRemember: boolean;
  rights: Right[];
  restricted: boolean;
};
export type PluginStatus = { label: string; tone?: UITag['tone']; detail?: string };
export type UITag = {
  text: string;
  tone?: 'neutral' | 'accent' | 'success' | 'warning' | 'danger';
};
export type UIToast = {
  title: string;
  tone?: 'info' | 'success' | 'warning' | 'danger';
};
export type UIAction = {
  back?: true;
  label: string;
  value?: string;
  copy?: string;
  browse?: string;
  navigate?: string[];
  primary?: boolean;
  danger?: boolean;
  confirm?: string;
};
export type UIMetaField = {
  label: string;
  value?: string;
  copy?: boolean;
  tags?: UITag[];
  progress?: number;
};
export type UIDetailView = {
  title?: string;
  subtitle?: string;
  body?: string;
  code?: boolean;
  metadata?: UIMetaField[];
  actions?: UIAction[];
  toast?: UIToast;
};
export type UIListItem = {
  id?: string;
  title: string;
  subtitle?: string;
  icon?: string;
  tags?: UITag[];
  detail?: UIDetailView;
  action?: UIAction;
  actions?: UIAction[];
};
export type UIListSection = {
  title?: string;
  subtitle?: string;
  items: UIListItem[];
};
export type UIListView = {
  title?: string;
  searchPlaceholder?: string;
  empty?: { title: string; description?: string };
  items?: UIListItem[];
  sections?: UIListSection[];
  actions?: UIAction[];
  toast?: UIToast;
};
export type UIFormField = {
  id: string;
  label: string;
  type: 'text' | 'password' | 'textarea' | 'number' | 'checkbox' | 'select';
  defaultValue?: string;
  placeholder?: string;
  hint?: string;
  required?: boolean;
  options?: Choice[];
};
export type UIFormView = {
  title?: string;
  description?: string;
  fields: UIFormField[];
  submitLabel?: string;
  actions?: UIAction[];
  toast?: UIToast;
};
export type UIGridItem = {
  title: string;
  value?: string;
  subtitle?: string;
  icon?: string;
  tags?: UITag[];
  progress?: number;
  action?: UIAction;
};
export type UIGridView = {
  title?: string;
  columns?: number;
  searchPlaceholder?: string;
  items: UIGridItem[];
  actions?: UIAction[];
  toast?: UIToast;
};
export type UIMediaSlide = {
  title?: string;
  subtitle?: string;
  dataUrl?: string;
  width?: number;
  height?: number;
};
export type ComicPreferences = {
  mode: 'scroll' | 'single' | 'spread';
  direction: 'ltr' | 'rtl';
  fit: 'page' | 'width' | 'height';
};
export type UIMediaView = {
  comicPreferences?: ComicPreferences;
  title?: string;
  subtitle?: string;
  kind?: 'image' | 'comic' | 'video' | 'audio';
  mode?: 'single' | 'scroll';
  current?: number;
  total?: number;
  src?: string;
  slides?: UIMediaSlide[];
  caption?: string;
  metadata?: UIMetaField[];
  actions?: UIAction[];
  toast?: UIToast;
};
export type EbookPosition = { chapter: number; cfi?: string; fraction: number };
export type EbookPreferences = {
  flow: 'paginated' | 'scrolled';
  theme: 'system' | 'light' | 'sepia' | 'dark';
  font: 'serif' | 'sans-serif' | 'monospace';
  fontSize: number;
  lineHeight: number;
  lineWidth: number;
};
export type EbookView = { position?: EbookPosition; preferences?: EbookPreferences };
export type PickPathSpec = {
  title: string;
  description?: string;
  mode: 'directory' | 'file' | 'any';
  multiple?: boolean;
  initialPath?: string[];
  submitLabel?: string;
  cancelLabel?: string;
};
export type CustomViewSpec = {
  title?: string;
  subtitle?: string;
  html: string;
  data?: unknown;
  height?: number;
  actions?: UIAction[];
};
export type UIView = {
  pickPath?: PickPathSpec;
  custom?: CustomViewSpec;
  kind: 'list' | 'detail' | 'form' | 'grid' | 'media' | 'ebook' | 'pickPath' | 'custom';
  list?: UIListView;
  detail?: UIDetailView;
  form?: UIFormView;
  grid?: UIGridView;
  media?: UIMediaView;
  ebook?: EbookView;
};
export type PluginResult = {
  title?: string;
  text?: string;
  copy?: string;
  prompt?: string;
  password?: boolean;
  choices?: Choice[];
  columns?: string[];
  rows?: string[][];
  entries?: Entry[];
  matched?: boolean;
  preventClose?: boolean;
  refresh?: boolean;
  navigate?: string[];
  view?: UIView;
  toast?: UIToast;
};
export type PluginSearchHit = {
  plugin: string;
  pluginName: string;
  title: string;
  subtitle?: string;
  snippet?: string;
  icon?: string;
  path?: string[];
  directory?: boolean;
  value?: string;
};
export type SearchHit = {
  path: string[];
  name: string;
  directory: boolean;
  size: number;
  modified?: number;
  snippet?: string;
};
export type SearchStatus = {
  ready: boolean;
  indexing: boolean;
  indexed: number;
  truncated: boolean;
  updatedAt: number;
  lastError?: string;
};
export type SearchStreamEvent =
  | { type: 'status'; indexing: boolean; indexed: number; scanned: number }
  | { type: 'hits'; hits: SearchHit[]; replace: boolean }
  | {
      type: 'done';
      total: number;
      truncated: boolean;
      truncateReason?: string;
      indexing: boolean;
      indexed: number;
      scanned: number;
      elapsedMs: number;
    }
  | { type: 'error'; error: string };
export type Job = {
  id: string;
  label: string;
  status: string;
  message: string;
  progress: number;
  created: number;
  output?: string[];
  result?: PluginResult;
  hasResult?: boolean;
  plugin?: string;
  retry: boolean;
  operation?: string;
  source?: string[];
  target?: string[];
  completed?: number;
  total?: number;
};
export const message = (e: unknown) => (e instanceof Error ? e.message : '操作失败');
export function saveAs(data: Blob, name: string) {
  const a = document.createElement('a');
  a.href = URL.createObjectURL(data);
  a.download = name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(a.href), 10000);
}
export function size(bytes: number) {
  const i = Math.max(0, Math.min(5, Math.floor(Math.log(bytes || 1) / Math.log(1024))));
  return (
    (bytes / 1024 ** i).toLocaleString('zh-CN', { maximumFractionDigits: i ? 1 : 0 }) +
    ' ' +
    ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'][i]
  );
}
export function mediaURL(
  action: string,
  path: string[],
  extra?: { provider?: string; location?: string; v?: string },
) {
  const params = new URLSearchParams({ path: JSON.stringify(path) });
  if (extra?.provider) params.set('provider', extra.provider);
  if (extra?.location) params.set('location', extra.location);
  if (extra?.v) params.set('v', extra.v);
  return '/api/media/' + action + '?' + params;
}
export async function request(path: string, body: unknown = {}, signal?: AbortSignal) {
  const response = await fetch('/api/' + path, {
    method: 'POST',
    headers: {
      'Content-Type': body instanceof Blob ? 'application/octet-stream' : 'application/json',
      'X-Requested-With': 'XMLHttpRequest',
      'X-Files-Locale': document.documentElement.lang || 'zh-CN',
    },
    body: body instanceof Blob ? body : JSON.stringify(body),
    signal,
    redirect: 'error',
  });
  if (!response.ok) {
    if (response.status === 401 && path !== 'login') window.dispatchEvent(new Event('expired'));
    throw Error((await response.json().catch(() => null))?.error || '请求失败，请稍后重试');
  }
  return response;
}
export async function json<T>(path: string, body: unknown = {}, signal?: AbortSignal): Promise<T> {
  return (await request(path, body, signal)).json();
}
export async function streamNDJSON<T>(
  path: string,
  body: unknown,
  onEvent: (ev: T) => void,
  signal?: AbortSignal,
): Promise<void> {
  const response = await request(path, body, signal);
  let buffer = '';
  const flushLines = (chunk: string, final = false) => {
    buffer += chunk;
    const lines = buffer.split('\n');
    buffer = final ? '' : (lines.pop() ?? '');
    for (const raw of lines) {
      if (signal?.aborted) return;
      const line = raw.trim();
      if (!line) continue;
      onEvent(JSON.parse(line) as T);
    }
  };
  if (!response.body) {
    flushLines(await response.text(), true);
    return;
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let finished = false;
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) {
        finished = true;
        break;
      }
      if (signal?.aborted) return;
      flushLines(decoder.decode(value, { stream: true }));
    }
    if (!signal?.aborted) {
      flushLines(decoder.decode(), true);
    }
  } finally {
    if (!finished) {
      await reader.cancel().catch(() => {});
    }
    reader.releaseLock();
  }
}
