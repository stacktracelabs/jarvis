# Jarvis

Jarvis is a local Laravel development environment for macOS and Ubuntu. Install it once, then run `jarvis link` in a Laravel project to open it in your browser at an address like `https://shop.test`. Jarvis handles local DNS and HTTPS, and your application can reach databases and other services on `localhost`.

## Install Jarvis

On an Apple Silicon Mac or Ubuntu (arm64 or x86_64), install the latest Jarvis CLI as your usual user.

```sh
curl -fsSL https://raw.githubusercontent.com/stacktracelabs/jarvis/main/install.sh | bash
```

The script installs `jarvis` in `~/.local/bin`. Open a new terminal, or run `export PATH="$HOME/.local/bin:$PATH"` in your current one. Then set up the development environment.

```sh
jarvis install
```

Jarvis sets up PHP 8.5, Composer, Nginx, local DNS, and HTTPS. It asks for `sudo` when it needs to configure system services. Open a fresh terminal to use the installed tools.

On the first install in a terminal, Jarvis asks whether to include Node.js LTS, npm, and fnm. Press Enter for the PHP stack alone. When setting up a new environment from a script, `jarvis install` with noninteractive input installs the PHP stack. Use `jarvis install --with node` to include Node.

To add Node to an existing environment, run `jarvis add node` and open a fresh terminal. Running `jarvis install` again repairs the stack and the components you selected. Environments created with a version that bundled Node keep it and their selected Node version on upgrade.

If you already use fnm, Jarvis reuses its executable and Node directory. It adds the selected Node.js LTS if missing and keeps your existing default. If fnm is absent, Jarvis installs its own copy.

## Open a project in your browser

To serve an existing Laravel project, run `jarvis link` from its root directory.

```sh
cd ~/code/shop
jarvis link
# https://shop.test
```

Open the printed URL in your browser. Jarvis uses the directory name for the hostname and serves Laravel's `public/` directory. Set `APP_URL=https://shop.test` in your project's `.env` if you want Laravel to generate URLs with that hostname.

To choose a hostname yourself, use `jarvis link shop-preview` for `https://shop-preview.test`. For a project with a different layout, specify the directory that contains its entry point, for example `jarvis link --root web`.

Use `jarvis sites` to list your sites, their URLs, and their PHP versions. Run `jarvis unlink` from the project root to stop serving it, or `jarvis unlink shop-preview` from any directory.

## Use Vite and Reverb

With Node installed, run `npm run dev` in the linked project. The Laravel Vite plugin discovers the site's TLS certificate using the project directory name. If the site has a different name, set the hostname in your existing Laravel plugin options.

```js
laravel({ input: ['resources/js/app.js'], detectTls: 'shop.test' })
```

Vite chooses its next free port and the plugin writes the address to `public/hot`, for example `https://shop.test:5174`. Assets and hot updates use that address both locally and from a connected machine.

For Laravel Reverb, set `REVERB_HOST=shop.test`, `REVERB_SCHEME=https`, and `REVERB_PORT=8080` in your project's environment. Use the same port for `REVERB_SERVER_PORT`. Laravel's standard Echo configuration reads the corresponding `VITE_REVERB_*` values. Start the server from the project root with `php artisan reverb:start`. For a second Reverb process on the same machine, choose an unused port for that project.

## Open sites from another machine

Install Jarvis and run `jarvis install` on both machines. On the machine serving the projects, enable access on an IP address your Mac can reach over your LAN or VPN.

```sh
jarvis remote enable
```

Choose the interface and IP from the menu. For a script, you can pass the IP directly, for example `jarvis remote enable 192.168.1.20`. Jarvis prints a connection command and a single-use code valid for ten minutes. On the Mac, run the printed command and paste the code at the prompt.

```sh
jarvis connect 192.168.1.20:7443
jarvis sites
```

If macOS asks for Local Network access, allow Jarvis to connect and repeat the command if the first attempt ended. Open the site's usual URL, such as `https://shop.test`, in your browser. The Mac resolves the hostname to the selected server IP and trusts that environment’s development authority for `.test`. The browser connects to the server on the web, Vite, or Reverb port shown in the URL. Devices that can reach the selected address can also reach the published sites and their development ports. Pairing controls site discovery and trust. Laravel and its databases run on the machine where you linked the site.

Jarvis reconnects automatically and picks up changes made with `jarvis link` and `jarvis unlink`. You can connect to several environments. If two advertise the same hostname, `jarvis sites` shows the conflict and the established site keeps its URL, including while its server is offline.

To remove a saved connection from the Mac and free its site names, run `jarvis disconnect 192.168.1.20:7443`.

Remote access starts off. To stop incoming connections, run `jarvis remote disable` on the server. To pair another client, run `jarvis remote enable` again for a fresh code. You can choose a different listening port by supplying an address such as `192.168.1.20:8443`.

## Run PHP and Composer

Run Artisan and Composer from your project directory with the same PHP version that serves the site.

```sh
jarvis php artisan migrate:status
jarvis composer install
```

Both commands keep your working directory and accept the usual PHP or Composer arguments. Inside a linked project's subdirectories they use that project's PHP version. Outside linked projects they use the default.

If one project needs PHP 8.4, install that version once. Then select it for the project with `jarvis php use`.

```sh
jarvis php install 8.4
cd ~/code/shop
jarvis php use 8.4
jarvis php --version
```

Web requests to `shop.test` now use PHP 8.4. So do `php`, Artisan, and Composer commands you run inside the project directory. To change the default for projects without a pinned version, run `jarvis php default 8.4`.

## Build from source

With Go 1.22 or later, you can build and install the CLI from the repository root. Then open a new terminal and run `jarvis install`.

```sh
go run ./cmd/jarvis install --cli-only
```
