# The released flagd that the upgrade differential starts from and rolls back to (UC-009, TC-005). Dependabot's docker
# ecosystem bumps the tag and the digest together (.github/dependabot.yml); the test builds this file into the image
# flagd-upgrade-baseline. The digest is the one of the multi-platform index, so every architecture gets its own image.
# Pick the flagd and flagd-proxy releases of the same upstream release train.
FROM ghcr.io/open-feature/flagd:v0.20.0@sha256:be9182385b650dbfed23502de60c3d6f0081cfa982ec0b25b59e82b13e7bcf61
