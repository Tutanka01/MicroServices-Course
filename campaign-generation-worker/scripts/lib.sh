# Helpers of the experiment scripts (sourced, POSIX sh). They drive the dev
# stack of this folder (make dev-workers): RabbitMQ, the dev stubs and the
# worker replicas, all with the demo timings (TIME_SCALE=60).
#
# Needs docker, jq, curl and go. Tasks are published with cmd/publish-task
# through campaign.retry, so GW_PUBLISH_AMQP_URL may name the worker's own
# RabbitMQ user (it never appears in the output).

# Decimal points, whatever the user's locale (awk, printf).
LC_ALL=C
export LC_ALL

COMPOSE="docker compose -f docker-compose.dev.yml --profile worker"
STUBS_URL=${STUBS_URL:-http://127.0.0.1:8090}

fail() {
	echo "error: $*" >&2
	exit 2
}

# check_stack fails unless the tools, GW_PUBLISH_AMQP_URL and at least
# $1 worker replicas are there.
check_stack() {
	for tool in docker jq curl go; do
		command -v "$tool" >/dev/null 2>&1 || fail "$tool is required"
	done
	[ -n "${GW_PUBLISH_AMQP_URL:-}" ] || fail "GW_PUBLISH_AMQP_URL is not set (a RabbitMQ user allowed to publish to campaign.retry)"
	n=$(workers | wc -l | tr -d ' ')
	[ "$n" -ge "$1" ] || fail "$n worker replica(s) running, $1 needed: run make dev-workers first"
	curl -fsS -o /dev/null "$STUBS_URL/health/live" || fail "the dev stubs do not answer on $STUBS_URL"
}

# workers prints the full IDs of the running worker replicas.
workers() { $COMPOSE ps -q generation-worker; }

rabbit() { $COMPOSE ps -q rabbitmq; }

# set_sim copies a simulator control file into the volume shared by the
# replicas; the simulator reads it again within a second, at its next call.
set_sim() {
	c=$(workers | head -n 1)
	[ -n "$c" ] || fail "no worker replica running"
	docker cp "$1" "$c:/data/sim-control.json" >/dev/null
	echo "simulator control: $(tr -d '\n' <"$1")"
}

# setup_work creates $WORK, removed on exit, and builds the publisher in it.
setup_work() {
	WORK=$(mktemp -d)
	trap 'rm -rf "$WORK"' EXIT
	go build -o "$WORK/publish-task" ./cmd/publish-task || fail "cannot build cmd/publish-task"
}

# publish_text publishes the example LinkedIn post task as taskId $1, in the
# job and campaign of the experiment $2.
publish_text() {
	jq --arg t "$1" --arg j "job_$2" --arg c "cmp_$2" \
		'.taskId = $t | .jobId = $j | .campaignId = $c | .correlationId = ("exp-" + $j)' \
		contracts/examples/campaign.generation.requested.json >"$WORK/task.json"
	"$WORK/publish-task" -file "$WORK/task.json" -via-retry >/dev/null || fail "cannot publish $1"
}

# now_utc prints the current time for docker logs --since.
now_utc() { date -u +%Y-%m-%dT%H:%M:%SZ; }

# logs prints the JSON log lines of every replica since $1, those of killed
# and restarted replicas included.
logs() {
	$COMPOSE logs --no-color --no-log-prefix --since "$1" generation-worker 2>/dev/null | grep '^{' || true
}

# JQ_EPOCH converts an RFC 3339 UTC time with an optional fraction to epoch
# seconds (with the fraction).
JQ_EPOCH='def epoch: capture("^(?<s>[^.Z]+)(\\.(?<f>[0-9]+))?Z$") | (.s + "Z" | fromdateiso8601) + ((.f // "0") | ("0." + .) | tonumber);'

# finals prints "taskId event attempt replica epoch" for the final event
# (task_succeeded or task_failed) of each task of the JSON array $2, from the
# logs since $1.
finals() {
	logs "$1" | jq -r --argjson ids "$2" "$JQ_EPOCH"'
		select(.taskId as $t | $ids | index($t))
		| select(.event == "task_succeeded" or .event == "task_failed")
		| "\(.taskId) \(.event) \(.attempt) \(.replica) \(.timestamp | epoch)"'
}

# wait_finals waits until every task of the JSON array $2 has a final event
# in the logs since $1, at most $3 seconds. It returns 1 on timeout.
wait_finals() {
	want=$(echo "$2" | jq 'length')
	end=$(($(date +%s) + $3))
	while [ "$(date +%s)" -le "$end" ]; do
		got=$(finals "$1" "$2" | awk '{print $1}' | sort -u | wc -l | tr -d ' ')
		[ "$got" -ge "$want" ] && return 0
		sleep 1
	done
	return 1
}

# dlq_count prints the number of messages in campaign.dead-letter.
dlq_count() {
	docker exec "$(rabbit)" rabbitmqctl -q list_queues name messages 2>/dev/null |
		awk '$1 == "campaign.dead-letter" { print $2 }'
}

# files_of prints how many files the dev file-service holds for taskId $1.
files_of() {
	curl -fsS "$STUBS_URL/dev/files" | jq --arg t "$1" '[.files[] | select(.taskId == $t)] | length'
}

# check prints a PASS/FAIL line and records failures in $FAILED.
FAILED=0
check() {
	if [ "$1" = ok ]; then
		echo "PASS  $2"
	else
		echo "FAIL  $2"
		FAILED=$((FAILED + 1))
	fi
}
