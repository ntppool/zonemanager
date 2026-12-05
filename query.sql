-- name: GetZones :many
SELECT * FROM zones;

-- name: GetSystemSetting :one
select value from system_settings where key = $1;
