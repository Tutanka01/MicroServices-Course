# MicroServices-Course

This is the ReadME of the Microservices project.
Done by :

- Mohamad El Akhal El Bouzidi
- Ana Fernanda Salinas Escalera
- Eduardo Rios Gomez
- Jose Alfredo Vazquez Rosiles
- Laila Benassim

## Running the platform

The whole platform runs on one machine with Docker Compose, behind one gateway. A setup script
first writes the local files that `docker-compose.yml` needs, all git-ignored: the root `.env`
(random File Service secrets and broker passwords), the broker definitions with these
passwords, the JWT key pair of the auth service and the env files of the services. It never
overwrites a file that exists (it only adds settings missing from an older `.env` and replaces
a stale API URL in `WebFrontEnd/.env`), so it can run again at any time. Details:
[deploy/README.md](deploy/README.md).

### macOS and Linux

Needs Docker (Compose v2), `openssl` and `jq`.

```sh
sh scripts/dev-setup.sh
docker compose up -d --build
docker compose ps              # every service healthy after ~30 s
```

### Windows

Needs [Docker Desktop](https://docs.docker.com/desktop/setup/install/windows-install/) with the
WSL 2 backend (Linux containers, the default) and [Git for Windows](https://git-scm.com/download/win).
Nothing else: the Windows setup script uses only the PowerShell built into Windows 10 and 11 (no
`openssl`, no `jq`).

1. Clone the repository. The `.gitattributes` file keeps LF line endings for every text file,
   whatever `core.autocrlf` says, since the containers read some of them (see
   [Troubleshooting](#troubleshooting-on-windows) for a clone made before it existed).

   ```powershell
   git clone https://github.com/Tutanka01/MicroServices-Course.git
   cd MicroServices-Course
   ```

2. Start Docker Desktop and wait until it says *Engine running*.

3. Run the setup script, from PowerShell or `cmd`, at the root of the repository:

   ```powershell
   scripts\dev-setup.cmd
   ```

   `dev-setup.cmd` runs `scripts\dev-setup.ps1` with PowerShell 7 if it is installed, else
   with Windows PowerShell 5.1, without changing the execution policy of the machine. To call
   the PowerShell script yourself:

   ```powershell
   powershell -NoProfile -ExecutionPolicy Bypass -File scripts\dev-setup.ps1
   ```

   It writes the same files as `scripts/dev-setup.sh`, in the same formats (UTF-8 without BOM,
   LF line endings), and prints only file names, never a secret. If Python is installed,
   `python scripts\check-dev-setup.py` checks them (CI does it on a Windows runner, with both
   PowerShells: `.github/workflows/dev-setup-windows.yml`).

4. Build and start everything:

   ```powershell
   docker compose up -d --build
   docker compose ps
   ```

The first build takes a few minutes. The Bash scripts (`sh scripts/dev-setup.sh`,
`sh scripts/e2e.sh`) also work on Windows from a WSL 2 shell, or from Git Bash for
`dev-setup.sh` once `jq` is installed (`winget install jqlang.jq`); `e2e.sh` also needs `curl`,
`unzip` and `python3`, so WSL is simpler for it.

#### Troubleshooting on Windows

| Symptom | Fix |
|---|---|
| `running scripts is disabled on this system` | Use `scripts\dev-setup.cmd`, or the `powershell -ExecutionPolicy Bypass -File ...` line above: neither changes the machine policy. |
| The setup script warns about CRLF line endings, or `minio-init` exits with `set: illegal option -` | The clone was made before `.gitattributes` existed, with `core.autocrlf=true`. Commit or stash your changes, then check the files out again: `git rm -r --cached -q .` followed by `git reset --hard`. |
| `docker: command not found`, or `error during connect` | Docker Desktop is not installed or not started. |
| `Bind for 127.0.0.1:443 failed: port is already allocated` | Another program uses port 443: set `BRIGHTFIELD_HTTPS_PORT=8443` in `.env`, run the setup script again (it writes `https://localhost:8443` in `WebFrontEnd/.env`), then `docker compose up -d --build` again and open <https://localhost:8443>. Same for port 8080 with `BRIGHTFIELD_HTTP_PORT`. |
| The browser warns that the connection is not private | Expected: the gateway uses a self-signed certificate for `localhost` (`api-gateway/certs/`, written by the setup script). Accept it once. |
| The web app loads but every API call fails (mixed content) | `WebFrontEnd/.env` was written before the gateway used HTTPS and still says `http://localhost:8080`. Run the setup script again (it replaces that URL), then `docker compose up -d --build web-frontend`. |
| `variable is not set ... run scripts/dev-setup.sh` | The setup script did not run from the root of this checkout, or failed: run `scripts\dev-setup.cmd` again and read its last line. |

### Then

Open <https://localhost> (frontend and public API; accept the self-signed certificate once).
RabbitMQ management:
<http://localhost:15672>. Stop with `docker compose down` (keeps the data), or
`docker compose down -v` to delete the volumes.
