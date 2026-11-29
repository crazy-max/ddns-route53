# Integration tests

Run from the repository root with Docker Compose.

```console
docker compose -f test/compose.yaml run --build --rm tests
```

The Go suite exercises the packaged CLI and application against Kumo's Route 53 API
and a local WAN IP provider. The containers use an internal network and test
credentials.
In-process application coverage is written to
`bin/coverage/integration/coverage.txt`.
Set `TEST_RUN` to select tests by name.

Clean up afterward.

```console
docker compose -f test/compose.yaml down --volumes --remove-orphans
```
