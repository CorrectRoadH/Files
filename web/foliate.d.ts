declare module 'foliate-js/view.js' {
  export type TocItem = { label: string; href: string; subitems?: TocItem[] };
  export type Navigation = string | number | { fraction: number };
  export type Location = {
    cfi?: string;
    fraction?: number;
    tocItem?: TocItem;
    pageItem?: TocItem;
    section?: { current: number; total: number };
  };
  export type Book = {
    toc?: TocItem[];
    destroy?: () => void;
    sections: { id: string | number; linear?: 'no' }[];
  };
  export type SearchMatch = {
    cfi: string;
    excerpt: { pre: string; match: string; post: string };
  };
  export type Renderer = HTMLElement & {
    goTo(target: { index: number; anchor?: number | ((doc: Document) => unknown) }): Promise<void>;
    getContents(): { doc: Document | null }[];
    setStyles?(styles: string): void;
    reportPosition?(): void;
  };
  export type FoliateView = HTMLElement & {
    book: Book;
    renderer: Renderer;
    isFixedLayout: boolean;
    lastLocation: Location | null;
    open(book: Book): Promise<void>;
    close(): void;
    next(): Promise<void>;
    prev(): Promise<void>;
    goLeft(): Promise<void>;
    goRight(): Promise<void>;
    goTo(target: Navigation): Promise<unknown>;
    resolveNavigation(target: Navigation): Parameters<Renderer['goTo']>[0] | undefined;
    search(opts: { query: string }): AsyncGenerator<
      { index: number; label: string; subitems: SearchMatch[] } | { progress: number } | 'done'
    >;
    clearSearch(): void;
  };
  export function makeBook(file: File): Promise<Book>;
}
