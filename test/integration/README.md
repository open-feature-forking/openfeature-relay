# Integration tests

The continuous integration runs a set of [gherkin integration tests](https://github.com/open-feature/test-harness/blob/main/features).
If you'd like to run them locally, first pull the `test-harness` git submodule

```shell
git submodule update --init --recursive
```

then build the `flagd` binary

```shell
make build
```

then run the `flagd` binary

```shell
make flagd-integration-test-harness
```

and finally run

```shell
make flagd-integration-test
```

The run builds the flagd image and the testbed image with the container engine in `CONTAINER_ENGINE` (`docker` by default), unless `FLAGD_TESTBED_IMAGE` names a testbed image that is already there.
With podman, name it on the command line: `make flagd-integration-test CONTAINER_ENGINE=podman`.
When no podman API socket listens, the test starts `podman system service` on a socket of its own for the run and points testcontainers at it.
It also sets `TESTCONTAINERS_RYUK_DISABLED`, because rootless podman does not let the reaper mount the socket.
To use a service that is already running, set `DOCKER_HOST` to its socket; the test then starts none.

## TLS

To run the integration tests against a `flagd` instance configured to use TLS, do the following:

Generate a cert and key in the repository root

```shell
openssl req -x509 -out localhost.crt -keyout localhost.key \
  -newkey rsa:2048 -nodes -sha256 \
  -subj '/CN=localhost' -extensions EXT -config <( \
   printf "[dn]\nCN=localhost\n[req]\ndistinguished_name = dn\n[EXT]\nsubjectAltName=DNS:localhost\nkeyUsage=digitalSignature\nextendedKeyUsage=serverAuth")
```

build the `flagd` binary

```shell
make build
```

then run the `flagd` binary with tls configuration

```shell
./bin/flagd start -f file:test-harness/symlink_testing-flags.json -c ./localhost.crt -k ./localhost.key
```

finally, either run the tests with an explicit path to the certificate:

```shell
make ARGS="-tls true -cert-path ./../../localhost.crt" integration-test
```

or, run without the path, defaulting to the host's root certificate authorities set (for this to work, the certificate must be registered and trusted in the host's system certificates)

```shell
make ARGS="-tls true" integration-test
```

## Against a testbed image

By default the suites build flagd from this checkout into the upstream testbed image. `FLAGD_TESTBED_IMAGE=<name:tag>` runs `TestRPC` and `TestInProcess` against an image that already exists, with the same tags.
`make testbed-suites` runs both suites against the upstream launchpad image and the relay testbed (`distributions/flagd-testbed`) and fails when they pass different scenarios.
`make testbed-rpc-outages` does the same for `TestRPC` with the `@reconnect`, `@events` and `@grace` scenarios included (`TESTBED_RPC_OUTAGES=true`).
