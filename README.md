# macproxy

One-binary macOS setup that routes traffic the way you want on a Russian network:
**everything goes through your SSH tunnel (VPS egress IP), except `.ru`/`.su`/`.рф`
and local networks, which go direct.**

```
Browser/GUI app
   │  asks PAC: "where does this site go?"
   ▼
proxy.pac  (served over http://127.0.0.1:8765/proxy.pac)
   │
   ├─ .ru / .su / .рф, LAN ──────────────────────► DIRECT
   │
   └─ everything else ──► SOCKS5 127.0.0.1:1080
                              │
                              ▼
                    SSH tunnel ──► your VPS (its egress IP)
```

`macproxy` installs and manages the whole scheme:

- **SSH tunnel** — `ssh -D <socks-port> <vps>` (SOCKS5 on `127.0.0.1`)
- **tunnel watchdog** (LaunchAgent) — every 10 s sends a *real* request through
  the tunnel; 3 consecutive failures → kills the hung ssh and restarts it
  (a listener alone does not mean the tunnel works)
- **PAC server + HTTP proxy** (LaunchAgent) — the binary itself serves the
  generated `proxy.pac` over HTTP and runs a local HTTP proxy
  (`127.0.0.1:8118`) that forwards everything into the SOCKS5 tunnel
  (no python, no external deps)
- **system proxy** — `networksetup -setautoproxyurl <service> <pac-url>`
- **shell env** — optional block in `~/.zshrc` / `~/.bash_profile`:
  `https_proxy/all_proxy=http://127.0.0.1:<http-port>` so that CLI tools
  (curl, git, npm, OpenCode) also use the tunnel

Everything is idempotent: re-running `install` re-renders and replaces only
macproxy's own blocks and files. Nothing outside `~/.macproxy`,
`~/Library/LaunchAgents`, `~/.ssh/config` and your shell rc-file is touched,
and only between `# >>> macproxy >>>` markers.

---

## Quick start

Requires macOS and Go — or grab a binary from Releases (binaries from
Releases are ready to use; building from source also needs Node.js 20+ for
the frontend, `make build` compiles it automatically).

```bash
go build -o macproxy ./cmd/macproxy        # or: make build
./macproxy install --ssh-addr 194.154.29.170 --ssh-user root
```

What `install` does:

1. writes/updates a marked `Host <alias>` block in `~/.ssh/config`
   (`--ssh-host`, default alias `proxysrv`);
2. generates an SSH key if there is none (`--gen-key` / asks) and prints the
   public key to add to the VPS `authorized_keys`;
3. **pre-flight**: verifies real ssh access to the VPS before touching anything;
4. renders `proxy.pac` (zones/ports from flags) and `tunnel-watch.sh` into
   `~/.macproxy/`, copies itself to `~/.macproxy/bin/macproxy`;
5. installs two LaunchAgents (`<user>.macproxy.tunnel-watch`,
   `<user>.macproxy.serve`);
6. sets the system PAC on the given network service (`--service`, default
   `Wi-Fi`);
7. offers to append the proxy env block to your shell rc-file;
8. prints the status report.

Then: Chrome → `chrome://net-internals/#proxy` → **Re-apply settings**
(or just restart the browser). Safari needs a full restart.

## Commands

| Command | Purpose |
|---|---|
| `install` | full setup (idempotent — safe to re-run) |
| `uninstall [--purge]` | rollback; `--purge` also removes `~/.macproxy` and the ssh block |
| `status` | all layers: agents, PAC, listener, real traffic, system proxy |
| `test` | egress IP through the tunnel vs directly |
| `start` / `stop` / `restart` | both LaunchAgents |
| `serve` | run the PAC HTTP server + HTTP→SOCKS5 proxy in foreground |
| `vpn on` / `vpn off` | switch to VPN mode (TUN intercept, sudo) / back to the PAC scheme |
| `vpn status` | VPN-mode checks: daemon, utun, routes, DNS, egress |
| `tun` | run the TUN engine in foreground under sudo (debug) |
| `ui [--no-open]` | open the traffic monitor in a browser (`--no-open`: just print the URL) |
| `flows` | print active connections of the running engine as a text table |
| `print-pac` | print the generated PAC |
| `env` | print `export https_proxy=...` lines (`eval "$(macproxy env)"`) |

Flags can go **before or after** the subcommand:
`macproxy --pac-port 9000 print-pac` works the same as
`macproxy print-pac --pac-port 9000`.

