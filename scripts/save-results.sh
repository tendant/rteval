#!/usr/bin/env bash
# Archive run artifacts from runs/ into results/<date>/<target>/<run-id>/
# and append one line per run to results/README.md. Use after runs against
# real targets; mock runs are reproducible and not worth keeping.
#
#   scripts/save-results.sh [runs/<id>...]     (default: every dir in runs/)
#
# Benchmark directories (runs/bench-*, from `rteval bench`) are archived
# whole under results/<date>/benchmarks/ with one line per target in the
# README's benchmark table; `rteval compare` takes the archived directory.
set -euo pipefail
cd "$(dirname "$0")/.."
date=$(date -u +%Y-%m-%d)
runs=("$@")
[ ${#runs[@]} -eq 0 ] && runs=(runs/*/)
for r in "${runs[@]}"; do
  r=${r%/}
  if [ -f "$r/bench.json" ]; then
    dest="results/$date/benchmarks/$(basename "$r")"
    mkdir -p "$(dirname "$dest")"
    cp -R "$r" "$dest"
    python3 - "$r/bench.json" "$date" "$dest" >> results/README.md <<'PY'
import json, sys
b = json.load(open(sys.argv[1])); date, dest = sys.argv[2], sys.argv[3]
rel = dest.split("results/", 1)[1] + "/"
for st in b.get("stats") or []:
    if st["metric"] not in ("response_latency_ms", "barge_in_latency_ms"):
        continue
    m = st["median"]
    print(f"| {date} | {st['target']} | bench {b['benchmark']['name']} ({b['benchmark']['sha256'][:12]}) / {st['scenario']} | n={st['n']} | "
          f"{st['metric']} median {m['value']:.0f}ms [{m['lo']:.0f}, {m['hi']:.0f}] | [{rel.rsplit('/', 2)[-2]}]({rel}) |")
PY
    echo "saved $dest"
    continue
  fi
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
