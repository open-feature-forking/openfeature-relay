// Package upgrade is the differential test of UC-009: the pinned flagd release and the flagd-full that the Builder made run side
// by side, with the same start command, configuration file, environment, sources and requests, and every difference
// they show is either listed in accepted.yaml or fails the run.
//
// The baseline is a released flagd, the image pinned by tag and digest in baseline/flagd/Dockerfile (and
// baseline/flagd-proxy/Dockerfile) and bumped by dependabot; the candidate is built from this working tree with
// flagd/build.Dockerfile. Both images get the same environment, so what differs is the code, not the setup.
package upgrade