## VPN mode (TUN)

PAC only works for apps that respect system proxies (browsers). Telegram and
other apps with hardcoded servers ignore it. `vpn on` intercepts **all** IPv4
traffic at the network layer:

```bash
macproxy install --ssh-addr <VPS_IP> --ssh-user root   # once
macproxy vpn on      # asks for sudo; installs + starts LaunchDaemon
macproxy vpn status
```

- **Split**: permissions for `.ru`/`.su`/`.рф` and `--direct-domains` are
  resolved directly and their IPs are dialed direct; everything else goes into
  the same SSH SOCKS5 tunnel to the VPS. Hardcoded IPs (e.g. Telegram DC) go
  through the tunnel.
- **DNS**: system DNS is temporarily set to the local `198.18.0.1`, where
  macproxy's own forwarder listens (UDP+TCP 53). RU zones are resolved by the
  local ISP resolver, the rest via DNS-over-TCP through the tunnel. Original
  DNS is saved to `~/.macproxy/vpn-state.json` and restored by `vpn off`.
- **Transport** is unchanged: the ssh tunnel stays a regular user LaunchAgent
  with its watchdog. The TUN engine runs as root LaunchDaemon
  (`com.<user>.macproxy.tun`), starts at boot and survives Wi-Fi switches.
- `vpn off` stops the daemon, restores routes and DNS and turns the system PAC
  back on. `uninstall` does `vpn off` first.
- While VPN mode is active, the serve agent and shell env keep running; system
  PAC is disabled.

Limitations (v1):

- IPv4 only; IPv6 is not intercepted and stays direct.
- Non-DNS UDP (QUIC etc.) is attempted directly, so foreign QUIC fails and
  browsers fall back to TCP through the tunnel.
- Hardcoded RU IPs of some apps go through the tunnel (domain rules only).
- `-.ru` domain hosted abroad goes direct, and vice versa.
- `vpn on/off` needs sudo; do not use together with a corporate VPN.

## Traffic monitor

`macproxy` shows the active network connections of the running engine in real
time: **application** (name + icon), **domain** (when known), **address**
(`ip:port`), **route** (`DIRECT` / `TUNNEL` badge), **traffic** (↑ sent /
↓ received) and **duration**. See [docs/monitor-guide.md](docs/monitor-guide.md)
for the step-by-step usage guide.

- `macproxy ui` — picks the running engine and opens the built-in web monitor
  in a browser (`--no-open` just prints the URL). The token is passed in the
  URL; it is read from `~/.macproxy/ui-token` (created automatically on the
  first engine start, permissions `0600`).
- `macproxy flows` — the same data as a text table in the terminal, including
  a short "recently closed" list.

The monitor API lives inside the running engine and listens on `127.0.0.1`
only: port `8766` for the TUN engine (VPN mode), port `8767` for `serve`
(PAC mode). Everything except `/api/health` and the static page requires the
token; connection content is never inspected — metadata only.

What each mode sees, honestly:

- **VPN mode (TUN)** — all IPv4: TCP connections and direct UDP. This is the
  full picture (browser + GUI apps + CLI).
- **PAC mode** — only traffic that goes through the local HTTP proxy
  (`http://127.0.0.1:8118`), i.e. CLI tools with the env block. Browser
  traffic by PAC (browsers talk to SOCKS5 directly) is **not** visible; use
  `vpn on` for that.
- **Domain** can be unknown (a dash): apps with hardcoded IPs (e.g. Telegram
  DCs) don't touch DNS, and the cache only knows what macproxy's DNS forwarder
  resolved itself.
- **Application** can be unknown: UDP flows and short-lived connections can
  escape the `lsof` snapshot.
- **History** is kept in memory only (last 200 closed flows, 5 minutes) and
  is lost when the engine restarts.
- IPv6 and ICMP are not shown.

## Configuration

Flags on first `install` are saved to `~/.macproxy/config` and reused later.

| Flag | Default | Meaning |
|---|---|---|
| `--ssh-addr` | — | VPS IP |
| `--ssh-user` | `root` | VPS user |
| `--ssh-host` | `proxysrv` | alias in `~/.ssh/config` |
| `--socks-port` | `1080` | local SOCKS5 port |
| `--pac-port` | `8765` | local PAC HTTP port |
| `--http-port` | `8118` | local HTTP proxy port (forwards into the SOCKS5 tunnel) |
| `--service` | `Wi-Fi` | macOS network service |
| `--ru-zones` | `ru,su,xn--p1ai` | TLDs that go DIRECT |
| `--direct-domains` | — | extra hosts/suffixes that go DIRECT, comma-separated |

