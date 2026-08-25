# Protocol dependency

The authoritative IDL and release artifacts live in
[`FireflyTang/codex-remote-protocol`](https://github.com/FireflyTang/codex-remote-protocol).
This repository consumes a released protocol; it is not another protocol
source.

## Current pin

| Field | Value |
| --- | --- |
| Release | `v1.1.2` |
| Source commit | `f4e147fd6aba4571f2753d8d1864a4ab936b0db9` |
| Descriptor SHA-256 | `6639fcaf3f91e2199f39916e5add55e5512b476463fd1105c06f662b77fa580a` |

Go code imports generated types directly from the external module. The client
contains no copied `.proto` files or generated Go bindings.
[`codex-remote-protocol.lock.json`](../codex-remote-protocol.lock.json) is the
only human-readable protocol lock in this repository.

The committed
[`web/src/protocol/schema.generated.js`](../web/src/protocol/schema.generated.js)
is generated from the same release descriptor so the browser can validate
ProtoJSON without shipping Go reflection data. It is a derived artifact, not a
second authority, and must not be edited by hand.

## Verification

Run:

```bash
make protocol-check
```

The check verifies that:

- `go.mod` resolves the module and release recorded in the lock;
- the downloaded module origin matches the locked source commit;
- the release `VERSION` and manifest match the lock;
- the release descriptor matches the locked SHA-256; and
- the committed Web schema exactly matches a fresh derivation from that
  descriptor and the external generated Go descriptors.

`make check` includes this verification before the Go tests.

## Upgrade

1. Publish or choose a release in the authoritative protocol repository.
2. Explicitly update the protocol version in `go.mod` and every corresponding
   value in `codex-remote-protocol.lock.json`.
3. Run `make protocol-generate`, then review the changed Web schema.
4. Run the complete verification gates:

   ```bash
   make protocol-check
   make check
   make web-check
   ./scripts/blackbox.sh
   ./scripts/web-blackbox.sh
   ```

Do not use a local `replace`, copied IDL, or Git submodule as an upgrade path.
Protocol changes belong in the authoritative repository and must arrive here
through a released external module.
