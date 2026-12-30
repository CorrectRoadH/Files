/** Files SDK v1. Available in every hook, with a fresh realm for each call. */
declare namespace Files {
  type JSONValue = null | string | boolean | number | JSONValue[] | { [key: string]: JSONValue };
  type Path = string[];
  type Right = 'read' | 'write' | 'download' | 'delete';
  type Entry = {
    name: string;
    directory: boolean;
    size: number;
    version?: string;
    versions?: number;
    modified?: number;
    rights?: Right[];
  };
  type StorageLocality = 'local' | 'remote' | 'virtual';
  type StorageSpeed = 'fast' | 'slow';
  type StorageMedium = 'posix' | 'block' | 'network' | 'object' | 'vault';
  type StorageCapability =
    | 'read'
    | 'write'
    | 'randomRead'
    | 'localFD'
    | 'trash'
    | 'versions'
    | 'share';
  type LocationContext = {
    id: string;
    provider: string;
    label: string;
    locality: StorageLocality;
    speed: StorageSpeed;
    medium: StorageMedium;
    capabilities: StorageCapability[];
  };
  type Item = Entry & { path: Path; ext: string };
  type OfficialTag =
    | 'storage'
    | 'security'
    | 'productivity'
    | 'analysis'
    | 'media'
    | 'developer'
    | 'backup'
    | 'automation';
  type FileTypeBadgeTone =
    | 'blue'
    | 'indigo'
    | 'purple'
    | 'orange'
    | 'amber'
    | 'green'
    | 'teal'
    | 'red'
    | 'pink'
    | 'slate';
  type FileTypeBadge = {
    extensions: string[];
    label: string;
    tone: FileTypeBadgeTone;
  };
  type FieldLocale = { label?: string; hint?: string };
  type LocalePack = {
    name?: string;
    description?: string;
    page?: string;
    fields?: Record<string, FieldLocale>;
    actions?: Record<string, string>;
    submenus?: Record<string, string[]>;
  };
  type Choice = { label: string; value: string };
  type ManifestField = {
    key: string;
    label: string;
    type: 'text' | 'number' | 'password' | 'url' | 'select' | 'checkbox';
    default?: string;
    hint?: string;
    required?: boolean;
    options?: Choice[];
  };
  type ManifestAction = {
    id: string;
    label: string;
    submenu?: string[];
    /**
     * Optional TanStack Hotkeys chord using at least one primary modifier
     * (e.g. "Mod+Shift+C", "Alt+Shift+R"). Users can remap or unbind it in Settings.
     */
    hotkey?: string;
    slots: string[];
    kind: 'file' | 'directory' | 'any' | 'background';
    localities?: StorageLocality[];
    extensions?: string[];
    multiple?: boolean;
    background?: boolean;
    threshold?: number;
  };
  type Schedule = { id: string; label: string; description?: string; defaultCron: string };
  type Manifest = {
    /** Requires the schedule grant. Every schedule starts disabled for each installed revision. */
    schedules?: Schedule[];
    id: string;
    name: string;
    version: string;
    description: string;
    icon?: string;
    mountIcon?: string;
    mountedIcon?: string;
    tags?: OfficialTag[];
    i18n?: Record<string, LocalePack>;
    permissions: string[];
    provider?: boolean;
    labelKey?: string;
    fields?: ManifestField[];
    actions?: ManifestAction[];
    events?: string[];
    preview?: string[];
    thumbnails?: string[];
    fileTypes?: FileTypeBadge[];
    page?: string;
    search?: boolean;
  };
  type TagTone = 'neutral' | 'accent' | 'success' | 'warning' | 'danger';
  type ToastTone = 'info' | 'success' | 'warning' | 'danger';
  type IconName =
    | 'file'
    | 'folder'
    | 'book'
    | 'archive'
    | 'clock'
    | 'tag'
    | 'key'
    | 'link'
    | 'check'
    | 'alert'
    | 'code'
    | 'server'
    | 'search'
    | 'info'
    | 'image'
    | 'film'
    | 'layers'
    | 'palette'
    | 'book-open';
  type SettingsStatus = { label: string; tone?: TagTone; detail?: string };
  type StatusHook = (ctx: Context) => SettingsStatus;
  type Tag = { text: string; tone?: TagTone };
  type ToastSpec = { title: string; tone?: ToastTone };
  type ActionItem = {
    /** Restore the previous view without invoking the plugin. Use alone as the action behavior. */
    back?: true;
    label: string;
    value?: string;
    copy?: string;
    browse?: string;
    navigate?: Path;
    primary?: boolean;
    danger?: boolean;
    confirm?: string;
  };
  type SearchHit = {
    title: string;
    subtitle?: string;
    snippet?: string;
    icon?: IconName;
    path?: Path;
    directory?: boolean;
    value?: string;
  };
  type MetaField = {
    label: string;
    value?: string;
    copy?: boolean;
    tags?: Tag[];
    progress?: number;
  };
  type DetailSpec = {
    title?: string;
    subtitle?: string;
    body?: string;
    code?: boolean;
    metadata?: MetaField[];
    actions?: ActionItem[];
    toast?: ToastSpec;
  };
  type ListItem = {
    id?: string;
    title: string;
    subtitle?: string;
    icon?: IconName;
    tags?: Tag[];
    detail?: DetailSpec;
    action?: ActionItem;
    actions?: ActionItem[];
  };
  type ListSection = {
    title?: string;
    subtitle?: string;
    items: ListItem[];
  };
  type ListSpec = {
    title?: string;
    searchPlaceholder?: string;
    empty?: { title: string; description?: string };
    items?: ListItem[];
    sections?: ListSection[];
    actions?: ActionItem[];
    toast?: ToastSpec;
  };
  type FormField = {
    id: string;
    label: string;
    type: 'text' | 'password' | 'textarea' | 'number' | 'checkbox' | 'select';
    defaultValue?: string;
    placeholder?: string;
    hint?: string;
    required?: boolean;
    options?: Choice[];
  };
  type FormSpec = {
    title?: string;
    description?: string;
    fields: FormField[];
    submitLabel?: string;
    actions?: ActionItem[];
    toast?: ToastSpec;
  };
  type GridItem = {
    title: string;
    value?: string;
    subtitle?: string;
    icon?: IconName;
    tags?: Tag[];
    progress?: number;
    action?: ActionItem;
  };
  type GridSpec = {
    title?: string;
    columns?: 2 | 3 | 4;
    searchPlaceholder?: string;
    items: GridItem[];
    actions?: ActionItem[];
    toast?: ToastSpec;
  };
  type MediaSlide = {
    title?: string;
    subtitle?: string;
    dataUrl?: string;
    width?: number;
    height?: number;
  };
  type ComicPreferences = {
    mode: 'scroll' | 'single' | 'spread';
    direction: 'ltr' | 'rtl';
    fit: 'page' | 'width' | 'height';
  };
  type MediaSpec = {
    comicPreferences?: ComicPreferences;
    title?: string;
    subtitle?: string;
    kind?: 'image' | 'comic' | 'video' | 'audio';
    mode?: 'single' | 'scroll';
    current?: number;
    total?: number;
    src?: string;
    slides?: MediaSlide[];
    caption?: string;
    metadata?: MetaField[];
    actions?: ActionItem[];
    toast?: ToastSpec;
  };
  type EbookPosition = { chapter: number; cfi?: string; fraction: number };
  type EbookPreferences = {
    flow: 'paginated' | 'scrolled';
    theme: 'system' | 'light' | 'sepia' | 'dark';
    font: 'serif' | 'sans-serif' | 'monospace';
    fontSize: number;
    lineHeight: number;
    lineWidth: number;
  };
  /** Reader state for the official ebook preview. The host supplies the selected file. */
  type EbookSpec = { position?: EbookPosition; preferences?: EbookPreferences };
  type PickPathSpec = {
    title: string;
    description?: string;
    mode: 'directory' | 'file' | 'any';
    multiple?: boolean;
    initialPath?: Path;
    submitLabel?: string;
    cancelLabel?: string;
  };
  type CustomViewSpec = {
    title?: string;
    subtitle?: string;
    /** Inline HTML and scripts, at most 256 KiB of UTF-8. */
    html: string;
    /** Read-only iframe data. Listen for the files:data event. */
    data?: JSONValue;
    /** Defaults to 480 px. Accepts 160 to 1200 px. */
    height?: number;
    actions?: ActionItem[];
  };
  type View =
    | { kind: 'list'; list: ListSpec }
    | { kind: 'detail'; detail: DetailSpec }
    | { kind: 'form'; form: FormSpec }
    | { kind: 'grid'; grid: GridSpec }
    | { kind: 'media'; media: MediaSpec }
    | { kind: 'ebook'; ebook: EbookSpec }
    | { kind: 'pickPath'; pickPath: PickPathSpec }
    | { kind: 'custom'; custom: CustomViewSpec };
  type EnqueueSpec = {
    input: string;
    label?: string;
  };
  type MultipartField = {
    name: string;
    value: string;
    contentType?: string;
  };
  type MultipartSpec = {
    fileField: string;
    fileName?: string;
    fileContentType?: string;
    fields?: MultipartField[];
    afterFields?: MultipartField[];
  };
  type Result = {
    title?: string; text?: string; copy?: string;
    prompt?: string; password?: boolean; choices?: Choice[];
    columns?: string[]; rows?: string[][]; entries?: Entry[];
    preventClose?: boolean;
    refresh?: boolean;
    navigate?: Path;
    hits?: SearchHit[];
    view?: View;
    toast?: ToastSpec;
    thumbnail?: string;
    enqueue?: EnqueueSpec;
  };
  type ComicPage = {
    index: number;
    name: string;
    size: number;
  };
  type ComicInfo = {
    format: string;
    total: number;
    pages: ComicPage[];
    [key: string]: JSONValue | undefined;
  };
  type AdobeLayer = {
    name: string;
    visible: boolean;
    opacity: number;
    blendMode?: string;
    width: number;
    height: number;
    group?: boolean;
  };
  type AdobeInfo = {
    format: string;
    width: number;
    height: number;
    colorMode?: string;
    depth?: number;
    channels?: number;
    resolutionDpi?: number;
    creator?: string;
    pages?: number;
    layers?: AdobeLayer[];
    hasPreview: boolean;
  };
  type RenderedImage = {
    name?: string;
    index?: number;
    total?: number;
    width?: number;
    height?: number;
    mime: string;
    dataUrl: string;
    [key: string]: JSONValue | undefined;
  };
  type OnThumbnailHook = (ctx: Context) => Result | { thumbnail: string } | null | undefined;
  type OnScheduleHook = (ctx: Context) => Result | null | void;
  type OnSearchHook = (ctx: Context) => Result | { hits: SearchHit[] } | null | undefined;
  type Page = { prefix?: string; limit?: number; offset?: number };
  type Change = { key: string; value: JSONValue } | { key: string; delete: true };
  type Document<T> = { key: string; value: T };
  type Event = { type: string; path?: Path; destination?: Path; job?: string; action?: string };
  interface Context {
    readonly protocol: 1;
    readonly plugin: { id: string; version: string; permissions: string[] };
    readonly user: string;
    readonly locale: string;
    readonly location: LocationContext;
    readonly hook: string;
    readonly directory: Path;
    readonly target: Item | null;
    readonly items: Item[];
    readonly kind: 'file' | 'directory' | 'background';
    readonly isShare: false;
    readonly action: string;
    readonly input: string;
    readonly browse: Path;
    readonly profile: Record<string, string>;
    readonly event?: Event;
    /** Local account-relative paths validated by the host after picker submission. */
    readonly pickedPaths?: Path[];
    /** Manifest schedule ID, available during onSchedule. */
    readonly scheduleId?: string;
    /** Interactive session storage. 32 keys, 16 KiB each, 15 minutes of inactivity. */
    session: {
      get<T = JSONValue>(key: string): T | null;
      set(key: string, value: JSONValue): boolean;
      delete(key: string): boolean;
      clear(): boolean;
    };
    store: {
      get<T = JSONValue>(key: string): T | null;
      set(key: string, value: JSONValue): boolean;
      delete(key: string): boolean;
      keys(page?: Page): string[];
      batch(changes: Change[]): boolean;
      compareAndSet(key: string, expected: JSONValue, value: JSONValue): boolean;
    };
    collections: {
      get<T = JSONValue>(collection: string, key: string): T | null;
      set(collection: string, key: string, value: JSONValue): boolean;
      delete(collection: string, key: string): boolean;
      list<T = JSONValue>(collection: string, page?: Page): Document<T>[];
    };
    cache: {
      get<T = JSONValue>(key: string): T | null;
      set(key: string, value: JSONValue, seconds: number): boolean;
      delete(key: string): boolean;
    };
    secrets: {
      get<T = string>(key: string): T | null;
      set(key: string, value: JSONValue): boolean;
      delete(key: string): boolean;
    };
    jobs: {
      report(percent: number, label: string): void;
      cancelled(): boolean;
      enqueue(input: string, label?: string): Result;
    };
    /** Every index addresses ctx.items. No absolute paths are accepted. */
    files: {
      text(index: number): string;
      hash(index: number, relativePath?: string[]): string;
      stat(index: number): {
        size: number;
        files: number;
        folders: number;
        modified: string;
        mode?: string;
        owner?: string;
        free?: number;
        total?: number;
        kind?: string;
      };
      list(index: number, relativePath?: string[]): Entry[];
      archive(index: number): Entry[];
      ebook(index: number, chapter?: number): Result;
      comic(index: number, op: 'info'): ComicInfo;
      comic(index: number, op: 'page', page?: number, maxDim?: number): RenderedImage;
      comic(index: number, op: 'info' | 'page', page?: number, maxDim?: number): ComicInfo | RenderedImage;
      adobe(index: number, op: 'info'): AdobeInfo;
      adobe(index: number, op: 'render', maxDim?: number): RenderedImage;
      adobe(index: number, op: 'info' | 'render', maxDim?: number): AdobeInfo | RenderedImage;
      readBase64(index: number, offset?: number, length?: number): {
        base64: string;
        size: number;
        offset: number;
        read: number;
        eof: boolean;
      };
      mediaInfo(index: number): {
        duration: number;
        format: string;
        streams: Array<{
          index: number;
          codec_type: string;
          codec_name: string;
          width?: number;
          height?: number;
          channels?: number;
        }>;
      };
      writeText(name: string, content: string, overwrite?: boolean): {
        name: string;
        path: Path;
        size: number;
      };
      writeBase64(name: string, base64: string, overwrite?: boolean): {
        name: string;
        path: Path;
        size: number;
      };
      mkdir(name: string): {
        name: string;
        path: Path;
      };
      rename(index: number, newName: string): {
        name: string;
        path: Path;
      };
    };
    /** Reads are delivered to the host, never copied into JavaScript. */
    storage: { list(): Entry[]; read(): void };
    vault: { inspect(index: number): string };
    /** Requires an operator binding for this account and exact installed revision. */
    services: { request(index: number): Result };
    /** Available when manifest declares "exec" and admin approves installation. */
    exec: {
      run(
        command: string,
        args?: string[],
        options?: {
          stdin?: string;
          env?: Record<string, string>;
          fileIndex?: number;
          maxBytes?: number;
          timeoutSec?: number;
          stateDir?: boolean;
          stateFiles?: Record<string, string>;
        },
      ): { exitCode: number; stdout: string; stderr: string };
    };
    /** Available when manifest declares "network" and admin approves installation. */
    http: {
      fetch(
        url: string,
        options?: {
          method?: string;
          headers?: Record<string, string>;
          body?: string;
          fileIndex?: number;
          fileOffset?: number;
          fileLength?: number;
          multipart?: MultipartSpec;
          timeoutSec?: number;
        },
      ): {
        status: number;
        ok: boolean;
        headers: Record<string, string>;
        setCookies: string[];
        text: string;
      };
    };
    ui: {
      message(text: string, title?: string): Result;
      table(columns: string[], rows: string[][], title?: string): Result;
      prompt(text: string, password?: boolean, choices?: Choice[]): Result;
      copy(value: string, text?: string): Result;
      list(spec: ListSpec): Result;
      detail(spec: DetailSpec): Result;
      form(spec: FormSpec): Result;
      grid(spec: GridSpec): Result;
      media(spec: MediaSpec): Result;
      pickPath(spec: PickPathSpec): Result;
      /** Requires the ui.custom grant. */
      custom(spec: CustomViewSpec): Result;
      toast(title: string, tone?: ToastTone): Result;
    };
  }
}
