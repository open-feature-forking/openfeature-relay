// Package control is the control API of a provider testbed: the four calls /start, /stop, /restart and /change that the
// provider test suites drive, as the flagd testbed's launchpad serves them, on a listener of its own.
//
// The package knows no flagd type. A Target supplies the behaviour: it starts and stops what is under test, and takes in
// a new combined flag document. The server supplies everything else, the same for every target: the calls, their
// texts and status codes, the delay of /restart and the cancellation of a pending restart by a later call, the
// timeouts, the in-memory state of the combined flag document with its toggled flag, and the rendering of that state
// to a file for providers that read it directly.
//
// A testbed for another provider SDK, or for another vendor, implements Target and reuses the server and its tests.
// The package imports the standard library only: it sits above the runtime and outlives it, so it cannot import it.
//
// Compatible with the pinned launchpad (the test-harness submodule) for every case that works there. Four quirks are
// fixed:
//   - a failed /start leaves the last good configuration remembered;
//   - an unknown configuration is answered at once, naming it, instead of after the readiness timeout;
//   - an unknown configuration no longer takes the target down: the launchpad kills flagd before it looks at the
//     name, so the target and a pending restart stay as they were;
//   - /change toggles the flag and the metadata change file in memory and rewrites no file of the raw flags.
//
// As the launchpad does, the selector files of the raw flags are not combined: each is written as it is next to the
// combined flag document, and /change also toggles the metadata change file. A target that is a SelectorLoader serves
// them to its sources from memory; one that is not reads them itself.
//
// One behaviour is taken from later upstream: /start restores the baseline flags and selector files, so a /change
// does not survive it; a full start restoring them is stricter than the pinned launchpad. When the target already
// runs the configuration and is open, the baseline is loaded into it in place and the target is not stopped or started;
// after a /stop, a /restart or a failed start, and for another configuration, the start is a full one. /restart keeps
// the changed flags.
//
// A pending /restart is cancelled by every later /stop, /restart and /start, as the launchpad's is, a /start that
// does not get ready included. The one exception is a /start of an unknown configuration, which changes nothing and
// so leaves the pending restart in place.
package control
