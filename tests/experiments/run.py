"""Runs the validation experiments of the architecture document (section 6) on the running stack.

    python3 tests/experiments/run.py e1 e2a e2b e2m e2u e3 e4 e5 e6 e7 e8      # any subset, one JSON each

Needs the stack started with the demo timings (deploy/README.md, "Demo timings"), docker, openssl
and python3, no package. See tests/experiments/README.md. Results go to tests/experiments/results/.
"""

import base64
import io
import json
import os
import re
import secrets
import subprocess
import sys
import tempfile
import threading
import time
import uuid
import zipfile
from concurrent.futures import ThreadPoolExecutor
from datetime import datetime
from pathlib import Path

import bf
from bf import Company, Probe, compose, crash, expect, http_call, median, percentile, save

RUNS = int(os.environ.get("RUNS", "3"))


def iso(text):
    return datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp()


def seconds(job, start="createdAt", end="finishedAt"):
    return round(iso(job[end]) - iso(job[start]), 2)


def task_key(task):
    return f"{task['channel'] or 'ALL'}/{task['assetKind'] or task['taskType']}"


def admin_token():
    """Token of the platform administrator (auth-service/scripts/seed_demo.py). Its password is
    random, kept in the git-ignored root .env for the next runs."""
    if "EXP_ADMIN_PASSWORD" not in bf.ENV:
        bf.ENV["EXP_ADMIN_PASSWORD"] = "Exp-" + secrets.token_hex(12)
        with open(bf.ROOT / ".env", "a") as env:
            env.write(f"\nEXP_ADMIN_PASSWORD={bf.ENV['EXP_ADMIN_PASSWORD']}\n")
        # Passed by name: the values never appear on a command line.
        os.environ["DEMO_ADMIN_PASSWORD"] = bf.ENV["EXP_ADMIN_PASSWORD"]
        os.environ["DEMO_USER_PASSWORD"] = "Exp-" + secrets.token_hex(12)
        compose("exec", "-T", "-e", "DEMO_ADMIN_PASSWORD", "-e", "DEMO_USER_PASSWORD",
                "auth-company", "python", "-m", "scripts.seed_demo")
    body = {"email": "admin@brightfield.test", "password": bf.ENV["EXP_ADMIN_PASSWORD"]}
    return expect(200, "POST", "/api/v1/auth/login", body=body)["accessToken"]


# --- E1: complete user journey ------------------------------------------------------------------

def e1():
    admin, runs = admin_token(), []
    for run in range(RUNS):
        user = Company(f"Journey {run}")
        campaign = user.campaign()
        start = time.time()
        status, _, _, upload = user.upload(campaign, bf.pptx_brief(5))
        assert status == 202, status
        assert user.wait_analysis(campaign) == "ANALYSED"
        analysis = time.time() - start
        pinned = expect(200, "GET", "/api/v1/guidelines/LINKEDIN", admin)
        launched = time.time()
        job = user.launch(campaign)
        accepted = time.time() - launched
        # An administrator publishes a new guideline during the job: the job must keep the old one (BR5).
        body = {k: pinned[k] for k in ("rules", "formatSpecifications")} | {"changeNote": f"E1 run {run}"}
        published = expect(200, "PUT", "/api/v1/admin/guidelines/LINKEDIN", admin, body)
        done = {}
        while True:
            state = user.job(campaign, job)
            for task in state["tasks"]:
                if task["status"] in ("SUCCEEDED", "FAILED"):
                    done.setdefault(task_key(task), round(time.time() - launched, 2))
            if state["status"] in bf.FINAL:
                break
            time.sleep(0.25)
        spans, tasks = {}, {t["taskId"]: task_key(t) for t in state["tasks"]}  # from the worker logs
        for line in bf.worker_logs(launched, "generation-worker", "media-worker"):
            took = line.get("durationMs", 0) / 1000 if line.get("event") == "task_succeeded" else float(
                (re.findall(r"succeeded.*elapsed=([\d.]+)s", line.get("event", "")) or [0])[0])
            if took and line.get("taskId") in tasks:
                end = iso(line["timestamp"]) - launched
                spans[tasks[line["taskId"]]] = [round(end - took, 2), round(end, 2)]
        manifest, names = user.package(campaign)
        versions = {a["channel"]: a["guidelineVersion"] for a in manifest["delivered"]}
        texts = [t for k, t in done.items() if not k.endswith(("IMAGE", "PACKAGING"))]
        runs.append({
            "status": state["status"], "uploadS": round(upload, 2), "analysisS": round(analysis, 2),
            "acceptedMs": round(accepted * 1000), "firstTextS": min(texts), "jobS": seconds(state),
            "delivered": len(manifest["delivered"]), "missing": len(manifest["missing"]),
            "zipMatchesManifest": {a["path"] for a in manifest["delivered"]} == set(names) - {"manifest.json"},
            "guidelineBefore": pinned["version"], "guidelinePublishedDuringRun": published["version"],
            "guidelineInPackage": versions["LINKEDIN"], "taskDoneAtS": done, "taskSpansS": spans,
        })
    save("e1", {"runs": runs, "median": {k: median([r[k] for r in runs])
                                         for k in ("uploadS", "analysisS", "acceptedMs", "firstTextS", "jobS")}})


