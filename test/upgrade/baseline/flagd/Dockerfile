# The released flagd that the upgrade differential starts from and rolls back to (UC-009, TC-005). Dependabot's docker
# ecosystem bumps the tag and the digest together (.github/dependabot.yml); the test builds this file into the image
# flagd-upgrade-baseline. The digest is the one of the multi-platform index, so every architecture gets its own image.
# Pick the flagd and flagd-proxy releases of the same upstream release train.
FROM ghcr.io/open-feature/flagd:v0.19.0@sha256:ff8a3331927805db001af431d27580a404e3dbcdcc1b94426984c46f7564d808
