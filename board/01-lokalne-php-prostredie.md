# Scope 01 · Lokálne PHP prostredie s HTTPS

Prvý míľnik je hotový, keď na čistej macOS aj Ubuntu VM stačí spustiť `jarvis install`, v pripravenom Laravel projekte zavolať `jarvis link` a otvoriť funkčný web na dôveryhodnej HTTPS adrese. Opakovaním `install` vie vývojár opraviť aj poškodenú inštaláciu.

Jarvis bude jedna CLI aplikácia napísaná v **Go**, distribuovaná ako binárka pre príslušný systém a architektúru. Pravidlá pre projekty, PHP a certifikáty sú spoločné. Platforma určuje spôsob inštalácie balíkov, registrácie služieb, nastavenia DNS a dôvery v certifikáty.

## Čo pripraví `jarvis install`

| Súčasť | Dohodnuté správanie a návrh realizácie |
| --- | --- |
| Nginx | Lokálny webserver na loopbacku, HTTP na porte 80 presmerované na HTTPS na porte 443. Každý registrovaný web má vlastné meno, dokumentový koreň a priradený PHP-FPM socket. |
| PHP | Predvolené **PHP 8.5** s CLI, FPM a rozšíreniami potrebnými pre Laravel. **PHP 8.4** sa dá doinštalovať vedľa 8.5. Pre príkladovú aplikáciu navrhujeme aj PDO SQLite. [Požiadavky Laravelu](https://laravel.com/docs/13.x/deployment#server-requirements) |
| Composer | Composer 2 dostupný ako `composer` v termináli. Návrh používa oficiálny Composer PHAR a overený inštalátor, aby sa pre Composer použilo rovnaké PHP ako pre Artisan. [Inštalácia Composera](https://getcomposer.org/doc/faqs/how-to-install-composer-programmatically.md) |
| fnm a Node.js | Jarvis nainštaluje `fnm` pre vývojársky účet a cezňho aj funkčné `node` a `npm`. Návrh pre čistú inštaláciu je aktuálna Node LTS. Zvolenú vetvu si Jarvis zapamätá. Inicializácia pre nový zsh alebo bash sa vloží raz. Pre neinteraktívny príkaz agenta bude použiteľné aj `fnm exec` s explicitnou verziou. [fnm](https://github.com/Schniz/fnm) · [Vetvy Node.js](https://nodejs.org/en/about/previous-releases) |
| DNS | Navrhujeme dnsmasq vyhradený pre `.test`, viazaný na loopback. Na macOS sa pre zónu použije `/etc/resolver/test`. Na Ubuntu sa zóna nasmeruje cez `systemd-resolved` na lokálnu adresu dnsmasq oddelenú od systémového DNS stubu. Bežné DNS aj DNS z VPN si zachovajú svoje smerovanie. [dnsmasq](https://dnsmasq.org/docs/dnsmasq-man.html) · [Smerovanie DNS v systemd](https://www.freedesktop.org/software/systemd/man/latest/resolved.conf.html) |
| Certifikáty | Jedna vývojová certifikačná autorita pre každý stroj. Jarvis v Go vytvorí autoritu, uloží jej kľúč s obmedzenými oprávneniami a zavedie dôveru vo verejný certifikát. Pre web vydá samostatný certifikát s presným DNS menom v SAN. Overí sa systémový klient aj prehliadač používaný na danej VM. [Go crypto/x509](https://pkg.go.dev/crypto/x509) · [Úložisko dôvery v Ubuntu](https://ubuntu.com/server/docs/how-to/security/install-a-root-ca-certificate-in-the-trust-store/) |

Na **macOS** Jarvis pripraví Homebrew, podľa potreby aj jeho predpoklady, a použije verziované PHP balíky. Na **Ubuntu** použije APT a schválený podpísaný PPA Ondřeja Surého pre paralelné PHP vetvy. Nginx a dnsmasq pochádzajú z distribúcie. Systémové služby zabezpečí na macOS `launchd` a na Ubuntu `systemd`, aby bol web dostupný aj po reštarte. Jarvis sa spúšťa pod vývojárskym účtom a zvýšené oprávnenia použije na konkrétne systémové kroky. [Homebrew](https://docs.brew.sh/Installation) · [PHP 8.5 v Homebrew](https://formulae.brew.sh/formula/php@8.5) · [PHP PPA pre Ubuntu](https://launchpad.net/~ondrej/+archive/ubuntu/php)

## Čo znamená idempotentná inštalácia

`install` pri každom spustení porovná požadovaný stav so skutočnosťou. Overí dostupnosť bináriek, konfiguráciu a stav služieb, PHP-FPM sockety, odpoveď systémového resolvera a dôveru v autoritu. Na konci vypíše, čo doplnil alebo opravil.

| Stav pred spustením | Očakávaný výsledok |
| --- | --- |
| Čistý stroj | Doplní chýbajúce súčasti a pripraví funkčný stack. |
| Zdravá inštalácia | Zachová zvolené verzie, registrácie webov, platné certifikáty aj identitu autority. Služba dostane reload len pri zmene svojej konfigurácie. |
| Zastavená služba, chýbajúci spravovaný súbor alebo odstránená dôvera | Spustí službu, obnoví súbor z registrovaného stavu alebo znova zavedie dôveru existujúcej autorite. Web s chýbajúcim či končiacim certifikátom dostane platný certifikát. |
| Prerušený beh alebo súbežné príkazy | Ďalší beh dokončí chýbajúce kroky. Zápisy do registra a konfigurácie sa serializujú. Nginx dostane novú konfiguráciu až po úspešnej validácii. |
| Cudzia služba drží potrebný port alebo chýba súkromný kľúč už dôveryhodnej autority | Príkaz skončí s konkrétnou diagnózou. Prevzatie cudzej služby alebo výmena identity autority vyžaduje samostatné rozhodnutie používateľa. |

## Registrácia webu a výber PHP

**`jarvis link [meno]`** sa spúšťa v adresári projektu alebo worktree. Bez argumentu odvodí meno z názvu adresára. Laravel rozpozná podľa štruktúry, napríklad prítomnosti `artisan` a `public/index.php`, a ako koreň webu použije `public/`. Pri nejednoznačnej štruktúre navrhujeme prijať koreň výslovne cez `--root`. Jarvis uloží absolútnu cestu, meno a výber PHP, pripraví DNS, Nginx a certifikát a vráti napríklad `https://obchod.test`. Kolízia s iným adresárom skončí vysvetlením, opakovaný príkaz pre ten istý web zachová registráciu.

**Konfigurácia aplikácie patrí vývojárovi.** Detekcia slúži iba na výber webového koreňa. Hodnoty `APP_URL`, obsah `.env`, závislosti projektu a nastavenia `vite.config.*` či Reverbu sú mimo správy Jarvisu. Vývojár pripraví projekt a nastaví jeho adresy podľa URL, ktorú dostane z `link`. Vite HMR a Reverb majú vlastný neskorší míľnik lokálnej fázy.

Navrhované rozhranie správy PHP rozlišuje tri voľby:

| Príkaz | Účinok |
| --- | --- |
| `jarvis php install 8.4` | Doplní CLI, FPM a rozšírenia pre 8.4. Weby ďalej používajú svoju doterajšiu verziu. |
| `jarvis php default 8.4` | Nastaví predvolenú verziu pre CLI a weby, ktoré dedia predvolené PHP. |
| `jarvis php use 8.5` | Pripne PHP 8.5 aktuálnemu registrovanému worktree. Nginx vyberie jeho FPM socket. V termináli tohto worktree použijú rovnakú verziu aj bežné `php artisan` a `composer`. |

Pre terminál navrhujeme umiestniť do `PATH` vstupné príkazy `php` a `composer`, ktoré vyberú PHP podľa pracovného adresára a registra Jarvisu. Vo worktree aj jeho podadresároch sa použije projektová verzia, inde predvolená. Dva terminály tak môžu používať rôzne verzie súčasne. Súčasťou správy registrácií bude aj výpis webov a zrušenie registrácie.

## Overenie vo VMPal

Inštalácia, poruchové skúšky, reštarty aj overovanie webu patria **výhradne do pripravených VM**. Na fyzickom Macu sa Jarvis netestuje. Cez VMPal MCP boli overené tieto samostatné východiskové body:

| VM | Systém hlásený VMPal | Snapshot |
| --- | --- | --- |
| `macOS JARVIS` | macOS 27.2.1 | `Clean Install` |
| `Ubuntu JARVIS` | Ubuntu 24.04.5 LTS | `Clean Install` |

Nasledujúce scenáre sa vykonajú na oboch VM počas implementácie. Snapshot každej VM slúži na zopakovanie celého postupu z čistej inštalácie.

1. Spustiť `install` na čistej VM. V novom termináli overiť PHP 8.5, Composer, fnm, Node a npm. Overiť aj spustenie Node v neinteraktívnej relácii agenta.
2. Pripraviť Laravel projekt v používateľskom adresári a spustiť `link`. Systém musí vyriešiť doménu. Bežná Laravel trasa musí cez HTTPS vrátiť odpoveď v prehliadači aj cez `curl` so zapnutým overovaním certifikátu. Súbory aplikácie vrátane `.env` zostanú po registrácii rovnaké. Overiť aj fungovanie DNS mimo `.test`.
3. Pridať PHP 8.4 a druhý worktree, pripnúť mu 8.4 a prvý nechať na predvolenej 8.5. V oboch termináloch aj cez web overiť zhodu CLI, Composera a FPM s verziou pridelenou konkrétnemu webu. Potom zmeniť predvolenú verziu na 8.4 a späť. Prvý worktree sleduje predvolenú verziu, druhý stále používa 8.4.
4. Zopakovať `install` a `link` na zdravom systéme. Porovnať adresy webov, verzie, odtlačky certifikátov aj počet záznamov v shell profile. Potom zastaviť FPM, odstrániť jeden spravovaný vhost a overiť, že ďalší `install` obnoví oba weby s pôvodnou CA.
5. Prerušiť inštaláciu po čiastočnom nastavení a zopakovať ju. Po následnom reštarte VM oba weby fungujú s dôveryhodným HTTPS. Pred nezávislým opakovaním čistého scenára možno VM vrátiť na jej `Clean Install`.
