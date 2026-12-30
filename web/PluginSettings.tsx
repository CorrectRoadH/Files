import { createEffect, createMemo, createSignal, For, onCleanup, Show, type JSX } from 'solid-js';
import { Check, Cloud, Lock, Plus, Server, Shield, ShieldCheck, Trash2 } from 'lucide-solid';
import {
  json,
  message,
  type App,
  type Connection,
  type Entry,
  type PluginStatus,
  type Profile,
  type Provider,
  type Session,
  type ScheduleConfig,
} from './api';
import { AppIcon, Modal } from './ui';
import { grantLabel } from './Catalog';

export type Remote = { provider: Provider; location: Connection; secrets: Profile };

const NO_AUTOFILL = {
  autocomplete: 'off' as const,
  'data-1p-ignore': 'true',
  'data-lpignore': 'true',
  'data-bwignore': 'true',
};

function ScheduleSettings(props: { app: App }) {
  const [configs, setConfigs] = createSignal<ScheduleConfig[]>([]);
  const [loading, setLoading] = createSignal(true);
  const [error, setError] = createSignal('');
  const target = () => ({ plugin: props.app.id, revision: props.app.revision });
  createEffect(() => {
    const plugin = target();
    const controller = new AbortController();
    setLoading(true);
    setError('');
    void json<ScheduleConfig[]>('plugins/schedules', plugin, controller.signal).then(
      (value) => { if (!controller.signal.aborted) setConfigs(value); },
      (error) => { if (!controller.signal.aborted) setError(message(error)); },
    ).finally(() => { if (!controller.signal.aborted) setLoading(false); });
    onCleanup(() => controller.abort());
  });
  return (
    <section class="panel stack" aria-label="定时任务">
      <h3>定时任务</h3>
      <Show when={loading()}><p role="status">正在加载…</p></Show>
      <Show when={error()}><p role="alert">{error()}</p></Show>
      <For each={configs()}>
        {(config) => {
          const [cron, setCron] = createSignal(config.cron);
          const [enabled, setEnabled] = createSignal(config.enabled);
          const [saved, setSaved] = createSignal(config);
          const [busy, setBusy] = createSignal(false);
          const [notice, setNotice] = createSignal('');
          const [problem, setProblem] = createSignal('');
          let controller: AbortController | undefined;
          onCleanup(() => controller?.abort());
          const dirty = () => cron() !== saved().cron || enabled() !== saved().enabled;
          async function mutate(run: boolean) {
            controller = new AbortController();
            const { signal } = controller;
            setBusy(true);
            setNotice('');
            setProblem('');
            const body = { ...target(), id: config.id };
            try {
              if (run) {
                await json('plugins/schedule-run', body, signal);
                if (!signal.aborted) setNotice('试跑完成');
              } else {
                const result = await json<ScheduleConfig[]>('plugins/schedule-save',
                  { ...body, cron: cron(), enabled: enabled() }, signal);
                const current = result.find((entry) => entry.id === config.id);
                if (!signal.aborted && current) {
                  setSaved(current);
                  setCron(current.cron);
                  setEnabled(current.enabled);
                  setNotice('已保存');
                }
              }
            } catch (error) {
              if (!signal.aborted) setProblem(message(error));
            } finally {
              if (!signal.aborted) setBusy(false);
            }
          }
          return (
            <form class="stack" aria-label={config.label} onSubmit={(event) => {
              event.preventDefault();
              if (dirty() && !busy()) void mutate(false);
            }}>
              <h4>{config.label}</h4>
              <Show when={config.description}><p>{config.description}</p></Show>
              <label>
                <input type="checkbox" checked={enabled()} disabled={busy()}
                  onChange={(event) => setEnabled(event.currentTarget.checked)} />
                启用定时任务
              </label>
              <label>
                Cron（UTC，分 时 日 月 周）
                <input required maxlength={128} spellcheck={false} disabled={busy()}
                  value={cron()} onInput={(event) => setCron(event.currentTarget.value)} />
              </label>
              <div class="actions">
                <button type="submit" class="primary" disabled={busy() || !dirty()}>保存定时设置</button>
                <button type="button" class="secondary" disabled={busy()} onClick={() => void mutate(true)}>
                  立即试跑一次
                </button>
              </div>
              <Show when={problem()}><p role="alert">{problem()}</p></Show>
              <Show when={notice()}><p role="status">{notice()}</p></Show>
            </form>
          );
        }}
      </For>
    </section>
  );
}

