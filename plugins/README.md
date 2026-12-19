# Files official plugins

[Catalog](catalog.json) · [Provider API](provider.go) · [SMB implementation](smb.go) · [Design](../docs/design.md)

The Files binary embeds this catalog and the compiled providers. Check for updates
requests the public catalog from this directory on main. The server compares numeric
major.minor.patch versions. Only metadata is fetched. Install a newer Files build to
use a newer bundled provider. Bump its version here when shipping provider changes.

SMB requires rclone on the server. Enable the plugin, configure a server, port, share,
username and optional domain, and enter the password to connect. Only the connection
profile and enablement are stored. Use Forget to remove the saved profile.
