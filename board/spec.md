# Jarvis product specification

Jarvis manages native development environments on macOS and Ubuntu, including headless Ubuntu machines used by agents. A project or Git worktree gets a stable HTTPS URL such as `https://shop-payments.test`. The application and its services run on the machine that owns the worktree, so it can reach local databases and Redis through `localhost`.

## Phase 1. Standalone development

Each machine must support the full local workflow independently.

- **PHP and HTTPS.** A developer or agent registers a worktree with one command and receives its URL. Each worktree can select a PHP version for both web requests and CLI commands. [Scope 01: Local PHP environment](01-local-php-environment.md)
- **Vite and Reverb.** In a later local milestone, Jarvis allocates internal ports per worktree and routes HTTPS and WebSocket traffic to the corresponding services. The developer configures the application and starts the usual development command. The URL written to `public/hot` must be reachable from the browser, and Echo must reach Reverb over `wss://`.

The complete local workflow must work on both platforms. With two worktrees running, editing a file reloads the matching site's assets and a broadcast reaches that worktree's client. A passkey-enabled application must support registration and sign-in on its stable HTTPS origin.

## Phase 2. Access over a private VPN

After standalone development works on both platforms, the Mac can connect to a remote Jarvis environment once, for example with `jarvis connect devbox`.

- Over authenticated SSH, the Mac retrieves the server's site registry and public CA certificate. The signing key stays on the server.
- The Mac resolves local site names to loopback and remote names to the server's VPN address. The browser connects directly to the server over HTTPS or WSS. Remote access is restricted to the private VPN.
- Registrations and removals propagate to connected clients and sync after reconnection. If two environments claim the same name, Jarvis identifies both and preserves the existing route.

To verify this workflow, an agent must be able to create and use a worktree while the Mac is offline. Once the Mac reconnects, the developer can open the agent's URL, see a Vite update, and receive a Reverb event without looking up a port.
