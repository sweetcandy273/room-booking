# Changelog

## 0.1.0 - unreleased
- Rooms (create, get, list) and bookings (create, day list, cancel) REST API; DB-enforced no-overlap.
- PostgreSQL primary, MySQL/MariaDB supported (MySQL path not yet run against a live engine).
- Docker image, docker-compose (ports bound to 127.0.0.1), Kustomize manifests under deploy/k8s, migration Jobs.
- Hosted deploy: `netlify.toml` + `scripts/netlify-build.sh` (UI, proxies /api), `render.yaml` (API), `make migrate-remote`, docs/DEPLOY.md.
