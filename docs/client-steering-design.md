# Dismist client steering (Wi-Fi DRS)

## Goal

Give operators soft AP affinity and airtime-aware client steering without
editing AP configs or pushing config revisions. Unlike static recommendations
in `internal/compile/recommend.go` (which mutate site/AP config through
`s.run(mutation{...})` and trigger AP config compiles), client steering is a
runtime operational engine in `internal/steering` that issues live
`ap-cmd-rx` `disconnect` commands only when safe and permitted.

## Storage model

Older binaries ignore unknown bbolt buckets, so both storage additions are
backwards-compatible:

- **Per-client affinity on `client_meta`** (`internal/model/clientmeta.go`):
  - `preferred_ap` (optional string, AP ID or name, max 64 chars)
  - `steering_policy` (optional string: `""`/`"auto"`, `"prefer"`,
    `"prefer_if_stronger"`, `"exempt"`)
  - A `client_meta` record is deleted only when alias, notes, preferred AP,
    and steering policy are all empty.
- **Dedicated `steering` bucket** (`internal/model/steering.go`):
  - `site:<site_id>` → `SteeringConfig` (`mode` defaults to `"manual"`;
    also `bands`, `max_moves_per_run`, `ap_min_uptime_sec`,
    `client_min_dwell_sec`, `congested_util_pct`, `congested_own_bss_pct`,
    `sustained_congestion_min`, `min_util_headroom_pct`, `min_rssi_gain_db`,
    `target_rssi_floor_dbm`, `history_days`, `cooldown_steps_min`, and
    optional `quiet_hours`).
  - `backoff:<mac>` → `SteeringBackoff` (`site_id`, `from_ap`, `target_ap`,
    `last_category`, `last_steered_at`, `reconciled_for`, `attempts`,
    `cooldown_until`, `sticky`, `last_result`).

## Evaluation rules and guardrails

1. **`AFFINITY`** (eligible in `partial` and `auto`): Client has
   `preferred_ap` with policy `prefer` or `prefer_if_stronger`, is on another
   AP, and `preferred_ap` is connected, `in_sync`, and past
   `ap_min_uptime_sec`. If `preferred_ap` is down or booting, failover stays
   untouched. `prefer_if_stronger` also skips when the current AP beats the
   historical median RSSI on `preferred_ap` by `min_rssi_gain_db` or when
   `preferred_ap` is more than 2 dB weaker.
2. **`SIGNAL_WIN`** (eligible in `partial` and `auto`): Unpinned (`auto`)
   client where a healthy peer AP has a historical session median RSSI
   (`>= 60 s` sessions preferred over `history_days`) at least
   `min_rssi_gain_db` stronger than current RSSI and peer utilisation is at
   most `source_util + 5%`.
3. **`AIRTIME_BALANCE`** (eligible in `auto` only; manual suggestion in
   `manual`/`partial`): Source AP exceeds `congested_util_pct` or
   `congested_own_bss_pct` continuously for `sustained_congestion_min`, a
   healthy peer AP has at least `min_util_headroom_pct` lower utilisation,
   the client is a talker (`mb_per_hr >= 5` or `est_airtime_pct >= 0.5`),
   its historical median RSSI on the peer is at least `target_rssi_floor_dbm`,
   and it is not pinned to the source AP.

Airtime cost estimates client bandwidth against the dominant direction PHY
rate (`rx_rate_mbps` when uploading, `tx_rate_mbps` when downloading, falling
back to the other rate or `12 Mbps`, assuming 50% MAC efficiency).

Safety guardrails:

- Clients in `exempt`, below `client_min_dwell_sec`, or inside an active
  cooldown/sticky backoff window are suppressed.
- Reconciling a previous steer resets backoff when the client lands on
  `target_ap`. If it returns to `from_ap` after steering, `attempts`
  increments and `cooldown_until` advances through `cooldown_steps_min`,
  flagging `sticky: true` once exhausted.
- Background automation respects `quiet_hours` (evaluated in the site's IANA
  timezone, supporting overnight spans such as `22:00`–`07:00`). Manual apply
  remains allowed.
- When a source AP lacks `ap_cmd` (`ap-cmd-rx`), recommendations are still
  shown with `can_apply: false` and a clear `cannot_apply_reason`.

## HTTP API

- `GET /api/sites/{site}/steering` — current config, recommendations,
  suppressed clients, sticky/backoff records, and `in_quiet_hours`.
- `PUT /api/sites/{site}/steering` — update site `SteeringConfig`.
- `POST /api/sites/{site}/steering/apply` — apply one client (`{"mac": ...}`)
  or a batch up to `max_moves_per_run`, supporting `?dry_run=1` and optional
  `mode` override.
- `DELETE /api/sites/{site}/steering/backoff/{mac}` — clear one client's
  backoff/sticky state.
- `POST /api/sites/{site}/steering/backoff/reset` — clear all backoff/sticky
  state for the site.
- `PUT /api/clients/{mac}/meta` — extended with `preferred_ap` and
  `steering_policy`.

## Auditing and metrics

- **Automated background steers** append an `EventV2` (`kind: "steering"`,
  `severity: "info"`) into `events2` so they appear in the site Events view.
- **Manual applies** record an action entry in Site Changes (`config_history`)
  with the operator actor.
- **Prometheus metrics**:
  - `dismist_steering_recommendations{site,category}` (gauge)
  - `dismist_steering_sticky_clients{site}` (gauge)
  - `dismist_steering_suppressed{site,reason}` (gauge)
  - `dismist_steering_actions_total{site,mode,category,result}` (counter;
    `mode` is `manual` or `auto`, `result` is `accepted`, `landed`,
    `returned`, or `error`)

## UI

- **RF page** (`/sites/$siteId/rf`): Client Steering section between Channel
  plan and Recommendations with a Manual / Partial / Auto selector,
  collapsible thresholds and quiet-hours settings, ranked recommendation
  cards with one-click Apply (disabled with reason when `!can_apply`), and a
  backoff/sticky list with reset controls.
- **Client detail page** (`/sites/$siteId/clients/$mac`): Preferred AP and
  Steering policy selectors inside the client metadata editor, plus status
  chips/facts when affinity or exemption is set.

## Verification

1. `internal/model`: `ClientMeta` affinity persistence/pruning and
   `SteeringStore` config/backoff CRUD and validation.
2. `internal/steering`: `AFFINITY`, `SIGNAL_WIN`, `AIRTIME_BALANCE`,
   sustained congestion, quiet hours (including overnight wrap), backoff
   escalation/reset, `ap_cmd` gating, and automated `events2` emission.
3. `internal/httpapi`: steering endpoints, `501` when unwired, validation,
   manual apply Site Changes logging, and `PUT /api/clients/{mac}/meta`.
4. `internal/metrics`: pedantic registry gather tests for all steering
   series plus `TestRulesAndDashboardsUseEmittedMetrics`.
5. `ui`: Vitest coverage for `SteeringSection`, `npm run typecheck`,
   `npm run lint`, and `npm run build`.