## Changing the VPS

Just re-run install with the new address:

```bash
macproxy install --ssh-addr <new-ip> --ssh-user root
```

It updates the ssh block, runs pre-flight (it will print your public key if
the new VPS doesn't know it yet), restarts the agents and verifies egress IP.

## CLI tools

GUI apps follow the system PAC. CLI tools don't read PAC — for them `install`
can add an env block to `~/.zshrc` (or `~/.bash_profile`), so `curl`, `git`,
`npm` etc. use the tunnel too. Note: env vars are terminal-only and have no
per-domain rules — *all* CLI traffic goes through the tunnel, including `.ru`.

The env block points at the local **HTTP** proxy (`http://127.0.0.1:8118`),
not at SOCKS directly: some runtimes (Bun — and therefore OpenCode) reject
`socks5h://` in proxy env vars with `UnsupportedProxyProtocol`. The HTTP proxy
is a dumb forwarder into the same SOCKS5 tunnel; hostnames are passed through
CONNECT, so DNS is still resolved on the VPS side (same semantics as `socks5h`).

For the OpenCode background service, set the proxy explicitly and restart it:

```bash
opencode service set env HTTPS_PROXY http://127.0.0.1:8118
opencode service set env ALL_PROXY http://127.0.0.1:8118
opencode service set env NO_PROXY localhost,127.0.0.1,::1
opencode service restart
```

## Logs

- `~/.macproxy/logs/watch.log` — watchdog events (DOWN / FAIL / DEAD / RESTART)
- `~/.macproxy/logs/ssh-vvv.log` — full ssh log (written on restarts)
- `~/.macproxy/logs/serve.log` — PAC server + HTTP proxy
- `~/.macproxy/logs/tun.log` — VPN-mode TUN engine (daemon)

Besides logs, `~/.macproxy` holds runtime state: `vpn-state.json` (DNS/routes
in VPN mode), `ui-token` (monitor API token, `0600`) and `icons/` (app icons
cached for the monitor). `uninstall --purge` removes the whole directory.

## FAQ

**Chrome silently ignores the PAC?** PAC must be served over HTTP
(`http://127.0.0.1:<pac-port>/proxy.pac`). Chrome cannot load `file://` PACs —
it silently falls back to DIRECT. Check `chrome://net-internals/#proxy`:
*Original* should show the URL and *Effective* should show the PAC, not
"Use DIRECT connections".

**2ip.ru shows the VPS IP?** That's correct behavior: `2ip.ru` redirects to
`2ip.io` (a non-`.ru` domain), so it goes through the tunnel. Good tests:
`macproxy test`, or open `ifconfig.me` (tunnel IP) vs `yandex.ru/internet`
(real IP).

**Watchdog kills a live tunnel?** It only acts after 3 consecutive failures of
a *real* request through the tunnel, so a hung (dead-traffic) ssh is caught too.

## Uninstall

```bash
macproxy uninstall            # vpn off, then agents, ssh process, system proxy, env block
macproxy uninstall --purge    # + remove ~/.macproxy and the ~/.ssh/config block
```

---

# macproxy (по-русски)

Однобинарный сетап для macOS: **весь трафик — через SSH-туннель на твой VPS,
кроме `.ru`/`.su`/`.рф` и локальных сетей — они ходят напрямую.**

## Быстрый старт

```bash
go build -o macproxy ./cmd/macproxy
./macproxy install --ssh-addr <IP_VPS> --ssh-user root
```

Нужны macOS и Go — или бинарь из Releases (готов к использованию как есть;
при сборке из исходников дополнительно нужен Node.js 20+ для фронтенда —
`make build` собирает его автоматически).

Дальше Chrome → `chrome://net-internals/#proxy` → «Re-apply settings»
(Safari — полностью перезапустить).

## Команды

- `install` — полная установка (идемпотентна, можно перезапускать)
- `uninstall [--purge]` — откат всего; `--purge` удаляет и `~/.macproxy`, и ssh-блок
- `status` — проверки всех слоёв: агенты, PAC, слушатель, реальный трафик, системный прокси
- `test` — egress IP через туннель и напрямую
- `start / stop / restart` — управление LaunchAgent'ами
- `serve` — раздача PAC + HTTP-прокси → SOCKS5 в форграунде
- `vpn on` / `vpn off` — переключить VPN-режим (TUN-перехват, sudo) / вернуть PAC-схему
- `vpn status` — проверки VPN-режима: демон, utun, маршруты, DNS, egress
- `tun` — foreground TUN-движок под sudo (отладка)
- `ui [--no-open]` — открыть веб-мониторинг трафика в браузере (`--no-open`: только напечатать URL)
- `flows` — таблица активных соединений работающего движка в терминале
- `print-pac` — напечатать сгенерированный PAC
- `env` — напечатать export-строки для шелла

Флаги можно писать и до, и после подкоманды.

## VPN-режим (TUN)

PAC работает только в приложениях, которые его уважают (браузеры). Telegram и
другие приложения с захардкоженными серверами его игнорируют. `vpn on`
перехватывает **весь** IPv4-трафик на сетевом уровне:

```bash
macproxy install --ssh-addr <IP_VPS> --ssh-user root   # один раз
macproxy vpn on      # спросит sudo; ставит и запускает LaunchDaemon
macproxy vpn status
```

- **Сплит**: домены `.ru`/`.su`/`.рф` и `--direct-domains` резолвятся напрямую,
  их IP идут напрямую; остальное — в тот же SSH SOCKS5-туннель на VPS.
  Захардкоженные IP (например, DC Telegram) идут через туннель.
- **DNS**: системный DNS временно ставится в локальный `198.18.0.1`, где
  слушает собственный форвардер macproxy (UDP+TCP 53). RU-зоны резолвятся
  местным резолвером провайдера, остальное — DNS-over-TCP через туннель.
  Исходный DNS сохраняется в `~/.macproxy/vpn-state.json` и возвращается в
  `vpn off`.
- **Транспорт** прежний: ssh-туннель остаётся пользовательским LaunchAgent
  со сторожем. TUN-движок — root LaunchDaemon (`com.<user>.macproxy.tun`),
  стартует при загрузке, переживает смену Wi-Fi.
- `vpn off` останавливает демон, возвращает маршруты и DNS и снова включает
  системный PAC. `uninstall` сначала делает `vpn off`.
- Пока VPN-режим активен, агент serve и env-блок шелла продолжают работать;
  системный PAC выключен.

Ограничения v1:

- только IPv4; IPv6 не перехватывается и идёт напрямую;
- не-DNS UDP (QUIC и т.п.) пробует идти напрямую: зарубежный QUIC не
  проходит, браузеры переходят на TCP через туннель;
- захардкоженные RU-IP приложений идут через туннель (правила доменные);
- `.ru`-домен на зарубежном хостинге идёт напрямую и наоборот;
- `vpn on/off` нужен sudo; не использовать вместе с корпоративным VPN.

## Мониторинг трафика

`macproxy` показывает активные сетевые соединения работающего движка в
реальном времени: **приложение** (имя + иконка), **домен** (когда известен),
**адрес** (`ip:port`), **маршрут** (бейдж `DIRECT` / `TUNNEL`), **трафик**
(↑ отправлено / ↓ получено) и **длительность**. Пошаговое руководство —
в [docs/monitor-guide.md](docs/monitor-guide.md).

- `macproxy ui` — находит запущенный движок и открывает встроенный
  веб-мониторинг в браузере (`--no-open` просто печатает URL). Токен
  передаётся в URL; он читается из `~/.macproxy/ui-token` (создаётся
  автоматически при первом старте движка, права `0600`).
- `macproxy flows` — те же данные текстовой таблицей в терминале, включая
  короткий список «недавно закрытых».

API мониторинга живёт внутри движка и слушает только `127.0.0.1`: порт
`8766` — TUN-движок (VPN-режим), порт `8767` — `serve` (PAC-режим). Всё,
кроме `/api/health` и статической страницы, требует токен; содержимое
соединений не инспектируется — только метаданные.

Честные ограничения того, что видно:

- **VPN-режим (TUN)** — весь IPv4: TCP-соединения и direct-UDP. Это полная
  картина (браузер + GUI-приложения + CLI).
- **PAC-режим** — только трафик через локальный HTTP-прокси
  (`http://127.0.0.1:8118`), то есть CLI-инструменты с env-блоком.
  Браузерный трафик по PAC (браузеры ходят в SOCKS5 напрямую) **не виден**;
  для него нужен `vpn on`.
- **Домен** может быть неизвестен (прочерк): приложения с захардкоженными IP
  (например, DC Telegram) DNS не трогают, а в кэше есть только то, что
  собственный DNS-форвардер macproxy резолвил сам.
- **Приложение** может не определиться: UDP-потоки и короткоживущие
  соединения могут проскочить между снимками `lsof`.
- **История** держится только в памяти (последние 200 закрытых потоков,
  5 минут) и теряется при перезапуске движка.
- IPv6 и ICMP не показываются.

## Что делает install

1. дописывает marked-блок `Host <alias>` в `~/.ssh/config` (`--ssh-host`, дефолт `proxysrv`);
2. при отсутствии ключа — генерит и печатает публичный ключ для добавления на VPS;
3. **pre-flight**: проверяет реальный ssh-доступ к VPS до установки агентов;
4. рендерит `proxy.pac` и `tunnel-watch.sh` в `~/.macproxy/`, копирует себя в `~/.macproxy/bin/`;
5. ставит 2 LaunchAgent'а: сторож туннеля и serve (PAC-сервер + HTTP-прокси, сам бинарь, без python);
6. включает системный PAC на выбранном сетевом сервисе (`--service`, дефолт `Wi-Fi`);
7. предлагает дописать env-блок в `~/.zshrc` / `~/.bash_profile` (CLI-тулзы);
8. печатает итоговый статус.

## Параметры

Флаги первого `install` сохраняются в `~/.macproxy/config` и используются дальше.

| Флаг | Дефолт | Смысл |
|---|---|---|
| `--ssh-addr` | — | IP VPS |
| `--ssh-user` | `root` | пользователь на VPS |
| `--ssh-host` | `proxysrv` | алиас в `~/.ssh/config` |
| `--socks-port` | `1080` | локальный SOCKS5 |
| `--pac-port` | `8765` | HTTP-порт PAC |
| `--http-port` | `8118` | локальный HTTP-прокси (форвардит в SOCKS5-туннель) |
| `--service` | `Wi-Fi` | сетевой сервис macOS |
| `--ru-zones` | `ru,su,xn--p1ai` | зоны, ходящие напрямую |
| `--direct-domains` | — | доп. домены напрямую через запятую |

## Смена VPS

```bash
macproxy install --ssh-addr <новый-ip> --ssh-user root
```

Обновит ssh-блок, прогонит pre-flight (если на новом VPS ещё нет ключа —
напечатает публичный), перезапустит агентов и проверит egress IP.

## Как это работает

- **Сторож** каждые 10 секунд делает *реальный* запрос через туннель
  (слушающий сокет ≠ живой туннель); 3 провала подряд → kill зависшего ssh и
  перезапуск. Причина падения видна в `logs/ssh-vvv.log` (полный `-vvv` лог).
- **PAC** раздаёт сам бинарь по HTTP — Chrome не умеет читать `file://` PAC
  (молча фолбэчится в DIRECT).
- **CLI-тулзы** PAC не читают: env-переменные из rc-файла гоняют их через
  туннель целиком, включая `.ru` (правил для CLI нет). Env указывает на
  локальный **HTTP**-прокси (`http://127.0.0.1:8118`), а не на SOCKS напрямую:
  Bun (а значит OpenCode) отвергает `socks5h://` в env с
  `UnsupportedProxyProtocol`. HTTP-прокси — тупой форвард в тот же туннель;
  имена хостов передаются через CONNECT, DNS резолвится на VPS (как `socks5h`).
  Для фонового сервиса OpenCode: `opencode service set env HTTPS_PROXY
  http://127.0.0.1:8118` (+ `ALL_PROXY`, `NO_PROXY`) и `opencode service restart`.
- **Идемпотентность**: всё, что пишет macproxy, обёрнуто маркерами
  `# >>> macproxy >>>` — чужой контент не трогается, повторный install
  обновляет свои блоки на месте.

В `~/.macproxy`, кроме логов, лежит runtime-состояние: `vpn-state.json`
(DNS/маршруты VPN-режима), `ui-token` (токен API мониторинга, `0600`) и
`icons/` (кэш иконок приложений для мониторинга). `uninstall --purge`
удаляет каталог целиком.

## Откат

```bash
macproxy uninstall --purge
```

## Лицензия

MIT — см. [LICENSE](LICENSE).
