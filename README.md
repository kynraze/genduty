# genduty

genduty watches GenLayer validators and sends alerts to Telegram, Discord,
PagerDuty or Gotify.
It works like [tenderduty](https://github.com/blockpane/tenderduty) does for
Cosmos chains, but it reads GenLayer's own sources: the staking and consensus
contracts on chain, the node's operations endpoint, and the node release bucket.

## What it watches

| Source | Check | Alert |
| --- | --- | --- |
| Chain | Ban (`validatorView.eBanned`) | critical |
| Chain | Quarantine list | critical |
| Chain | Idleness strikes in the open epoch | warning; critical one strike before the ban |
| Chain | Not primed for the open epoch, past `prime_grace` | warning |
| Chain | Missing from the selectable set (stake below the minimum, not primed) | warning |
| Chain | A vote handed to another validator (`ValidatorReplaced`) or a missed leader turn (`LeaderIdlenessProcessed`) | warning, per scan |
| Node | Every `/health` condition in `warning`, `degraded` or `unavailable`, with the node's own reason, impact and action; a `warning` only once it has held for `node_warning_after` | warning / critical |
| Node | Ops endpoint unreachable `node_down_after` times in a row | critical |
| Chain | Validator state unreadable 3 times in a row while the RPC answers (contracts moved by an upgrade, or a changed interface) | critical |
| Node | `/health` reports a different validator address than the config | warning |
| Releases | A new GenLayer node release, with the changelog's lead paragraph | info |
| Releases | A node running behind the latest release | warning |

An open alert is repeated after `alerts.reminder` and when its severity changes.
When the problem clears, genduty sends a "Resolved" message.

## Alert channels

| Channel | Setup | Notes |
| --- | --- | --- |
| Telegram | bot `token`, `chat_id` | A user, a group, a supergroup or a channel. Add the bot to the group, or make it an admin that may post in the channel. `thread_id` posts into one topic of a forum group. |
| Discord | channel `webhook` | |
| PagerDuty | `routing_key` of an Events API v2 integration | Opens an incident per problem and resolves it when the problem clears. One-off notices (a missed duty, a new release) are not sent. Defaults to `min_severity: critical`. |
| Gotify | server `url`, application `token` | Priority 2 for info, 5 for warning, 8 for critical. |

Each channel takes `enabled: yes` or `no`, and `min_severity` (`info`,
`warning` or `critical`) to drop lighter messages.

## Telegram commands

With Telegram on, genduty answers commands sent in the configured chat:

- `/status`: the same report as `-once` for every validator, with the alerts open right now.
- `/status <name>`: one validator, by its name or wallet.
- `/help`: the commands and the validators watched.

Messages from any other chat get no answer, and commands sent while genduty
was down are skipped. Use a bot for genduty alone: Telegram gives each bot's
messages to one reader, so a second program on the same bot steals them.
Set `commands: no` to turn this off.

On-chain checks need only the public RPC, so genduty can run on any machine.
Node checks need the node's operations port (`node.ops.port`, default 9153).

## Where to run it

- **On the node's machine.** Point `ops` at `http://127.0.0.1:9153`. Simplest.
- **On a separate monitoring host.** This survives the node's machine going down.
  Open port 9153 to the monitoring host's IP only, or reach it through WireGuard
  or an SSH tunnel. Do not expose the ops port to the internet.
- **Without `ops`.** genduty then watches chain state, duties and releases only.

## Install

Build from source (Go 1.26 or newer):

```bash
git clone https://github.com/kynraze/genduty.git
cd genduty
make build            # writes ./bin/genduty
```

Or, with Go installed and access to the repository:

```bash
go install github.com/kynraze/genduty@latest
```

## Configure

```bash
cp config.example.yml config.yml
```

Set your validator wallet, the ops URL and an alert channel. Write the bot
token and chat id straight into the file and keep it `chmod 600`; a value may
also come from the environment (`token: ${TELEGRAM_TOKEN}`). Add
`contracts.rpc_backup` to fall over to other RPCs when the public one fails.
Every option is described in [config.example.yml](config.example.yml).

Check the config before you rely on it:

```bash
./bin/genduty -config config.yml -once         # one pass, prints what it sees, sends nothing
./bin/genduty -config config.yml -test-alert   # one test message to every channel
```

Sample `-once` output (Telegram's `/status` sends the same):

```
📡 GenLayer clarke · block 1,015,024 · latest node v0.6.1

🟡 my-validator
0x6d9e60f4851d0ce94f68ac2e3e5dab22b9c43b91
🗓 Epoch 5 · started 3h33m ago
✅ Primed · ✅ Selectable
💰 104,070.20 GEN self · 0.00 GEN delegated · min 42,000.00 GEN
⚡ Strikes 0/3
🗳 Last 20,000 blocks: 39 votes · 7 leader picks · ✅ nothing missed
🖥 Node v0.6.1 · GenVM v0.6.0-rc17
⚠️ node.disk: warning (disk_filling_up)
   free: 266.7 GiB · free: 30% · hours to full: 11 · total: 880.5 GiB
❔ node.snapshot_age: unknown
```

The dot is the validator's worst state right now: 🟢 fine, 🟡 a warning, 🔴 critical.

## Run as a service

```bash
sudo install -m 755 bin/genduty /usr/local/bin/genduty
sudo useradd --system --home /var/lib/genduty --create-home genduty
sudo install -o genduty -m 600 config.yml /var/lib/genduty/config.yml
sudo cp deploy/genduty.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl enable --now genduty
journalctl -u genduty -f
```

Or with Docker:

```bash
docker build -t genduty .
docker run -d --name genduty --network host -v "$PWD:/data" genduty
```

`--network host` lets the container reach a node on `127.0.0.1:9153`.

## Networks

`network: clarke` fills in the public RPC and the Clarke protocol contracts.
After an upgrade that deploys new contracts, genduty follows on its own: it
reads GenLayer's published deployments
([genlayer-networks](https://github.com/genlayerlabs/genlayer-networks) `index.json`)
and switches to the deployment your node reports in `/health`, with an info
message. Setting any address under `contracts:` turns this off.
For any other deployment, set `contracts.rpc`, `contracts.staking`,
`contracts.consensus_main` and `contracts.idleness`.

## How it reads the chain

- State: `eth_call` against the Staking contract (`epoch`, `validatorView`,
  `selectableValidators`, `getValidatorQuarantineList`, `validatorMinStake`,
  `epochOdd`/`epochEven`) and the Idleness contract (`strikesPerEpoch`, `strikesMax`).
- Duties: `eth_getLogs` on ConsensusMain, filtered to your wallets. The scan
  starts at the head on first run and resumes from `state_file` after a restart.
- Releases: the `gh-af/genlayer-node/bin/amd64/` bucket listing the official
  installer downloads from, and the validator changelog.

## License

Apache License 2.0. See [LICENSE](LICENSE).
