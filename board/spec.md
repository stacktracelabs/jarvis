# Jarvis product specification

Jarvis provides a native Laravel development environment on macOS and Ubuntu, including headless Ubuntu machines used by agents. Each linked project gets a stable HTTPS URL such as `https://shop.test`. The application runs on the same machine as its local services, so it can reach databases and Redis through `localhost`.

## Phase 1. Standalone development

PHP, Composer, Nginx, DNS, and HTTPS form the base environment. Optional components are selected per environment, beginning with Node.js. Future database services can use the same selection mechanism.

Each machine works independently. A developer or agent links a project directory with one command and receives its HTTPS URL. Each project can use its own PHP version for both web requests and CLI commands. A passkey-enabled application must support registration and sign-in on its stable HTTPS origin. [Scope 01. Local PHP environment](01-local-php-environment.md)

## Phase 2. Private access to remote Laravel sites

A developer enables remote access on a server and pairs a Mac using the server's IP address and a one-time code. The same workflow works on a LAN or over WireGuard. The Mac can connect to several servers at once and open their Laravel sites at their usual HTTPS addresses. Paired environments exchange site names and a development trust anchor. The browser connects directly to the selected server IP on the port in the URL. [Scope 02. Remote Laravel sites](02-remote-laravel-sites.md)

## Phase 3. Daily Laravel development

A developer runs Vite and Reverb on the machine hosting each project. Browser assets, hot updates, broadcasts, and passkeys use the site's hostname with the standard HTTPS and development service ports. A local site and a site reached through a paired environment use the same project configuration. [Scope 03. Daily Laravel development](03-daily-laravel-development.md)
