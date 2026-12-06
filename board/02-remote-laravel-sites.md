# Scope 02. Remote Laravel sites

A developer on a Mac can open a Laravel site served by Jarvis on Ubuntu at the same HTTPS URL used on the server. The client needs network access to the server's IP address and port. A LAN address and a WireGuard address work the same way.

## Enable access and pair a client

- Remote access is off after installation. On the server, `jarvis remote enable` starts a service on a selected local IP address and prints the connection command and a short-lived, single-use pairing code. If the machine has several addresses, the developer can choose which one to expose.
- On the Mac, the developer runs `jarvis connect <ip>:<port>` and enters the code when prompted. Pairing authenticates the server and authorizes this client. Jarvis remembers the pairing and reconnects automatically after sleep or a network interruption.
- Enabling access persists across server restarts. `jarvis remote disable` closes the listener and active tunnels. The server continues to serve its sites locally. The `jarvis share` command name is reserved for a future public tunnel.

## Opening a site

The server advertises all its linked sites to each paired client. A normal `jarvis link` or `jarvis unlink` on the server updates connected clients. After reconnecting, the Mac reconciles its routes with the server's current list, including sites added or removed while it was offline.

On the Mac, `.test` names resolve to loopback. Local Jarvis serves browser HTTPS using the Mac's existing development CA. For a remote site, it forwards requests and responses through the encrypted, authenticated tunnel to the server's local web endpoint, preserving the original hostname and HTTPS origin. The Laravel application, PHP, databases, and project files stay on the server.

A Mac can use local sites and several remote environments simultaneously. `jarvis sites` identifies the environment serving each hostname. If another environment advertises a name already in use, the established route keeps its owner and Jarvis reports the conflict. While a server is offline, its names stay assigned to it and a browser request reports that the environment is unavailable.

## Acceptance criteria

1. Enable remote access on Ubuntu, pair a Mac by IP, and open an existing Laravel route in the Mac's browser. Verify the expected application response and trusted HTTPS at its original `.test` URL.
2. Disconnect the Mac. Link one project and unlink another on Ubuntu. Reconnect and verify that both changes appear automatically.
3. Use a local site and sites from two connected servers at the same time. Introduce a duplicate hostname and verify that the existing site still answers and the conflict is visible.
4. Verify that an unpaired client cannot list or open sites through the listener and that a consumed pairing code cannot authorize a second client.
5. Disable remote access while connected. Verify that the tunnel closes, the Mac reports the remote site as unavailable, and the same site still opens on Ubuntu.
