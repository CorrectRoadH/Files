export type Profile = { host: string; port: number; share: string; user: string; domain: string };
export type Entry = { name: string; directory: boolean; size: number };
export type Provider = {
  id: string;
  label: string;
  configurable: boolean;
  profile?: Profile;
  enabled: boolean;
  importable: boolean;
};
export type Session = { user: string; admin: boolean; providers: Provider[] };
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
