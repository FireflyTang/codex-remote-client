# Linux client black-box matrix

This matrix covers the first usable Linux client against the deterministic
`testdata/fake_host` process. The tests build and execute the real client
binary. They never import client internals, start the real Host, or join a
Tailnet. Every network test opts into the loopback-only `--direct-url` seam.

| Area | External assertion | Test |
| --- | --- | --- |
| Boundary | Explicit loopback `--direct-url` works; a non-loopback direct URL is rejected before dialing | `TestDirectLoopbackGetHost`, `TestDirectModeRejectsNonLoopback` |
| Hello | The client negotiates `codex-remote.v1.protojson`, sends and requires exact protocol 1.1.2 `ClientHello`/`ServerHello`, and answers protocol Ping | `TestDirectLoopbackGetHost` |
| Protocol rejection | Missing subprotocol, invalid ProtoJSON, and binary protocol frames fail cleanly without machine-stdout pollution | `TestMissingSubprotocolIsRejected`, `TestInvalidProtoJSONFromHostIsRejected`, `TestBinaryProtocolFrameFromHostIsRejected` |
| Hello validation | An incomplete `ServerHello` is a protocol error rather than a partially usable connection | `TestIncompleteServerHelloIsProtocolError` |
| Preflight | Missing/invalid arguments, unknown commands, conflicting routes, and subcommand help complete before client identity persistence or Host connection | `TestCLIValidationAndHelpDoNotConnect` |
| Human usability | Default output presents readable Host, directory, session, Codex, and history summaries | `TestHumanReadableDiscoveryFlow` |
| Interactive shell | A user can inspect status/directories/sessions/Codexes, select a Codex, read history, and start a turn in one process | `TestHumanInteractiveShellMainFlow` |
| Typed commands | All 22 protocol RPC command constructors reach the fake Host and produce the expected response type (21 one-shot plus streaming Watch), including rename, forget, unmanage, and all six workspace operations | `TestTypedCommandMatrixJSON`, `TestWatchJSONStreamsCanonicalEvents` |
| Lifecycle and workspace | CLI can rename, forget, and unmanage a Codex, and use get/list/read/write/upload/download workspace RPCs with the externally generated v1.1.2 ProtoJSON shape; text writes retain CAS while uploads are token-gated create-or-replace | `TestTypedCommandMatrixJSON` |
| Machine output | One-shot `--json` emits exactly one strict ProtoJSON `Response` document | `TestTypedCommandMatrixJSON` |
| Watch | Initial RESET is printed before the ordered replay/live event stream | `TestWatchJSONStreamsCanonicalEvents` |
| Reducer/event visibility | Codex, turn, item start/delta/update/complete, pending approval, and warning event variants are observable | `TestWatchJSONStreamsCanonicalEvents` |
| Pending interaction | Human output lists exactly the Host-allowed decisions, resolved requests offer no reply, and commands name the event's Codex explicitly | `TestHumanPendingPrompts`, `TestResolvedPendingDoesNotOfferReplyAndAllowedDecisionsAreExact` |
| Multi-Codex pending | An explicit reply is routed to the event Codex even while another Codex is selected | `TestMultiCodexPromptAndExplicitReplyRouteToEventCodex` |
| Error contract | Invalid one-shot input uses stderr plus non-zero exit; a remote shell conflict is emitted as a correlated structured error while the shell stays usable | `TestInvalidCommandExitContract`, `TestShellRequestIDReuse` |
| Typed request ID | All eight typed side-effect commands accept global `--rpc-request-id`; identical retries deduplicate, changed payloads conflict, and disconnect errors retain the ID | `TestTypedSideEffectRequestIDReplayAndConflict`, `TestTypedDisconnectErrorIncludesRequestID` |
| Request ID semantics | Same request ID/same payload is accepted as a deduplicated replay; a changed payload is rejected as conflict | `TestShellRequestIDReuse` |
| Concurrency | JSON shell accepts multiple requests without serializing stdin and correlates out-of-order responses by request ID | `TestShellConcurrentOutOfOrderResponses` |
| Response correlation | Truly unknown and duplicate response IDs cause a protocol error, while one bounded late response after a deadline is ignored and the connection remains usable | `TestUnknownResponseIDIsProtocolError`, `TestDuplicateResponseIDIsProtocolError`, `TestDeadlineLateResponseIsIgnoredAndConnectionRemainsUsable` |
| Manual Watch | A fresh process may use a paired cursor; valid RESUMED output stays connected, accepts a first replay delta at chunk 9, and marks its baseline/reducer explicitly incomplete | `TestManualWatchCursorResumesAndStreamsPartialEvent`, `TestManualWatchCursorReducerMarksPartial` |
| Watch validation | RESET head/view mismatch and impossible RESUMED replay ranges are protocol errors | `TestInvalidWatchResponsesAreProtocolErrors` |
| Recovery | After a forced WebSocket loss, explicit reconnect succeeds, automatically rewatches with the paired cursor, and retains the reducer view | `TestShellReconnectAndWatchResume` |
| Shell lifecycle | Closing JSON shell cancels an inflight RPC in under two seconds; reconnect emits exactly one final `connected` state | `TestJSONShellCloseCancelsInflightRPCPromptly`, `TestJSONShellReconnectHasOneFinalConnected` |
| Signal shutdown | Human and JSON shells exit promptly on both SIGTERM and SIGINT while an idle stdin pipe remains open, then leave no fixture connection behind | `TestIdleShellsExitPromptlyOnSignalsWithoutStdinEOF` |
| Host restart | A changed `host_run_id` causes rewatch RESET rather than reuse of an invalid event cursor | `TestShellReconnectAfterHostRestartResets` |
| Large frames | A large bounded item/event is accepted up to the advertised limit and its `Completeness` metadata remains visible | `TestLargeFrameCompleteness` |
| Cleanup | The harness owns temporary state, fixture/client PIDs and logs; traps terminate children and remove the temp directory | `scripts/blackbox.sh` |

The shell/recovery rows run through the public `shell --json` machine contract;
they are intentionally not replaced with in-process client tests.

Cross-generation stale frames are intentionally not simulated here. A real
WebSocket reconnect closes the old peer, so forcing an old-connection response
to arrive after a replacement connection would require timing sleeps and would
not be deterministic. The core race test
`TestStaleGenerationCannotDispatchIntoReplacement` uses a controlled connection
that releases stale response, event, Ping, and nonce-reused Pong frames only
after the replacement generation and matching request ID exist. It runs under
the repository race gate; this is the correct lower-level boundary for that
concurrency invariant.
