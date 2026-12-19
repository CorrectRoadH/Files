import { render } from 'solid-js/web';
import { createSignal, onMount, onCleanup, Show } from 'solid-js';
import { ArrowRight } from 'lucide-solid';
import { json, type Session } from './api';
import Workspace from './Workspace';
import './style.css';

function App() {
  const [session, setSession] = createSignal<Session>();
  const [error, setError] = createSignal('');
  const [busy, setBusy] = createSignal(true);
  const clear = () => {
    setSession(undefined);
    setError('');
  };
  onMount(async () => {
    window.addEventListener('expired', clear);
    try {
      setSession(await json<Session>('session'));
    } catch (e) {
      if (!(e instanceof Error && e.message === '请登录')) setError(String(e));
    } finally {
      setBusy(false);
    }
  });
  onCleanup(() => window.removeEventListener('expired', clear));
  async function login(event: SubmitEvent) {
    event.preventDefault();
    const form = event.currentTarget as HTMLFormElement;
    const data = new FormData(form);
    setError('');
    setBusy(true);
    try {
      setSession(await json<Session>('login', Object.fromEntries(data)));
    } catch (e) {
      setError((e as Error).message);
    } finally {
      setBusy(false);
    }
  }
  return (
    <Show
      when={session()}
      fallback={
        <main class="login">
          <form onSubmit={login}>
            <h1>
              <img width="30" height="30" src="/files.svg" alt="" /> Files
            </h1>
            <label>
              账号
              <input required name="user" autocomplete="username" />
            </label>
            <label>
              密码
              <input required type="password" name="password" autocomplete="current-password" />
            </label>
            <Show when={error()}>
              <p role="alert">{error()}</p>
            </Show>
            <button class="primary" disabled={busy()}>
              登录 <ArrowRight size={17} />
            </button>
          </form>
        </main>
      }
    >
      {(current) => <Workspace session={current()} update={setSession} logout={clear} />}
    </Show>
  );
}
render(() => <App />, document.getElementById('root')!);
