# Validation experiments

`run.py` runs the experiments E1 to E8 of the architecture document on the running stack, through
the gateway, and writes one JSON file per experiment in `results/`. The figures of the
validation report and of the slides come from these files. The test data (companies, users, 5 MB briefs) is
created by the scripts themselves (`bf.py`), through the public API.

1. Start the stack with the demo timings (`deploy/README.md`, "Demo timings"), 3 `generation-worker`,
   2 `analysis-worker` and 2 `media-worker` replicas.
2. For E8, build two images of the Campaign Manager: `v1.0` (the commit before `e554230`) and
   `v1.1` (the current code):

   ```sh
   git archive e554230~1:CampaignManager | docker build -t brightfield/campaign-manager:v1.0 -
   docker build -t brightfield/campaign-manager:v1.1 CampaignManager
   ```

3. Run any subset. `RUNS` sets the number of runs (3 by default).

```sh
RUNS=3 python3 tests/experiments/run.py e1 e2u e3 e4 e5 e6 e7 e8
python3 tests/experiments/run.py e2a       # load, about 12 minutes, one run
# then TEXT_TASK_TIMEOUT_S=960 in CampaignManager/.env.campaign-manager and restart that service:
python3 tests/experiments/run.py e2b       # 1, 3 and 5 workers, about 20 minutes, one run
```

It needs Docker, `openssl` and Python 3, no package. E3, E4, E5 and E8 crash or replace containers of
this stack: never run them on a stack that people use.

On Docker Desktop for Windows, set `PYTHONUTF8=1` and `K6_NETWORK=container:<gateway container>`: k6 cannot
reach the published port through `--network host` there.

## E2u before and after the fix of the uploads

| File | Code | Host |
|---|---|---|
| `e2uBefore.json` | before | Apple M5 Pro |
| `e2uBeforeHost2.json` (one run) | before | AMD Ryzen 7 5700U, Windows 11 |
| `e2u.json` | after | AMD Ryzen 7 5700U, Windows 11 |
| `e2uInNetwork.json` | after, client inside the Docker network | AMD Ryzen 7 5700U, Windows 11 |

The other result files were measured before the fix, on the Apple M5 Pro.
