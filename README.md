# zonemanager

zonemanager will build the zone data that GeoDNS serves for the NTP
Pool. It's meant to take over the zone building that happens today
between the api and the ntppool website, and to change how servers get
assigned to zones: by capacity and demand instead of plain zone
membership. [How the NTP Pool works](https://docs.ntppool.dev/how-the-pool-works)
explains the current system and the new one.

This is work in progress. It builds zones from production data for
testing, but they aren't published in DNS yet.

## How zones are built today

GeoDNS fetches its zone data as JSON from the ntppool website
(`NTPPool::Control::DNSZone`). The website authenticates the request
with a service API key that holds the `dns-zone-read` grant, then:

1. Calls `ZoneService.GetDnsZoneData` in the api with the zone origin
   (for example `pool.ntp.org`). The api returns the DNS root (origin
   and NS list), every zone with `dns = true`, the approved vendor zones
   for that root and the `dns_ttl` system setting (default 120).
2. Calls `ZoneService.GetZoneActiveServers` for each zone, once for
   IPv4 and once for IPv6. A server is included when it's in the zone,
   `in_pool = 1`, `netspeed > 0`, its score is at or above
   `dnsrule.ActiveScoreThreshold` (10), and it isn't within
   `dnsrule.DnsRemovalLeadDays` (14) days of its deletion date.
3. Builds the GeoDNS data in `NP::DNSZone::Root`:
   - Each country zone gets all its IPv4 servers, weighted by netspeed.
   - The numbered zones (`0.` to `3.`) split the servers between them
     when there are enough servers. Smaller zones repeat the whole
     shuffled list in each numbered zone.
   - All IPv6 servers go in the `2.` zone.
   - Vendor zones become aliases: `sntp` vendors get the bare name,
     `legacy` vendors also get `0.` to `3.`. On `pool.ntp.org` the
     vendor names in the website's `vendordns/` directory are added as
     legacy vendors too.
   - Static records (NS, null MX, `www`, verification TXT records and
     so on) are added per origin.

The JSON has `serial` (the current Unix time), `ttl`, `data` and
`max_hosts` (4).

## Plans

[NOTES.md](NOTES.md) has the earlier design notes. In short:

**Names.** The existing `pool.ntp.org` names keep working through a
DNAME to `pool.classic.ntp.dev`, which starts out with the zones from
the current system. Numbered zones keep being split. New names under
`ntp.dev` drop the numbered zones and expect clients to use `pool`
statements. `time.pool.ntp.dev` is for SNTP clients, and vendor zones
like `ubuntu.pool.ntp.dev` can be set up for NTP or SNTP.

**Filling zones.** Instead of putting every active server in its
country zone, zonemanager will size each zone by demand:

- Each zone should cover 90% of its demand and have at least 20 servers,
  scaled up with demand.
- Each server's capacity is split across zones relative to their demand.
- Limits on how much of a country's capacity can come from one place:
  15% per server, 20% per account and 40% per ASN.
- Zones that are still short get filled, most underserved first, from
  servers with capacity left over in other countries: first on the same
  continent, then in the rest of the world. Preferring nearby countries
  is planned for later.

The builder will make a few variations: all servers, a "filtered" set,
and the legacy numbered zones. Vendor zones will alias to the right
country zones.

Demand data is expected to come from ClickHouse, possibly through the
data-api.

## Repository layout

| Path | What it is |
| --- | --- |
| `main.go`, `cmd/` | Kong CLI: `analyze` and `build`, and the pipeline they share. |
| `zones/` | Allocation: which servers go in which zone, for one IP version and time slot. Pure code, no I/O. |
| `dbinput/` | Reads zones, eligible servers and the DNS TTL from the database (read-only). |
| `demand/` | Fetches each country's share of DNS queries and keeps the last-good snapshot. |
| `geodns/` | Renders the allocation as a GeoDNS zone file. |
| `report/` | The text and JSON output of `analyze`. |
| `ntpdb/` | sqlc generated database code (pgx/v5). Don't edit by hand. |
| `query.sql` | sqlc queries. |
| `schema.sql` | PostgreSQL schema, copied from the api. |
| `NOTES.md` | Design notes. |

## Running

All commands read the api's PostgreSQL database and never write to it.

```sh
zonemanager analyze --demand-snapshot demand.json
zonemanager build --demand-snapshot demand.json \
    --origin pool.ntp.dev --ns ns1.example.org. --ns ns2.example.org. \
    --out-dir /var/lib/geodns/dns
```

`analyze` prints what each country zone gets: demand, target, members
and whether it is satisfied. `native` is the weight from the country's
own servers and `imported` the weight from servers in other countries.
`lent` is what the country's servers carry in other zones and `idle`
what they have left; countries with servers but no demand get a row of
their own. `--json` writes the full report, with every
zone's members. `build` writes `<out-dir>/<origin>.json` for GeoDNS
(through a dot-file and a rename, so GeoDNS never reads a partial file),
with the serial set to the build time. Before the rename it reads the new
file with GeoDNS's own zone reader. It exits with an error and writes
nothing if an input is missing or fails a check, or if GeoDNS can't read
the file.

The zone file has the `time` label (all pool servers), `time.<continent>`,
`time.<country>` and `time.gb` as an alias of `time.uk`. Extra records
(`www`, TXT and so on) come from `--static`, a JSON file
of label, then record type, then the records as GeoDNS expects them:

```json
{"www": {"a": [["192.0.2.10", 100]]}, "": {"txt": "v=spf1 -all"}}
```

Labels and record types are lowercased, as GeoDNS does. Static records
can't add A or AAAA records at the apex, or a record type the builder
generates for that label.

**Database.** The connection comes from `DATABASE_URI`, or the YAML file
named by `DATABASE_CONFIG_FILE`, or `database.yaml` (and
`/vault/secrets/database.yaml`), or the standard `PG*` variables.

**Demand.** Each country's share of queries is fetched from `--demand-url`
(`DEMAND_URL`, default `https://www.ntppool.org/api/data/usercc`).
`--demand-snapshot` (`DEMAND_SNAPSHOT`, required) is the path of the
last-good copy: `build` and `server` update it after a good fetch,
`analyze` only reads it. If the fetch fails or the response fails its
checks, the snapshot is used however old it is, with a logged warning
and a line in the `analyze` output. The run fails only if the snapshot
can't be read either. So the first run needs a fetch that works.

**Settings.** `--time` (RFC 3339, default now) picks the time slot and
the serial; the zone allocation is repeatable for a given time. The
allocation settings are flags with defaults: `--coverage` 0.9, `--keep`
1.0, `--min-servers` 20, `--min-servers-factor` 0.3, `--server-limit`
0.15, `--account-limit` 0.20 and `--slot` 15m (at least a minute, in
whole seconds). The server and account
limits are hard. There is no ASN limit in this version.

**Server.** `server` takes the same flags as `build` and keeps running.
It rejects `--time`, since it always builds for the current time. It
builds the zone at start, then every `--interval` (default 3m) and
at each slot boundary, so the overflow rotation changes on time. It
fetches the demand data again every `--demand-interval` (default 1h),
and on the next build after a fetch fails. Static records are read once
at start. The server writes `<origin>.json` to disk when you supply
`--out-dir`.

```sh
zonemanager server --demand-snapshot demand.json \
    --origin pool.ntp.dev --ns ns1.example.org. --ns ns2.example.org. \
    --out-dir /var/lib/geodns/dns \
    --interval 3m --demand-interval 1h --metrics-port 9000 --health-port 8080 \
    --http-port 8000 \
    --deployment-mode devel --download-keys-file /etc/zonemanager/trusted.pem
```

The download listener runs on `--http-port` (default 8000). It serves the
last good build at `/downloads/v1/geodns/<origin>.json`, using the exact
`--origin` value. A failed build is logged and counted, and the previous
successful build stays available. When `--out-dir` is set, the file write
must succeed before a new build is served over HTTP. If the first file
write fails, downloads and readiness return 503 until a build succeeds.

The token check comes before everything else in this table. Without a
valid token, every path and method under `/downloads/` gets the 401.

| Request | Response |
| --- | --- |
| Any request under `/downloads/` without a valid token | 401 with `WWW-Authenticate: Bearer` and `Cache-Control: no-store` |
| GET or HEAD after a successful build | 200 with the zone JSON for GET |
| GET or HEAD with a matching `If-None-Match` | 304 |
| Request with a query string | 400 |
| Other path under `/downloads/` | 404 |
| Other method on the zone path | 405 with `Allow: GET, HEAD` |
| GET or HEAD before the first successful build | 503 |

**Download tokens.** Each download needs a token from the environment's
API in `Authorization: Bearer <token>`. The rules are the ones Fastly
applies, in `go.ntppool.org/common/auth/downloadtoken`. No setting turns
the check off. Still limit the ingress to Fastly, as a second barrier.

- `--deployment-mode` (`DEPLOYMENT_MODE`, required) is `devel`, `test` or
  `prod`. It picks the API whose tokens are accepted, for example
  `https://api.ntppool.dev` for `prod`. The server doesn't start without
  it. `API_HOST` overrides the API's URL, for local testing against
  another API. If the server stops with an error about the issuer, either
  the mode is empty or `API_HOST` is wrong: it must be an http or https
  URL without a trailing slash, `@`, `?` or `#`. The startup log shows
  the issuer in use.
- `--download-keys-file` (`DOWNLOAD_KEYS_FILE`, required) is a file
  with the trusted RSA public keys, one PEM `PUBLIC KEY` block after
  another. Tokens name their key by the SHA-256 of its DER form:
  `openssl pkey -pubin -outform DER < key.pem | sha256sum`.

The key file is read at start and again every minute, so changing keys
needs no restart. The log lists each key that is added or removed.

| The key file is | At start | While running |
| --- | --- | --- |
| missing or empty | The server doesn't start | Every download is refused, with a warning |
| not valid | The server doesn't start | It keeps the keys it had, logs an error and counts it |

To stop trusting a key, remove it from the file.

Metrics on `:9000/metrics` include `zonemanager_requests_total` and related
Echo request metrics, along with `zonemanager_builds_total`
(by `result`), `zonemanager_build_duration_seconds`,
`zonemanager_last_success_timestamp_seconds`, `zonemanager_zone_serial`,
`zonemanager_zone_file_bytes`, `zonemanager_demand_from_snapshot`,
`zonemanager_demand_fetched_timestamp_seconds`, and
`zonemanager_servers`, `zonemanager_zones` and
`zonemanager_zones_unsatisfied` (by `ip_version`). For the token check
there are `auth_requests_total` (by `decision` and `reason`),
`download_token_keys` (the number of trusted keys; with 0, every download
is refused) and `download_token_key_reload_errors_total`. Health checks are on
`:8080`: `/healthz` is always 200, and `/readyz` and `/startupz` are 200
once a good build exists. Alert on a stale
`zonemanager_last_success_timestamp_seconds`. Also alert when
`download_token_keys` is 0. A server that loses its keys while running
stays ready, and Fastly passes its 401s on to clients instead of serving
a stale copy.

## Development

The database is the api's PostgreSQL database, and the api owns the
schema. `schema.sql` is a copy of the `pg_dump` in the api repository.
To update it from a checkout of the api next to this one, and
regenerate the database code:

```sh
make schema
make generate
```

Run `make generate` on its own after changing `query.sql`.

## License

MIT, see [LICENSE](LICENSE).
