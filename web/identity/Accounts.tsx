import { createSignal, onMount, For, Show } from 'solid-js';
import { json, type Session } from '../api';
import Admin from './Admin';
import './identity.css';

type Overview = {
  totp: boolean;
  configured: boolean;
  remaining: number;
  keys: string[];
  tokens: { id: string; label: string; expires: number }[];
};

export default function Accounts(props: { session: Session }) {
  const [overview, setOverview] = createSignal<Overview>();
  const [busy, setBusy] = createSignal(false);
  const [message, setMessage] = createSignal('');
  const [secret, setSecret] = createSignal('');
  const [token, setToken] = createSignal('');
  const [codes, setCodes] = createSignal<string[]>([]);
  const [admin, setAdmin] = createSignal(false);
  let password!: HTMLInputElement;
  let code!: HTMLInputElement;
  const logout = () => window.dispatchEvent(new Event('expired'));
  async function refresh() {
    setOverview(await json<Overview>('account/list'));
  }
  async function run(fn: () => Promise<void>) {
    if (busy()) return;
    setBusy(true);
    setMessage('');
    setToken('');
    try {
      await fn();
    } catch (e) {
      setMessage((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  onMount(() => void run(refresh));
  async function change(op: string, extra: Record<string, string> = {}) {
    let ok = false;
    await run(async () => {
      const current = password.value;
      const verification = code.value;
      if (['password', 'token', 'register', 'totp-start', 'totp-disable'].includes(op) && !current)
        throw Error('请先填写当前密码');
      const result = await json<{
        secret?: string;
        token?: string;
        codes?: string[];
        publicKey?: PublicKeyCredentialCreationOptionsJSON;
      }>('account/' + op, { current, code: verification, ...extra });
      password.value = '';
      code.value = '';
      if (op === 'totp-confirm') setSecret('');
      ok = true;
      if (result.codes) {
        setCodes(result.codes);
        return;
      }
      if (['password', 'logout-all', 'totp-disable'].includes(op)) {
        logout();
        return;
      }
      if (result.secret) {
        setSecret(result.secret);
        return;
      }
      if (result.token) setToken(result.token);
      if (result.publicKey) {
        if (!window.PublicKeyCredential?.parseCreationOptionsFromJSON)
          throw Error('请使用支持通行密钥的新版浏览器和安全连接');
        const key = (await navigator.credentials.create({
          publicKey: PublicKeyCredential.parseCreationOptionsFromJSON(result.publicKey),
        })) as PublicKeyCredential | null;
        if (!key) throw Error('未创建通行密钥');
        await json('account/save-key', { credential: key.toJSON() });
      }
      setMessage('已保存');
      await refresh();
    });
    return ok;
  }
  return (
    <div class="id-panel">
      <Show
        when={codes().length}
        fallback={
          <>
            <div class="id-row">
              <h2>{props.session.user}</h2>
              <Show when={props.session.admin}>
                <button
                  disabled={busy()}
                  onClick={() => {
                    setAdmin(!admin());
                    setSecret('');
                    setToken('');
                    setMessage('');
                  }}
                >
                  {admin() ? '返回账号' : '用户、组和活动'}
                </button>
              </Show>
            </div>
            <Show when={message()}>
              <p role="status">{message()}</p>
            </Show>
            <Show
              when={admin()}
              fallback={
                <Show when={overview()}>
                  {(data) => (
                    <fieldset disabled={busy()}>
                      <div class="id-card">
                        <h3>验证身份</h3>
                        <label>
                          更改密码、设置双重验证或添加凭据前，请输入当前密码
                          <input ref={password} type="password" autocomplete="current-password" />
                        </label>
                        <label>
                          动态验证码或恢复码
                          <input ref={code} autocomplete="one-time-code" />
                        </label>
                      </div>
                      <div class="id-card">
                        <h3>双重验证</h3>
                        <p>适用于密码登录。变更后会撤销所有会话与 API 令牌。</p>
                        <Show when={!data().configured}>
                          <p>请配置 FILES_MASTER_KEY（32 字节密钥的 Base64 编码）。</p>
                        </Show>
                        <Show
                          when={data().totp}
                          fallback={
                            <Show
                              when={secret()}
                              fallback={
                                <button
                                  disabled={!data().configured}
                                  onClick={() => change('totp-start')}
                                >
                                  设置验证器
                                </button>
                              }
                            >
                              <p>在验证器中输入此密钥，再在上方填写动态验证码。</p>
                              <code>{secret()}</code>
                              <button onClick={() => change('totp-confirm')}>验证并开启</button>
                            </Show>
                          }
                        >
                          <p>已开启，剩余 {data().remaining} 个恢复码</p>
                          <button
                            onClick={() => {
                              if (confirm('确定关闭双重验证并退出全部登录会话吗？'))
                                void change('totp-disable');
                            }}
                          >
                            关闭并退出登录
                          </button>
                        </Show>
                      </div>
                      <div class="id-card">
                        <h3>通行密钥</h3>
                        <For each={data().keys}>
                          {(id) => (
                            <div class="id-row">
                              <code>{id.slice(0, 16)}…</code>
                              <button
                                onClick={() => {
                                  if (confirm('确定移除此通行密钥吗？'))
                                    void change('remove-key', { id });
                                }}
                              >
                                移除
                              </button>
                            </div>
                          )}
                        </For>
                        <button onClick={() => change('register')}>添加通行密钥</button>
                      </div>
                      <div class="id-card">
                        <h3>API 令牌</h3>
                        <For each={data().tokens}>
                          {(t) => (
                            <div class="id-row">
                              <span>
                                {t.label} · {new Date(t.expires * 1000).toLocaleDateString()} 到期
                              </span>
                              <button
                                onClick={() => {
                                  if (confirm(`确定撤销令牌「${t.label}」吗？`))
                                    void change('revoke', { id: t.id });
                                }}
                              >
                                撤销
                              </button>
                            </div>
                          )}
                        </For>
                        <form
                          onSubmit={(e) => {
                            e.preventDefault();
                            const form = e.currentTarget;
                            void change('token', {
                              label: String(new FormData(form).get('label')),
                            }).then(() => {
                              if (token()) form.reset();
                            });
                          }}
                        >
                          <input
                            required
                            name="label"
                            placeholder="令牌名称"
                            aria-label="令牌名称"
                          />
                          <button>创建 90 天令牌</button>
                        </form>
                        <Show when={token()}>
                          <p>请立即保存，令牌仅显示一次。</p>
                          <code>{token()}</code>
                        </Show>
                      </div>
                      <div class="id-card">
                        <h3>密码和会话</h3>
                        <p>修改密码或退出全部设备会撤销所有 API 令牌。</p>
                        <form
                          onSubmit={(e) => {
                            e.preventDefault();
                            const f = e.currentTarget;
                            void change('password', {
                              password: String(new FormData(f).get('password')),
                            }).then((ok) => {
                              if (ok) f.reset();
                            });
                          }}
                        >
                          <input
                            required
                            type="password"
                            name="password"
                            autocomplete="new-password"
                            placeholder="新密码（12–72 字节）"
                            aria-label="新密码"
                          />
                          <button>修改密码</button>
                        </form>
                        <button
                          onClick={() => {
                            if (confirm('确定退出全部设备并撤销所有 API 令牌吗？'))
                              void change('logout-all');
                          }}
                        >
                          退出全部设备
                        </button>
                      </div>
                    </fieldset>
                  )}
                </Show>
              }
            >
              <Admin user={props.session.user} logout={logout} />
            </Show>
          </>
        }
      >
        <h3>保存一次性恢复码</h3>
        <p>每个恢复码只能使用一次。请离线保存，离开后无法再次查看。</p>
        <For each={codes()}>{(v) => <code>{v}</code>}</For>
        <button class="primary" onClick={logout}>
          已保存，重新登录
        </button>
      </Show>
    </div>
  );
}
