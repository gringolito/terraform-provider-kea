---
page_title: "kea Provider"
description: |-
  Manages the configuration of ISC Kea https://www.isc.org/kea/ servers.
---

# kea Provider

Manages the configuration of [ISC Kea](https://www.isc.org/kea/) servers.

The provider talks to a control socket of a running Kea server, and every change it makes is saved
to the server's configuration file with `config-write`. It is tested against Kea 3.0 and 3.2.

## Example Usage

```terraform
variable "kea_password" {
  type      = string
  sensitive = true
}

variable "kea_client_key" {
  type      = string
  sensitive = true
}

provider "kea" {
  dhcp4 {
    address     = "https://kea.example.com:8000"
    ca_cert     = file("${path.module}/ca.pem")
    client_cert = file("${path.module}/client.pem")
    client_key  = var.kea_client_key
    username    = "terraform"
    password    = var.kea_password
  }
}
```

## Connection types

The scheme of `address` selects the control socket, which the server has to open with the matching
`socket-type`. Certificates and keys are given as the content of PEM files, which `file()` reads.
Every setting can also come from its environment variable.

### HTTPS

The provider checks the server certificate against `ca_cert`, or against the system's authorities
without it. The certificate has to name the host in `address`.

Kea asks HTTPS clients for a certificate unless the socket has `"cert-required": false`, so set
`client_cert` and `client_key`. The certificate has to be signed by the socket's `trust-anchor`.
Basic authentication, with `username` and `password`, works with or without a client certificate.

### HTTP

```terraform
provider "kea" {
  dhcp4 {
    address  = "http://127.0.0.1:8000"
    username = "terraform"
    password = var.kea_password
  }
}
```

HTTP encrypts nothing, so use it only over a network you trust completely, such as the loopback
interface or a tunnel.

### UNIX socket

```terraform
provider "kea" {
  dhcp4 {
    address = "unix:///var/run/kea/kea4-ctrl-socket"
  }
}
```

This works when Terraform runs on the server. The path is the `socket-name` of a `unix` control
socket. There is no login: file permissions decide access, and the user that runs Terraform needs
to reach the socket's directory and to write to the socket. Client certificates and basic
authentication don't apply.

## The bootstrap file

The provider doesn't install Kea or create its first configuration file. Before the first apply,
start the DHCPv4 server from a configuration file that has:

- a `control-sockets` entry of type `https`, `http` or `unix`, which is what the provider connects
  to;
- the `libdhcp_host_cmds.so` hook library in `hooks-libraries`, needed by
  `kea_dhcp4_reservation`;
- the `libdhcp_subnet_cmds.so` hook library in `hooks-libraries`, needed by the
  `kea_dhcp4_subnet` resource;
- the `libdhcp_lease_cmds.so` hook library in `hooks-libraries`, needed only by the
  `kea_dhcp4_leases` data source.

```json
{
  "Dhcp4": {
    "control-sockets": [
      {
        "socket-type": "https",
        "socket-address": "192.0.2.1",
        "socket-port": 8000,
        "trust-anchor": "/etc/kea/tls/ca.pem",
        "cert-file": "/etc/kea/tls/server.pem",
        "key-file": "/etc/kea/tls/server.key",
        "cert-required": true,
        "authentication": {
          "type": "basic",
          "directory": "/etc/kea",
          "clients": [{ "user-file": "api-user", "password-file": "api-password" }]
        }
      }
    ],
    "hooks-libraries": [
      { "library": "libdhcp_host_cmds.so" },
      { "library": "libdhcp_subnet_cmds.so" },
      { "library": "libdhcp_lease_cmds.so" }
    ]
  }
}
```

Before starting Kea, create the certificates, the server's key, and the files
`/etc/kea/api-user` and `/etc/kea/api-password` with the user name and password of the provider.
The user that runs Kea has to be able to read them all, and nobody else should read the key or the
password. Kea 3.2 refuses to start with a user name or password written in the configuration file.

The provider can't manage listening interfaces yet. Add `interfaces-config` to this file, because
Kea serves no clients without an interface.

~> **Create this file only when it is missing.** From the first change on, Kea owns it:
`config-write` replaces it with the running configuration, which holds what Terraform manages. A
bootstrap tool that writes the file again reverts those changes on the next restart. Distribution
packages install a sample file at the same path, so remove the sample when installing Kea, or a
check for a missing file never creates yours.

`config-write` also drops comments and replaces `<?include?>` directives with the included content.
The user that runs Kea needs permission to write the file.

## Security

Kea has no scoped access. The `rbac` hook library, which limits what a client may do, is reserved
for ISC support customers, so without it **any client that can log in has full control of the
server**: it can change or delete any setting and read the whole configuration.

- Use HTTPS. Plain HTTP exposes the password and the configuration to anyone on the path.
- Require client certificates (`"cert-required": true`), signed by an authority that issues
  certificates only to the clients of Kea. A password alone can be guessed or reused.
- Allow the control socket to be reached only from the hosts that run Terraform, with a firewall
  rule, and don't listen on `0.0.0.0` when one address is enough.
- Keep passwords and private keys out of configuration files in version control. Pass them in
  sensitive variables or environment variables.
- A saved plan file holds the values of variables, sensitive ones included. When you store plans, as
  a CI pipeline often does, pass secrets in the `KEA_DHCP4_*` environment variables.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `dhcp4` (Block, Optional) Connection to the DHCPv4 server. Required by the `kea_dhcp4_*` resources and data sources, unless the `KEA_DHCP4_*` environment variables are set. (see [below for nested schema](#nestedblock--dhcp4))

<a id="nestedblock--dhcp4"></a>
### Nested Schema for `dhcp4`

Optional:

- `address` (String) Address of the control socket: `http://host:port`, `https://host:port`, or `unix:///path/to/socket` for a UNIX socket on the machine that runs Terraform. Defaults to the `KEA_DHCP4_ADDRESS` environment variable.
- `ca_cert` (String) Certificates in PEM format of the authorities that may sign the server certificate, for an `https://` address. Without it, the system's authorities are trusted. Defaults to the `KEA_DHCP4_CA_CERT` environment variable.
- `client_cert` (String) Client certificate in PEM format, followed by any intermediate certificates, for an `https://` address. Set it together with `client_key`. Defaults to the `KEA_DHCP4_CLIENT_CERT` environment variable.
- `client_key` (String, Sensitive) Private key of the client certificate, in PEM format and not encrypted. Defaults to the `KEA_DHCP4_CLIENT_KEY` environment variable.
- `password` (String, Sensitive) Password for basic authentication. Defaults to the `KEA_DHCP4_PASSWORD` environment variable.
- `username` (String) User name for basic authentication over HTTP or HTTPS. Set it together with `password`. Defaults to the `KEA_DHCP4_USERNAME` environment variable.
