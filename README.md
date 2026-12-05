# zonemanager

zonemanager will build the zone data that GeoDNS serves for the NTP
Pool. It's meant to take over the zone building that happens today
between the [api](https://gitea.develooper.com/ntppool/api) and the ntppool
website, and to change how servers get assigned to zones: by capacity
and demand instead of plain zone membership.

This is early work in progress. Most of the zone logic exists only as
design notes, and the code doesn't build yet (`zones/zones.go` is a
sketch with an unfinished `Build` method).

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

[NOTES.md](NOTES.md) and the comments in [zones/zones.go](zones/zones.go)
have the current design. In short:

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
  servers with capacity left over in nearby countries.

The builder will make a few variations: all servers, a "filtered" set,
and the legacy numbered zones. Vendor zones will alias to the right
country zones.

Demand data is expected to come from ClickHouse, possibly through the
data-api.

## Repository layout

| Path | What it is |
| --- | --- |
| `main.go`, `cmd/` | Kong CLI. `analyze` is the only command, and it's a stub. |
| `zones/` | Zone builder (sketch). |
| `ntpdb/` | sqlc generated database code (pgx/v5). Don't edit by hand. |
| `query.sql` | sqlc queries. |
| `schema.sql` | PostgreSQL schema, copied from the api. |
| `NOTES.md` | Design notes. |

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
