import { createEffect, For, on, Show, type JSX } from 'solid-js';
import {
  Cloud,
  HardDrive,
  Keyboard,
  Link2,
  ListChecks,
  Lock,
  LogOut,
  Moon,
  Plug,
  Plus,
  Puzzle,
  Search,
  Settings2,
  Shield,
  ShieldCheck,
  Star,
  Sun,
  SunMoon,
  Trash2,
  X,
} from 'lucide-solid';
import type { Connection, Provider, Session } from './api';
import { formatAriaKey, formatKey, getEffectiveAppBinding, Kbd } from './hotkeys';
import type { Remote } from './PluginSettings';
import type { ThemeMode } from './theme';

export type Page =
  | 'local'
  | 'remote'
  | 'plugins'
  | 'settings'
  | 'page'
  | 'trash'
  | 'account'
  | 'preferences'
  | 'shares'
  | 'jobs';

export default function Sidebar(props: {
  session: Session;
  view: Page;
  plugin: string;
  remote?: Remote;
  favorites: string[][];
  activeJobs: number;
  sidebarOpen: boolean;
  theme: ThemeMode;
  onCloseMobile: () => void;
  onNavigate: (page: Page, id?: string) => void;
  onConfigure: (id: string, connection?: string) => void;
  onConnect: (provider: Provider, location: Connection) => void;
  onUnmountVault: (provider: Provider, location: Connection) => void;
  onForgetVault: (provider: Provider, location: Connection) => void;
  onSelectLocal: (dir: string[]) => void;
  onStar: (dir: string[]) => void;
  onDrop: (e: DragEvent, dir: string[]) => void;
  onSearch: () => void;
  onShowHotkeys: () => void;
  onCycleTheme: () => void;
  onLogout: () => void;
}) {
  let navList!: HTMLDivElement;
  const enabled = () => props.session.providers.filter((p) => p.manifest && p.enabled);

  // After connecting from a settings page the location may be far above
  // the scrolled menu. Recheck when the mobile drawer becomes visible too.
  createEffect(
    on(
      () => [props.view, props.plugin, props.remote, props.sidebarOpen] as const,
      () => {
        const active = navList?.querySelector('button[aria-current]');
        active?.scrollIntoView({ block: 'nearest', inline: 'nearest' });
      },
    ),
  );

  function Nav(p: { page: Page; label: string; icon: JSX.Element; id?: string; count?: number }) {
    const active = () => props.view === p.page && (!p.id || p.id === props.plugin);
    return (
      <button
        classList={{ active: active() }}
        aria-current={active() ? 'page' : undefined}
        onClick={() => props.onNavigate(p.page, p.id)}
      >
        {p.icon}
        <span>{p.label}</span>
        <Show when={p.count}>
          <b>{p.count}</b>
        </Show>
      </button>
    );
  }

  const themeTitle = () =>
    props.theme === 'dark'
      ? '主题：深色（点击切换）'
      : props.theme === 'light'
        ? '主题：浅色（点击切换）'
        : '主题：跟随系统（点击切换）';

  return (
    <aside class="side">
      <div class="brand">
        <img src="/files.svg" width="31" height="31" alt="" />
        <h1>Files</h1>
        <button class="mobile-only" aria-label="收起侧栏" onClick={props.onCloseMobile}>
          <X />
        </button>
      </div>
      <div class="side-search-wrap">
        <button
          type="button"
          class="side-search"
          aria-label="搜索"
          aria-keyshortcuts={formatAriaKey(getEffectiveAppBinding('search.open'))}
          title={
            getEffectiveAppBinding('search.open')
              ? `全局搜索 (${formatKey(getEffectiveAppBinding('search.open'))})`
              : '全局搜索'
          }
          onClick={props.onSearch}
        >
          <Search />
          <span>搜索</span>
          <Kbd hotkey={getEffectiveAppBinding('search.open')} />
        </button>
      </div>
      <div class="side-scroll" ref={navList}>
        <section class="side-card">
          <small>位置</small>
          <Nav page="local" icon={<HardDrive />} label="本地文件" />
          <For each={enabled().filter((p) => p.manifest?.provider)}>
            {(provider) => (
              <For
                each={provider.locations}
                fallback={
                  <Show when={provider.id !== 'veracrypt'}>
                    <button onClick={() => props.onConfigure(provider.id)}>
                      <Cloud />
                      <span>{provider.label}</span>
                      <Plus />
                    </button>
                  </Show>
                }
              >
                {(location) => (
                  <Show
                    when={provider.id === 'veracrypt'}
                    fallback={
                      <button
                        classList={{ active: props.remote?.location.id === location.id }}
                        aria-current={
                          props.remote?.location.id === location.id ? 'location' : undefined
                        }
                        title={provider.label + ' · ' + location.label}
                        onClick={() => props.onConnect(provider, location)}
                      >
                        <Cloud />
                        <span>{location.label}</span>
                        <Show when={props.remote?.location.id === location.id}>
                          <i />
                        </Show>
                      </button>
                    }
                  >
                    <div class="side-loc-row">
                      <button
                        classList={{ active: props.remote?.location.id === location.id }}
                        aria-current={
                          props.remote?.location.id === location.id ? 'location' : undefined
                        }
                        title={
                          provider.label +
                          ' · ' +
                          location.label +
                          (location.mounted ? '（已挂载）' : '（已锁定，点击解锁挂载）')
                        }
                        onClick={() => props.onConnect(provider, location)}
                      >
                        <Show when={location.mounted} fallback={<Shield />}>
                          <ShieldCheck />
                        </Show>
                        <span>{location.label}</span>
                        <Show when={location.mounted}>
                          <i />
                        </Show>
                      </button>
                      <Show when={location.mounted}>
                        <button
                          type="button"
                          class="side-loc-act side-loc-unmount"
                          title="锁定并卸载加密卷 (Unmount)"
                          aria-label={'锁定并卸载 ' + location.label}
                          onClick={(e) => {
                            e.stopPropagation();
                            props.onUnmountVault(provider, location);
                          }}
                        >
                          <Lock />
                        </button>
                      </Show>
                      <button
                        type="button"
                        class="side-loc-act fav-remove"
                        title="从侧栏移除（不删除原加密卷文件）"
                        aria-label={'从侧栏移除 ' + location.label}
                        onClick={(e) => {
                          e.stopPropagation();
                          props.onForgetVault(provider, location);
                        }}
                      >
                        <X />
                      </button>
                    </div>
                  </Show>
                )}
              </For>
            )}
          </For>
        </section>
        <Show when={props.favorites.length}>
          <section class="side-card">
            <small>收藏</small>
            <For each={props.favorites}>
              {(dir) => (
                <div class="fav-row">
                  <button
                    title={dir.join(' / ')}
                    onClick={() => props.onSelectLocal(dir)}
                    onDragOver={(e) => e.preventDefault()}
                    onDrop={(e) => props.onDrop(e, dir)}
                  >
                    <Star />
                    <span>{dir.at(-1)}</span>
                  </button>
                  <button
                    class="fav-remove"
                    title="移除收藏"
                    aria-label={'取消收藏 ' + dir.join(' / ')}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onStar(dir);
                    }}
                  >
                    <X />
                  </button>
                </div>
              )}
            </For>
          </section>
        </Show>
        <section class="side-card">
          <small>工作区</small>
          <Nav page="shares" label="分享" icon={<Link2 />} />
          <Nav page="jobs" label="后台任务" icon={<ListChecks />} count={props.activeJobs} />
          <Show when={props.session.rights.includes('delete') && !props.session.restricted}>
            <Nav page="trash" label="回收站" icon={<Trash2 />} />
          </Show>
          <For each={props.session.apps.filter((a) => a.page && a.enabled)}>
            {(app) => <Nav page="page" id={app.id} label={app.page!} icon={<Puzzle />} />}
          </For>
        </section>
        <section class="side-card">
          <small>设置</small>
          <Nav page="preferences" label="偏好设置" icon={<Settings2 />} />
          <Show when={props.session.admin}>
            <Nav page="plugins" label="插件" icon={<Plug />} />
            <For each={enabled().filter((p) => p.configurable)}>
              {(provider) => (
                <Nav
                  page="settings"
                  id={provider.id}
                  label={provider.label + ' 设置'}
                  icon={<Settings2 />}
                />
              )}
            </For>
          </Show>
        </section>
      </div>
      <div class="identity-bar">
        <button
          class="profile"
          classList={{ active: props.view === 'account' }}
          onClick={() => props.onNavigate('account')}
          aria-label="账号与安全"
        >
          <div class="avatar">{props.session.user.slice(0, 1).toUpperCase()}</div>
          <div>
            <span>{props.session.user}</span>
            <small>{props.session.admin ? '管理员' : '个人账号'}</small>
          </div>
        </button>
        <button
          type="button"
          class="identity-icon"
          title={
            getEffectiveAppBinding('hotkeys.help')
              ? `快捷键 (${formatKey(getEffectiveAppBinding('hotkeys.help'))})`
              : '快捷键'
          }
          aria-label="快捷键"
          onClick={props.onShowHotkeys}
        >
          <Keyboard />
        </button>
        <button
          type="button"
          class="identity-icon"
          title={themeTitle()}
          aria-label="切换主题"
          onClick={props.onCycleTheme}
        >
          <Show when={props.theme === 'dark'} fallback={props.theme === 'light' ? <Sun /> : <SunMoon />}>
            <Moon />
          </Show>
        </button>
        <button
          type="button"
          class="identity-icon"
          title="退出登录"
          aria-label="退出登录"
          onClick={props.onLogout}
        >
          <LogOut />
        </button>
      </div>
    </aside>
  );
}
