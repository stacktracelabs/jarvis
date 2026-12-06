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

Jarvis sets up PHP 8.5, Composer, Nginx, and Node.js LTS with fnm and npm. It asks for `sudo` when it needs to configure system services. Open a fresh terminal to use the installed tools. You can rerun `jarvis install` to repair the environment.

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

## Use a different PHP version

If one project needs PHP 8.4, install that version once. Then select it for the project with `jarvis php use`.

```sh
jarvis php install 8.4
cd ~/code/shop
jarvis php use 8.4
php --version
```

Web requests to `shop.test` now use PHP 8.4. So do `php`, Artisan, and Composer commands you run inside the project directory. To change the default for projects without a pinned version, run `jarvis php default 8.4`.

## Build from source

With Go 1.22 or later, you can build and install the CLI from the repository root. Then open a new terminal and run `jarvis install`.

```sh
go run ./cmd/jarvis install --cli-only
```
