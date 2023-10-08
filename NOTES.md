
## Legacy names

- pool.ntp.org => DNAME pool.classic.ntp.dev
- pool.classic.ntp.dev => CNAME time.ntp.dev

- pool.classic.ntp.dev => start with pool zone from the classic system

- 0,1,2,3.pool.ntp.org => (via DNAME) CNAME 0.pool.classic.ntp.dev
- 0.ubuntu.pool.ntp.org => (via DNAME) 0.ubuntu.pool.classic.ntp.dev
- 0.ubuntu.pool.classic - enabled by option on old zones

- numbered zones continue to be split, non-numbered can be changed to
  alias to new system.

## New names

No numbered options, use `pool` statements.

- beta.time.ntp.dev => CNAME time.pool.ntp.dev
- time.ntp.dev => CNAME time.pool.ntp.dev

- pool.ntp.dev => HTTPS record for website, no A/AAAA

- time.pool.ntp.dev => SNTP
- ubuntu.pool.ntp.dev => { configurable for NTP/SNTP, no numbers }

## Filling zones

- zone requirements
  - each zone should have 90% demand fulfilled
  - each zone should have at least X servers
    - X is at least 20, scale based on demand

- calculate global capacity fraction for each server
  - split country capacity for each server relatively to demand in that zone

- calculate "native" capacity per country zone
  - list servers and their capacity for that country
  - count excess capacity
  - no server should be more than 15% of country capacity
    - only allow that much to be native capacity, the rest is excess for the server

- starting with the most under served zone
  - calculate needed capacity
  - count needed servers

- for each server with extra capacity
  - fill nearby countries proportionally
  - minimum fill per server to not make the zones too large
  - minimum based on how many servers are needed?
