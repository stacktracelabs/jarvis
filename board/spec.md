# Jarvis

Jarvis je vlastný nástroj na správu natívnych vývojových prostredí na macOS a Ubuntu. Na Macu preberá úlohu Laravel Valetu. Každý stroj dokáže samostatne hostovať a testovať projekty. Prepojenie strojov neskôr umožní otvoriť vzdialený web z Macu cez súkromnú VPN pod rovnakou adresou, akú používa agent na serveri.

Základnou jednotkou je adresár projektu alebo konkrétneho Git worktree. Jarvis mu priradí stabilnú HTTPS adresu, napríklad `https://obchod-platby.test`. Kód, PHP, Vite aj Reverb bežia na stroji, kde leží worktree. Databáza a Redis môžu ďalej používať `localhost`.

## 1. Samostatné prostredie na jednom stroji

Cieľom prvej fázy je celý lokálny vývojový cyklus na **každej platforme zvlášť**. Platí aj pre Ubuntu bez grafického rozhrania, na ktorom pracuje agent.

Prvým míľnikom je opakovateľná inštalácia a sprístupnenie PHP projektu cez HTTPS. [Scope 01 · Lokálne PHP prostredie s HTTPS](01-lokalne-php-prostredie.md)

- **Príprava stroja.** `jarvis install` pripraví natívne PHP, PHP-FPM, Nginx, Composer, fnm a Node.js, nastaví lokálne DNS pre `.test` a dôveru vo vývojovú certifikačnú autoritu. Systémové služby sa spustia aj po reštarte. Samostatné weby sú v tejto fáze dostupné cez loopback.
- **Registrácia webu.** Používateľ alebo agent spustí `jarvis link` v adresári worktree. Jarvis odvodí meno z adresára alebo prijme zadané meno, nastaví webový koreň Laravelu na `public/`, priradí PHP a vystaví certifikát pre zvolenú doménu. Výstupom príkazu je URL, ktorú možno hneď otvoriť. Opakované spustenie pre ten istý worktree zachová jeho adresu.
- **Viac projektov.** Každý registrovaný worktree má vlastnú doménu a môže používať vlastnú podporovanú verziu PHP. Rovnakú verziu má používať PHP-FPM aj projektové príkazy ako Artisan. Jarvis vie vypísať registrované weby a zrušiť registráciu po skončení práce. Ak meno už patrí inému worktree, oznámi kolíziu a zachová pôvodné smerovanie.
- **Vite a Reverb.** V ďalšom míľniku lokálnej fázy Jarvis zabezpečí pridelenie interných portov a smerovanie HTTPS a WebSocketov ku konkrétnemu worktree. Vývojár nastavuje `APP_URL`, Vite aj Reverb a spúšťa dev stack bežným projektovým príkazom. Cieľom je, aby Laravel Vite plugin zapísal do `public/hot` adresu dostupnú z prehliadača, napríklad `https://vite.obchod-platby.test`, a aby Reverb prijímal spojenia cez `wss://`.

### Kedy je prvá fáza hotová

Každý scenár overíme samostatne na macOS aj na Ubuntu. Na Ubuntu možno použiť prehliadač spustený na tom istom stroji.

1. Po prvotnom nastavení zaregistrujeme Laravel projekt a otvoríme jeho `.test` URL cez HTTPS. Prehliadač certifikátu dôveruje a aplikácia aj Artisan používajú PHP zvolené pre projekt.
2. Spustíme dva worktrees jedného projektu súčasne. Oba načítajú vlastné assety. Po úprave súboru v prvom worktree Vite aktualizuje správnu stránku a druhá ostane bez zmeny.
3. V oboch worktrees spustíme Reverb. Udalosť odoslanú z aplikácie dostane klient príslušného worktree. Vývojár pri tom ručne neprideľuje porty.
4. V aplikácii s podporou passkeys zaregistrujeme a následne použijeme passkey na jej stabilnej HTTPS doméne.
5. Po reštarte stroja zostanú registrované domény a certifikáty funkčné. Po zrušení registrácie jedného worktree druhý web naďalej funguje.

## 2. Prepojenie prostredí cez VPN

Táto fáza nasleduje po overení samostatného prostredia na oboch platformách. Využije tie isté weby, domény a projektové príkazy.

- Používateľ na Macu raz pripojí Ubuntu server, napríklad cez `jarvis connect devbox`. Jarvis cez overené SSH získa zoznam webov a verejný certifikát vývojovej autority servera. Súkromný kľúč autority zostáva na stroji, ktorý certifikáty vydáva.
- Resolver na Macu smeruje lokálne mená na loopback a mená vzdialených webov na VPN adresu príslušného servera. Prehliadač nadviaže HTTPS alebo WSS spojenie priamo so serverom. Prístup zvonka je obmedzený na súkromnú VPN.
- Registrácia a zrušenie vzdialeného webu sa automaticky prejavia aj na pripojenom Macu. Ak bol Mac vypnutý, zoznam sa zosúladí po opätovnom pripojení. Pri kolízii mien Jarvis identifikuje dotknuté weby a zachová existujúce smerovanie.

Fázu overíme vytvorením worktree na Ubuntu pri vypnutom Macu. Agent na serveri otvorí jeho HTTPS adresu a otestuje aplikáciu. Po pripojení Macu používateľ otvorí tú istú adresu, načíta assety, uvidí zmenu cez Vite HMR a prijme udalosť cez Reverb. Postačí mu URL bez čísla portu a bez ďalšej konfigurácie worktree.
