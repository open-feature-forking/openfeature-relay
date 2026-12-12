# The flagd-testbed 4.x launchpad the contract of test/testbed runs against (`make testbed-contract-v4`, #299, #330). The Makefile
# reads the image from this line; Dependabot's docker ecosystem bumps the tag and the digest together (.github/dependabot.yml).
# The digest is the one of the multi-platform index. A bump of the beta is a pull request that must keep the contract green or
# change the goldens (TESTBED_UPDATE_GOLDEN=1 with KIND=launchpad-v4 writes testdata/v4 where the bytes differ from the shared ones).
FROM ghcr.io/open-feature/flagd-testbed:v4.0.0-beta.3@sha256:2d7b1b8e1e3870ecfa50e58103fd35e5e55025625ccff00916d0a88e38a57b86
