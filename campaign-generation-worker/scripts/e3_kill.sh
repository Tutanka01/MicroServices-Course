#!/bin/sh
# E3 — a replica crashes in the middle of a task (SAD experiment E3).
#
# Publishes E3_TASKS text tasks with a slow simulator (2.5–3 s per call), kills
# (SIGKILL) the replica that starts the first one, starts it again if Docker
# does not, and checks:
#   - the killed replica is ready again (consuming) within 30 s of the kill;
#   - the task it was running is redelivered and ends with a final result;
#   - every task ends with a final result, at attempt <= 4;
#   - no task has two visible files in file-service (0 duplicate assets).
#
# Usage (dev stack running: make dev-workers):
#   GW_PUBLISH_AMQP_URL=amqp://user:pass@127.0.0.1:5672/ scripts/e3_kill.sh
# Exit status: 0 all checks pass, 1 a check fails, 2 the stack is not ready.
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh

TASKS=${E3_TASKS:-6}
READY_LIMIT=30          # s, E3 criterion
FINAL_LIMIT=${E3_FINAL_LIMIT:-120} # s, to wait for the final results

check_stack 2
setup_work
run="e3_$(date +%s)"
start=$(now_utc)
set_sim scripts/sim-control/slow.json
sleep 2

ids="[]"
i=1
while [ "$i" -le "$TASKS" ]; do
	id="task_${run}_${i}"
	publish_text "$id" "$run"
	ids=$(echo "$ids" | jq --arg id "$id" '. + [$id]')
	i=$((i + 1))
done
echo "published $TASKS tasks (job_$run)"

# The first of our tasks to start, and the replica running it.
victim=""
end=$(($(date +%s) + 30))
while [ -z "$victim" ] && [ "$(date +%s)" -le "$end" ]; do
	victim=$(logs "$start" | jq -r --argjson ids "$ids" \
		'select(.event == "task_started" and (.taskId as $t | $ids | index($t))) | "\(.taskId) \(.replica)"' | head -n 1)
	[ -n "$victim" ] || sleep 0.2
done
[ -n "$victim" ] || fail "no task started within 30 s"
victim_task=${victim% *}
replica=${victim#* }
docker kill "$replica" >/dev/null
killed_at=$(docker inspect -f '{{.State.FinishedAt}}' "$replica")
echo "killed replica $replica while it ran $victim_task"

# Docker does not apply the restart policy to a container killed through its
# API (manual stop): start it again, as the policy would after a crash.
sleep 3
if [ "$(docker inspect -f '{{.State.Running}}' "$replica")" != true ]; then
	docker start "$replica" >/dev/null
	echo "replica $replica started again"
fi
ready=""
end=$(($(date +%s) + 60))
while [ -z "$ready" ] && [ "$(date +%s)" -le "$end" ]; do
	ready=$(docker logs --since "$killed_at" "$replica" 2>&1 | grep '^{' |
		jq -r 'select(.message == "consuming" and .queue == "campaign.generation") | .timestamp' | head -n 1)
	[ -n "$ready" ] || sleep 0.5
done
ready_s=""
if [ -n "$ready" ]; then
	ready_s=$(jq -nr --arg a "$killed_at" --arg b "$ready" "$JQ_EPOCH"'($b | epoch) - ($a | epoch) | . * 10 | round / 10')
fi

wait_finals "$start" "$ids" "$FINAL_LIMIT" || echo "some tasks have no final result after ${FINAL_LIMIT} s"
set_sim scripts/sim-control/normal.json

echo
echo "taskId event attempt replica"
finals "$start" "$ids" | awk '{print $1, $2, $3, $4}'
echo
if [ -n "$ready_s" ]; then
	check "$(awk -v a="$ready_s" -v b="$READY_LIMIT" 'BEGIN { print (a < b) ? "ok" : "ko" }')" \
		"killed replica ready again ${ready_s} s after the kill (limit ${READY_LIMIT} s)"
else
	check ko "killed replica ready again (no 'consuming' line within 60 s)"
fi
starts=$(logs "$start" | jq -r --arg t "$victim_task" 'select(.event == "task_started" and .taskId == $t) | .replica' | wc -l | tr -d ' ')
victim_final=$(finals "$start" "$ids" | awk -v t="$victim_task" '$1 == t {print $2}' | head -n 1)
check "$([ "$starts" -ge 2 ] && [ -n "$victim_final" ] && echo ok)" \
	"killed task redelivered ($starts starts) and final (${victim_final:-none})"
nfinal=$(finals "$start" "$ids" | awk '{print $1}' | sort -u | wc -l | tr -d ' ')
check "$([ "$nfinal" -eq "$TASKS" ] && echo ok)" "$nfinal/$TASKS tasks final"
over=$(finals "$start" "$ids" | awk '$3 > 4' | wc -l | tr -d ' ')
check "$([ "$over" -eq 0 ] && echo ok)" "every final attempt <= 4"
dups=0
for id in $(echo "$ids" | jq -r '.[]'); do
	n=$(files_of "$id")
	[ "$n" -le 1 ] || dups=$((dups + 1))
done
check "$([ "$dups" -eq 0 ] && echo ok)" "$dups task(s) with more than one visible file"

[ "$FAILED" -eq 0 ] || exit 1
