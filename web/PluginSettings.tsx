import { createMemo, createSignal, For, onCleanup, Show, type JSX } from 'solid-js';
import { Check, Cloud, Plus, Server, Trash2 } from 'lucide-solid';
import {
  json,
  message,
  type App,
  type Connection,
  type Entry,
  type Profile,
  type Provider,
  type Session,
} from './api';
import { AppIcon, Modal } from './ui';
import { grantLabel } from './Catalog';

export type Remote = { provider: Provider; location: Connection; secrets: Profile };
export default function PluginSettings(props: {
  app: App;
  provider: Provider;
  session: Session;
  initial?: string;
  actions?: JSX.Element;
  update: (session: Session) => void;
  connected: (remote: Remote, entries: Entry[]) => void;
}) {
  const fields = () => props.app.fields || [];
  const conn = () => props.provider.locations || [];
  const first = () =>
    conn().find((l) => l.id === props.initial) || (!props.initial ? conn()[0] : undefined);
  const defaults = () =>
    Object.fromEntries(
      fields()
        .filter((f) => f.type !== 'password')
        .map((f) => [f.key, f.default || '']),
    );
  const [selected, setSelected] = createSignal(first()?.id || '');
  const [profile, setProfile] = createSignal<Profile>({ ...defaults(), ...first()?.profile });
  const [passwords, setPasswords] = createSignal<Profile>({});
  const [label, setLabel] = createSignal(first()?.label || '');
  const [remember, setRemember] = createSignal(!!first()?.savedSecret);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [remove, setRemove] = createSignal(false);
  const current = createMemo(() => conn().find((x) => x.id === selected()));
  const reusable = createMemo(
    () =>
      remember() &&
      current()?.savedSecret &&
      Object.entries(profile()).every(([k, v]) => current()?.profile[k] === v),
  );
  let ctrl: AbortController | undefined;
  let form!: HTMLFormElement;
  function load(l?: Connection) {
    ctrl?.abort();
    setBusy(false);
    setPasswords({});
    setSelected(l?.id || '');
    setProfile({ ...defaults(), ...l?.profile });
    setLabel(l?.label || '');
    setRemember(!!l?.savedSecret);
    setNotice('');
    setError('');
  }
  function field(key: string, value: string) {
    setProfile({ ...profile(), [key]: value });
  }
  async function submit(mode: 'save' | 'connect' | 'forget') {
    ctrl?.abort();
    ctrl = new AbortController();
    const { signal } = ctrl;
    setBusy(true);
    setNotice('');
    setError('');
    const secrets = Object.fromEntries(Object.entries(passwords()).filter(([, value]) => !!value));
    try {
      const base = 'providers/' + props.app.id + '/';
      const body = {
        id: selected(),
        label: label().trim(),
        profile: profile(),
        revision: props.app.revision,
        secrets,
        remember: remember(),
      };
      const response = await json<Connection | { location: Connection; entries: Entry[] }>(
        base + mode,
        mode === 'forget' ? { id: selected(), revision: props.app.revision } : body,
        signal,
      );
      const session = await json<Session>('session', {}, signal);
      if (signal.aborted) return;
      const provider = session.providers.find(
        (p) => p.id === props.app.id && p.revision === props.app.revision,
      );
      if (!provider) throw Error('插件已变更，请刷新页面');
      props.update(session);
      setPasswords({});
      if (mode === 'connect' && 'location' in response) {
        props.connected(
          {
            provider,
            location: response.location,
            secrets: response.location.savedSecret ? {} : secrets,
          },
          response.entries,
        );
      } else {
        load(mode === 'forget' ? provider.locations?.[0] : (response as Connection));
        setNotice(mode === 'forget' ? '连接已移除' : '设置已保存');
      }
    } catch (e) {
      if (!signal.aborted) setError(message(e));
    } finally {
      if (!signal.aborted) setBusy(false);
      setRemove(false);
    }
  }
  let timeout: number | undefined;
  function idle() {
    clearTimeout(timeout);
    timeout = window.setTimeout(() => setPasswords({}), 300000);
  }
  onCleanup(() => {
    ctrl?.abort();
    clearTimeout(timeout);
    setPasswords({});
  });
  return (
    <div class="plugin-config">
      <div class="config-about">
        <div class="app-heading">
          <AppIcon app={props.app} />
          <div>
            <h3>{props.app.name}</h3>
            <small>v{props.app.version} · 已启用</small>
          </div>
        </div>
        <p>{props.app.description}</p>
        <div class="badges">
          <For each={props.app.permissions}>{(v) => <span>{grantLabel(v)}</span>}</For>
        </div>
      </div>
      <div class="settings-body">
        <Show when={props.app.provider}>
          <div class="locations">
            <div class="line">
              <h3>我的连接</h3>
              <button onClick={() => load()}>
                <Plus />
                添加连接
              </button>
            </div>
            <For each={conn()} fallback={<small>保存后，连接会显示在侧栏的位置列表中。</small>}>
              {(l) => (
                <button classList={{ active: selected() === l.id }} onClick={() => load(l)}>
                  <Server />
                  <span>{l.label}</span>
                  <Show when={l.savedSecret}>
                    <small>已加密</small>
                  </Show>
                </button>
              )}
            </For>
          </div>
        </Show>
        <form
          ref={form}
          class="settings-form"
          onSubmit={(e) => {
            e.preventDefault();
            void submit(props.app.provider ? 'connect' : 'save');
          }}
        >
          <fieldset disabled={busy()}>
            <h3>{props.app.provider ? (current() ? '连接设置' : '新建连接') : '插件设置'}</h3>
            <Show when={props.app.provider}>
              <label>
                显示名称
                <input
                  value={label()}
                  maxlength="128"
                  placeholder="可选，显示在左侧栏"
                  onInput={(e) => setLabel(e.currentTarget.value)}
                />
              </label>
            </Show>
            <For each={fields()}>
              {(f) => (
                <label classList={{ inline: f.type === 'checkbox' }}>
                  {f.label}
                  <Show
                    when={f.type === 'select'}
                    fallback={
                      <Show
                        when={f.type === 'checkbox'}
                        fallback={
                          <input
                            type={f.type}
                            name={f.key}
                            required={f.required && !(f.type === 'password' && reusable())}
                            value={
                              f.type === 'password'
                                ? passwords()[f.key] || ''
                                : profile()[f.key] || ''
                            }
                            placeholder={
                              f.type === 'password' && reusable()
                                ? '已加密保存，留空即可使用'
                                : f.hint
                            }
                            autocomplete={f.type === 'password' ? 'new-password' : 'off'}
                            onInput={(e) => {
                              if (f.type === 'password') {
                                setPasswords({ ...passwords(), [f.key]: e.currentTarget.value });
                                idle();
                              } else field(f.key, e.currentTarget.value);
                            }}
                          />
                        }
                      >
                        <input
                          type="checkbox"
                          checked={profile()[f.key] === 'true'}
                          onChange={(e) => field(f.key, String(e.currentTarget.checked))}
                        />
                      </Show>
                    }
                  >
                    <select
                      required={f.required}
                      value={profile()[f.key]}
                      onChange={(e) => field(f.key, e.currentTarget.value)}
                    >
                      <For each={f.options}>
                        {(o) => <option value={o.value}>{o.label}</option>}
                      </For>
                    </select>
                  </Show>
                  <Show when={f.hint}>
                    <small>{f.hint}</small>
                  </Show>
                </label>
              )}
            </For>
            <Show when={fields().some((f) => f.type === 'password')}>
              <Show
                when={props.session.canRemember}
                fallback={<small>未配置加密密钥，密码只用于本次连接。</small>}
              >
                <label class="inline">
                  <input
                    type="checkbox"
                    checked={remember()}
                    onChange={(e) => setRemember(e.currentTarget.checked)}
                  />
                  加密保存登录凭据
                </label>
              </Show>
              <small>临时密码在离开位置、退出登录或闲置 5 分钟后清除。</small>
            </Show>
            <Show when={error()}>
              <p role="alert">{error()}</p>
            </Show>
            <Show when={notice()}>
              <p class="notice">
                <Check />
                {notice()}
              </p>
            </Show>
            <Show when={fields().length} fallback={<p>此插件无需额外配置。</p>}>
              <div class="actions">
                <Show when={props.app.provider}>
                  <Show when={current()}>
                    <button class="subtle-danger" type="button" onClick={() => setRemove(true)}>
                      <Trash2 />
                      移除连接
                    </button>
                  </Show>
                  <button
                    class="secondary"
                    type="button"
                    onClick={() => {
                      const controls = Array.from(
                        form.querySelectorAll<HTMLInputElement | HTMLSelectElement>(
                          'input, select',
                        ),
                      );
                      for (const el of controls) {
                        if (el.type === 'password' && !remember()) continue;
                        if (!el.reportValidity()) return;
                      }
                      void submit('save');
                    }}
                    disabled={
                      remember() &&
                      !reusable() &&
                      fields().some(
                        (f) => f.type === 'password' && f.required && !passwords()[f.key],
                      )
                    }
                  >
                    仅保存
                  </button>
                </Show>
                <button class="primary">
                  <Show when={props.app.provider} fallback="保存设置">
                    <Cloud />
                    {busy() ? '正在连接…' : '连接并浏览'}
                  </Show>
                </button>
              </div>
            </Show>
          </fieldset>
          {props.actions}
        </form>
      </div>
      <Show when={remove()}>
        <Modal title="移除连接" onClose={() => setRemove(false)}>
          <div class="stack">
            <p>移除 {current()?.label} 及其已保存的凭据，远程文件不受影响。</p>
            <div class="actions">
              <button onClick={() => setRemove(false)}>取消</button>
              <button class="danger" disabled={busy()} onClick={() => void submit('forget')}>
                确认移除
              </button>
            </div>
          </div>
        </Modal>
      </Show>
    </div>
  );
}
