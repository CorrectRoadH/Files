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
  let user!: HTMLInputElement;
  onMount(() => {
    void json<{ oidc: boolean }>('account/options')
      .then((v) => setOidc(v.oidc))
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
    </main>
  );
}
