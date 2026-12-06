# Jarvis

Jarvis serves a local PHP project or Git worktree at a stable HTTPS address such as `https://shop.test` on macOS and Ubuntu.

## Installation

Download the archive for your operating system and CPU from [GitHub Releases](https://github.com/stacktracelabs/jarvis/releases). For an Apple Silicon Mac, choose `macos-arm64`. For Ubuntu, choose `linux-arm64` or `linux-x86_64` to match your CPU. The macOS binary carries a Developer ID signature and Apple notarization. Extract the archive and run Jarvis as your development user. It requests elevated privileges for individual system changes.

```sh
./jarvis install
```

To build from source, run these commands from the repository root with Go 1.22 or later.

```sh
mkdir -p dist
go build -o dist/jarvis ./cmd/jarvis
./dist/jarvis install
```

Open a new terminal to use `jarvis`, `php`, and `composer` from `~/.local/bin`. PHP 8.5 is the default. The installer also sets up fnm, Node.js, and npm. If another program owns a required command or port, Jarvis reports the conflict.

Run `jarvis version` to see the release version (for example, `jarvis 0.1.0` for tag `v0.1.0`). Local source builds report `jarvis dev`.

## Serve a project

```sh
cd ~/code/shop
jarvis link
# https://shop.test
php artisan --version
composer --version
jarvis sites
```

For a Laravel project with `artisan` and `public/index.php`, Jarvis serves `public/`. For a different layout, pass the document root explicitly, for example `jarvis link shop-demo --root web`. Use the printed URL in your browser and set the application's `APP_URL` yourself.

If a name is taken, Jarvis reports which project owns it. Run `jarvis unlink` from the worktree root to remove its registration, or `jarvis unlink shop-demo` from any directory.

## Select a PHP version

```sh
jarvis php install 8.4
cd ~/code/shop
jarvis php use 8.4
jarvis php default 8.5
```

The example pins the shop worktree to PHP 8.4 and sets the default to 8.5. PHP-FPM serves the shop with 8.4, and both `php` and Composer use 8.4 anywhere inside that worktree. Unpinned sites and CLI commands outside registered projects use the default.

## Repair an installation

After an interruption, repeat the original command or run `jarvis install`. Jarvis repairs the managed components using the registry in `~/.config/jarvis`. Run `jarvis sites` to see active registrations and any pending change. If a pending project directory has been deleted, remove its registration with `jarvis unlink <name>`.

Jarvis stores its development certificate authority, site certificates, and Composer in `~/.local/share/jarvis`.