export default function PluginSettings(props: {
  app: App;
  provider: Provider;
  session: Session;
  initial?: string;
  actions?: JSX.Element;
  actionRevision: number;
  update: (session: Session) => void;
  connected: (remote: Remote, entries: Entry[]) => void;
}) {
  const isVault = () => props.app.permissions.includes('storage.vault');
  const hasActions = () => props.app.actions?.some((action) => action.slots.includes('settings'));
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
  const defaultFields = () => fields().filter((f) => f.type !== 'password' && f.default !== undefined);
  const [status, setStatus] = createSignal<PluginStatus | null>(null);
  const [statusError, setStatusError] = createSignal('');
  const [statusRefresh, setStatusRefresh] = createSignal(0);
  const [selected, setSelected] = createSignal(first()?.id || '');
  const [profile, setProfile] = createSignal<Profile>({ ...defaults(), ...first()?.profile });
  const [passwords, setPasswords] = createSignal<Profile>({});
  const [label, setLabel] = createSignal(first()?.label || '');
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal('');
  const [notice, setNotice] = createSignal('');
  const [remove, setRemove] = createSignal(false);
  const [creating, setCreating] = createSignal(false);
  const [newDir, setNewDir] = createSignal('');
  const [newName, setNewName] = createSignal('vault.hc');
  const [newSizeMB, setNewSizeMB] = createSignal('64');
  const [newLabel, setNewLabel] = createSignal('');
  const [newPass, setNewPass] = createSignal('');
  const [newPassConfirm, setNewPassConfirm] = createSignal('');

  const current = createMemo(() => conn().find((x) => x.id === selected()));
  const reusable = createMemo(
    () =>
      props.session.canRemember &&
      current()?.savedSecret &&
      Object.entries(profile()).every(([k, v]) => (current()?.profile[k] || '') === (v || '')),
  );

  let ctrl: AbortController | undefined;
  createEffect(() => {
    const app = props.app;
    props.actionRevision;
    statusRefresh();
    const controller = new AbortController();
    void json<PluginStatus | null>(
      'providers/' + app.id + '/status',
      { revision: app.revision, id: selected() },
      controller.signal,
    ).then((value) => {
      if (controller.signal.aborted) return;
      setStatusError('');
      setStatus(value);
    }).catch((e) => {
      if (controller.signal.aborted) return;
      setStatus(null);
      setStatusError(message(e));
    });
    onCleanup(() => controller.abort());
  });

  function restoreDefaults() {
    setProfile((previous) => ({
      ...previous,
      ...Object.fromEntries(defaultFields().map((f) => [f.key, f.default!])),
    }));
    setError('');
    setNotice('已填入默认值，保存后生效');
  }

  function load(l?: Connection) {
    ctrl?.abort();
    setBusy(false);
    setPasswords({});
    setSelected(l?.id || '');
    setProfile({ ...defaults(), ...l?.profile });
    setLabel(l?.label || '');
    setNotice('');
    setError('');
  }
  function field(key: string, value: string) {
    setProfile({ ...profile(), [key]: value });
  }

  async function refreshSession(signal?: AbortSignal) {
    const session = await json<Session>('session', {}, signal);
    if (signal?.aborted) return undefined;
    props.update(session);
    return session.providers.find(
      (p) => p.id === props.app.id && p.revision === props.app.revision,
    );
  }

  async function submit(mode: 'save' | 'connect' | 'forget' | 'unmount') {
    ctrl?.abort();
    ctrl = new AbortController();
    const { signal } = ctrl;
    setBusy(true);
    setNotice('');
    setError('');
    const secrets = Object.fromEntries(Object.entries(passwords()).filter(([, value]) => !!value));
    const remember = props.session.canRemember;
    try {
      const base = 'providers/' + props.app.id + '/';
      const body =
        mode === 'forget' || mode === 'unmount'
          ? { id: selected(), revision: props.app.revision }
          : {
              id: selected(),
              label: label().trim(),
              profile: profile(),
              revision: props.app.revision,
              secrets,
              remember,
            };
      const response = await json<Connection | { location: Connection; entries: Entry[] } | boolean>(
        base + mode,
        body,
        signal,
      );
      const provider = await refreshSession(signal);
      if (signal.aborted) return;
      if (!provider) throw Error('插件已变更，请刷新页面');
      setPasswords({});
      setStatusRefresh((n) => n + 1);
      if (mode === 'connect' && typeof response === 'object' && response && 'location' in response) {
        props.connected(
          {
            provider,
            location: response.location,
            secrets: response.location.savedSecret ? {} : secrets,
          },
          response.entries,
        );
      } else if (mode === 'unmount') {
        load(provider.locations?.find((l) => l.id === selected()));
        setNotice('加密卷已锁定并卸载');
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

  async function createVault(e: SubmitEvent) {
    e.preventDefault();
    if (!newPass() || newPass() !== newPassConfirm()) {
      setError('两次输入的加密卷密码不一致');
      return;
    }
    const cleanName = newName().trim();
    if (!cleanName) {
      setError('请输入卷文件名');
      return;
    }
    const dirParts = newDir()
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);
    const fullPath = [...dirParts, cleanName];
    const sizeMB = Number(newSizeMB());
    if (!Number.isFinite(sizeMB) || sizeMB < 4 || sizeMB > 16384) {
      setError('卷大小需在 4 MiB 到 16384 MiB 之间');
      return;
    }
    ctrl?.abort();
    ctrl = new AbortController();
    const { signal } = ctrl;
    setBusy(true);
    setError('');
    try {
      const response = await json<{ location: Connection; entries: Entry[] }>(
        'providers/' + props.app.id + '/create',
        {
          revision: props.app.revision,
          path: fullPath,
          size: Math.round(sizeMB) * 1024 * 1024,
          label: newLabel().trim() || cleanName.replace(/\.(hc|tc|vc)$/i, ''),
          secrets: { password: newPass() },
          remember: props.session.canRemember,
        },
        signal,
      );
      const provider = await refreshSession(signal);
      if (signal.aborted || !provider) return;
      const pw = newPass();
      setCreating(false);
      setNewPass('');
      setNewPassConfirm('');
      props.connected(
        {
          provider,
          location: response.location,
          secrets: response.location.savedSecret ? {} : { password: pw },
        },
        response.entries,
      );
    } catch (err) {
      if (!signal.aborted) setError(message(err));
    } finally {
      if (!signal.aborted) setBusy(false);
    }
  }

  onCleanup(() => {
    ctrl?.abort();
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
        <Show when={status()}>
          {(state) => (
            <div class="plugin-connection-status" role="status">
              <span class={'pui-tag tone-' + (state().tone || 'neutral')}>{state().label}</span>
              <Show when={state().detail}><small>{state().detail}</small></Show>
            </div>
          )}
        </Show>
        <Show when={statusError()}><p role="alert">{statusError()}</p></Show>
        <p>{props.app.description}</p>
        <div class="badges">
          <For each={props.app.permissions}>{(v) => <span>{grantLabel(v)}</span>}</For>
        </div>
      </div>
      <Show when={hasActions()}>
        <section class="panel plugin-settings-actions" aria-label="账号与操作">
          <h3>账号与操作</h3>
          <div class="actions">{props.actions}</div>
        </section>
      </Show>
      <Show when={!!props.app.schedules?.length && props.app} keyed>
        {(app) => <ScheduleSettings app={app} />}
      </Show>
      <div class="settings-body">
        <Show when={props.app.provider}>
          <div class="locations">
            <div class="line">
              <h3>{isVault() ? '我的加密卷' : '我的连接'}</h3>
              <div class="loc-actions">
                <Show when={isVault() && props.provider.writable}>
                  <button
                    type="button"
                    class="primary-soft"
                    onClick={() => {
                      setError('');
                      setCreating(true);
                    }}
                  >
                    <Shield />
                    新建卷
                  </button>
                </Show>
                <button type="button" onClick={() => load()}>
                  <Plus />
                  {isVault() ? '挂载已有' : '添加连接'}
                </button>
              </div>
            </div>
            <For
              each={conn()}
              fallback={
                <small>
                  {isVault()
                    ? '创建或挂载加密卷后，会直接出现在左侧栏的位置列表中。'
                    : '连接成功后会自动保存并显示在左侧栏的位置列表中。'}
                </small>
              }
            >
              {(l) => (
                <button
                  type="button"
                  classList={{ active: selected() === l.id }}
                  onClick={() => load(l)}
                >
                  <Show when={isVault()} fallback={<Server />}>
                    <Show when={l.mounted} fallback={<Shield />}>
                      <ShieldCheck />
                    </Show>
                  </Show>
                  <span>{l.label}</span>
                  <Show when={l.mounted}>
                    <small>已挂载</small>
                  </Show>
                  <Show when={!l.mounted && l.savedSecret}>
                    <small>已保存</small>
                  </Show>
                </button>
              )}
            </For>
          </div>
        </Show>
        <form
          class="settings-form"
          {...NO_AUTOFILL}
          onSubmit={(e) => {
            e.preventDefault();
            void submit(props.app.provider ? 'connect' : 'save');
          }}
        >
          <fieldset disabled={busy()}>
            <h3>
              {props.app.provider
                ? isVault()
                  ? current()
                    ? '加密卷设置'
                    : '挂载加密卷'
                  : current()
                    ? '连接设置'
                    : '新建连接'
                : '插件设置'}
            </h3>
            <Show when={props.app.provider}>
              <label>
                显示名称
                <input
                  name="cfg_display_label"
                  value={label()}
                  maxlength="128"
                  placeholder="可选，显示在左侧栏"
                  {...NO_AUTOFILL}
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
                            name={'cfg_' + f.key}
                            data-field={f.key}
                            required={f.required && !(f.type === 'password' && reusable())}
                            value={
                              f.type === 'password'
                                ? passwords()[f.key] || ''
                                : profile()[f.key] || ''
                            }
                            placeholder={
                              f.type === 'password' && reusable()
                                ? '已加密保存，留空即可直接连接'
                                : f.hint
                            }
                            {...NO_AUTOFILL}
                            onInput={(e) => {
                              if (f.type === 'password') {
                                setPasswords({ ...passwords(), [f.key]: e.currentTarget.value });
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
            <Show when={fields().some((f) => f.type === 'password') && !props.session.canRemember}>
              <small>服务端未配置主密钥（FILES_MASTER_KEY），密码仅用于本次会话。</small>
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
                <Show when={!props.app.provider && defaultFields().length}>
                  <button type="button" class="secondary" onClick={restoreDefaults}>恢复默认</button>
                </Show>
                <Show when={props.app.provider && current()}>
                  <Show when={isVault() && current()?.mounted}>
                    <button
                      class="secondary"
                      type="button"
                      onClick={() => void submit('unmount')}
                    >
                      <Lock />
                      锁定并卸载
                    </button>
                  </Show>
                  <button class="subtle-danger" type="button" onClick={() => setRemove(true)}>
                    <Trash2 />
                    移除
                  </button>
                </Show>
                <button class="primary">
                  <Show when={props.app.provider} fallback="保存设置">
                    <Show when={isVault()} fallback={<Cloud />}>
                      <ShieldCheck />
                    </Show>
                    {busy()
                      ? isVault()
                        ? '正在挂载…'
                        : '正在连接…'
                      : isVault()
                        ? '挂载并打开'
                        : '连接并浏览'}
                  </Show>
                </button>
              </div>
            </Show>
          </fieldset>
        </form>
      </div>
      <Show when={remove()}>
        <Modal title={isVault() ? '移除加密卷' : '移除连接'} onClose={() => setRemove(false)}>
          <div class="stack">
            <p>
              {isVault()
                ? `移除 ${current()?.label} 的挂载记录并卸载，原始 .hc 文件不会被删除。`
                : `移除 ${current()?.label} 及其已保存的凭据，远程文件不受影响。`}
            </p>
            <div class="actions">
              <button type="button" onClick={() => setRemove(false)}>
                取消
              </button>
              <button
                type="button"
                class="danger"
                disabled={busy()}
                onClick={() => void submit('forget')}
              >
                确认移除
              </button>
            </div>
          </div>
        </Modal>
      </Show>
      <Show when={creating()}>
        <Modal title="新建 VeraCrypt 加密卷" onClose={() => setCreating(false)}>
          <form class="stack" {...NO_AUTOFILL} onSubmit={(e) => void createVault(e)}>
            <label>
              保存目录（留空为根目录）
              <input
                value={newDir()}
                placeholder="例如 HDD-Storage 或 Documents"
                {...NO_AUTOFILL}
                onInput={(e) => setNewDir(e.currentTarget.value)}
              />
            </label>
            <label>
              卷文件名
              <input
                required
                value={newName()}
                placeholder="例如 secret.hc"
                {...NO_AUTOFILL}
                onInput={(e) => setNewName(e.currentTarget.value)}
              />
            </label>
            <label>
              卷大小（MiB）
              <select value={newSizeMB()} onChange={(e) => setNewSizeMB(e.currentTarget.value)}>
                <option value="16">16 MiB</option>
                <option value="64">64 MiB</option>
                <option value="256">256 MiB</option>
                <option value="1024">1 GiB</option>
                <option value="4096">4 GiB</option>
              </select>
            </label>
            <label>
              左侧栏显示名称（可选）
              <input
                value={newLabel()}
                placeholder="默认使用文件名"
                {...NO_AUTOFILL}
                onInput={(e) => setNewLabel(e.currentTarget.value)}
              />
            </label>
            <label>
              卷密码
              <input
                type="password"
                required
                value={newPass()}
                placeholder="建议使用高强度密码"
                {...NO_AUTOFILL}
                onInput={(e) => setNewPass(e.currentTarget.value)}
              />
            </label>
            <label>
              确认密码
              <input
                type="password"
                required
                value={newPassConfirm()}
                placeholder="再次输入密码"
                {...NO_AUTOFILL}
                onInput={(e) => setNewPassConfirm(e.currentTarget.value)}
              />
            </label>
            <small>使用标准 AES-256-XTS + PBKDF2-SHA512 与 FAT 文件系统，与桌面版 VeraCrypt 完全互通。</small>
            <Show when={error()}>
              <p role="alert">{error()}</p>
            </Show>
            <div class="actions">
              <button type="button" onClick={() => setCreating(false)}>
                取消
              </button>
              <button class="primary" disabled={busy()}>
                {busy() ? '正在创建并挂载…' : '创建并挂载'}
              </button>
            </div>
          </form>
        </Modal>
      </Show>
    </div>
  );
}
