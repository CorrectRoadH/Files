import { render } from 'solid-js/web';
import { createSignal, onMount, onCleanup, Show } from 'solid-js';
import { json, message, type Session } from './api';
import Login from './identity/Login';
import { Shared } from './sharing/Shares';
import Workspace from './Workspace';
import { initTheme } from './theme';
import './style.css';

initTheme();

const sharedToken = () => /^#\/share\/([A-Za-z0-9_-]+)$/.exec(location.hash)?.[1];

function App() {
  const [session, setSession] = createSignal<Session>();
  const [token, setToken] = createSignal(sharedToken());
  const [showLogin, setShowLogin] = createSignal(false);
  const [ready, setReady] = createSignal(false);
  const [error, setError] = createSignal('');
  const clear = () => {
    setSession(undefined);
    setError('');
    if (!sharedToken() && ready()) history.replaceState(null, '', location.pathname);
  };
  function route() {
    setToken(sharedToken());
    setShowLogin(false);
  }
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
    window.addEventListener('hashchange', route);
    window.addEventListener('pageshow', restore);
    void resume();
  });
  onCleanup(() => {
    window.removeEventListener('expired', clear);
    window.removeEventListener('hashchange', route);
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
        when={token() && !showLogin()}
        fallback={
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
                    setShowLogin(false);
                  }}
                />
              </>
            }
          >
            {(current) => <Workspace session={current()} update={setSession} logout={clear} />}
          </Show>
        }
      >
        <Show when={token()} keyed>
          {(id) => <Shared token={id} session={session()} onLogin={() => setShowLogin(true)} />}
        </Show>
      </Show>
    </Show>
  );
}
render(() => <App />, document.getElementById('root')!);
