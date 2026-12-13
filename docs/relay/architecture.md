---
description: How a distribution's runtime moves flag configurations from sources to clients
---

# Architecture

This is the design the code on `main` follows; [Status and roadmap](status.md) says what is done and what is still open.

```mermaid
flowchart LR
  src[(Source)] --> sp[Sync provider]
  sp --> cf[Configuration format]
  cf --> st[(Store)]
  st --> router[Evaluation router]
  router --> ev[Evaluator]
  ev --> se[Service endpoints<br/>OFREP · flag evaluation]
  st --> fs[Service endpoint<br/>flag sync]
  mw[Middleware] -.wraps.-> se
  cf -. configuration change .-> bus{{Event bus}}
  se -. evaluation .-> bus
  bus --> sink[Event sink]
  bus --> se
```

The **runtime** is the part of a distribution that starts the sync providers, hands their flag configurations to configuration formats, publishes events on the event bus and starts the service endpoints.

1. A **sync provider** reads a source. A fetching sync provider only fetches on request; the core's poller schedules it, sends conditional requests and refetches on a trigger.
2. The core decodes the **encoding** (JSON or YAML) and hands the result to the source's **configuration format**, which validates it and writes documents to the **store**. A rejected configuration leaves the store unchanged.
3. On a change, the runtime publishes a **configuration change event** on the **event bus**.
4. A client request reaches a **service endpoint**, through its middleware. For evaluation, the **evaluation router** picks, for the selector and flag key, the configuration format holding the flag and its evaluator; the **evaluator** returns untyped results, and type checks stay in the core.
5. The flag sync endpoint and the OFREP event stream watch the store; **event sinks** subscribe to the event bus.

The evaluator emits no telemetry: in-process providers get their observability from OpenFeature hooks, and flagd-full's service endpoints record the evaluation spans.

The rules behind each step are in the use cases, for example [UC-018 Develop Configuration Format Extension](../use_cases/UC-018-develop-configuration-format-extension.md) and [UC-004 Develop Service Endpoint Extension](../use_cases/UC-004-develop-service-endpoint-extension.md).

## Shutdown

On SIGTERM or SIGINT the runtime stops in this order, with fixed bounds that are constants in the code and not configurable:

1. Readiness fails, and every service endpoint, sync provider and the management port gets the end of its context. An endpoint has 5 s to return: the flag evaluation endpoint sends `provider_shutdown` to its event streams and ends them, then drains its requests, all within those 5 s, even when a client has stopped reading.
2. The runtime waits for them at most 6 s: the 5 s budget plus 1 s for a member that used its whole budget to report its own error. A member that has not returned by then is logged by name (`shutdown: not stopped within 6s: service endpoint "…"`) and left behind, and flagd exits with an error.
3. The event bus closes, then the shutdown hooks run in order within 5 s: hosted endpoints, event sinks, evaluators, telemetry.

A clean shutdown is as fast as its slowest member; the worst case is about 11 s, so a termination grace period should stay above that. A sync provider whose initialization fails stops the start, and the same steps still run, so ports are released and telemetry is flushed. The management port has its own 5 s budget, `managementShutdownBudget`, inside the 6 s. The rules are NFR-018, UC-004 BR-010 and UC-003 BR-008 and BR-009.

flagd's own deployment patterns (RPC and in-process evaluation, flagd-proxy) are described in [flagd's architecture](../architecture.md).
