# TEST_DATABASE_URL に、データベースを作れる接続先を入れると、DBを使うテストも動く。
.PHONY: generate check lint test secrets image

# db/ を変えたら実行し、できたコードもコミットする。
generate:
	go run github.com/sqlc-dev/sqlc/cmd/sqlc@v1.32.0 generate

check: lint test

lint:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	go mod tidy -diff

test:
	go test -race ./...

# 秘密情報が混ざっていないかを、履歴を含めて調べる。
secrets:
	go run github.com/zricethezav/gitleaks/v8@v8.30.1 git --redact .

image:
	docker build -t support .
