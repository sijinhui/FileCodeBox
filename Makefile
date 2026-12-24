.PHONY: build frontend test check-themes
build: check-themes
	CGO_ENABLED=0 go build -trimpath -o bin/filecodebox ./cmd/server

frontend:
	docker build --target themes --output type=local,dest=themes .

check-themes:
	@for theme in 2023 2024 glass; do \
		test -s themes/$$theme/index.html || { echo "Run make frontend first"; exit 1; }; \
	done

test:
	go vet ./...
	go test -race ./...
