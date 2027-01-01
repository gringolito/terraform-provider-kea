# The address selects the transport, and certificates are given as content

A daemon's connection is one block: the scheme of `address` (`http`, `https` or `unix`) selects the
transport, and `ca_cert`, `client_cert` and `client_key` hold PEM content. A setting that doesn't
apply to the transport is an error, whether it comes from the configuration or the environment, and
`""` opts out of the environment. Every daemon's block follows this.

## Considered options

- **A separate attribute for a UNIX socket path.** Two attributes for where to connect need rules
  for setting both or neither.
- **Paths of certificate files.** A CI runner holds secrets in variables rather than files, and
  `file()` already reads a file.
- **Ignore settings that don't apply.** A client certificate left in place over plain HTTP would
  look like it protects the connection.
