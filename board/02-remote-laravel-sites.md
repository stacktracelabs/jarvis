# Scope 02. Remote Laravel sites

A developer pairs two Jarvis environments across a reachable LAN or VPN. The machine hosting a site serves the same hostname and ports to local and remote browsers.

## Enable access

Remote access starts off. Running `jarvis remote enable` always prompts for an address, listing active interface names and IPs. The developer can also pass a specific IP and optional control port. The default control port is 7443. Enabling access prints the client command and a single-use pairing code that expires after ten minutes. The selected binding survives restarts. Running the command again for the same address issues a fresh code.

The client runs `jarvis connect <ip>:<port>` and supplies the code. The code pins the server identity. Mutual TLS authenticates catalog updates. The client trusts the server's dedicated development authority for TLS under `.test`. All private keys stay on their originating machine.

## Reachability and ownership

The client resolves each imported site to the selected server IP. Browsers connect to that IP on the port in the URL. Devices with network access to this address can open the sites and their development ports. Access to the catalog requires pairing.

The server advertises all its active links. Link and unlink changes reach connected clients automatically. Clients retain existing name ownership while offline and reconcile on reconnect. Local names and previously established remote names keep their owner when a new peer advertises a duplicate. `jarvis sites` shows the owner and conflict. Disconnecting releases the names and removes the server's development trust when no remaining pairing uses it.

`jarvis remote disable` closes the control and published web listeners and active connections. Local development continues. The command name `share` is reserved for future public sharing.

## Acceptance criteria

- The address picker works with one or several interfaces. An explicit address bypasses it.
- A paired Mac opens a linked Ubuntu site over trusted HTTPS. DNS and the browser connection both identify the selected Ubuntu IP. Unpaired devices can reach published ports, and cannot read the catalog or reuse a pairing code.
- Changes to links, duplicate names, offline peers, and a client disconnect preserve the documented name ownership.
- Disabling access closes browser connections on the selected interface. The server still serves the same URLs on loopback.
