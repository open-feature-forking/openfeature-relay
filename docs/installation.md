---
description: installing flagd
---

# Installation

!!! note "These are upstream flagd's releases"

    The binaries, images and packages below are released flagd from [open-feature/flagd](https://github.com/open-feature/flagd); flagd-full keeps their behaviour.
    OpenFeature Relay publishes no releases yet; to run this repository's code, [build it from source](relay/try-it.md).

## Docker

:octicons-terminal-24: Install from the command line:

```shell
docker pull ghcr.io/open-feature/flagd:latest
```

:octicons-code-square-24: Use as base image in Dockerfile:

```dockerfile
FROM ghcr.io/open-feature/flagd:latest
```

## Kubernetes

flagd was designed with cloud-native paradigms in mind.
You can run it as a sidecar, or as a central service in your cluster.
If you're interested in a full-featured solution for using flagd in Kubernetes, consider the [OpenFeature operator](https://github.com/open-feature/open-feature-operator).

For more information, see [OpenFeature Operator](./reference/openfeature-operator/overview.md).

You can also choose to run a Kubernetes service in front of a deployment with multiple flagd pods connecting to the same data source. However, if doing so, be aware that synchronization is not instant. The service may return different values after a change until all pods have synchronized with the data source. This synchronization delay is typically brief.

---

## Binary

:fontawesome-brands-linux::fontawesome-brands-windows::fontawesome-brands-apple: Binaries are available in x86/ARM.

[Releases](https://github.com/open-feature/flagd/releases)

!!! note

    Installing flagd with `go install github.com/open-feature/flagd/flagd@latest` is not recommended, because the module depends on potentially unpublished, local workspace modules.
    Please use one of the official, versioned binary releases above.

### systemd

A systemd wrapper is available [here](https://github.com/open-feature/flagd/blob/main/systemd/flagd.service).
The unit in this repository (`systemd/flagd.service`, installed by `make install`) runs flagd as a dynamic, unprivileged user with a read-only file system apart from a private `/tmp`: put the flag configuration under `/etc/flagd`, readable by everyone, and use a port above 1023.

## Summary

Once flagd is installed, you can start using it within your application.
Check out the [OpenFeature providers page](./providers/index.md) to learn more.
