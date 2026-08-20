import { describe, expect, it } from "vitest";
import { decodeFrame, encodeFrame } from "./frame.js";

describe("canonical ProtoJSON frames", () => {
  it("encodes the client hello with canonical field names", () => {
    expect(JSON.parse(encodeFrame({ clientHello: {
      clientId: "client", clientRunId: "run", protocolVersion: { major: 1, minor: 0 },
      clientName: "web", clientVersion: "1",
    } }))).toEqual({ clientHello: {
      clientId: "client", clientRunId: "run", protocolVersion: { major: 1, minor: 0 },
      clientName: "web", clientVersion: "1",
    } });
  });

  it("rejects binary, snake_case, null, numeric uint64 and multiple payloads", () => {
    expect(() => decodeFrame(new Uint8Array())).toThrow(/text/);
    expect(() => decodeFrame('{"ping":{"sent_at_unix_ms":"1"}}')).toThrow(/lowerCamelCase/);
    expect(() => decodeFrame('{"ping":{"nonce":null}}')).toThrow(/omitted/);
    expect(() => decodeFrame('{"ping":{"nonce":1}}')).toThrow(/quoted/);
    expect(() => decodeFrame('{"ping":{},"pong":{}}')).toThrow(/exactly one/);
  });

  it("rejects response and event envelope fields outside the IDL", () => {
    expect(() => decodeFrame('{"response":{"requestId":"r","getHost":{},"mystery":true}}')).toThrow(/unknown/);
    expect(() => decodeFrame('{"event":{"codexId":"c","eventSeq":"1","occurredAtUnixMs":"1","codexUpdated":{},"mystery":true}}')).toThrow(/unknown/);
  });

  it("accepts arbitrary metadata map keys without treating them as protobuf fields", () => {
    const frame = decodeFrame(JSON.stringify({ response: {
      requestId: "r", respondedAtUnixMs: "1",
      error: { code: "ERROR_CODE_INTERNAL_ERROR", message: "boom", metadata: { "request-id": "r", "x.debug/value": "yes" } },
    } }));
    expect(frame.response.error.metadata["x.debug/value"]).toBe("yes");
  });

  it("rejects invalid nested enums and unknown nested fields", () => {
    expect(() => decodeFrame(JSON.stringify({ response: {
      requestId: "r", respondedAtUnixMs: "1", getHost: { host: { hostId: "h", status: "READY_ENOUGH" } },
    } }))).toThrow(/invalid enum/);
    expect(() => decodeFrame(JSON.stringify({ response: {
      requestId: "r", respondedAtUnixMs: "1", getHost: { host: { hostId: "h", mystery: true } },
    } }))).toThrow(/unknown field/);
  });

  it("accepts real ServerHello capabilities with non-empty scalar lists", () => {
    const frame = decodeFrame(JSON.stringify({ serverHello: {
      connectionId: "conn", hostId: "host", hostRunId: "run",
      protocolVersion: { major: 1, minor: 0 }, hostVersion: "demo",
      hostStatus: "HOST_STATUS_READY",
      runtime: { status: "RUNTIME_STATUS_READY", codexVersion: "codex-demo", restartCount: "0" },
      capabilities: {
        featureIds: ["watch", "history"], models: ["gpt-5"], modes: ["default", "plan"],
        approvalPolicies: ["on-request"], sessionSourceKinds: ["codex-jsonl"],
        maxWatchesPerConnection: 16, maxPageSize: 100,
      },
      heartbeatIntervalMs: "1000", connectionTimeoutMs: "3000", maxFrameBytes: "1048576",
    } }));
    expect(frame.serverHello.capabilities.approvalPolicies).toEqual(["on-request"]);
    expect(frame.serverHello.capabilities.featureIds).toEqual(["watch", "history"]);
  });

  it("rejects wrong string, uint32, and Event envelope types", () => {
    const hello = {
      connectionId: "conn", hostId: "host", hostRunId: "run",
      protocolVersion: { major: 1, minor: 0 }, hostVersion: "demo", hostStatus: "HOST_STATUS_READY",
      runtime: { status: "RUNTIME_STATUS_READY" },
      capabilities: { approvalPolicies: ["on-request"], maxWatchesPerConnection: 16 },
      heartbeatIntervalMs: "1000", connectionTimeoutMs: "3000", maxFrameBytes: "1048576",
    };
    expect(() => decodeFrame(JSON.stringify({ serverHello: { ...hello, hostId: 7 } }))).toThrow(/must be a string/);
    expect(() => decodeFrame(JSON.stringify({ serverHello: { ...hello, capabilities: { ...hello.capabilities, maxWatchesPerConnection: "sixteen" } } }))).toThrow(/uint32/);
    expect(() => decodeFrame(JSON.stringify({ response: {
      requestId: "r", respondedAtUnixMs: "1", getHost: { host: { hostId: "h", name: 99 } },
    } }))).toThrow(/must be a string/);
    expect(() => decodeFrame(JSON.stringify({ event: {
      codexId: 42, eventSeq: "1", occurredAtUnixMs: "1", warningRaised: { warning: { message: "bad id" } },
    } }))).toThrow(/must be a string/);
  });
});
