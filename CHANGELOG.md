# Changelog

## v0.1.3 (2026-12-14)

- A validator whose on-chain state fails to read 3 times in a row, while the RPC answers, raises a critical alert. Before, the on-chain checks went silent, for example after an upgrade that moves the staking contracts. The alert says to set the new addresses under `contracts:`.
- Contract addresses follow GenLayer's published deployments (genlayer-networks `index.json`, the file the official consensus monitor reads). When a node's `/health` reports another published deployment, genduty reads that deployment's contracts and says so; a newly published deployment no node runs yet is announced once. At start, a wallet the built-in addresses do not know is looked up in the newest published deployment before genduty gives up; retired deployments (Bradbury phases, Asimov) are never used for that. Addresses set under `contracts:` are never replaced.

## v0.1.2 (2026-12-14)

- `/status` and `-once` read better: a 🟢/🟡/🔴 dot per validator, one fact per line, thousands separators, and the node's open conditions with their numbers on one line.
- Disk numbers read as GiB, as `df -h` shows them. The node sends some numbers as strings; those are formatted too.
- `contracts.rpc_backup`: RPCs tried in order when the main one fails or rate-limits.
- `config.example.yml` holds plain values instead of `${...}`; environment values still work.

## v0.1.1 (2026-12-13)

- A node `warning` alerts only after it has held for `node_warning_after` (default 30m). A short spike, such as a burst of disk writes that trips `node.disk`, no longer sends an alert followed by a resolved message a few minutes later. `degraded` and `unavailable` still alert at once.
- Node alerts and `/status` show the node's own numbers for the condition (free space, hours to full, path). `node.disk` adds a note on what the node measures.
- Telegram commands: `/status` (every validator, with the alerts open right now), `/status <name>` and `/help`, answered only in the configured chat. Commands sent while genduty was down are skipped. `commands: no` turns them off.
- A validator's `name` is optional: genduty uses the moniker the validator set on chain, else the start of its wallet.
- `-once` checks every wallet before the report, as a normal start does.

## v0.1.0 (2026-12-13)

First version.

- On-chain checks: ban, quarantine, idleness strikes, priming, selectable set.
- Missed duties from ConsensusMain events: votes handed to another validator, missed leader turns.
- Node checks from `/health`: every alerting condition with its reason, impact and action; an unreachable ops endpoint; a mismatched validator address.
- Release watch: new GenLayer node releases with the changelog lead, and nodes behind the latest release.
- Alert channels: Telegram (users, groups, channels, forum topics), Discord, PagerDuty (incidents opened and resolved per problem) and Gotify. Each channel takes `enabled` and `min_severity`.
- Reminders for open alerts and a message when a problem clears.
- `-once` report and `-test-alert`.
