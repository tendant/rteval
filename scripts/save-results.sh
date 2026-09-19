#!/usr/bin/env bash
# Archive run artifacts from runs/ into results/<date>/<target>/<run-id>/
# and append one line per run to results/README.md. Use after runs against
# real targets; mock runs are reproducible and not worth keeping.
#
#   scripts/save-results.sh [runs/<id>...]     (default: every dir in runs/)
set -euo pipefail
cd "$(dirname "$0")/.."
date=$(date -u +%Y-%m-%d)
runs=("$@")
[ ${#runs[@]} -eq 0 ] && runs=(runs/*/)
for r in "${runs[@]}"; do
  r=${r%/}
  [ -f "$r/run.json" ] || continue
  id=$(basename "$r")
  read -r target scenario outcome < <(python3 -c "
import json,sys
run=json.load(open('$r/run.json')); res=json.load(open('$r/result.json'))
print(run['target']['name'], run['scenario']['name'], res['outcome'])")
  dest="results/$date/$target/$id"
  mkdir -p "$(dirname "$dest")"
  cp -R "$r" "$dest"
  # First numeric oracle measurement, for the index line.
  metric=$(python3 -c "
import json
res=json.load(open('$r/result.json'))
for o in res.get('oracles') or []:
    m=o.get('measured') or {}
    if 'value_ms' in m: print(f\"{m.get('metric')}={m['value_ms']:.0f}ms\"); break
    if 'value' in m: print(f\"{m.get('metric')}={m['value']:.3f}\"); break
else: print('-')")
  echo "| $date | $target | $scenario | $outcome | $metric | [$id]($date/$target/$id/) |" >> results/README.md
  echo "saved $dest ($scenario -> $target: $outcome)"
done
# Aggregate summaries from --repeat / matrix runs.
for f in runs/summary-*.json runs/matrix-*.json; do
  [ -f "$f" ] || continue
  mkdir -p "results/$date/summaries"
  cp "$f" "results/$date/summaries/"
  echo "saved results/$date/summaries/$(basename "$f")"
done
