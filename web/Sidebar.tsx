import { createEffect, createSignal, For, on, onCleanup, Show, type JSX } from 'solid-js';
import { Portal } from 'solid-js/web';
import {
  ChevronDown,
  HardDrive,
  Keyboard,
  ListChecks,
  Lock,
  LogOut,
  Moon,
  MoreHorizontal,
  Palette,
  PanelLeftClose,
  Plug,
  Plus,
  RadioTower,
  RotateCcw,
  Search,
  Settings2,
  Star,
  Sun,
  SunMoon,
  Trash2,
  X,
} from 'lucide-solid';
import type { Connection, Provider, Session } from './api';
import { formatAriaKey, formatKey, getEffectiveAppBinding, Kbd } from './hotkeys';
import { MOUNT_ICON_CHOICES, PluginIcon } from './icons';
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
  | 'mcp'
  | 'jobs';

type LocMenu = {
  provider: Provider;
  location: Connection;
  x: number;
  y: number;
  pickingIcon: boolean;
};

export function locationIconKey(provider: Provider, location: Connection): string {
  if (provider.mountable && location.profile?.path) {
    return provider.id + ':' + location.profile.path;
  }
  return provider.id + ':' + location.id;
}

function resolveLocationIcon(
  provider: Provider,
  location: Connection,
  customIcons?: Record<string, string>,
): string {
  const custom = customIcons?.[locationIconKey(provider, location)];
  if (custom) return custom;
  const m = provider.manifest;
  if (location.mounted && m?.mountedIcon) return m.mountedIcon;
  if (m?.mountIcon) return m.mountIcon;
  if (m?.icon) return m.icon;
  if (provider.mountable) return location.mounted ? 'shield-check' : 'shield';
  return 'cloud';
}

