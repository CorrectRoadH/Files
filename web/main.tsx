import { render } from 'solid-js/web';
import { createSignal, onMount, onCleanup, Show } from 'solid-js';
import { json, message, type Session } from './api';
import Login from './identity/Login';
import Workspace from './Workspace';
import { initTheme } from './theme';
import './style.css';

initTheme();

function App() {
  const [session, setSession] = createSignal<Session>();
  const [ready, setReady] = createSignal(false);
  const [error, setError] = createSignal('');
  const clear = () => {
    setSession(undefined);
    setError('');
    if (ready()) history.replaceState(null, '', location.pathname);
  };
  async function resume() {
    try {
      const next = await json<Session>('session');
      if (session() && session()?.user !== next.user) clear();
      setSession(next);
    } catch (e) {
      if (message(e) !== '请登录') setError(message(e));
    } finally {
      setReady(true);
    }
  }
  function restore(e: PageTransitionEvent) {
    if (e.persisted) location.reload();
  }
  onMount(() => {
    window.addEventListener('expired', clear);
    window.addEventListener('pageshow', restore);
    void resume();
  });
  onCleanup(() => {
    window.removeEventListener('expired', clear);
    window.removeEventListener('pageshow', restore);
  });
  return (
    <Show
      when={ready()}
      fallback={
        <main class="login" aria-busy="true">
          正在打开 Files…
        </main>
      }
    >
      <Show
        when={session()}
        fallback={
          <>
            <Show when={error()}>
              <p role="alert">{error()}</p>
            </Show>
            <Login
              onLogin={(s) => {
                setError('');
                setSession(s);
              }}
            />
          </>
        }
      >
        {(current) => <Workspace session={current()} update={setSession} logout={clear} />}
      </Show>
    </Show>
  );
}
render(() => <App />, document.getElementById('root')!);
