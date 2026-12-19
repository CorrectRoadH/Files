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
  | 'settings';
export type Action = {
  id: string;
  label: string;
  slots: Slot[];
  kind: 'file' | 'directory' | 'any' | 'background';
  extensions?: string[];
  multiple?: boolean;
  background?: boolean;
  threshold?: number;
};
export type Manifest = {
  id: string;
  name: string;
  version: string;
  description: string;
  permissions: string[];
  provider?: boolean;
  fields?: Field[];
  labelKey?: string;
  page?: string;
  preview?: string[];
  events?: string[];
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
export type Connection = { id: string; label: string; profile: Profile; savedSecret: boolean };
export type Provider = {
  id: string;
  label: string;
  configurable: boolean;
  enabled: boolean;
  importable: boolean;
  writable: boolean;
  manifest?: Manifest;
  revision?: string;
  locations?: Connection[];
};
export type Session = {
  user: string;
  admin: boolean;
  providers: Provider[];
  apps: App[];
  canRemember: boolean;
  rights: Right[];
  restricted: boolean;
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
};
export type Job = {
  id: string;
  label: string;
  status: string;
  message: string;
  progress: number;
  created: number;
  output?: string[];
  result?: PluginResult;
  plugin?: string;
  retry: boolean;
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
export function mediaURL(action: string, path: string[]) {
  return '/api/media/' + action + '?' + new URLSearchParams({ path: JSON.stringify(path) });
}
export async function request(path: string, body: unknown = {}, signal?: AbortSignal) {
  const response = await fetch('/api/' + path, {
    method: 'POST',
    headers: {
      'Content-Type': body instanceof Blob ? 'application/octet-stream' : 'application/json',
      'X-Requested-With': 'XMLHttpRequest',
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
