# Scope 01. Local PHP environment with HTTPS

On a clean macOS or Ubuntu machine, run `jarvis install` and then `jarvis link` in a Laravel project directory to serve the application over HTTPS. Jarvis ships as a Go CLI binary for each target platform. These commands must work independently of any connected machine.

## Native stack

| Component | Requirement |
| --- | --- |
| Packages and services | Use Homebrew and `launchd` on macOS. Use APT, the signed `ondrej/php` PPA, and `systemd` on Ubuntu. Prepare package manager prerequisites on a clean machine. Run Jarvis as the developer and elevate individual system operations. Managed services must start after reboot. |
| Web server | Nginx accepts local connections on loopback. HTTP on port 80 redirects to HTTPS on port 443. Each registered hostname has its own document root and routes to the selected PHP-FPM socket. |
| PHP and Composer | Install PHP 8.5 by default, with CLI, FPM, the extensions required by Laravel, and PDO SQLite. PHP 8.4 can be installed alongside it. Composer 2 uses the same PHP interpreter as Artisan in each project. |
| Node.js | Install fnm for the developer account. On first install, select the current Node.js LTS with npm. Preserve that selection on repair. Initialize bash and zsh once and support noninteractive use through `fnm exec`. |
| DNS | Use a loopback dnsmasq resolver for `.test`. Route that zone through `/etc/resolver/test` on macOS and through `systemd-resolved` on Ubuntu. Preserve ordinary and VPN DNS routing. |
| TLS | Maintain one development CA per machine. Restrict access to its signing key and issue a certificate with the exact DNS name for each site. Both the system HTTP client and the browser must trust the chain. |

## Linking projects and selecting PHP versions

`jarvis link [name]` derives the default hostname from the project directory name and prints the site's HTTPS URL. It can identify a Laravel document root from the presence of `artisan` and `public/index.php`. Other layouts use an explicit `--root`. Jarvis stores the project path, document root, hostname, and PHP selection in its own registry. The developer owns application settings, including `.env`, `APP_URL`, Vite, and Reverb.

| Command | Behavior |
| --- | --- |
| `jarvis php install 8.4` | Adds the branch and its extensions while preserving current PHP selections. |
| `jarvis php default 8.4` | Selects the default for unpinned sites and CLI commands outside registered projects. |
| `jarvis php use 8.5` | Pins the current project to that installed branch. Web requests, `php`, and Composer use it. CLI selection follows the working directory, including subdirectories. |
| `jarvis sites` / `jarvis unlink` | Lists registered sites or removes a registration. Other sites retain their routes. |

## Install and repair guarantees

- On each run, check installed binaries, services, FPM sockets, DNS, and certificate trust against the desired state. Report changes. A healthy repeat preserves version selections, registrations, valid certificates, and running services.
- Restore missing managed configuration, restart stopped services, repair trust in the existing CA, and reissue missing or expiring site certificates.
- Serialize registry and configuration changes. Resume interrupted operations on retry. Validate candidate Nginx configuration before applying it.
- Identify hostname and port conflicts and preserve the existing owner. If a trusted CA loses its private key, report the recovery needed and require an explicit decision before replacing its identity.

## Acceptance criteria

Run installation, recovery, reboot, and browser tests only inside the designated `macOS JARVIS` and `Ubuntu JARVIS` VMPal guests. Each guest's `Clean Install` snapshot is the baseline.

1. From a clean guest, run `install`. Check PHP, Composer, fnm, Node.js, and npm in a fresh shell and run Node.js from a noninteractive shell.
2. Register a prepared Laravel project. Open a route with normal TLS verification in both a browser and `curl`. Verify DNS outside `.test` and confirm registration preserves the application files.
3. Serve two projects with PHP 8.5 and 8.4. Switch the default and verify that the pinned project keeps its version in both FPM and CLI.
4. Repeat `install` and `link` on a healthy system. Then stop FPM and remove a managed site configuration. One `install` must restore both sites with the original CA.
5. Interrupt setup and repeat it. After reboot, both registered sites must serve trusted HTTPS before another Jarvis command runs.
