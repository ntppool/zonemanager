generate: sqlc
	go generate ./...

sqlc:
	go tool sqlc compile
	go tool sqlc generate

# Copy the PostgreSQL schema from the api repository
schema:
	cp ../api/schema.sql schema.sql

TAG ?= ""

tag:
	GIT_COMMITTER_DATE="$(git show --format=%aD | head -1)" git tag -a $(TAG)

sign:
	drone sign --save ntppool/zonemanager
