#!/bin/sh
# E4 — the LLM provider is down (SAD experiment E4).
#
# Turns the simulator into an outage (every call answers 5xx), publishes
# E4_TASKS text tasks, then puts the provider back and publishes
# E4_AFTER_TASKS more. Checks:
#   - the circuit breaker opens;
#   - every task of the outage ends with a final result within the scaled
#     R4 limit (30 min / TIME_SCALE 60 = 30 s after it was published);
#   - the dead-letter queue grew by the number of tasks that failed;
#   - the tasks published after the recovery succeed.
#
# The dead-letter count is exact only when nothing else runs on the stack.
#
# Usage (dev stack running: make dev-workers):
#   GW_PUBLISH_AMQP_URL=amqp://user:pass@127.0.0.1:5672/ scripts/e4_outage.sh
# Exit status: 0 all checks pass, 1 a check fails, 2 the stack is not ready.
set -eu
cd "$(dirname "$0")/.."
. scripts/lib.sh

TASKS=${E4_TASKS:-10}
AFTER_TASKS=${E4_AFTER_TASKS:-5}
R4_LIMIT=${E4_R4_LIMIT:-30} # s: R4 (30 min) / TIME_SCALE (60)

check_stack 1
setup_work
run="e4_$(date +%s)"
start=$(now_utc)
dlq_before=$(dlq_count)

set_sim scripts/sim-control/outage.json
sleep 2
ids="[]"
published=$(date +%s)
i=1
while [ "$i" -le "$TASKS" ]; do
	id="task_${run}_${i}"
	publish_text "$id" "$run"
	ids=$(echo "$ids" | jq --arg id "$id" '. + [$id]')
	i=$((i + 1))
done
echo "outage: published $TASKS tasks (job_$run)"
wait_finals "$start" "$ids" $((R4_LIMIT * 3)) || echo "some tasks have no final result after $((R4_LIMIT * 3)) s"

# Recovery: the provider answers again; the breaker lets a trial call through
# after its open time (0.5 s in the demo) and closes.
set_sim scripts/sim-control/fast.json
sleep 2
after_start=$(now_utc)
after="[]"
i=1
while [ "$i" -le "$AFTER_TASKS" ]; do
	id="task_${run}_after_${i}"
	publish_text "$id" "$run"
	after=$(echo "$after" | jq --arg id "$id" '. + [$id]')
	i=$((i + 1))
done
echo "recovery: published $AFTER_TASKS tasks"
wait_finals "$after_start" "$after" 60 || echo "some tasks have no final result after 60 s"
set_sim scripts/sim-control/normal.json
sleep 2 # dead-lettering is asynchronous
dlq_after=$(dlq_count)

echo
echo "taskId event attempt replica seconds-after-publish"
finals "$start" "$ids" | awk -v p="$published" '{printf "%s %s %s %s %.1f\n", $1, $2, $3, $4, $5 - p}'
echo
echo "breaker transitions (count, replica, new state)"
logs "$start" | jq -r 'select(.event == "breaker_state_changed") | "\(.replica) \(.to)"' | sort | uniq -c
deferred=$(logs "$start" | jq -r --argjson ids "$ids" 'select(.event == "task_deferred" and (.taskId as $t | $ids | index($t))) | .taskId' | wc -l | tr -d ' ')
retried=$(logs "$start" | jq -r --argjson ids "$ids" 'select(.event == "retry_scheduled" and (.taskId as $t | $ids | index($t))) | .taskId' | wc -l | tr -d ' ')
echo "retries scheduled: $retried, breaker deferrals: $deferred"
echo

opened=$(logs "$start" | jq -r 'select(.event == "breaker_state_changed" and .to == "open") | .replica' | wc -l | tr -d ' ')
check "$([ "$opened" -ge 1 ] && echo ok)" "circuit breaker opened ($opened time(s))"
nfinal=$(finals "$start" "$ids" | awk '{print $1}' | sort -u | wc -l | tr -d ' ')
late=$(finals "$start" "$ids" | awk -v p="$published" -v l="$R4_LIMIT" '$5 - p > l' | wc -l | tr -d ' ')
check "$([ "$nfinal" -eq "$TASKS" ] && [ "$late" -eq 0 ] && echo ok)" \
	"$nfinal/$TASKS outage tasks final, $late later than ${R4_LIMIT} s after publishing"
failed=$(finals "$start" "$ids" | awk '$2 == "task_failed"' | wc -l | tr -d ' ')
dlq_delta=$((dlq_after - dlq_before))
check "$([ "$dlq_delta" -eq "$failed" ] && echo ok)" "dead-letter queue +$dlq_delta for $failed failed task(s)"
ok_after=$(finals "$after_start" "$after" | awk '$2 == "task_succeeded"' | wc -l | tr -d ' ')
check "$([ "$ok_after" -eq "$AFTER_TASKS" ] && echo ok)" "$ok_after/$AFTER_TASKS tasks after the recovery succeeded"

[ "$FAILED" -eq 0 ] || exit 1
