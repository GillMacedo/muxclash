# Security

Report vulnerabilities through [GitHub's private vulnerability reporting](https://github.com/GillMacedo/muxclash/security/advisories/new), not in a public issue.

`muxclash` reads and type-checks Go source. It runs `go list` and `go env`, with module and toolchain downloads turned off, and never builds or runs the code it checks. Please report privately if a crafted module could make it do anything else, such as run code, reach the network, or hang. A wrong or missed finding is a normal bug, unless it makes broken input look clean. If it does, report it privately too. `muxclash` is a diagnostic aid and doesn't enforce anything.
