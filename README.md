# Country Search API

A Go REST service that looks up a country by name and returns its capital, currency and population. Answers come from a hand-written, thread-safe in-memory cache. On a cache miss the service calls the [REST Countries API](https://restcountries.com/), stores the result and returns it.

```console
$ curl "http://localhost:8000/api/countries/search?name=India"
{"name":"India","capital":"New Delhi","currency":"₹","population":1380004385}
```

The service uses only the Go standard library: `go.mod` has no `require` lines.

## Contents

- [Quick start](#quick-start)
- [Configuration](#configuration)
- [API](#api)
- [How it works](#how-it-works)
- [Project structure](#project-structure)
- [Testing](#testing)
- [Design decisions](#design-decisions)
- [A note on the REST Countries API version](#a-note-on-the-rest-countries-api-version)

## Quick start

You need Go 1.23 or newer and a free REST Countries API key. To get the key, sign up at <https://restcountries.com> and copy it from the dashboard. [Why a key is needed](#a-note-on-the-rest-countries-api-version).

```sh
cp .env.example .env              # then set RESTCOUNTRIES_API_KEY in .env
go run ./cmd/server               # or: make run
```

At startup the server reads `.env` from the current directory, if the file exists. Variables already set in the environment take precedence, so `PORT=9000 go run ./cmd/server` overrides the file.

The server listens on port 8000:

```sh
curl "http://localhost:8000/api/countries/search?name=India"
curl "http://localhost:8000/api/countries/search?name=united%20states"
```

Press Ctrl-C (or send SIGTERM) to stop it. The server stops accepting connections and lets in-flight requests finish before it exits.

Other `make` targets: `build`, `test`, `race`, `cover`, `vet`, `fmt`, `check`, `clean`. Run `make help` for the list.

**Docker:**

```sh
docker build -t country-search .
docker run --rm -p 8000:8000 -e RESTCOUNTRIES_API_KEY=your-key country-search
```

## Configuration

All settings come from environment variables, which can also be set in a `.env` file (see `.env.example`). The real environment wins over the file. At startup the server checks every value and reports all problems at once.

| Variable | Default | Description |
|---|---|---|
| `RESTCOUNTRIES_API_KEY` | *(required)* | Bearer token for the REST Countries API. |
| `PORT` | `8000` | HTTP listen port. |
| `RESTCOUNTRIES_BASE_URL` | `https://api.restcountries.com/countries/v5` | Upstream API root. |
| `UPSTREAM_TIMEOUT` | `5s` | Maximum time for one upstream call. |
| `CACHE_TTL` | `1h` | How long a country stays cached. `0` keeps entries forever. Upstream recomputes population every 4 hours. |
| `SHUTDOWN_TIMEOUT` | `10s` | How long in-flight requests get to finish after a shutdown signal. |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn` or `error`. `debug` also logs cache hits and misses. |

Durations use Go syntax, for example `500ms`, `5s` or `1h30m`.

## API

The full spec is in [`docs/openapi.yaml`](docs/openapi.yaml).

### `GET /api/countries/search?name={name}`

| Parameter | In | Required | Rules |
|---|---|---|---|
| `name` | query | yes | 1–100 characters after trimming; no control characters. Case and extra whitespace are ignored. |

**200 OK**

```json
{
  "name": "India",
  "capital": "New Delhi",
  "currency": "₹",
  "population": 1380004385
}
```

| Field | Meaning |
|---|---|
| `name` | Common name of the country. |
| `capital` | Primary capital. Countries with several capitals (South Africa, Bolivia) return the one flagged primary. Empty if the country has none. |
| `currency` | Symbol of the first currency, as in the assignment's example (`₹`). Falls back to the ISO code if there is no symbol; empty if there is no currency. |
| `population` | Integer population. |

**Choosing among several matches.** Upstream matches substrings of common, official, alternate and native names, and returns matches in alphabetical order. A search for `india` returns *British Indian Ocean Territory* before *India*. The service ranks the matches and returns the best one:

1. exact common name (`India`)
2. exact official name (`Republic of India`)
3. exact alternate name (`USA`, `Bharat`)
4. common name starting with the query (`domin` → *Dominica*)
5. otherwise, the first match alphabetically

**Errors.** Every error has a JSON body of the form `{"error": "message"}`.

| Status | When |
|---|---|
| `400 Bad Request` | `name` is missing, blank, too long or has control characters. |
| `404 Not Found` | No country matches. |
| `405 Method Not Allowed` | A method other than `GET`/`HEAD` (plain-text body from `net/http`, with an `Allow` header). |
| `502 Bad Gateway` | Upstream unreachable, key rejected, or invalid response. Details are logged, not returned. |
| `503 Service Unavailable` | Upstream rate limit hit (`Retry-After: 10`). |
| `504 Gateway Timeout` | Upstream did not answer within `UPSTREAM_TIMEOUT`. |

## How it works

```
                 ┌──────────────────────── country.Service ─────────────────────────┐
GET /api/...  →  │ validate + normalise name → cache.Get(key)                       │
httpapi handler  │       hit  ─────────────────────────────────────────→ return     │
                 │       miss → inflight.do(key)   (one fetch per key at a time)    │
                 │                 └→ cache.Get again → restcountries.Client        │
                 │                        → pick best match → map → cache.Set       │
                 └───────────────────────────────────────────────────────────────────┘
```

1. **Handler** (`internal/httpapi`) reads `name`, calls the service, and turns the result or error into JSON and a status code. Middleware logs every request and turns panics into 500s.
2. **Service** (`internal/country`) trims the name, collapses repeated spaces and validates it. It then builds the cache key, which is the lower-cased name, so `India`, ` india ` and `INDIA` share one entry.
3. On a **hit** it returns the cached value.
4. On a **miss** it joins the *in-flight group*. The first request for a key starts the upstream fetch, and concurrent requests for the same key wait for that result instead of making their own calls. The fetch checks the cache again before calling upstream, which closes the gap between a request's cache miss and another request's fetch finishing.
5. The **client** (`internal/restcountries`) calls `GET /name?q=…&response_fields=…` with the bearer key, a context deadline, and a response-size cap. It validates the body and returns typed errors.
6. The service picks the best match, maps it to the response shape, **caches only successful results**, and returns it.

## Project structure

```
cmd/server/            main: wiring, HTTP server, graceful shutdown
internal/cache/        Cache interface + thread-safe in-memory implementation (TTL, janitor)
internal/restcountries/ HTTP client for REST Countries v5: request, errors, parsing, validation
internal/country/      Service: validation, cache-aside flow, request coalescing, matching, mapping
internal/httpapi/      Routing, handler, error → status mapping, logging/recovery middleware
internal/config/       Environment-variable configuration with validation, .env loader
docs/openapi.yaml      API specification
```

Dependencies point inwards: `httpapi` → `country` → (`cache`, `restcountries`). Each layer depends on a small interface rather than on the concrete type below it (`httpapi.Searcher`, `country.Fetcher`, `cache.Cache`), so each layer can be tested with a fake.

## Testing

```sh
make test     # go test ./...
make race     # go test -race -count=1 ./...
make cover    # coverage summary + HTML report
```

Coverage (`go test -race -cover ./...`):

| Package | Coverage |
|---|---|
| `internal/cache` | 100% |
| `internal/config` | 97% |
| `internal/country` | 98% |
| `internal/httpapi` | 98% |
| `internal/restcountries` | 97% |
| `cmd/server` | 74% (`main()` itself is untested; `run()` is tested) |

What the tests cover:

- **Cache.** Get/Set/Delete, overwrites, TTL expiry at the exact boundary (with a fake clock), and lazy and bulk eviction. There is a janitor test and two race tests. One test runs 64 goroutines mixing reads, writes and eviction. The other races lazy removal of an expired entry against a fresh `Set` of the same key, and checks the fresh value is never lost.
- **HTTP client.** These tests run against `httptest` servers. They check the request (path, query encoding, auth header) and response parsing. They also cover an empty result (not found), records without names, malformed or oversized bodies, demo-key responses, and 401/403/429/5xx. Timeouts are tested from both the context deadline and `http.Client.Timeout`, and are told apart from cancellation and connection errors.
- **Service.** Cache hit and miss, key normalisation, a bad entry in the cache, and input validation. Also: error classification, failures not being cached, and the fetch timeout. The match ranking and field mapping use table tests. For concurrency, 50 simultaneous identical requests must make one upstream call, and many concurrent distinct requests must make one call per country. A caller that cancels must not abort a fetch other callers share, and a panicking fetcher must not crash the process.
- **Handlers.** Exact JSON output, mapping of every error to its status (internal details never leak), 405/404/HEAD, `Retry-After`, panic recovery, and request logging. There is also an end-to-end race test: 200 concurrent HTTP requests go through a real server, router, service and cache, and each country must be fetched exactly once.
- **Graceful shutdown.** `run()` starts on a free port against a fake upstream and serves a request. The test then cancels the context while a slow request is in flight. That request must still get its 200, and `run` must return cleanly.

## Design decisions

- **Cache.** A `map` guarded by a `sync.RWMutex`, so reads run in parallel and writes are exclusive. It implements the assignment's interface exactly (`Get(key string) (interface{}, bool)` / `Set(key string, value interface{})`, written with `any`, which is the same type). A TTL is optional. Expired entries are never returned. They are removed lazily on `Get`, with a re-check under the write lock so a concurrent fresh `Set` is not deleted, and in bulk by a janitor goroutine.
- **Request coalescing.** Without it, a burst of requests for an uncached country would each call upstream, wasting quota and risking the upstream limit of 20 requests per 10 seconds. The small generic `inflight` type works like `golang.org/x/sync/singleflight`, but is written here to stay within the standard library. The shared fetch runs on a context that keeps the request's values but not its cancellation (`context.WithoutCancel`) and has its own timeout. One client disconnecting therefore cannot fail other clients waiting on the same fetch, and the result is still cached.
- **Failures are not cached.** Not-found results and upstream errors are retried on the next request rather than kept for a TTL.
- **Timeouts at every layer.** The upstream call has a context deadline (`UPSTREAM_TIMEOUT`), with an `http.Client.Timeout` as a backstop. The server has read-header, read, write and idle timeouts. Shutdown has its own deadline.
- **Errors.** The client returns sentinel errors and a `*StatusError`. The service turns them into domain errors, wrapped with `%w` so `errors.Is` still finds the original cause for logging. The handler maps domain errors to status codes. Clients get fixed messages for 5xx responses, and the full error chain is logged.
- **Logging.** `log/slog` writes JSON: one line per request, an info line per upstream fetch with its duration, warnings for upstream failures, and errors for 5xx responses. Cache hits and misses are logged at debug level.
- **Graceful shutdown.** `signal.NotifyContext` catches SIGINT/SIGTERM, and `http.Server.Shutdown` drains connections within `SHUTDOWN_TIMEOUT`.

**Known limitations and next steps:**

- The cache has no size limit. Only successful lookups are stored, and only queries that match a real country can succeed, so the number of keys is bounded. Even so, an LRU limit would be the next step for a long-running deployment.
- The cache is per process. Several replicas would each keep their own copy; a shared cache such as Redis would fix that.
- There is no rate limiting on incoming requests, and no metrics or health endpoint. The assignment asked for a single endpoint.

## A note on the REST Countries API version

The assignment links to `restcountries.com`, whose older v3.1 endpoints (`/v3.1/name/{name}`) no longer work. Every request to them now returns `{"success":false,"errors":[{"code":"countries.version_deprecated", ...}]}`. Their replacement, v5 at `https://api.restcountries.com/countries/v5`, needs a bearer API key (free tier: 1,000 requests a month) and has a different response shape:

| v3.1 | v5 (used here) |
|---|---|
| `/name/{name}` | `/name?q={name}` |
| `?fields=a,b` | `?response_fields=a,b` |
| response: a bare JSON array | response: `{"data": {"objects": [...]}}` |
| `capital: ["New Delhi"]` | `capitals: [{"name": "New Delhi", "attributes": {"primary": true}}]` |
| `currencies: {"INR": {"symbol": "₹"}}` | `currencies: [{"code": "INR", "symbol": "₹"}]` |

The client is written against v5. The public demo key (`rc_live_demo`) returns the same sample record (Canada) for every query. The client detects this and refuses to serve it as real data: such requests fail with a 502, and the server logs a warning at startup. Use a real key to get real answers. The unit tests do not need a key or network access.
