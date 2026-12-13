# Changelog

## v0.1.0 (2026-12-13)

First version.

- On-chain checks: ban, quarantine, idleness strikes, priming, selectable set.
- Missed duties from ConsensusMain events: votes handed to another validator, missed leader turns.
- Node checks from `/health`: every alerting condition with its reason, impact and action; an unreachable ops endpoint; a mismatched validator address.
- Release watch: new GenLayer node releases with the changelog lead, and nodes behind the latest release.
- Alert channels: Telegram (users, groups, channels, forum topics), Discord, PagerDuty (incidents opened and resolved per problem) and Gotify. Each channel takes `enabled` and `min_severity`.
- Reminders for open alerts and a message when a problem clears.
- `-once` report and `-test-alert`.
