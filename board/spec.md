# Jarvis product specification

Jarvis provides a native Laravel development environment on macOS and Ubuntu, including headless Ubuntu machines used by agents. Each linked project gets a stable HTTPS URL such as `https://shop.test`. The application runs on the same machine as its local services, so it can reach databases and Redis through `localhost`.

## Phase 1. Standalone development

Each machine works independently. A developer or agent links a project directory with one command and receives its HTTPS URL. Each project can use its own PHP version for both web requests and CLI commands. A passkey-enabled application must support registration and sign-in on its stable HTTPS origin. [Scope 01. Local PHP environment](01-local-php-environment.md)

## Phase 2. Private access to remote Laravel sites

A developer enables remote access on a server and pairs a Mac using the server's IP address and a one-time code. The same workflow works on a LAN or over WireGuard. The Mac can connect to several servers at once and open their Laravel sites at their usual HTTPS addresses. Each authenticated Jarvis tunnel carries site updates and web traffic. [Scope 02. Remote Laravel sites](02-remote-laravel-sites.md)

## Later milestones. Vite and Reverb

Vite is the next milestone. Jarvis allocates internal ports per site and routes asset requests and hot reload connections to that site's Vite server. The developer configures Vite and starts the usual development command. The URL in `public/hot` must work in the browser for both local and remote sites. With two sites running, an edit reloads the matching site's assets.

Reverb uses the site's secure WebSocket route so Echo can receive broadcasts over `wss://`.
