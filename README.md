# finny

Bookkeeping and invoice reconciliation: import bank movements, attach the
*fatura* each one needs, export a period for the accountant. Go API +
PostgreSQL; the web app lives in the sibling repo `finny-web`.

What it does and why: [docs/knowledge-base.md](docs/knowledge-base.md).
What's next: [docs/roadmap.md](docs/roadmap.md).

## Run it locally

Needs Docker, Go (see `go.mod`) and, for the web app, Node (see
`finny-web/.nvmrc`).

```bash
make dev
```

That creates `.env` from `.env.example` with a random JWT secret (first run
only), starts Postgres, the API and Swagger UI, applies migrations, and seeds
an admin. Then:

```bash
cd ../finny-web && npm install && npm run dev
```

| | |
|---|---|
| Web app | http://localhost:5173 |
| API | http://localhost:8080/api/v1 |
| Swagger UI | http://localhost:8081 |
| Login | `admin` / `changeme` (set `SEED_*` in `.env`) |

The admin owns one seeded organization. To use local document storage, add a
`local` backend in *Settings → Backends*; files land in the `documents` Docker
volume.

## Everyday commands

| Command | Does |
|---|---|
| `make start` / `make stop` | Start or stop the compose stack |
| `make logs` | Follow API logs |
| `make run` | Run the API on the host against the compose database |
| `make test` | All Go tests; the tenant-isolation suite needs Docker and skips without it |
| `make migrate-up` / `migrate-down` | Goose by hand (no install needed) |
| `make mock` | Regenerate mocks |

Migrations are embedded in the binaries and applied when the API starts. Set
`DB_MIGRATEONSTART=false` to run them as a separate step instead.
