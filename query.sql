-- name: ListDnsZones :many
SELECT id, name, parent_id
FROM zones
WHERE dns = true
ORDER BY name;

-- name: ListActiveServers :many
-- Servers DNS serves under the api's rule (GetZoneActiveServers in the api's
-- sql/zones.sql), with the as-of date passed in instead of now().
SELECT s.id, s.ip, s.ip_version, s.netspeed, s.account_id
FROM servers s
WHERE s.in_pool = 1
  AND s.score_raw >= sqlc.arg(score_threshold)
  AND s.netspeed > 0
  AND (s.deletion_on IS NULL OR s.deletion_on > sqlc.arg(as_of)::date + (sqlc.arg(lead_days)::int * INTERVAL '1 day'))
ORDER BY s.id;

-- name: ListServerZones :many
SELECT sz.server_id, sz.zone_id
FROM server_zones sz
JOIN zones z ON z.id = sz.zone_id
WHERE z.dns = true
ORDER BY sz.server_id, sz.zone_id;

-- name: GetSystemSettingInt :one
SELECT CAST(value::text AS INTEGER) AS value
FROM system_settings
WHERE key = $1;
