# Scope 03. Daily Laravel development

A normal link makes the site's TLS certificate available for Laravel's development tools. Application configuration belongs to the project. Local and remote browsers use the same project settings.

Vite selects an available port and the Laravel Vite plugin writes its HTTPS origin to `public/hot`. If the linked hostname differs from the name inferred by the plugin, the developer can specify it through the plugin's `detectTls` option. While the environment is accessible remotely, its selected interface serves assets and hot updates on that hostname and port.

Laravel Reverb uses the site's certificate and the host and port configured by the developer. Echo uses its standard WebSocket path and Laravel publishes events using its normal configuration. Each simultaneously running Reverb process needs an available port.

## Acceptance criteria

1. Open a Laravel site over trusted HTTPS. PHP-FPM, Artisan, and Composer use the selected PHP branch, including when a second project uses another branch.
2. Run two Vite servers with their default port selection. Both hot files contain the corresponding site hostname and actual port. Each project hot-updates independently in a browser on the server and on a paired machine.
3. Broadcast an event through Laravel. The matching Echo subscriber receives it over WSS, and the other project's subscriber stays unchanged.
4. Register a passkey, sign out, and sign in with that credential. The application verifies the challenge, origin, relying party and signature.
5. Repeat installation and restart the machine. Site names, PHP selections, published interface and trust persist. After restarting normal project commands, existing passkeys, HMR, and broadcasts work again.
