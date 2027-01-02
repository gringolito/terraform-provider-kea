# Terraform Provider for Kea

A Terraform provider for the configuration of [ISC Kea](https://www.isc.org/kea/). It manages
subnets and host reservations of the DHCPv4 server; the rest of what is planned is in the
[open epics](https://github.com/gringolito/terraform-provider-kea/issues?q=is%3Aissue+label%3Atype%3Aepic).

The [provider documentation](docs/index.md) covers the connection settings and the configuration
file the server has to start from.

## Installation

| Requirement | Version    |
|-------------|------------|
| Terraform   | >= 1.0     |
| Kea         | 3.0 or 3.2 |

Add the provider to your configuration and run `terraform init`, which downloads it from the
[Terraform Registry](https://registry.terraform.io/providers/gringolito/kea/latest):

```hcl
terraform {
  required_providers {
    kea = {
      source  = "gringolito/kea"
      version = "~> 0.1"
    }
  }
}
```

## Development

You need Go, Terraform, [golangci-lint](https://golangci-lint.run), Docker and OpenSSL.

| Command           | What it does                                                  |
|-------------------|---------------------------------------------------------------|
| `make build`      | Builds the provider.                                          |
| `make lint`       | Lints the Go code and checks the format of the examples.      |
| `make unit-tests` | Runs the tests that need no server.                           |
| `make acc-tests`  | Starts Kea in containers, runs all tests and removes them.    |
| `make generate`   | Regenerates `docs/` from the schema, templates and examples.  |

Set `KEA_VERSION` to test against another Kea image, such as `KEA_VERSION=3.2.1 make acc-tests`.
While working on the tests, `make testacc-up` keeps the servers running between `make testacc` runs.

To try a local build, point Terraform at your Go binary directory with a
[development override](https://developer.hashicorp.com/terraform/cli/config/config-file#development-overrides-for-provider-developers)
and run `make install`.

## License

[Mozilla Public License 2.0](LICENSE)
