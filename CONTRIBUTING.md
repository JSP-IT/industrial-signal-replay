# Contributing

Bug reports, documentation and code are welcome.

- Search the existing issues first. For a bug tell what you did, what you expected and what happened, with the version and
  the smallest **invented** fixture that shows it. Never attach recordings from a real site, addresses or credentials.
- Security problems go through [private reporting](SECURITY.md).
- Talk about large changes in an issue before writing them.

## Things that do not change

1. No controller protocols and no writing to PLCs.
2. Nothing leaves the computer without the user's explicit choice.
3. The same input gives the same decisions. A change to them needs a new version of the scenario format.
4. Only synthetic data in the repository.

## Development

You need Go 1.26 or newer.

```sh
gofmt -l .                                             # prints nothing
go vet ./... && go test -race ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
go run ./scripts/licenses
go run ./scripts/examples                              # after changing the example data
```

New dependencies need a permissive licence and a good reason. Describe user-visible changes in
[CHANGELOG.md](CHANGELOG.md).
