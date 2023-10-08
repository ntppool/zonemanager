generate: sqlc
	go generate ./...

sqlc:
	sqlc compile
	sqlc generate

TAG ?= ""

tag:
	GIT_COMMITTER_DATE="$(git show --format=%aD | head -1)" git tag -a $(TAG)

sign:
	drone sign --save ntppool/zonemanager
