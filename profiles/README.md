# Load profiles

A scenario describes what one user does; a profile describes how many users
do it and when (design §23):

```yaml
version: v1
name: production-peak
users: 200            # concurrent virtual users
ramp_up: 2m           # users start evenly over this period
duration: 30m         # steady state after the ramp; no new sessions after
think_time: 2s        # pause between a user's sessions
scenarios: [../scenarios/golden]
mix:                  # relative weights; % is allowed for readability
  basic-conversation: 60%
  barge-in-basic: 40%
max_scheduler_lag_ms: 50   # generator health gate (§25)
artifacts: failed     # failed | all | none (§29)
```

Run with `rteval load profiles/smoke.yaml --target mock`. The run directory
holds `load.json` (outcome, per-scenario aggregates, generator health),
`timeseries.jsonl` (active sessions per second) and `sessions/` with the
kept artifacts.
