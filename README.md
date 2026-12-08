
# NPS
![](https://img.shields.io/github/stars/ehang-io/nps.svg)   ![](https://img.shields.io/github/forks/ehang-io/nps.svg)
[![Gitter](https://badges.gitter.im/cnlh-nps/community.svg)](https://gitter.im/cnlh-nps/community?utm_source=badge&utm_medium=badge&utm_campaign=pr-badge)
![Release](https://github.com/ehang-io/nps/workflows/Release/badge.svg)
![GitHub All Releases](https://img.shields.io/github/downloads/ehang-io/nps/total)

[README](https://github.com/ehang-io/nps/blob/master/README.md)|[中文文档](https://github.com/ehang-io/nps/blob/master/README_zh.md)

NPS is a lightweight, high-performance, powerful **intranet penetration** proxy server, with a powerful web management terminal.


![image](https://github.com/ehang-io/nps/blob/master/image/web.png?raw=true)

## Feature

- Comprehensive protocol support, compatible with almost all commonly used protocols, such as tcp, udp, http(s), socks5, socks4/4a, p2p, http proxy ...
- Full platform compatibility (linux, windows, macos, Synology, etc.), support installation as a system service simply.
- Comprehensive control, both client and server control are allowed.
- Https integration, support to convert backend proxy and web services to https, and support multiple certificates.
- Just simple configuration on web ui can complete most requirements.
- Complete information display, such as traffic, system information, real-time bandwidth, client version, etc.
- Powerful extension functions, everything is available (cache, compression, encryption, traffic limit, bandwidth limit, port reuse, etc.)
- Domain name resolution has functions such as custom headers, 404 page configuration, host modification, site protection, URL routing, and pan-resolution.
- Multi-user and user registration support on server.
- The socks tunnel accepts SOCKS5, SOCKS4 and SOCKS4a on the same port.
- Built-in VPN server: flip a switch and nps listens on the public port itself, handing traffic to the local accel-pppd — no npc, no tunnel. Currently this works for SSTP only: it is a single TCP stream, so the daemon can bind any port.
- SOCKS5 / PPTP / L2TP / IPsec / IKEv2 clients dial fixed ports (1723, 1701, 500/4500) or have no port at all (GRE, ESP). nps does not grab those: it generates the accel-pppd / strongSwan config and steps, and the daemon listens on the public ports itself.
- Five admin tabs for VPN: overview, server-side VPN (switches, connections, traffic), accounts (multiple), online clients, and deployment plan (config plus steps; the tunnel path is only for a daemon on another intranet host).

**Didn't find the feature you want? It doesn't matter, click [Enter the document](https://ehang-io.github.io/nps/) to find it!**

## Quick start

### Installation

> [releases](https://github.com/ehang-io/nps/releases)

Download the corresponding system version, the server and client are separate.

### Server start

After downloading the server compressed package, unzip it, and then enter the unzipped folder.

- execute installation command

For linux、darwin ```sudo ./nps install```

For windows, run cmd as administrator and enter the installation directory ```nps.exe install```

- default ports

The default configuration file of nps use 80，443，8080，8024 ports

80 and 443 ports for host mode default ports (leave them empty when nginx already owns 80/443, see "Running behind nginx" below)

8080 for web management access port

8024 for net bridge port, to communicate between server and client

- start up

For linux、darwin ```sudo nps start```

For windows, run cmd as administrator and enter the program directory ```nps.exe start```

```After installation, the windows configuration file is located at C:\Program Files\nps, linux or darwin is located at /etc/nps```

**If you don't find it started successfully, you can check the log (Windows log files are located in the current running directory, linux and darwin are located in /var/log/nps.log).**

- Access server IP:web service port (default is 8080).
- Login with username and password (default is admin/123, must be modified when officially used).
- Create a client.

### Client connection
- Click the + sign in front of the client in web management and copy the startup command.
- Execute the startup command, Linux can be executed directly, Windows will replace ./npc with npc.exe and execute it with cmd.


If you need to register to the system service, you can check [Register to the system service](https://ehang-io.github.io/nps/#/use?id=注册到系统服务)

### Running behind nginx (80/443 conflict)

`http_proxy_port` / `https_proxy_port` are ports nps listens on itself (default 80/443), so it competes with
nginx on the same host: whichever starts second fails (`bind() to 0.0.0.0:80 failed (98: Address already in use)`).
Since 0.29.1 a busy port only disables that single listener with a clear log line instead of exiting the whole
process, but to run both, pick one of:

**A. nginx owns 80/443 (recommended)** — nps only serves tunnels and the admin page:

```ini
# nps.conf
http_proxy_port=
https_proxy_port=
web_port=8080
```

```nginx
server {
    listen 80;
    server_name nps.example.com;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

Publish intranet sites through a `mode=tcp` tunnel and let nginx `server_name` reverse proxy to that port.
For a sub path deployment set `web_base_url=/nps` and use `location /nps/`.

**B. nps owns 80/443** — move nginx to another port and enable `allow_local_proxy=true`, then mark the site as
"forward to server local" so nps hands the domain back to the local nginx.

**Note:** with nginx in front, `api_allow_ip` sees the proxy address (`127.0.0.1` by default), configure it accordingly.

### Security hardening (read before upgrading)

Up to 0.28.0 four entries could be walked through with nothing but a default or empty value. 0.29.0 changes that:

| Setting | Old behaviour | Now |
| --- | --- | --- |
| `auth_key` empty | signature degraded to `md5(timestamp)`; with `/auth/gettime` anyone could log into the admin panel | the path is closed while `auth_key` is empty; set a random `auth_key` if you need the signed login/legacy web api |
| `auth_crypt_key` default | `/auth/getauthkey` handed out the auth_key ciphertext to anyone, and the shipped key decrypts it | default values (`1234567812345678` and friends) are refused, ciphertext now uses a random IV |
| source ip | `/auth/getauthkey` open to the internet | restricted to `auth_ip`, loopback only when it is empty |
| `public_vkey` weak | knowing `123` was enough to attach to the bridge and take over that client's public ports | shorter than 8 chars or on the weak list: the mode is disabled at startup with an error log |

Checklist:

```ini
# nps.conf
web_password=<strong password>       # default is admin/123
auth_key=<random string>             # only if you call the signed api; keep empty otherwise
#auth_crypt_key=<16 random chars>    # only if you need /auth/getauthkey
#auth_ip=127.0.0.1,10.0.0.0/8
#public_vkey=<8+ random chars>       # leave empty to keep config-file mode off
```

### Proxy and VPN tunnels
`nps` is not a VPN protocol stack: it moves an intranet exit to a public port, and what a public port speaks depends on the tunnel mode.

| Tunnel mode | Protocol on the public port | Notes |
| --- | --- | --- |
| `tcp` / `udp` | any TCP / UDP | carries WireGuard (UDP), OpenVPN, anything on top of TCP/UDP |
| `socks5` | SOCKS5 + SOCKS4 + SOCKS4a | one port serves all three, auth optional |
| `httpProxy` / `https` | HTTP / HTTPS proxy | host and port proxy |

- **WireGuard** only speaks UDP. Map the UDP port of the intranet machine with a `mode=udp` tunnel and point the peer at the public address; `nps` does not parse the packets, keys and peers stay on the WireGuard side.
- **PPTP** uses TCP 1723 for control but GRE (IP protocol 47) for data. GRE is neither TCP nor UDP, so a tunnel cannot carry it: put the PPTP server on a machine with a real public address and GRE allowed. See [VPN servers](#vpn-servers-socks5--pptp--l2tp--ipsec--ikev2--sstp) for the full picture and alternatives.
- **SOCKS5** is the layer `nps` terminates itself, so it needs neither an edge machine nor an extra daemon; SOCKS5, SOCKS4 and SOCKS4a share one port.

```bash
# a socks5 tunnel on 1080; an empty target means "connect wherever the client asks"
curl -s -X POST http://127.0.0.1:8080/api/v1/tunnels \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"client_id":2,"mode":"socks5","port":1080}'
```

Point the client at `server:1080` (`socks5h://` when the name must be resolved remotely); the exit is the intranet of the client the tunnel is bound to.

### VPN servers (SOCKS5 / PPTP / L2TP / IPsec / IKEv2 / SSTP)
`nps` serves the VPN itself. Two topologies, picked per protocol in the admin UI:

- **Direct (recommended)** — the daemon runs on this same server and owns the public port itself; nps never touches the data plane. The client IP is preserved and **all six protocols work**, PPTP (GRE) and native IPsec (ESP) included. No separate edge host is needed: this machine already holds the public address.
- **Relay** — only for a daemon hiding behind another host's NAT. nps listens on the public port and forwards to `127.0.0.1:port+10000`. The price: the daemon sees `127.0.0.1` as every peer, and GRE / ESP has no port to forward, so relay is offered for SSTP only.

For relay the daemon terminates the public port itself: IKEv2 / L2TP clients always dial UDP 500/4500, and PPTP / IPsec carry GRE / native ESP, so a user-space relay would rewrite the source address and break the handshake halfway through. Those protocols are refused in relay mode with the reason spelled out per protocol, and direct mode is what makes them work.

`nps` still is not a VPN protocol stack — GRE and native ESP are neither TCP nor UDP, so user space never sees those packets — but "who listens and who terminates" is handled by the server instead of being delegated to you.

#### Five minute quick start

1. **Install the daemon**: accel-pppd (SSTP / PPTP / L2TP) or strongSwan (IKEv2 / IPsec) on this server. It owns the public port; no second "edge" machine is needed.
2. **Add an account**: **Tunnel management → VPN services → Accounts**, type a username and a password (8+ characters) and save.
3. **Flip the switch**: open **Server-side VPN**, pick topology **Direct (daemon on this host, recommended)**, keep the protocol's default port (443 for SSTP) and press *Enable*. nps will not take that port; it only records config and status. If it complains the port is used by nps itself (`https_proxy_port`), blank that key in `nps.conf` and restart.
4. **Connect**: clients dial this server's public IP or domain. The certificate lives on the daemon and its SAN must contain the name clients use.

Filled in for you: the pool (`192.168.100.0/24`), the pushed DNS (`1.1.1.1,8.8.8.8`) and the report URL/key (this admin address plus `api_key`). Open **Advanced options** to change them.

#### Direct vs. relay

- **Direct** (default in the UI): the daemon runs on this machine and owns the public port; nps only generates config, stores accounts, shows status and probes the backend. `pptp` and `ipsec` can only run this way.
- **Relay**: for a daemon behind another host's NAT. nps listens on the public port and forwards to `127.0.0.1:port+10000`; only SSTP is relayable because GRE / ESP has no port and every peer would look like `127.0.0.1`.

Admin entrance: **Tunnel management → VPN services**, five tabs:

| Tab | Purpose |
| --- | --- |
| Overview | online clients, enabled accounts, session traffic, protocol matrix |
| Server-side VPN | pick topology, edit ports, enable/disable, see probe result, connections and traffic |
| Accounts | add / disable / reset password / delete, scoped to a protocol if you want |
| Online clients | who is connected, from where, which tunnel address, uptime, up/down |
| Deployment plan | generate config and steps, or land on another intranet host (online clients are collected by nps itself) |

| Protocol | Data plane | Direct (recommended) | Relay |
| --- | --- | --- | --- |
| `socks5` | SOCKS5 / SOCKS4 / SOCKS4a (TCP) | terminated by `nps` itself via a `socks5` tunnel | same |
| `sstp` | PPP over TLS (TCP 443) | accel-pppd binds 443 itself | listen 443 → `127.0.0.1:10443` |
| `ikev2` | IKE UDP 500 + ESP over UDP 4500 | strongSwan binds 500 / 4500 | unsupported: 500 and 4500 land on two sockets |
| `l2tp` | L2TP UDP 1701 + IPsec NAT-T 4500 | accel-pppd on 1701, strongSwan on 500 / 4500 | unsupported (same reason) |
| `pptp` | GRE (IP protocol 47) | accel-pppd on 1723 + kernel GRE | unsupported: GRE has no port |
| `ipsec` | native ESP (IP protocol 50) | strongSwan + allow protocol 50 | unsupported: ESP has no port |

Accounts live in `conf/vpn_accounts.json` (mode `0600`) and passwords never come back out: the page and the API only report "set", never the plaintext.

```bash
# add an account (the same can be done in the admin page)
curl -s -X POST http://127.0.0.1:8080/api/v1/vpn/accounts \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"name":"alice","password":"Passw0rd!","remark":"laptop"}'

# ports and limitations of every protocol
curl -s -H "Authorization: Bearer $API_KEY" http://127.0.0.1:8080/api/v1/vpn/protocols

# deployment plan for SSTP: tunnels + accel-ppp.conf + steps + warnings
# an empty users list reuses the accounts that are valid for this protocol
curl -s -X POST http://127.0.0.1:8080/api/v1/vpn/plan \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: application/json" \
  -d '{"protocol":"sstp","public_host":"vpn.example.com","target":"192.168.1.10:443",
       "pool":"192.168.100.0/24","report_url":"http://nps.example.com:8080",
       "report_key":"'"$API_KEY"'"}'
```

The response carries `tunnels` (mappings to create on `nps`), `files` (config text ready to be written), `steps` (commands in order) and `warnings`. The endpoint only computes: it writes nothing and starts nothing, because touching `/etc` and restarting services needs root and belongs in a deploy script.

#### Where the online clients and traffic come from

PPP sessions live in accel-pppd on the edge host, so nps cannot see them. The `ip-up` / `ip-down` scripts report them back:

1. The plan also generates `/usr/local/bin/nps-vpn-up.sh` and `nps-vpn-down.sh`, and `[ppp]` points `ip-up` / `ip-down` at them.
2. The up script forks into the background and returns immediately (accel-pppd waits for it before finishing the session), then reports every 30 seconds from `/sys/class/net/<iface>/statistics/{rx,tx}_bytes` to `/api/v1/vpn/sessions`.
3. The down script reports `closed` once and the flow is folded into the account total.
4. Sessions silent for more than 3 minutes are cleared as offline and settled the same way; a repeated `closed` is not counted twice.

The report URL and key need no hand editing: the plan writes **the admin address you are browsing from** and `api_key` from `nps.conf` straight into both scripts. Only when `api_key` is still empty do the scripts keep the placeholder `YOUR_API_KEY` — and then the online count stays at 0; generate one in **Settings** first, or type a separate report key under **Advanced options**.

strongSwan has no `ip-up` hook, so IKEv2/IPsec clients have to be polled on the edge host (`swanctl --list-sas`) and POSTed to the same endpoint; the plan says so in its warnings.

- **Certificate SAN**: SSTP and IKEv2 certificates must cover the address the client connects to, otherwise Windows reports an invalid certificate and gives up.
- **443 already owned by nps itself**: `http_proxy_port` / `https_proxy_port` in `nps.conf` listen on 80/443 by default, which is mutually exclusive with a VPN entry on the same port. With the defaults, enabling 443 is rejected outright and names the config key that owns it (on Windows it is nastier: both binds succeed, the page says enabled, and the client handshake hangs). Either blank those two keys or move the VPN to another port.
- **PPTP with only 1723 open**: GRE has no port, so the firewall must allow IP protocol 47 as well, or you get "dial-up succeeded but nothing loads".
- **IKEv2 with only 500 mapped**: clients behind NAT always use NAT-T, so a missing 4500 means phase 1 succeeds and no data flows.

Behind NAT, GRE from PPTP clients is routinely dropped, especially with several clients; use `sstp` for legacy Windows machines and `ikev2` for everything modern.

#### Resource use and long-lived connections

The generated config is already tuned for "leave it running":

- **strongSwan**: `mobike = yes` migrates the SA when a client switches networks (Wi-Fi ↔ 4G) instead of forcing a full reconnect; `dpd_delay=30s` / `dpd_timeout=90s` reclaims dead SAs so they stop holding pool addresses; IKE SA rekeys every 4h and child SAs every 1h, with `over_time` / `rand_time` spreading rekeys out so a fleet of clients does not renegotiate at the same instant.
- **accel-pppd**: `verbose=0` (session logging gets expensive past a few hundred connections — flip it to 1 only while debugging); `thread-count` defaults to 4, drop it to 2 on a small box serving a few dozen clients; `single-session=replace` replaces the old session when an account dials twice, use `allow` (or one account per device) if devices share an account.
- **Tunnel side**: `mode=udp` keeps one session per source address and reclaims it after 120 idle seconds; each task caps concurrently processed datagrams (1024) and drops the excess, which is normal UDP behaviour, so goroutines cannot grow with traffic. **Do not disable the client's NAT-T keepalive** (Windows and strongSwan send one every 20~30s): once the SA is up the data plane can stay silent for a long time, and without keepalives the mapping is reclaimed and the client has to reconnect.
- **Fixed in 0.30.0**: any connection that went quiet for 5 seconds used to be torn down by the client-side tail logic — idle SSH/RDP/database sessions and UDP tunnel mappings alike. Now the idle cleanup only kicks in after one direction has actually ended, so silence no longer means disconnect.
- **Server-side relay (0.36.1)**: forwarded TCP connections carry a 30s keepalive; when one direction ends the half-close is propagated and the other direction gets up to 30 seconds to drain, so the last reply of a PPP shutdown handshake is no longer truncated; concurrent TCP connections are capped at 2048 across all entries and the excess is reset, so port scans cannot grow goroutines without bound; when the daemon is not running the log asks whether `accel-pppd / strongSwan` is listening on that port.
- The plan's `steps` include a `logrotate` config: `/var/log/accel-ppp` fills the disk if it is never rotated.

### AI reverse proxy (OpenAI API, Gemini upstream)

The admin page "AI proxy" wraps Gemini behind an OpenAI compatible endpoint, so clients such as Cursor, Cherry Studio, Continue or a plain openai SDK only need a new `base_url`.

```ini
# nps.conf -- leaving ai_proxy_port empty keeps it off
ai_proxy_port=8081
ai_proxy_upstream=https://generativelanguage.googleapis.com
ai_proxy_key=AIza...                       # Gemini API key
ai_proxy_token=sk-nps-xxxx                 # clients send it as Authorization: Bearer
ai_proxy_allow_ip=127.0.0.1,192.168.0.0/16 # source whitelist
ai_proxy_model=gemini-2.5-flash            # fallback for unknown model names
```

One port serves two kinds of entry:

- `/v1/chat/completions`, `/v1/models`: OpenAI format, translated into Gemini `generateContent`. Supports `stream`, `tools` (function calling), image data URLs and `temperature` / `top_p` / `max_tokens` / `stop`.
- `/v1beta/*`: relayed verbatim to the upstream, for the official Gemini SDK; nps only injects the key.

```bash
curl http://nps-host:8081/v1/chat/completions \
  -H "Authorization: Bearer sk-nps-xxxx" \
  -H "Content-Type: application/json" \
  -d '{"model":"gpt-4o","messages":[{"role":"user","content":"hi"}],"stream":true}'
```

Notes:

- **Model aliases**: hard coded names like `gpt-4o`, `gpt-4`, `claude-3-5-sonnet` map to `gemini-2.5-flash` / `gemini-2.5-pro`; override them with `ai_proxy_model_map`, while `gemini-*` is passed through untouched.
- **Auth**: `ai_proxy_token` and the upstream key share the `Authorization` header, so when both are used the key must live in `nps.conf`. A token without a key is rejected at startup.
- **Source limit**: `ai_proxy_allow_ip` accepts single ips, CIDR and prefix wildcards. Leaving both empty lets anyone spend your quota.
- **Admin page**: listen address, upstream, whether a token is set, total / failed / in flight requests and token usage, plus per request client ip, model, status and duration (refreshed every 5 s).
- **Port conflicts**: a port that cannot be bound only logs one line; the rest of nps keeps running. Without `ai_proxy_port` nothing is started at all.

#### Can it sign in with a Gemini account instead of an API key?

No, only API keys are supported. Not because nobody wrote it, but because that path does not hold up:

- The Gemini web app and Gemini Code Assist authenticate a personal Google account with OAuth against **private endpoints** such as `cloudcode-pa.googleapis.com`, which is not a public API. Reusing it means copying gemini-cli's client_id, User-Agent and request shape — impersonating an official client.
- That violates Google's terms, and the endpoints, fields and quotas can change at any time, so an in-tree implementation would break periodically. The quota belongs to a personal subscription; proxying it for several people can trip risk controls and get the account limited.
- `nps` is a tunnelling tool. Baking a login flow that expires with someone else's client release, and carries terms risk, into the core program is the wrong trade.

If you really want to spend a personal subscription, run an OAuth → OpenAI adapter on your own machine and point `ai_proxy_upstream` at it: `nps` only forwards, never signs in, and a dead adapter cannot affect tunnelling. The terms still apply — evaluate that yourself.

The supported route stays an API key: create one in AI Studio (there is a free tier) and put it in `ai_proxy_key`, or point `ai_proxy_upstream` at Vertex AI and authenticate the GCP way.

### Configuration
- After the client connects, configure the corresponding penetration service in the web.
- For more advanced usage, see [Complete Documentation](https://ehang-io.github.io/nps/)

## Contribution
- If you encounter a bug, you can submit it to the dev branch directly.
- If you encounter a problem, you can feedback through the issue.
- The project is under development, and there is still a lot of room for improvement. If you can contribute code, please submit PR to the dev branch.
- If there is feedback on new features, you can feedback via issues or qq group.
