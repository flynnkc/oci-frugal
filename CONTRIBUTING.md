# Contributing

Read [AGENTS.md](AGENTS.md) for repository conventions, architecture and safety
invariants. Use the Go toolchain in go.mod and run `make check`; these tests use
mock clients and need no OCI credentials. `make build` writes /tmp/oci-frugal.

For a behavioral change, describe the problem and acceptance criteria, add a
focused regression test, implement the smallest change, and update user-facing
docs. Keep dependency updates separate where practical. Review go.mod and go.sum
changes and run `make security` using an organization-reviewed govulncheck version.

Pull requests should state the behavior change, actual validation, compatibility
impact and any new cloud permissions. A human maintainer must review changes to
scheduling, authentication, resource discovery, lifecycle handling and writes.
Do not attach raw tenant reports, credentials or private resource inventories.
Live sandbox validation is a separately authorized operator activity; follow
[the runbook](docs/OPERATIONS.md). No live cloud calls belong in default tests.

Repository maintainers configure required CI checks and review protections in
the repository host. GitHub Actions checks formatting, race-enabled tests, vet,
and binary builds. The mocked tests cover scheduling, discovery and pagination,
lifecycle rechecks, power request construction, partial failures, cancellation,
and regional rate limiting. Validate live behavior through the operator runbook.
