# Downloadable apps for Files

## Decision and acceptance

A fresh Files installation has one built-in filesystem and zero installed apps. The public
catalog lives at CorrectRoadH/Files main under plugins/catalog.json. It is fetched at run
time. Neither the catalog nor any app is linked into the server or web bundle. The SolidJS
client renders typed contributions. No downloaded HTML, JavaScript, shell fragments or
plugin-supplied URLs are executed by the browser. The existing single binary stays usable
offline, including previously installed packages. Files has its own contracts. No imports,
adapters or migration dependencies on the old project.

## Distribution, trust and rollback

A package is one versioned JavaScript or erasable TypeScript ES module (at most 256 KiB).
The server interprets it with [MoeJS](https://github.com/MoeForge/moejs) v0.1.1 in Go.
This supersedes the native plugin proposal. The operator chose implementation and isolated
tests without external review. No plugin binaries, host rebuild, Node dependency or
per-platform downloads. Publish immutable versioned sources under plugins/apps, then the
schema 1 catalog. Pin the source, manifest and SHA-256 of the script on confirmation.
The official source is fixed. Administrators may add GitHub repositories and HTTPS origins
allowed by the operator. A one-use source token goes only to the selected repository. Never
forward it across origins or persist it. Refresh each source independently and preserve its
last good catalog on failure.

Only an authenticated administrator can manage or run apps. Reject stale confirmations,
origin changes, invalid IDs, unsupported contracts, conflicting IDs, digest mismatches and
downgrades. Verify, compile and load each download with no host services before installing.
Atomically replace the account's descriptor and script in SQL after validation. A failed
update leaves the previous version usable. Preserve disabled state and profiles on update.
Verify each installed package before use. Disable, update or removal cancels running plugin
work and revokes contributions. Removal drops the code and leaves settings for reinstall
from the same source unless explicitly erased.

Go installs only the SDK globals and validates every host call. No Node modules, shell,
environment, raw paths, free network access, direct SQL, eval, JIT or browser scripts.
Use a new realm for every call with bounded time, memory, input, output and callback counts.
This limits capabilities without guaranteeing isolation from engine flaws. Install only
reviewed sources. The Go host keeps credentials out of arguments, logs and task history.
Remote transports consume operator-approved configuration and session credentials in Go.
The module can request the configured operation without receiving passwords. Never publish
private source packages, tokens or private service addresses to the official catalog.

## Contracts

The host provides a versioned TypeScript contract, a Go-backed SDK and one registry for installed
contributions. File selections are server-validated before probes, execution and worker
start. Scope paths to the signed-in account and the selected resource. Reject arbitrary
browser absolute paths and stale plugin revisions. Use a fresh execution context with a
stable user identifier, locale, directory, selected items, sizes, version, read permissions,
input, cancellation, progress and optional browse state. Never expose shares or the session
token to plugins. UI hooks register actions for background, file, directory and selections,
toolbar, inspector, preview and job results. The host owns every dialog and route.
Results include bounded text, choices, prompts, tables, browse entries and safe previews.
Lifecycle hooks include match, open, before-close, close, commands, job completion and
file change events. Hooks failing in one plugin must not prevent other files from opening.

Per-account, per-plugin services expose the existing JSON store, collections with bounded
pagination and filtering, expiring cache, encrypted secrets, cancellable jobs and file
operations. Secrets are opt-in, backed by an operator key outside the database, with
authenticated encryption scoped to account, app and key. Without a key use transient
passwords. Remote file providers list, read, preview and import to a local destination.
Writes are advertised explicitly. Local operations never infer a remote path as local.
Settings and location entries come from package descriptors. Only enabled packages
may contribute navigation. Browser memory is cleared on logout, navigation and timeout.

## Acceptance matrix

| Feature | Verify |
| --- | --- |
| Marketplace and sources | Fresh install, real remote download, version upgrade, disabled upgrade, tamper, offline restart, repair, removal, source failure |
| Remote locations | Online SMB package, real Samba, password lifecycle, directory navigation, preview, download, import and name conflict. S3 and WebDAV adapters with isolated servers |
| Actions | Right-click and multiselect, toolbar, details, checksum, exact size, preview action, result view, lifecycle, task progress, retry, cancel and events |
| Plugin data | Verify SQLite and PostgreSQL, namespace isolation, bounded records, collection paging, TTL, opt-in encryption, migration |
| Files UI | Navigation, favorites, shares, settings, search, details, views, uploads, versions, trash, tasks, keyboard and mobile |
| Administration | Users, roles, access rules, authentication, activity, settings and protected endpoints |
| Production | No cutover of the old service. Test via standalone builds and disposable data only |

## Host interfaces

The root Go package owns the HTTP listener, auth boundary, scope selection, database setup,
migration, Local operations, jobs, events and extensions. All POST APIs use same-origin
JSON and X-Requested-With (except explicit binary uploads). Use request contexts, generic
error JSON and never return a raw OS path. A logical path is a string[] of safe components.
The main process supplies scoped roots to services. Only authenticated admins may manage
sources, install or run external code. Untrusted public shares use a separate token endpoint
and cannot call any authenticated APIs. No automatic public exposure.

### Identity and ACL

Package internal/identity wraps the database opened by the host. It provides New(db *sql.DB)
(*Service,error), Service.Register(*http.ServeMux), Service.Login(w http.ResponseWriter,
r *http.Request) (username string, ok bool), Service.Authenticate(r *http.Request)
(Principal,error), Service.Lookup(ctx context.Context, username string) (Principal,error).
Register owns /api/account/* and /api/admin/* only. Login is called after host CSRF checks
on /api/login, consumes JSON and sets the files_session cookie; on successful login host
calls its own session handler. Login handles failures. Existing files_accounts username and
bcrypt password_hash and files_sessions token (SHA256 hex), username, expires (Unix seconds)
stay authoritative. At startup after bootstrap, add a companion account metadata table
and mark the initial preexisting accounts admins once. New users are created transactionally
with a unique username, non-admin by default. Do not permit removing the last admin.
Disabling or changing permissions revokes sessions. No cross-user identity sharing.

Principal has fields Username string, Admin bool, Root []string, ReadOnly bool, plus
Allow(path []string, action string) bool for a relative path and one of read, download,
write, delete. Root is an operator-assigned existing subdirectory of FILES_ROOT for non-admins
and empty only for admins. Reject invalid roots, reserved paths, missing assignments, and
disabled accounts. Roles and groups can narrow access by prefix. Expose a Conservative()
bool for users with path restrictions so bulk operations can be refused when children might
be hidden. The host checks ancestors, filters listings, rechecks access per operation and
never grants plugin, elevated administrative or unscoped capabilities to restricted users.
Additional account tables are described to the migration layer by package-level
MigrationTables() map[string][]string (table to ordered columns, no transient tables).
Solid exports Login default from web/identity/Login.tsx with props {onLogin:(session:Session)=>void}
and Accounts default from web/identity/Accounts.tsx with props {session:Session}; session.user
is string, session.admin boolean. Provide styles scoped to these components. Account and
admin views use the existing json helper. Host provides session fields and navigation links.

### Media

Package internal/media operates only on an already authorized open file or a provider
callback. No file path from a URL is passed to tools. Export Inspect(ctx context.Context,
file *os.File, name string) (Info,error), Thumbnail(ctx context.Context,file *os.File,name string)
([]byte,error) returning PNG or JPEG, and Subtitle(ctx context.Context,file *os.File,
name string,track int) ([]byte,error) returning WebVTT. Tool subprocesses use inherited
file descriptors, timeouts and bounded output. The host supplies authenticated GET URLs
under /api/media/{stream,info,thumbnail,subtitle}?path=<URL-encoded JSON array>&track=N.
Track -1 refers to a selected external subtitle file. The server handles range streaming,
thumbnails and authorization. Solid component web/media/Viewer.tsx default export accepts
{entry:Entry; directory:string[]; entries:Entry[]; onOpen:(entry:Entry)=>void; onClose:()=>void;
actions?:JSX.Element}. It renders its own modal, and exports supportsMedia(name:string):boolean.
Local image, PDF, audio and video only. Source URLs must be same-origin and include credentials.
Use only sandboxed PDF, safe image types, no active HTML. Gallery, zoom, captions and
codec notices belong to Viewer. Download requires explicit permission from the host.
Remote preview and extension preview lifecycle are owned by the host.

### Search, folders and archives

Package internal/library receives a scoped *os.Root. All functions accept ctx context.Context
and root *os.Root as first two parameters. Export Search(ctx,root,dir []string,q string,
content bool,allow func([]string)bool)([]Hit,error), Stat(ctx,root,path []string,
recursive bool)(Details,error), Archive(ctx,root,path []string)([]ArchiveEntry,error),
Extract(ctx,root,path []string,destination []string)error, and Zip(ctx,root,paths [][]string,
out io.Writer)error. Hit fields Path []string, Name string, Directory bool, Size int64,
Snippet string. Details provides JSON fields size,modified (RFC3339),mode,owner,files,folders,
free,total,kind. ArchiveEntry provides JSON name,size,directory. No links or .files-trash
or .files-* internal directories, hidden resources or arbitrary local tools. Guard cancellation,
entry counts and expansion. Extraction creates a new destination dir, atomic publishing with
no overwrite. Never write outside it. The host handles permissions before invoking functions,
checks every search hit, denies multi-path/archive operations for restricted users and provides
POST /api/library/{search,stat,archive,extract,zip} with {path,query,content,recursive,destination,
paths} as applicable. Search returns Hit[] as lower camelCase. Solid web/library/Library.tsx
exports SearchPanel, InfoPanel and ArchivePanel with shared props {path:string[];onClose:()=>void;
onOpen:(path:string[],directory:boolean)=>void;onRefresh:()=>void;actions?:JSX.Element;writable:boolean}.
SearchPanel.path is the starting directory. Other panels use the selected file path.
The host renders these as modal panels and handles keyboard/menu integration.


## Documents and versioning

internal/documents exports a zero-value Service. Its Handle(w http.ResponseWriter,
r *http.Request, root *os.Root, allow func([]string,string)bool) (changed []string)
serves POST /api/documents/{action}, using r.PathValue("action"). The host authenticates,
checks CSRF, supplies the account root and authorizer and serializes mutations. A changed
relative path triggers a file event. All actions accept JSON with path:string[], never
absolute paths. For text up to 4 MiB, read returns text,version. Save requires a matching
version, returns a new version and creates a snapshot before replacing an existing file.
Create is exclusive. List and read earlier versions, restore with optimistic concurrency
and preserve the overwritten version. Require read and download for content, plus write
for changes. History lives under the containing directory's reserved .files-versions/
outside visible listings, scoped to the original file identity. No symlinks or reserved
components. Keep ordinary files usable on error. web/documents/Editor.tsx default export
takes {path:string[];writable:boolean;onClose:()=>void;onRefresh:()=>void;actions?:JSX.Element;
history?:boolean}, renders its own dialog including dirty-close handling, and exports
isText(name:string):boolean. Host owns new-file UI, calling create with {path,text:""}.
Host provides JSON helpers and avoids a 64 KiB body cap for this route.

## Shares

internal/sharing exports New(db *sql.DB, auth *identity.Service, root *os.Root) (*Service,error),
Service.Register(*http.ServeMux), Schema() string and MigrationTables() map[string][]string.
All persistent fields TEXT or BIGINT NOT NULL. The host initializes Schema in openDB.
The package registers POST /api/shares/{action} for authenticated browser sessions and
POST /api/shared/{action} for token access. Enforce same-origin JSON and X-Requested-With
(binary uploads excepted), with bounded bodies. Links use /#/share/<random token> on
FILES_PUBLIC_URL or the origin. Support public or named recipients, password, expiration,
view vs download, folder upload (exclusive only), revocation, own links and received
links. Revalidate the owner's current root, policy and selected file or directory identity
at every access. Reject restricted subtree shares, links, traversal and .files-* internals.
No guest host session, plugin or administrative access. Hash passwords and high entropy
tokens before storage. Show a newly created URL once. Named recipients may access their
received items by opaque ID with their own session and any required password.
web/sharing/Shares.tsx exports Shares, CreateShare and Shared. Shares takes {session:Session},
CreateShare takes {path:string[];onClose:()=>void} and renders a role=dialog section
inside the host overlay, Shared takes {token:string;session?:Session;onLogin:()=>void}
and renders a standalone page. Host handles login and routing. Provide scoped CSS.

## Operator-managed services

Private integrations stay outside the public binary, image and catalog. The service
adapter is an operator-installed executable, never a marketplace download. The host
does not accept commands, options, environment values or executable paths from scripts.
A module requesting the `services` grant can call `ctx.services.request(index)` once
in a foreground `run` hook, with no arbitrary arguments. The host independently
verifies the selection and binds the full installation revision (including source,
manifest and code hash) and account to a preconfigured adapter. This is disabled
by default. A new version needs a matching operator binding. Only the operator can
add a service, and its code must be trusted as fully as Files itself.

Set FILES_PLUGIN_SERVICES to the absolute path of a private JSON file outside
FILES_ROOT. Its keys are 64-character installation revisions from the installed app
details. Each value is an object with an absolute `executable` path outside FILES_ROOT
and an explicit `users` array. A helper receives no command-line arguments. FD 3 is
the selected read-only file or directory. Standard input carries one JSON object with
`protocol:1`, `user` (a stable account hash), `action`, `name`, `directory` (boolean),
`size`, `input` and `browse`. It returns one SDK result object on stdout. Service state
and credentials belong outside FILES_ROOT. The adapter enforces its own operation
policy. Only explicitly submitted choices can authorize outbound delivery. No
service may process downloaded code, accept an unscoped path, or log input.

## Plugin settings status

An enabled plugin may export `status(ctx): SettingsStatus` to show its current
connection or authorization state. Return a short `label`, an optional
`TagTone`, and optional explanatory `detail`. Keep all three safe to show to
the administrator. The host calls the hook on demand through the revision-bound
provider settings endpoint, with a two-second deadline and read-only access to
declared plugin data. Use local authorization records for this check. For example:

```ts
export function status(ctx: Files.Context): Files.SettingsStatus {
  return ctx.store.get('authorized')
    ? { label: '已授权', tone: 'success' }
    : { label: '未授权', tone: 'warning', detail: '请在账号与操作中完成授权。' };
}
```

Avoid putting credential values in status text. The server reports a classified
failure and a host-written explanation in development mode, without including
JavaScript exception messages or credential values.

Remote provider settings are available in the sidebar. Tool settings and
settings actions are available from the installed plugin list. The existing
`#/settings/<plugin>` route opens either kind.

`files.list(index, relativePath?)` and `files.hash(index, relativePath?)` can
address descendants of a selected local directory. Relative paths are segment
arrays. Files checks the selected directory's revision and validates the
descendant against the account root and access rules on each call.

## SDK v2 additive capabilities

The manifest API and runtime protocol stay at 1. Interactive invocation sessions
belong to the server instance and are bound to the account, plugin and installed
revision. The client releases the session when its dialog or plugin page closes.
The host also expires sessions after 15 minutes of inactivity. Back restores the
previous rendered view in the client. Plugins can update session state explicitly
when they need an undo operation.

The local path picker submits to the same hook and selection that produced it.
The host binds the picker to the session and invocation target, verifies the
declared mode and multiplicity, and checks every path against the scoped
filesystem and account read policy before populating `ctx.pickedPaths`.

Permission `ui.custom` allows an opaque-origin iframe with inline scripts and
styles. Host data is limited to the result's explicit JSON data. Frame messages
can invoke a declared action value through the host. The browser sandbox bars
top-level navigation, forms and popups; the CSP restricts subresource requests.

Permission `schedule` allows an installed plugin to declare recurring tasks. The
host persists administrator opt-in and a five-field UTC cron expression per
account, plugin revision and schedule. Reinstalling after removal or installing a
different revision requires opt-in again. Manual runs and automatic runs share
the same execution lock. Each run looks up the current administrator account
and executes the pinned revision within its scoped root. Activity records
contain the plugin ID, schedule ID and outcome.
