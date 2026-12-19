# Files

A self-hosted file manager for Linux. The Go executable serves its SolidJS interface directly.
It uses SQLite or PostgreSQL for accounts, sessions and plugin settings. Files stay on disk.
The interface is in Chinese.

## Features

- Browse local directories, filter by name and preview text and raster images.
- Upload, download, create folders, rename, move and copy files. Name conflicts never overwrite.
- Send files or directories to the trash and restore them at the original location.
- Save a read-only SMB profile and copy individual remote files into a local folder.
- Check the [official Files catalog](plugins/) for bundled provider updates.

Reads, copies and uploads are limited to 32 MiB per file. Inline previews are limited to
4 MiB. Directories support up to 10,000 entries. Use a Linux filesystem with hard links and
renameat2 support. The reserved .files-trash directory stays inside the root. Trash has no
automatic purge. Back it up with the files. This release is designed for one local administrator.

## Quick start

Build with Go 1.27.4, a C compiler, Node 26, npm and Make. The browser assets are compiled
once. Running Files only needs the binary and, for remote SMB shares, rclone.

```bash
make build
export FILES_ROOT="$HOME/.local/share/files/data"
install -d -m 700 "$FILES_ROOT"
export DATABASE_URL="$HOME/.local/share/files/files.sqlite"
export FILES_ADMIN=admin
read -rs -p 'Initial password (12–72 bytes) ' FILES_PASSWORD
export FILES_PASSWORD
./bin/files
unset FILES_PASSWORD
```

Open http://127.0.0.1:8317. The first start creates an administrator if the database is empty.
Omit FILES_ADMIN and FILES_PASSWORD on later starts. The administrator has full access to
the selected directory. Use a dedicated root with no sensitive mounts, device files or external
hard links. Keep your database and backups outside the root. Only bind to loopback.
Change the port with FILES_PORT. Configure RCLONE_BIN if rclone is outside PATH.

## Storage

Set DATABASE_DRIVER to sqlite (default) with an absolute file path in DATABASE_URL, or
postgresql with a PostgreSQL connection URL. Use a dedicated database with schema creation
privileges. Keep the connection URL out of version control.

To migrate an existing Files SQLite database to PostgreSQL, stop both instances. Configure
the PostgreSQL URL and set DATABASE_DRIVER=postgresql. Choose a new private backup path.

```bash
./bin/files migrate /absolute/files.sqlite /absolute/backup.sqlite
```

The command makes a SQLite snapshot, copies accounts and plugin settings to empty tables
and checks every record before committing. Sessions are excluded. Keep the original database
for rollback. Changes after switching to PostgreSQL will only exist in PostgreSQL.

## Development

Run `make test` to build the web assets and test Go. Set FILES_TEST_PG to a disposable
PostgreSQL URL to include migration tests. See [design](docs/design.md) for the storage
and extension contracts. The SMB integration test expects a private loopback Samba fixture
on port 21445, share Books, with a single file under 中文 containing `Hello from Samba`
and a newline. Set FILES_TEST_SMB=1, FILES_TEST_SMB_USER, FILES_TEST_SMB_PASSWORD
and RCLONE_BIN for that fixture.

## License

GPL-3.0. See [LICENSE](LICENSE).
