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
  type FieldLocale = { label?: string; hint?: string };
  type LocalePack = {
    name?: string;
    description?: string;
    page?: string;
    fields?: Record<string, FieldLocale>;
    actions?: Record<string, string>;
  };
  type Choice = { label: string; value: string };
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
    | 'info';
  type Tag = { text: string; tone?: TagTone };
  type ToastSpec = { title: string; tone?: ToastTone };
  type ActionItem = {
    label: string;
    value?: string;
    copy?: string;
    browse?: string;
    primary?: boolean;
    danger?: boolean;
    confirm?: string;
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
  type View =
    | { kind: 'list'; list: ListSpec }
    | { kind: 'detail'; detail: DetailSpec }
    | { kind: 'form'; form: FormSpec }
    | { kind: 'grid'; grid: GridSpec };
  type Result = {
    title?: string; text?: string; copy?: string;
    prompt?: string; password?: boolean; choices?: Choice[];
    columns?: string[]; rows?: string[][]; entries?: Entry[];
    preventClose?: boolean;
    view?: View;
    toast?: ToastSpec;
  };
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
    jobs: { report(percent: number, label: string): void; cancelled(): boolean };
    /** Every index addresses ctx.items. No absolute paths are accepted. */
    files: {
      text(index: number): string;
      hash(index: number): string;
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
      list(index: number): Entry[];
      archive(index: number): Entry[];
      ebook(index: number, chapter?: number): Result;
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
          timeoutSec?: number;
        },
      ): { status: number; ok: boolean; headers: Record<string, string>; text: string };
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
      toast(title: string, tone?: ToastTone): Result;
    };
  }
}
