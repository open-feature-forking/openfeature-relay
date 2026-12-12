// Package flagdwasm is an experimental evaluator for flagd's configuration format that evaluates each flag with
// flagd-evaluator, the flagd evaluation core compiled to WebAssembly and run on wazero (FR-064). It replaces
// evaluator/flagd in a distribution's manifest; the two cannot be listed together, because both evaluate the
// format "flagd".
//
// Everything before the rule engine stays in the relay: flagd's configuration format, the store, selectors, source
// priority, flag sets, the bulk rules, FLAG_NOT_FOUND, disabled flags and the flag-set metadata of a result. The
// evaluator reads the flag the store returns for the request and hands only that flag to flagd-evaluator, which
// picks the variant, the reason and the flag's metadata. The value is the record's value of that variant.
//
// Each flag is prepared once per definition: the evaluator keeps the prepared flag under the fingerprint that
// flagd's configuration format stores per flag, prepares on a miss, and forgets the prepared flags whose
// fingerprint no longer appears in the store.
package flagdwasm
