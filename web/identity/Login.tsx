import { createSignal, onMount, Show } from 'solid-js';
import { json, type Session } from '../api';
import './identity.css';

export default function Login(props: { onLogin: (session: Session) => void }) {
  const [error, setError] = createSignal(
    new URLSearchParams(location.search).get('login') === 'failed'
      ? '单点登录失败，请检查账号绑定'
      : '',
  );
  const [busy, setBusy] = createSignal(false);
  const [oidc, setOidc] = createSignal(false);
  const [requiresSetup, setRequiresSetup] = createSignal(false);
  let user!: HTMLInputElement;
  onMount(() => {
    void json<{ oidc: boolean; requiresSetup?: boolean }>('account/options')
      .then((v) => {
        setOidc(v.oidc);
        setRequiresSetup(!!v.requiresSetup);
      })
      .catch(() => {});
  });
  async function run(action: () => Promise<void>) {
    if (busy()) return;
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  async function passkey() {
    if (!user.reportValidity()) return;
    if (!window.PublicKeyCredential?.parseRequestOptionsFromJSON)
      throw Error('请使用支持通行密钥的新版浏览器和安全连接');
    const options = await json<{ publicKey: PublicKeyCredentialRequestOptionsJSON }>(
      'account/challenge',
      { user: user.value.trim() },
    );
    const key = (await navigator.credentials.get({
      publicKey: PublicKeyCredential.parseRequestOptionsFromJSON(options.publicKey),
    })) as PublicKeyCredential | null;
    if (!key) throw Error('未选择通行密钥');
    await json('account/login-key', { credential: key.toJSON() });
    props.onLogin(await json<Session>('session'));
  }
  return (
    <main class="login identity-login">
      <Show
        when={!requiresSetup()}
        fallback={
          <form
            onSubmit={(e) => {
              e.preventDefault();
              const data = new FormData(e.currentTarget);
              const username = String(data.get('user') ?? '').trim();
              const password = String(data.get('password') ?? '');
              const confirm = String(data.get('confirm') ?? '');
              if (password !== confirm) {
                setError('两次输入的密码不一致');
                return;
              }
              void run(async () => {
                await json('account/setup', { user: username, password });
                setRequiresSetup(false);
                props.onLogin(await json<Session>('session'));
              });
            }}
          >
            <h1>
              <img width="30" height="30" src="/files.svg" alt="" />
              初始化 Files
            </h1>
            <p>创建首个管理员账号，完成后即可开始使用。</p>
            <label>
              管理员账号
              <input required name="user" autocomplete="username" />
            </label>
            <label>
              密码（12–72 字节）
              <input required type="password" name="password" autocomplete="new-password" />
            </label>
            <label>
              确认密码
              <input required type="password" name="confirm" autocomplete="new-password" />
            </label>
            <Show when={error()}>
              <p role="alert">{error()}</p>
            </Show>
            <button class="primary" disabled={busy()}>
              创建管理员并进入
            </button>
          </form>
        }
      >
        <form
          onSubmit={(e) => {
            e.preventDefault();
            const data = Object.fromEntries(new FormData(e.currentTarget));
            void run(async () => props.onLogin(await json<Session>('login', data)));
          }}
        >
          <h1>
            <img width="30" height="30" src="/files.svg" alt="" />
            Files
          </h1>
          <label>
            账号
            <input required name="user" autocomplete="username" ref={user} />
          </label>
          <label>
            密码
            <input required type="password" name="password" autocomplete="current-password" />
          </label>
          <label>
            动态验证码或恢复码（如已开启）
            <input name="code" autocomplete="one-time-code" />
          </label>
          <Show when={error()}>
            <p role="alert">{error()}</p>
          </Show>
          <button class="primary" disabled={busy()}>
            登录
          </button>
          <button type="button" disabled={busy()} onClick={() => run(passkey)}>
            使用通行密钥
          </button>
          <Show when={oidc()}>
            <button
              type="button"
              disabled={busy()}
              onClick={() =>
                run(async () => location.assign((await json<{ url: string }>('account/oidc')).url))
              }
            >
              单点登录
            </button>
          </Show>
        </form>
      </Show>
    </main>
  );
}
