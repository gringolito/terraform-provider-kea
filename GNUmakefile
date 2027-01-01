default: fmt lint install generate

build:
	go build -v ./...

install: build
	go install -v ./...

lint:
	golangci-lint run
	terraform fmt -check -recursive examples/

generate:
	go tool tfplugindocs generate --provider-name kea

fmt:
	golangci-lint fmt
	terraform fmt -recursive examples/

unit-tests:
	go test -race -timeout=120s ./...

testing/certs/server.pem: testing/certs.sh
	./testing/certs.sh

testacc-up: testing/certs/server.pem
	docker compose up --detach --wait

testacc:
	TF_ACC=1 go test -v -race -count=1 -timeout=20m ./...

testacc-down:
	docker compose down --volumes

acc-tests:
	$(MAKE) testacc-up && $(MAKE) testacc; STATUS=$$?; $(MAKE) testacc-down; exit $$STATUS

.PHONY: default build install lint generate fmt unit-tests testacc-up testacc testacc-down acc-tests
