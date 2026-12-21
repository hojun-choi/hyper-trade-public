POSTGRES_IMAGE ?= postgres:18-bookworm

.PHONY: test race bench sql vet verify

test:
	go test -count=1 ./...

race:
	go test -race -count=1 ./...

bench:
	go test ./examples/history -run '^$$' -bench '^BenchmarkOrderSameMs$$' -benchmem

sql:
	docker run --rm --network none -i --user postgres --entrypoint sh \
		-v "$(CURDIR)/sql:/sql:ro" \
		$(POSTGRES_IMAGE) -ec ' \
		set -eu; \
		PGDATA=$$(mktemp -d /tmp/pgdata.XXXXXX); \
		cleanup() { pg_ctl -D "$$PGDATA" -m immediate stop >/dev/null 2>&1 || true; rm -rf "$$PGDATA"; }; \
		trap cleanup EXIT; \
		initdb -D "$$PGDATA" -A trust -U postgres >/dev/null; \
		pg_ctl -D "$$PGDATA" -o "-k /tmp -c listen_addresses=" -l "$$PGDATA/server.log" -w start; \
		for file in /sql/idempotency.sql /sql/reservation.sql /sql/selection.sql; do \
			psql -h /tmp -U postgres -d postgres -X -v ON_ERROR_STOP=1 -f "$$file"; \
		done'

vet:
	go vet ./...

verify: vet race sql
