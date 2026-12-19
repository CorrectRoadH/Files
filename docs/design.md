# Files architecture

Files is a single-user Linux file manager. The Go binary serves a bundled SolidJS client on
loopback. Choose a dedicated root. A signed-in administrator can read the root and import,
upload, create directories, copy, move, rename, trash and restore items there. Remote SMB
access is read-only. Never accept a filesystem path from the browser. The API takes arrays
of single path components and checks every component before opening a directory.

## Local writes

All local operations are confined to FILES_ROOT. Reject symlinks along the path, device files,
invalid names, and the reserved top-level .files-trash directory. Use directory descriptors
and Linux renameat2 with RENAME_NOREPLACE for atomic moves. Cross-device moves fail.
Upload and copy publish complete files only. An occupied destination is always a conflict.
Copy supports individual files. Moving a directory moves its contents as a unit.

Trash is a reversible move. Each entry has a random ID, original relative path and deletion
time in .files-trash/<id>/metadata.json. The moved item lives beside the metadata as item.
Persist the metadata before moving the item. Only display complete entries. Restore to the
original path without replacement. Leave the item recoverable if its parent disappeared or
the name is now occupied. There is no automatic expiry or permanent delete endpoint.
Keep this directory with the files during backup. Avoid concurrent external writers.

## Extensions and data

The host registers compiled providers. Each describes its capabilities and implements List
and Read with a cancellation context. Only the local provider handles mutations. The host
supplies a Store bound to the session identity and provider ID for settings. Store has Get,
Set and Delete with JSON values up to 16 KiB, 64 keys per scope. Plugins are trusted process
code. SQLite and PostgreSQL share the same account, expiring session and plugin schema.
The SMB password lives in the active page, expires on inactivity and is never saved.