# --- E2: load ---------------------------------------------------------------------------------------

def k6(duration, users, out):
    work = Path(tempfile.mkdtemp(dir=bf.ROOT))
    try:
        (work / "users.json").write_text(json.dumps(users))
        (work / "load_mixed.js").write_text((Path(__file__).parent / "load_mixed.js").read_text())
        os.chmod(work, 0o777)
        subprocess.run(
            ["docker", "run", "--rm", "--network", os.environ.get("K6_NETWORK", "host"), "-v", f"{work}:/w", "-e", "USERS=/w/users.json",
             "-e", f"BASE=https://localhost:{bf.PORT}", "-e", f"DURATION={duration}", "grafana/k6", "run", "-q",
             "--summary-export", "/w/summary.json", "--out", "json=/w/points.json", "/w/load_mixed.js"],
            check=False, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        summary = json.loads((work / "summary.json").read_text())["metrics"]
        points = []
        with open(work / "points.json") as lines:
            for line in lines:
                p = json.loads(line)
                if p["type"] == "Point" and p["metric"] == "http_req_duration":
                    points.append((iso(re.sub(r"(\.\d{6})\d+", r"\1", p["data"]["time"])), p["data"]["value"],
                                   p["data"]["tags"]["name"]))
        by_route = {}
        for _, value, name in points:
            by_route.setdefault(name, []).append(value)
        out.update({
            "requests": summary["http_reqs"]["count"], "rps": round(summary["http_reqs"]["rate"], 1),
            "failedPct": round(100 * summary["http_req_failed"]["value"], 3),
            "p50Ms": round(summary["http_req_duration"]["med"], 1),
            "p95Ms": round(summary["http_req_duration"]["p(95)"], 1),
            "p99Ms": round(summary["http_req_duration"]["p(99)"], 1),
            "routes": {n: {"count": len(v), "p95Ms": round(percentile(v, 95), 1)} for n, v in by_route.items()},
            "points": points,
        })
    finally:
        bf.sh("rm", "-rf", str(work))


def clean_queue():
    """Texts left by an earlier run would be written first and distort the measurement."""
    waiting = bf.queue_depths()["campaign.generation"]
    if waiting:
        raise RuntimeError(f"{waiting} texts are still in campaign.generation: wait, or purge the queue")


def load_users(count=50):
    def one(i):
        user = Company(f"Load {i}")
        user.campaign_id = user.ready_campaign(channels=bf.CHANNELS[:1])
        user.job_id = user.launch(user.campaign_id, media=False)
        user.wait_job(user.campaign_id, user.job_id)
        return user
    with ThreadPoolExecutor(5) as pool:
        users = list(pool.map(one, range(count)))
    for user in users:
        user.login()  # a fresh 45-minute token
    return [{"token": u.token, "email": u.email, "password": u.password, "campaign": u.campaign_id, "job": u.job_id}
            for u in users]


def e2a():
    """50 briefs in 10 minutes from one company, each with a full generation, and 50 virtual users."""
    briefs, window = int(os.environ.get("BRIEFS", "50")), int(os.environ.get("WINDOW_S", "600"))
    # One company may upload 60 briefs per hour (BR6): spread a larger burst over several companies.
    users, brief = load_users(), bf.pptx_brief(5)
    bursts = [Company(f"Trade show {k + 1}") for k in range((briefs + 49) // 50)]
    clean_queue()
    dead_before = bf.queue_depths()["campaign.dead-letter"]
    load, samples, jobs, stop = {}, [], [], threading.Event()
    start = time.time()

    def sample():
        while not stop.is_set():
            depth = bf.queue_depths()
            samples.append({"t": round(time.time() - start, 1), "generation": depth["campaign.generation"],
                            "media": depth["campaign.media"], "accepted": len(jobs),
                            "finished": sum(1 for j in jobs if j.get("finished"))})
            stop.wait(5)

    def one(i):
        time.sleep(max(0, start + i * window / briefs - time.time()))
        entry = {"i": i}
        company = bursts[i % len(bursts)]
        try:
            campaign = company.campaign(f"Brief {i}")
            status, _, _, entry["uploadS"] = company.upload(campaign, brief)
            entry["upload"] = status
            entry["analysis"] = company.wait_analysis(campaign)
            job = company.launch(campaign)
            jobs.append(entry)
            state = company.wait_job(campaign, job, timeout=900, every=2)
            entry.update(finished=time.time() - start, status=state["status"], jobS=seconds(state),
                         waitS=seconds(state, "createdAt", "startedAt"))
        except Exception as error:  # a lost brief is a result, not a crash of the experiment
            entry["error"] = str(error)[:200]
        return entry

    threading.Thread(target=sample, daemon=True).start()
    loader = threading.Thread(target=k6, args=(f"{window}s", users, load))
    loader.start()
    with ThreadPoolExecutor(briefs) as pool:
        entries = list(pool.map(one, range(briefs)))
    loader.join()
    stop.set()
    last_upload = (briefs - 1) * window / briefs
    points = load.pop("points")
    series = []
    for t in range(0, window, 10):
        values = [v for at, v, _ in points if t <= at - start < t + 10]
        if values:
            series.append({"t": t, "p95Ms": round(percentile(values, 95), 1), "rps": len(values) / 10})
    save("e2a", {
        "api": load, "briefs": briefs, "windowS": window,
        "rejected": sum(1 for e in entries if e.get("upload") != 202),
        "lost": sum(1 for e in entries if e.get("status") not in bf.FINAL),
        "statuses": {s: sum(1 for e in entries if e.get("status") == s) for s in bf.FINAL},
        "lastJobAfterLastUploadS": round(max(e.get("finished", 0) for e in entries) - last_upload, 1),
        "jobP50S": median([e["jobS"] for e in entries if "jobS" in e]),
        "jobMaxS": max(e["jobS"] for e in entries if "jobS" in e),
        "uploadP95S": round(percentile([e["uploadS"] for e in entries if "uploadS" in e], 95), 2),
        "deadLettered": bf.queue_depths()["campaign.dead-letter"] - dead_before,
        "errors": [e["error"] for e in entries if "error" in e], "samples": samples, "series": series})


def e2u():
    """P2: 50 uploads of 5 MB at the same time."""
    runs, brief = [], bf.pptx_brief(5)
    for run in range(RUNS):
        companies = [Company(f"Upload {run}-{i}") for i in range(5)]
        targets = [(companies[i % 5], companies[i % 5].campaign(f"Upload {i}")) for i in range(50)]
        with ThreadPoolExecutor(50) as pool:
            answers = list(pool.map(lambda t: t[0].upload(t[1], brief), targets))
        times = [a[3] for a in answers]
        codes = [a[0] for a in answers]
        analysed = sum(c.wait_analysis(k) == "ANALYSED" for (c, k), a in zip(targets, answers) if a[0] == 202)
        runs.append({"accepted": codes.count(202), "codes": {str(c): codes.count(c) for c in set(codes)},
                     "p50S": median(times), "p95S": round(percentile(times, 95), 2), "maxS": round(max(times), 2),
                     "analysed": analysed})
    save("e2u", {"runs": runs, "p95S": median([r["p95S"] for r in runs])})


def e2b():
    """P5: the same burst of 50 text jobs (400 texts) with 1, 3 and 5 generation workers.
    The texts wait much longer than TEXT_TASK_TIMEOUT_S (40 s in the demo): this also checks that
    the watchdog does not count the time in the queue."""
    clean_queue()
    manager = bf.inspect(bf.replicas("campaign-manager")[0], "{{range .Config.Env}}{{println .}}{{end}}")
    task_timeout = int(re.search(r"^TEXT_TASK_TIMEOUT_S=(\d+)", manager, re.M)[1])
    companies = [Company(f"Burst {i}") for i in range(10)]
    campaigns = [(c, c.ready_campaign()) for c in companies]
    results = []
    for workers in (1, 3, 5):
        bf.scale("generation-worker", workers)
        for company in companies:
            company.login()
        start = time.time()
        with ThreadPoolExecutor(10) as pool:
            jobs = list(pool.map(lambda t: (*t, t[0].launch(t[1], media=False)), campaigns * 5))
        states = [c.wait_job(k, j, timeout=2400, every=2) for c, k, j in jobs]
        first = min(iso(s["createdAt"]) for s in states)
        ends = sorted(round(iso(s["finishedAt"]) - first, 1) for s in states)
        results.append({"workers": workers, "jobs": len(states), "texts": 8 * len(states),
                        "succeeded": sum(s["status"] == "SUCCEEDED" for s in states),
                        "makespanS": ends[-1], "finishedAtS": ends})
        print(workers, ends[-1], round(time.time() - start), flush=True)
    bf.scale("generation-worker", 3)
    save("e2b", {"taskTimeoutS": task_timeout, "bursts": results})


def e2m():
    """Short and long jobs together, at two load levels, with 1 and 3 generation workers. Short: one
    channel, texts only. Long: four channels with images."""
    clean_queue()
    companies, series = [Company(f"Mixed {i}") for i in range(6)], []
    kinds = {"short": {"channels": bf.CHANNELS[:1]}, "long": {"channels": bf.CHANNELS}}
    campaigns = [{kind: c.ready_campaign(**options) for kind, options in kinds.items()} for c in companies]
    for workers in (1, 3):
        bf.scale("generation-worker", workers)
        for level, each in (("low", 1), ("high", 5)):  # jobs per company: at most 5 run at once (BR6)
            for company in companies:
                company.login()
            since = time.time()
            plan = [(c, i, "short" if (i + n) % 2 else "long") for n in range(each) for i, c in enumerate(companies)]
            with ThreadPoolExecutor(6) as pool:
                jobs = list(pool.map(lambda p: p[0].launch(campaigns[p[1]][p[2]], media=p[2] == "long"), plan))
            states = [c.wait_job(campaigns[i][kind], job, timeout=1200) for (c, i, kind), job in zip(plan, jobs)]
            started = {}
            for line in bf.worker_logs(since):
                if line.get("event") == "task_started":
                    started.setdefault(line["taskId"], iso(line["timestamp"]))
            waits = [started[task["taskId"]] - iso(state["startedAt"]) for state in states for task in state["tasks"]
                     if task["taskType"] == "TEXT_GENERATION"]
            took = {kind: [seconds(s) for s, p in zip(states, plan) if p[2] == kind] for kind in kinds}
            makespan = max(iso(s["finishedAt"]) for s in states) - min(iso(s["createdAt"]) for s in states)
            series.append({
                "level": level, "workers": workers, "jobs": len(jobs), "texts": len(waits),
                "short": len(took["short"]), "long": len(took["long"]),
                "succeeded": sum(s["status"] == "SUCCEEDED" for s in states), "makespanS": round(makespan, 1),
                "jobsPerMinute": round(60 * len(jobs) / makespan, 1),
                "waitP50S": median(waits), "waitP95S": round(percentile(waits, 95), 2),
                **{f"{kind}P50S": median(v) for kind, v in took.items()},
                **{f"{kind}P95S": round(percentile(v, 95), 2) for kind, v in took.items()}})
    bf.scale("generation-worker", 3)
    save("e2m", {"series": series})


# --- E3: a process crashes ----------------------------------------------------------------------------

def crash_run(service, slow=False):
    """Crash a replica of `service` while a job runs; measure its restart and what users see."""
    user, watcher = Company("Crash"), Company("Watcher")
    campaign = user.ready_campaign()
    if slow:
        bf.set_llm("slow")
    probe = Probe(watcher)
    probe.start()
    since = time.time()
    job = user.launch(campaign)
    victim = interrupted = None
    while service == "generation-worker" and not victim:  # the first replica that starts one of our tasks
        for line in bf.worker_logs(since):
            if line.get("event") == "task_started" and line.get("jobId") == job:
                interrupted, victim = line["taskId"], next(
                    c for c in bf.replicas(service) if c.startswith(line["replica"]))
                break
    if not victim:
        time.sleep(1.5)
        victim = bf.replicas(service)[0]
    restarts = int(bf.inspect(victim, "{{.RestartCount}}"))
    crash(victim)
    killed = iso(re.sub(r"(\.\d{6})\d+", r"\1", bf.inspect(victim, "{{.State.FinishedAt}}")))
    while not bf.health(victim) or int(bf.inspect(victim, "{{.RestartCount}}")) == restarts:
        if time.time() - killed > 90:
            raise RuntimeError(f"{service}: not healthy 90 s after the crash")
        time.sleep(0.2)
    healthy = time.time() - killed
    restarted = iso(re.sub(r"(\.\d{6})\d+", r"\1", bf.inspect(victim, "{{.State.StartedAt}}"))) - killed
    state = user.wait_job(campaign, job)
    users = probe.stop()
    if slow:
        bf.set_llm("normal")
    manifest, names = user.package(campaign)
    result = {"service": service, "restartedS": round(restarted, 2), "healthyS": round(healthy, 2),
              "crashedAt": round(killed, 2), "job": state["status"], "jobS": seconds(state), "delivered": len(manifest["delivered"]),
              "filesInZip": len(names) - 1, "maxAttempt": max(t["attempt"] for t in state["tasks"]), "api": users}
    if interrupted:
        starts = [(l["replica"], round(iso(l["timestamp"]) - killed, 2)) for l in bf.worker_logs(since)
                  if l.get("event") == "task_started" and l.get("taskId") == interrupted]
        result["interruptedTask"] = {"starts": len(starts), "takenOverAfterS": starts[-1][1],
                                     "byAnotherReplica": starts[-1][0] != starts[0][0]}
    return result


def e3():
    out = {}
    for service in ("generation-worker", "media-worker", "campaign-manager"):
        out[service] = [crash_run(service, slow=service == "generation-worker") for _ in range(RUNS)]
    save("e3", {"runs": out, "medianHealthyS": {s: median([r["healthyS"] for r in v]) for s, v in out.items()}})


# --- E4: the LLM is down -------------------------------------------------------------------------------

def e4():
    outage, runs = 30, []
    for run in range(RUNS):
        users = [Company(f"Outage {run}-{i}") for i in range(4)]
        watcher = Company("Watcher")
        campaigns = [(u, u.ready_campaign()) for u in users]
        dead, since = bf.queue_depths()["campaign.dead-letter"], time.time()
        probe = Probe(watcher)
        probe.start()
        bf.set_llm("outage")
        start = time.time()
        jobs = [(u, c, u.launch(c)) for u, c in campaigns for _ in range(5)]
        states = [u.wait_job(c, j) for u, c, j in jobs]
        time.sleep(max(0, start + outage - time.time()))
        bf.set_llm("normal")
        recovered = time.time()
        user, campaign = campaigns[0]
        # What the user does next: relaunch only the failed assets of a partial job.
        retried = expect(202, "POST", f"/api/v1/campaigns/{campaign}/retry", user.token, {"jobId": jobs[0][2]})
        after = user.wait_job(campaign, retried.get("jobId", jobs[0][2]))
        api = probe.stop()
        logs = bf.worker_logs(since)
        opened = [l for l in logs if l.get("event") == "breaker_state_changed" and l.get("to") == "open"]
        texts = [t for s in states for t in s["tasks"] if t["taskType"] == "TEXT_GENERATION"]
        images = [t for s in states for t in s["tasks"] if t["taskType"] == "MEDIA_GENERATION"]
        runs.append({
            "jobs": len(states), "statuses": {s: sum(1 for x in states if x["status"] == s) for s in bf.FINAL},
            "slowestFinalS": max(seconds(s) for s in states), "breakerOpened": len(opened),
            "firstOpenedAfterS": round(iso(opened[0]["timestamp"]) - start, 2) if opened else None,
            "textsFailed": sum(t["status"] == "FAILED" for t in texts), "texts": len(texts),
            "imagesDelivered": sum(t["status"] == "SUCCEEDED" for t in images), "images": len(images),
            "errorCodes": sorted({t["error"]["code"] for t in texts if t["error"]}),
            "maxAttempt": max(t["attempt"] for t in texts),
            "deadLettered": bf.queue_depths()["campaign.dead-letter"] - dead,
            "retryAfterRecovery": after["status"], "retryS": round(time.time() - recovered, 1), "api": api})
    save("e4", {"outageS": outage, "runs": runs})


# --- E5: saturation and fair use --------------------------------------------------------------------------

def e5():
    runs = []
    for run in range(RUNS):
        a, b = Company("Greedy A"), Company("Quiet B")
        ca, cb = a.ready_campaign(), b.ready_campaign()
        jobs = [(a, ca, a.launch(ca, media=False)) for _ in range(8)]
        jobs_b = [(b, cb, b.launch(cb, media=False)) for _ in range(2)]
        time.sleep(2.5)
        seen = [a.job(ca, j)["status"] for _, _, j in jobs]
        done = [u.wait_job(c, j) for u, c, j in jobs + jobs_b]
        c = Company("Uploader")
        target = c.campaign()
        codes, retry_after = [], None
        for _ in range(70):
            status, headers, _, _ = c.upload(target, b"A short brief about a new coffee.", "brief.txt")
            codes.append(status)
            if status == 429 and retry_after is None:
                retry_after = headers.get("Retry-After")
            time.sleep(0.06)
        runs.append({"running": seen.count("RUNNING") + seen.count("PACKAGING"), "queued": seen.count("QUEUED"),
                     "allFinal": all(s["status"] == "SUCCEEDED" for s in done),
                     "waitA_S": max(seconds(s, "createdAt", "startedAt") for s in done[:8]),
                     "waitB_S": max(seconds(s, "createdAt", "startedAt") for s in done[8:]),
                     "uploadsAccepted": codes.count(202), "uploads429": codes.count(429),
                     "firstRefused": codes.index(429) + 1 if 429 in codes else None, "retryAfterS": retry_after})
    # Saturation: the analysis queue may hold 5 messages and nobody consumes it.
    compose("stop", "analysis-worker")
    compose("exec", "-T", "rabbitmq", "rabbitmqctl", "set_policy", "e5", "^campaign.analysis$",
            '{"max-length":5,"overflow":"reject-publish"}', "--apply-to", "queues")
    try:
        d = Company("Saturation")
        accepted, codes, retry_after = [], [], None
        for i in range(8):
            campaign = d.campaign(f"Saturation {i}")
            status, headers, _, _ = d.upload(campaign, b"A short brief about a new coffee.", "brief.txt")
            codes.append(status)
            if status == 202:
                accepted.append(campaign)
            elif status == 503:
                retry_after = headers.get("Retry-After")
    finally:
        compose("exec", "-T", "rabbitmq", "rabbitmqctl", "clear_policy", "e5")
        compose("start", "analysis-worker")
    analysed = sum(d.wait_analysis(k) == "ANALYSED" for k in accepted)
    save("e5", {"runs": runs, "saturation": {"codes": codes, "retryAfterS": retry_after,
                                              "accepted": len(accepted), "analysedAfterwards": analysed},
                "invalid": invalid_brief()})


def invalid_brief():
    """A PPTX without text passes the upload check and fails in the worker, while other work goes on."""
    user, content = Company("Invalid brief"), io.BytesIO()
    with zipfile.ZipFile(content, "w") as z:
        z.writestr("[Content_Types].xml", "<Types/>")
    ready, bad, others = user.ready_campaign(), user.campaign("Invalid"), [user.campaign(f"Valid {i}") for i in range(5)]
    dead, since = bf.queue_depths()["campaign.dead-letter"], time.time()
    job = user.launch(ready)
    status, _, data, _ = user.upload(bad, content.getvalue())
    assert status == 202, status
    brief = json.loads(data)["briefId"]
    for campaign in others:
        assert user.upload(campaign, bf.pptx_brief(0.05))[0] == 202
    user.wait_analysis(bad)
    analysis = expect(200, "GET", f"/api/v1/campaigns/{bad}/analysis", user.token)
    analysed = sum(user.wait_analysis(c) == "ANALYSED" for c in others)
    finished = user.wait_job(ready, job)["status"]
    events = [line["event"] for line in bf.worker_logs(since, "analysis-worker") if line.get("task_id") == brief]
    return {"analysisStatus": analysis["status"], "error": analysis["error"],
            "taskStarts": events.count("task_received"), "retries": events.count("task_scheduled_for_retry"),
            "deadLettered": bf.queue_depths()["campaign.dead-letter"] - dead,
            "otherBriefs": len(others), "otherBriefsAnalysed": analysed, "otherJob": finished}


# --- E6: security and isolation, E7: secrets and encryption --------------------------------------------------

def b64(data):
    return base64.urlsafe_b64encode(data).rstrip(b"=").decode()


def sign(claims, key, alg="RS256"):
    head = b64(json.dumps({"alg": alg, "typ": "JWT", "kid": "auth-key-1"}).encode())
    message = f"{head}.{b64(json.dumps(claims).encode())}"
    if alg == "none":
        return message + "."
    done = subprocess.run(["openssl", "dgst", "-sha256", "-sign", str(key)], input=message.encode(), capture_output=True, check=True)
    return f"{message}.{b64(done.stdout)}"


def e6():
    a, b, admin, checks = Company("Tenant A"), Company("Tenant B"), admin_token(), []
    campaign = a.ready_campaign()
    job = a.launch(campaign)
    state = a.wait_job(campaign, job)
    file_id = next(t["outputs"][0]["fileId"] for t in state["tasks"] if t["outputs"])

    def check(group, name, expected, *call):
        status, _, body, _ = http_call(*call)
        code = json.loads(body).get("error", {}).get("code") if body[:1] == b"{" else None
        checks.append({"group": group, "check": name, "expected": expected, "got": status, "code": code, "pass": status == expected})

    payload = a.token.split(".")[1]
    claims = json.loads(base64.urlsafe_b64decode(payload + "=" * (-len(payload) % 4)))
    real, other = bf.ROOT / "auth-service/keys/jwt_private.pem", Path(tempfile.mkdtemp()) / "other.pem"
    bf.sh("openssl", "genpkey", "-algorithm", "RSA", "-pkeyopt", "rsa_keygen_bits:2048", "-out", str(other))
    now = int(time.time())
    head, body, signature = a.token.split(".")
    altered = b64(json.dumps(claims | {"companyId": str(uuid.uuid4())}).encode())
    tokens = {"no token": None, "expired token": sign(claims | {"iat": now - 7200, "exp": now - 3600}, real),
              "token signed with another key": sign(claims, other), "unsigned token (alg none)": sign(claims, None, "none"),
              "company changed in the token": f"{head}.{altered}.{signature}"}
    routes = {"campaigns": "/api/v1/campaigns", "company profile": "/api/v1/company/profile", "guidelines": "/api/v1/guidelines/WEB"}
    for name, token in tokens.items():
        for service, path in routes.items():
            check("token", f"{name} on {service}", 401, "GET", path, token)

    base = f"/api/v1/campaigns/{campaign}"
    for name, method, path, content in [
        ("read the campaign", "GET", base, None), ("read the analysis", "GET", f"{base}/analysis", None),
        ("list the jobs", "GET", f"{base}/jobs", None), ("read the job", "GET", f"{base}/jobs/{job}", None),
        ("get the package", "GET", f"{base}/package", None), ("retry the job", "POST", f"{base}/retry", {"jobId": job}),
        ("download a file", "GET", f"/api/v1/files/{file_id}/download", None)]:
        check("tenant", f"company B: {name} of company A", 404, method, path, b.token, content)
    status = b.generate(campaign)[0]
    checks.append({"group": "tenant", "check": "company B: launch a generation of company A", "expected": 404, "got": status, "pass": status == 404})
    status = b.upload(campaign, b"text", "brief.txt")[0]
    checks.append({"group": "tenant", "check": "company B: upload a brief to company A", "expected": 404, "got": status, "pass": status == 404})
    ids = [c["campaignId"] for c in expect(200, "GET", "/api/v1/campaigns", b.token)["items"]]
    checks.append({"group": "tenant", "check": "company B: its list holds nothing of company A", "expected": 200, "got": 200, "pass": campaign not in ids})

    check("role", "administrator reads campaigns", 403, "GET", "/api/v1/campaigns", admin)
    check("role", "administrator reads a campaign of company A", 403, "GET", base, admin)
    check("role", "administrator reads a brand profile", 403, "GET", "/api/v1/company/profile", admin)
    check("role", "marketing user publishes a guideline", 403, "PUT", "/api/v1/admin/guidelines/WEB", a.token,
          {"rules": ["x"], "formatSpecifications": {}, "changeNote": "x"})
    for path in ("/internal/v1/guidelines", "/metrics", "/health/ready"):
        status, _, page, _ = http_call("GET", path)
        hidden = status == 404 or b'<div id="root">' in page  # the web app answers unknown pages
        checks.append({"group": "exposure", "check": f"{path} is not reachable from outside", "expected": "web app or 404", "got": status, "pass": hidden})
    for name, content, filename, expected in [
        ("an .exe file", b"MZ\x90", "tool.exe", 415), ("a PNG image", bf.LOGO, "photo.png", 415),
        ("a text file renamed .pdf", b"not a pdf", "brief.pdf", 415), ("an empty file", b"", "brief.txt", 400),
        ("a 25 MB file", bf.pptx_brief(25), "big.pptx", 413)]:
        status, _, page, _ = a.upload(campaign, content, filename)
        checks.append({"group": "file", "check": f"brief is {name}", "expected": expected, "got": status, "pass": status == expected})
    save("e6", {"passed": sum(c["pass"] for c in checks), "total": len(checks), "checks": checks})


def e7():
    import http.client
    connection = http.client.HTTPConnection("127.0.0.1", bf.HTTP_PORT, timeout=10)
    connection.request("GET", "/api/v1/campaigns")
    answer = connection.getresponse()
    script = ('export MC_HOST_local="http://$MINIO_ROOT_USER:$MINIO_ROOT_PASSWORD@minio:9000"; '
              'mc stat --json --recursive "local/$FS_MINIO_BUCKET"')
    listing = compose("run", "--rm", "--no-deps", "-T", "--entrypoint", "/bin/sh", "minio-init", "-c", script)
    objects = [json.loads(line) for line in listing.splitlines() if line.startswith("{")]
    objects = [o for o in objects if o.get("type") == "file"]
    encrypted = [o for o in objects if any("server-side-encryption" in k.lower() for k in o.get("metadata", {}))]
    save("e7", {"httpStatus": answer.status, "httpLocation": answer.getheader("Location"), "objects": len(objects),
                "encryptedObjects": len(encrypted), "example": objects[0] if objects and not encrypted else None,
                "prefixes": sorted({"/".join(o["name"].removeprefix("brightfield-files/").split("/")[:1]) for o in objects})})


# --- E8: update and rollback ----------------------------------------------------------------------------------

def rolling(image):
    """Replace the campaign-manager replicas one at a time: start a new one, wait until it is healthy
    and routed, then stop an old one. Two replicas answer at any moment."""
    os.environ["CM_IMAGE"] = image
    old, start = bf.replicas("campaign-manager"), time.time()
    for container in old:
        bf.scale("campaign-manager", len(bf.replicas("campaign-manager")) + 1)
        time.sleep(6)  # the gateway checks /health/ready every 5 s
        bf.sh("docker", "stop", container)
        bf.sh("docker", "rm", container)
    return round(time.time() - start, 1)


def e8():
    v1, v2 = os.environ.get("CM_V1", "brightfield/campaign-manager:v1.0"), os.environ.get("CM_V2", "brightfield/campaign-manager:v1.1")
    runs, user, watcher = [], Company("Update"), Company("Watcher")
    rolling(v1)
    has_jobs_route = lambda c: http_call("GET", f"/api/v1/campaigns/{c}/jobs", user.token)[0]
    for _ in range(RUNS):
        user.login(), watcher.login()
        campaign, entry = user.ready_campaign(), {}
        for step, image in (("update", v2), ("rollback", v1)):
            before = has_jobs_route(campaign)
            probe = Probe(watcher)
            probe.start()
            jobs = [user.launch(campaign) for _ in range(3)]
            took = rolling(image)
            states = [user.wait_job(campaign, j)["status"] for j in jobs]
            new = user.ready_campaign()
            fresh = user.wait_job(new, user.launch(new))["status"]
            entry[step] = {"tookS": took, "api": probe.stop(), "runningJobs": states, "newJob": fresh,
                           "newRouteBefore": before, "newRouteAfter": has_jobs_route(campaign)}
        runs.append(entry)
    rolling(v2)
    save("e8", {"from": v1, "to": v2, "runs": runs})


if __name__ == "__main__":
    for name in sys.argv[1:] or ["e1", "e2u", "e3", "e4", "e5", "e6", "e7", "e8", "e2b", "e2m", "e2a"]:
        print(f"== {name}", flush=True)
        globals()[name]()