export default function Sidebar(props: {
  session: Session;
  view: Page;
  plugin: string;
  remote?: Remote;
  favorites: string[][];
  locationIcons?: Record<string, string>;
  activeJobs: number;
  pluginUpdates: number;
  sidebarOpen: boolean;
  theme: ThemeMode;
  onCloseMobile: () => void;
  onToggleCollapse?: () => void;
  onNavigate: (page: Page, id?: string) => void;
  onConfigure: (id: string, connection?: string) => void;
  onConnect: (provider: Provider, location: Connection) => void;
  onUnmountVault: (provider: Provider, location: Connection) => void;
  onForgetVault: (provider: Provider, location: Connection) => void;
  onSetLocationIcon: (key: string, icon: string | undefined) => void;
  onSelectLocal: (dir: string[]) => void;
  onStar: (dir: string[]) => void;
  onDrop: (e: DragEvent, dir: string[]) => void;
  onSearch: () => void;
  onShowHotkeys: () => void;
  onCycleTheme: () => void;
  onLogout: () => void;
}) {
  let navList!: HTMLDivElement;
  const [locMenu, setLocMenu] = createSignal<LocMenu | null>(null);
  const readCollapsedGroups = (): Record<string, boolean> => {
    try {
      const raw = localStorage.getItem('files_sidebar_groups_v1');
      if (raw) return JSON.parse(raw);
    } catch {
      /* ignore */
    }
    return {};
  };
  const [collapsedGroups, setCollapsedGroups] = createSignal<Record<string, boolean>>(
    readCollapsedGroups(),
  );
  function toggleGroup(id: string) {
    setCollapsedGroups((prev) => {
      const next = { ...prev, [id]: !prev[id] };
      try {
        localStorage.setItem('files_sidebar_groups_v1', JSON.stringify(next));
      } catch {
        /* ignore */
      }
      return next;
    });
  }
  const enabled = () => props.session.providers.filter((p) => p.manifest && p.enabled);

  function closeLocMenu() {
    setLocMenu(null);
  }

  function openLocMenu(provider: Provider, location: Connection, x: number, y: number) {
    const maxW = 248;
    const maxH = 340;
    const clampedX = Math.max(8, Math.min(x, window.innerWidth - maxW - 8));
    const clampedY = Math.max(8, Math.min(y, window.innerHeight - maxH - 8));
    setLocMenu({ provider, location, x: clampedX, y: clampedY, pickingIcon: false });
  }

  createEffect(() => {
    if (!locMenu()) return;
    const onPointerDown = (e: PointerEvent) => {
      const target = e.target as HTMLElement | null;
      if (target?.closest('.side-loc-popover, .side-loc-more')) return;
      closeLocMenu();
    };
    const onKeyDown = (e: KeyboardEvent) => {
      if (e.key === 'Escape') {
        e.stopPropagation();
        closeLocMenu();
      }
    };
    window.addEventListener('pointerdown', onPointerDown, true);
    window.addEventListener('keydown', onKeyDown, true);
    onCleanup(() => {
      window.removeEventListener('pointerdown', onPointerDown, true);
      window.removeEventListener('keydown', onKeyDown, true);
    });
  });

  // After connecting from a settings page the location may be far above
  // the scrolled menu. Recheck when the mobile drawer becomes visible too.
  createEffect(
    on(
      () => [props.view, props.plugin, props.remote, props.sidebarOpen] as const,
      () => {
        const active = navList?.querySelector('[aria-current]');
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
        aria-label={p.label}
        aria-description={p.page === 'plugins' && p.count ? p.count + ' 个插件可更新' : undefined}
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

  function SideGroup(p: { id: string; label: string; children: JSX.Element }) {
    const collapsed = () => !!collapsedGroups()[p.id];
    return (
      <section class="side-card" classList={{ 'is-collapsed': collapsed() }}>
        <button
          type="button"
          class="side-group-toggle"
          aria-expanded={!collapsed()}
          onClick={() => toggleGroup(p.id)}
        >
          <span>{p.label}</span>
          <ChevronDown class="side-group-caret" />
        </button>
        <Show when={!collapsed()}>
          <div class="side-group-body">{p.children}</div>
        </Show>
      </section>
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
        <img src="/files.svg" width="22" height="22" alt="" />
        <h1>Files</h1>
        <Show when={props.onToggleCollapse}>
          <button
            type="button"
            class="desktop-only side-collapse-btn"
            aria-label="收起侧栏"
            title={
              getEffectiveAppBinding('ui.sidebar')
                ? `收起侧栏 (${formatKey(getEffectiveAppBinding('ui.sidebar'))})`
                : '收起侧栏'
            }
            onClick={() => props.onToggleCollapse?.()}
          >
            <PanelLeftClose />
          </button>
        </Show>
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
        <SideGroup id="locations" label="位置">
          <Nav page="local" icon={<HardDrive />} label="本地文件" />
          <For each={enabled().filter((p) => p.manifest?.provider)}>
            {(provider) => (
              <For
                each={provider.locations}
                fallback={
                  <Show when={!provider.mountable}>
                    <button onClick={() => props.onConfigure(provider.id)}>
                      <PluginIcon name={provider.manifest?.mountIcon || provider.manifest?.icon} fallback="cloud" />
                      <span>{provider.label}</span>
                      <Plus />
                    </button>
                  </Show>
                }
              >
                {(location) => {
                  const isActive = () =>
                    props.view === 'remote' && props.remote?.location.id === location.id;
                  const menuOpen = () => locMenu()?.location.id === location.id;
                  const isMounted = () =>
                    !!location.mounted || (provider.mountable && isActive());
                  const iconName = () =>
                    resolveLocationIcon(
                      provider,
                      isMounted() ? { ...location, mounted: true } : location,
                      props.locationIcons,
                    );
                  const tip = () =>
                    provider.label +
                    ' · ' +
                    location.label +
                    (provider.mountable
                      ? isMounted()
                        ? '（已挂载，右键可卸载或更换图标）'
                        : '（已锁定，点击解锁挂载，右键管理）'
                      : '（右键可设置或更换图标）');
                  return (
                    <div
                      class="side-loc-row"
                      classList={{ active: isActive(), 'menu-open': menuOpen() }}
                      onContextMenu={(e) => {
                        e.preventDefault();
                        openLocMenu(provider, location, e.clientX, e.clientY);
                      }}
                    >
                      <button
                        type="button"
                        class="side-loc-main"
                        aria-current={isActive() ? 'location' : undefined}
                        title={tip()}
                        onClick={() => props.onConnect(provider, location)}
                      >
                        <PluginIcon name={iconName()} fallback="cloud" />
                        <span>{location.label}</span>
                      </button>
                      <div class="side-loc-tail">
                        <Show when={isActive() || isMounted()}>
                          <i class="side-loc-dot" aria-hidden="true" />
                        </Show>
                        <button
                          type="button"
                          class="side-loc-more"
                          title="位置操作与自定义图标"
                          aria-label={location.label + ' 更多操作'}
                          aria-haspopup="menu"
                          aria-expanded={menuOpen()}
                          onClick={(e) => {
                            e.stopPropagation();
                            if (menuOpen()) {
                              closeLocMenu();
                              return;
                            }
                            const rect = e.currentTarget.getBoundingClientRect();
                            openLocMenu(provider, location, rect.right + 6, rect.top);
                          }}
                        >
                          <MoreHorizontal />
                        </button>
                      </div>
                    </div>
                  );
                }}
              </For>
            )}
          </For>
        </SideGroup>
        <Show when={props.favorites.length}>
          <SideGroup id="favorites" label="收藏">
            <For each={props.favorites}>
              {(dir) => (
                <div class="side-loc-row fav-row">
                  <button
                    type="button"
                    class="side-loc-main"
                    title={dir.join(' / ')}
                    onClick={() => props.onSelectLocal(dir)}
                    onDragOver={(e) => e.preventDefault()}
                    onDrop={(e) => props.onDrop(e, dir)}
                  >
                    <Star />
                    <span>{dir.at(-1)}</span>
                  </button>
                  <div class="side-loc-tail">
                    <button
                      type="button"
                      class="side-loc-more"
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
                </div>
              )}
            </For>
          </SideGroup>
        </Show>
        <SideGroup id="workspace" label="工作区">
          <Nav page="jobs" label="后台任务" icon={<ListChecks />} count={props.activeJobs} />
          <Show when={props.session.rights.includes('delete') && !props.session.restricted}>
            <Nav page="trash" label="回收站" icon={<Trash2 />} />
          </Show>
          <For each={props.session.apps.filter((a) => a.page && a.enabled)}>
            {(app) => (
              <Nav
                page="page"
                id={app.id}
                label={app.page!}
                icon={<PluginIcon name={app.icon} fallback="puzzle" />}
              />
            )}
          </For>
        </SideGroup>
        <SideGroup id="settings" label="设置">
          <Nav page="preferences" label="偏好设置" icon={<Settings2 />} />
          <Show when={props.session.admin}>
            <Nav page="plugins" label="插件" icon={<Plug />} count={props.pluginUpdates} />
            <Nav page="mcp" label="MCP 服务" icon={<RadioTower />} />
            <For each={enabled().filter((p) => p.configurable && p.manifest?.provider && !p.manifest.permissions.includes('storage.vault'))}>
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
        </SideGroup>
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
          <Show
            when={props.theme === 'dark'}
            fallback={
              <Show when={props.theme === 'light'} fallback={<SunMoon />}>
                <Sun />
              </Show>
            }
          >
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

      <Show when={locMenu()}>
        {(m) => {
          const key = () => locationIconKey(m().provider, m().location);
          const currentCustom = () => props.locationIcons?.[key()];
          return (
            <Portal>
              <div
                class="context-menu side-loc-popover"
                role="menu"
                style={{ left: m().x + 'px', top: m().y + 'px' }}
              >
                <div class="side-loc-pop-head">
                  <strong>{m().location.label}</strong>
                  <small>{m().provider.label}</small>
                </div>
                <Show when={m().provider.configurable}>
                  <button
                    type="button"
                    role="menuitem"
                    onClick={() => {
                      const { provider, location } = m();
                      closeLocMenu();
                      props.onConfigure(provider.id, location.id);
                    }}
                  >
                    <Settings2 />
                    <span class="menu-item-label">连接设置</span>
                  </button>
                </Show>
                <button
                  type="button"
                  role="menuitem"
                  onClick={() =>
                    setLocMenu((prev) => (prev ? { ...prev, pickingIcon: !prev.pickingIcon } : null))
                  }
                >
                  <Palette />
                  <span class="menu-item-label">自定义图标</span>
                </button>
                <Show when={m().pickingIcon}>
                  <div class="side-icon-picker">
                    <div class="side-icon-grid">
                      <For each={MOUNT_ICON_CHOICES}>
                        {(item) => (
                          <button
                            type="button"
                            class="side-icon-choice"
                            classList={{ active: currentCustom() === item.id }}
                            title={item.label}
                            aria-label={item.label}
                            onClick={() => {
                              props.onSetLocationIcon(key(), item.id);
                              closeLocMenu();
                            }}
                          >
                            <PluginIcon name={item.id} />
                          </button>
                        )}
                      </For>
                    </div>
                    <Show when={currentCustom()}>
                      <button
                        type="button"
                        class="side-icon-reset"
                        onClick={() => {
                          props.onSetLocationIcon(key(), undefined);
                          closeLocMenu();
                        }}
                      >
                        <RotateCcw />
                        <span>恢复插件默认图标</span>
                      </button>
                    </Show>
                  </div>
                </Show>
                <Show when={m().provider.mountable}>
                  <div class="menu-sep" role="separator" />
                  <button
                    type="button"
                    role="menuitem"
                    class="subtle-danger"
                    title="锁定加密卷、清除内存密钥并从侧栏移除（不删除原文件）"
                    onClick={() => {
                      const { provider, location } = m();
                      closeLocMenu();
                      props.onUnmountVault(provider, location);
                    }}
                  >
                    <Lock />
                    <span class="menu-item-label">锁定并卸载 (Unmount)</span>
                  </button>
                </Show>
              </div>
            </Portal>
          );
        }}
      </Show>
    </aside>
  );
}
