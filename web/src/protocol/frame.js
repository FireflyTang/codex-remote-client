const FRAME_PAYLOADS = ["clientHello", "serverHello", "request", "response", "event", "ping", "pong", "close"];
const RESPONSE_RESULTS = [
  "getHost", "listDirectories", "listSessionCandidates", "listCodexes", "createCodex",
  "importSession", "watchCodex", "unwatchCodex", "listHistory", "startTurn",
  "interruptTurn", "respondApproval", "respondUserInput", "error",
];
const EVENT_PAYLOADS = [
  "codexUpdated", "turnUpdated", "itemStarted", "itemDelta", "itemUpdated",
  "itemCompleted", "pendingRequestUpdated", "warningRaised",
];
const REQUEST_PAYLOADS = RESPONSE_RESULTS.filter((name) => name !== "error");

const U64_FIELDS = new Set([
  "heartbeatIntervalMs", "connectionTimeoutMs", "maxFrameBytes", "nonce", "retryAfterMs",
  "originalSizeBytes", "eventSeq", "headEventSeq", "replayFromEventSeq", "afterEventSeq", "chunkSeq", "restartCount",
]);
const I64_FIELDS = new Set([
  "sentAtUnixMs", "pingSentAtUnixMs", "pongSentAtUnixMs", "respondedAtUnixMs", "deadlineUnixMs",
  "startedAtUnixMs", "createdAtUnixMs", "updatedAtUnixMs", "importedAtUnixMs", "lastActivityAtUnixMs",
  "completedAtUnixMs", "resolvedAtUnixMs", "generatedAtUnixMs", "occurredAtUnixMs",
]);
function isObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function assertCanonicalScalar(key, value, path) {
  if (value === null) throw new Error(`${path} must be omitted instead of null`);
  if (U64_FIELDS.has(key)) {
    if (typeof value !== "string" || !/^(0|[1-9][0-9]*)$/.test(value)) {
      throw new Error(`${path} uint64 must be a quoted canonical decimal string`);
    }
  }
  if (I64_FIELDS.has(key)) {
    if (typeof value !== "string" || !/^(0|-?[1-9][0-9]*)$/.test(value)) {
      throw new Error(`${path} int64 must be a quoted canonical decimal string`);
    }
  }
}

function validateCanonicalTree(value, path = "Frame", mapValue = false) {
  if (Array.isArray(value)) {
    value.forEach((child, index) => {
      if (child === null) throw new Error(`${path}[${index}] must not be null`);
      validateCanonicalTree(child, `${path}[${index}]`, mapValue);
    });
    return;
  }
  if (!isObject(value)) return;
  for (const [key, child] of Object.entries(value)) {
    if (!mapValue && !/^[a-z][A-Za-z0-9]*$/.test(key)) throw new Error(`${path}.${key} is not a canonical lowerCamelCase field`);
    if (!mapValue) assertCanonicalScalar(key, child, `${path}.${key}`);
    if (key === "metadata") {
      if (!isObject(child) || Object.values(child).some((entry) => typeof entry !== "string")) throw new Error(`${path}.metadata must be a string map`);
    } else validateCanonicalTree(child, `${path}.${key}`, mapValue);
  }
}

const scalar = Object.freeze({ kind: "string" });
const bool = Object.freeze({ kind: "bool" });
const u32 = Object.freeze({ kind: "u32" });
const i32 = Object.freeze({ kind: "i32" });
const u64 = Object.freeze({ kind: "u64" });
const i64 = Object.freeze({ kind: "i64" });
const list = (item) => ({ list: item });
const enumeration = (...values) => ({ enum: new Set(values) });
const message = (fields, oneofs = []) => ({ fields, oneofs });
const stringMap = { map: "string" };

const ErrorCode = enumeration("ERROR_CODE_UNSPECIFIED", "ERROR_CODE_INVALID_REQUEST", "ERROR_CODE_DEADLINE_EXCEEDED", "ERROR_CODE_NOT_FOUND", "ERROR_CODE_CONFLICT", "ERROR_CODE_INTERNAL_ERROR", "ERROR_CODE_HOST_NOT_READY", "ERROR_CODE_RUNTIME_UNAVAILABLE", "ERROR_CODE_CAPABILITY_NOT_SUPPORTED", "ERROR_CODE_DIRECTORY_NOT_FOUND", "ERROR_CODE_DIRECTORY_NOT_ACCESSIBLE", "ERROR_CODE_DIRECTORY_CREATE_FAILED", "ERROR_CODE_SESSION_NOT_FOUND", "ERROR_CODE_SESSION_NOT_RESUMABLE", "ERROR_CODE_SESSION_IMPORT_FAILED", "ERROR_CODE_LIVE_SESSION_CONCURRENCY_UNSUPPORTED", "ERROR_CODE_CODEX_NOT_FOUND", "ERROR_CODE_TURN_ALREADY_RUNNING", "ERROR_CODE_TURN_NOT_RUNNING", "ERROR_CODE_APPROVAL_NOT_FOUND", "ERROR_CODE_APPROVAL_ALREADY_RESOLVED", "ERROR_CODE_USER_INPUT_REQUEST_NOT_FOUND", "ERROR_CODE_USER_INPUT_ALREADY_RESOLVED");
const HostStatus = enumeration("HOST_STATUS_UNSPECIFIED", "HOST_STATUS_STARTING", "HOST_STATUS_READY", "HOST_STATUS_DEGRADED", "HOST_STATUS_STOPPING");
const RuntimeStatus = enumeration("RUNTIME_STATUS_UNSPECIFIED", "RUNTIME_STATUS_STARTING", "RUNTIME_STATUS_READY", "RUNTIME_STATUS_RESTARTING", "RUNTIME_STATUS_UNAVAILABLE", "RUNTIME_STATUS_STOPPED");
const CodexStatus = enumeration("CODEX_STATUS_UNSPECIFIED", "CODEX_STATUS_IDLE", "CODEX_STATUS_RUNNING", "CODEX_STATUS_WAITING_FOR_APPROVAL", "CODEX_STATUS_WAITING_FOR_USER_INPUT", "CODEX_STATUS_INTERRUPTING", "CODEX_STATUS_UNAVAILABLE", "CODEX_STATUS_ERROR");
const CodexOrigin = enumeration("CODEX_ORIGIN_UNSPECIFIED", "CODEX_ORIGIN_REMOTE_CREATED", "CODEX_ORIGIN_LOCAL_EXISTING");
const SessionAvailability = enumeration("SESSION_AVAILABILITY_UNSPECIFIED", "SESSION_AVAILABILITY_RESUMABLE", "SESSION_AVAILABILITY_ALREADY_MANAGED", "SESSION_AVAILABILITY_POSSIBLY_LIVE_ELSEWHERE", "SESSION_AVAILABILITY_NOT_RESUMABLE");
const TurnStatus = enumeration("TURN_STATUS_UNSPECIFIED", "TURN_STATUS_RUNNING", "TURN_STATUS_COMPLETED", "TURN_STATUS_FAILED", "TURN_STATUS_INTERRUPTED");
const ItemStatus = enumeration("ITEM_STATUS_UNSPECIFIED", "ITEM_STATUS_RUNNING", "ITEM_STATUS_COMPLETED", "ITEM_STATUS_FAILED", "ITEM_STATUS_CANCELLED");
const ApprovalStatus = enumeration("APPROVAL_STATUS_UNSPECIFIED", "APPROVAL_STATUS_PENDING", "APPROVAL_STATUS_ALLOWED", "APPROVAL_STATUS_DENIED", "APPROVAL_STATUS_CANCELLED");
const ApprovalDecision = enumeration("APPROVAL_DECISION_UNSPECIFIED", "APPROVAL_DECISION_ALLOW", "APPROVAL_DECISION_ALLOW_FOR_SESSION", "APPROVAL_DECISION_DENY");
const OutputStream = enumeration("OUTPUT_STREAM_UNSPECIFIED", "OUTPUT_STREAM_STDOUT", "OUTPUT_STREAM_STDERR", "OUTPUT_STREAM_COMBINED");
const WarningCode = enumeration("WARNING_CODE_UNSPECIFIED", "WARNING_CODE_LIVE_SESSION_CONCURRENCY_RISK", "WARNING_CODE_HISTORY_IMPORT_INCOMPLETE", "WARNING_CODE_AUDIT_DEGRADED", "WARNING_CODE_RUNTIME_RESTARTED");
const Provenance = enumeration("PROVENANCE_KIND_UNSPECIFIED", "PROVENANCE_KIND_LIVE_WIRE", "PROVENANCE_KIND_IMPORTED_HISTORY", "PROVENANCE_KIND_HOST_SYNTHESIZED");
const FileChangeKind = enumeration("FILE_CHANGE_KIND_UNSPECIFIED", "FILE_CHANGE_KIND_ADDED", "FILE_CHANGE_KIND_MODIFIED", "FILE_CHANGE_KIND_DELETED", "FILE_CHANGE_KIND_RENAMED");
const WatchMode = enumeration("WATCH_MODE_UNSPECIFIED", "WATCH_MODE_RESUMED", "WATCH_MODE_RESET");
const ResetReason = enumeration("WATCH_RESET_REASON_UNSPECIFIED", "WATCH_RESET_REASON_INITIAL_WATCH", "WATCH_RESET_REASON_HOST_RESTARTED", "WATCH_RESET_REASON_CURSOR_UNAVAILABLE", "WATCH_RESET_REASON_CURSOR_INVALID");
const CloseCode = enumeration("CLOSE_CODE_UNSPECIFIED", "CLOSE_CODE_NORMAL", "CLOSE_CODE_SERVER_SHUTDOWN", "CLOSE_CODE_PROTOCOL_VERSION_UNSUPPORTED", "CLOSE_CODE_HELLO_REQUIRED", "CLOSE_CODE_INVALID_FRAME", "CLOSE_CODE_FRAME_TOO_LARGE", "CLOSE_CODE_CONNECTION_TIMEOUT", "CLOSE_CODE_SLOW_CONSUMER", "CLOSE_CODE_INTERNAL_PROTOCOL_ERROR");

const Completeness = message({ truncated: bool, incomplete: bool, originalSizeBytes: u64, reason: scalar });
const PageInfo = message({ nextPageToken: scalar });
const ProtocolError = message({ code: ErrorCode, message: scalar, retryable: bool, retryAfterMs: u64, metadata: stringMap });
const Warning = message({ code: WarningCode, message: scalar, metadata: stringMap });
const RuntimeInfo = message({ status: RuntimeStatus, codexVersion: scalar, appServerVersion: scalar, startedAtUnixMs: i64, restartCount: u64 });
const Capabilities = message({ featureIds: list(scalar), models: list(scalar), modes: list(scalar), approvalPolicies: list(scalar), sessionSourceKinds: list(scalar), maxWatchesPerConnection: u32, maxPageSize: u32 });
const HostInfo = message({ hostId: scalar, name: scalar, status: HostStatus, hostVersion: scalar, runtime: RuntimeInfo, startedAtUnixMs: i64 });
const DirectoryEntry = message({ name: scalar, path: scalar });
const SessionCandidate = message({ sessionId: scalar, cwd: scalar, title: scalar, preview: scalar, source: scalar, createdAtUnixMs: i64, updatedAtUnixMs: i64, availability: SessionAvailability, managedCodexId: scalar, warnings: list(Warning), completeness: Completeness });
const Codex = message({ codexId: scalar, threadId: scalar, cwd: scalar, title: scalar, origin: CodexOrigin, status: CodexStatus, activeTurnId: scalar, createdAtUnixMs: i64, importedAtUnixMs: i64, lastActivityAtUnixMs: i64, warnings: list(Warning) });
const TextInput = message({ text: scalar });
const UserInputPart = message({ text: TextInput }, [["text"]]);
const PlanStep = message({ text: scalar, status: scalar });
const CommandItem = message({ argv: list(scalar), cwd: scalar, output: scalar, exitCode: i32, hasExitCode: bool });
const ToolItem = message({ toolName: scalar, summary: scalar, resultSummary: scalar });
const FileChange = message({ path: scalar, kind: FileChangeKind, oldPath: scalar, newPath: scalar });
const FileChangeItem = message({ changes: list(FileChange), unifiedDiff: scalar });
const Item = message({ itemId: scalar, turnId: scalar, status: ItemStatus, userMessage: message({ input: list(UserInputPart) }), agentMessage: message({ text: scalar }), reasoningSummary: message({ text: scalar }), plan: message({ steps: list(PlanStep) }), command: CommandItem, tool: ToolItem, fileChange: FileChangeItem, completeness: Completeness, provenance: Provenance }, [["userMessage", "agentMessage", "reasoningSummary", "plan", "command", "tool", "fileChange"]]);
const TurnSnapshot = message({ turnId: scalar, status: TurnStatus, startedAtUnixMs: i64, completedAtUnixMs: i64, items: list(Item), failure: ProtocolError, completeness: Completeness, provenance: Provenance });
const UserInputOption = message({ optionId: scalar, label: scalar, description: scalar });
const UserInputQuestion = message({ questionId: scalar, header: scalar, prompt: scalar, options: list(UserInputOption), allowsMultiple: bool, allowsFreeForm: bool });
const UserInputAnswer = message({ questionId: scalar, selectedOptionIds: list(scalar), freeFormText: scalar });
const Approval = message({ approvalId: scalar, turnId: scalar, itemId: scalar, kind: scalar, status: ApprovalStatus, title: scalar, explanation: scalar, command: list(scalar), allowedDecisions: list(ApprovalDecision), createdAtUnixMs: i64, resolvedAtUnixMs: i64, resolvedDecision: ApprovalDecision });
const UserInputRequest = message({ userInputRequestId: scalar, turnId: scalar, itemId: scalar, resolved: bool, createdAtUnixMs: i64, resolvedAtUnixMs: i64, questions: list(UserInputQuestion), resolvedAnswers: list(UserInputAnswer), completeness: Completeness });
const PendingRequest = message({ approval: Approval, userInput: UserInputRequest }, [["approval", "userInput"]]);
const CurrentView = message({ codex: Codex, activeTurn: TurnSnapshot, pendingRequests: list(PendingRequest), headEventSeq: u64, generatedAtUnixMs: i64, completeness: Completeness });
const HistoryPage = message({ codexId: scalar, turns: list(TurnSnapshot), page: PageInfo, historyComplete: bool, completeness: Completeness });

const ResponseSchemas = {
  getHost: message({ host: HostInfo, capabilities: Capabilities }),
  listDirectories: message({ parentPath: scalar, directories: list(DirectoryEntry), page: PageInfo }),
  listSessionCandidates: message({ normalizedCwd: scalar, sessions: list(SessionCandidate), page: PageInfo }),
  listCodexes: message({ codexes: list(Codex), page: PageInfo }),
  createCodex: message({ codex: Codex, directoryCreated: bool, deduplicated: bool }),
  importSession: message({ codex: Codex, alreadyManaged: bool, historyComplete: bool, deduplicated: bool, warnings: list(Warning) }),
  watchCodex: message({ codexId: scalar, mode: WatchMode, headEventSeq: u64, replayFromEventSeq: u64, resetView: CurrentView, resetReason: ResetReason }),
  unwatchCodex: message({ codexId: scalar }), listHistory: message({ history: HistoryPage }),
  startTurn: message({ turnId: scalar, deduplicated: bool }), interruptTurn: message({ turnId: scalar, deduplicated: bool }),
  respondApproval: message({ approval: Approval, deduplicated: bool }), respondUserInput: message({ request: UserInputRequest, deduplicated: bool }), error: ProtocolError,
};
const EventSchemas = {
  codexUpdated: message({ codex: Codex }), turnUpdated: message({ turnId: scalar, status: TurnStatus, startedAtUnixMs: i64, completedAtUnixMs: i64, failure: ProtocolError }),
  itemStarted: message({ item: Item }), itemUpdated: message({ item: Item }), itemCompleted: message({ item: Item }),
  itemDelta: message({ turnId: scalar, itemId: scalar, chunkSeq: u64, text: scalar, commandOutput: message({ stream: OutputStream, text: scalar }) }, [["text", "commandOutput"]]),
  pendingRequestUpdated: message({ request: PendingRequest }), warningRaised: message({ warning: Warning }),
};
const ServerHello = message({ connectionId: scalar, hostId: scalar, hostRunId: scalar, protocolVersion: message({ major: u32, minor: u32 }), hostVersion: scalar, hostStatus: HostStatus, runtime: RuntimeInfo, capabilities: Capabilities, heartbeatIntervalMs: u64, connectionTimeoutMs: u64, maxFrameBytes: u64 });
const Ping = message({ nonce: u64, sentAtUnixMs: i64 });
const Pong = message({ nonce: u64, pingSentAtUnixMs: i64, pongSentAtUnixMs: i64 });
const Close = message({ code: CloseCode, message: scalar, reconnectAllowed: bool, retryAfterMs: u64 });

function validateKnown(value, schema, path) {
  if (schema.kind) {
    if (schema.kind === "string" && typeof value !== "string") throw new Error(`${path} must be a string`);
    if (schema.kind === "bool" && typeof value !== "boolean") throw new Error(`${path} must be a boolean`);
    if (schema.kind === "u32" && (!Number.isInteger(value) || value < 0 || value > 0xffffffff)) throw new Error(`${path} must be a uint32 JSON number`);
    if (schema.kind === "i32" && (!Number.isInteger(value) || value < -0x80000000 || value > 0x7fffffff)) throw new Error(`${path} must be an int32 JSON number`);
    if (schema.kind === "u64" && (typeof value !== "string" || !/^(0|[1-9][0-9]*)$/.test(value))) throw new Error(`${path} must be a quoted canonical uint64`);
    if (schema.kind === "i64" && (typeof value !== "string" || !/^(0|-?[1-9][0-9]*)$/.test(value))) throw new Error(`${path} must be a quoted canonical int64`);
    return;
  }
  if (schema.enum) {
    if (typeof value !== "string" || !schema.enum.has(value)) throw new Error(`${path} has an invalid enum value`);
    return;
  }
  if (Object.hasOwn(schema, "list")) {
    if (!Array.isArray(value)) throw new Error(`${path} must be an array`);
    value.forEach((entry, index) => { if (entry === null) throw new Error(`${path}[${index}] must not be null`); validateKnown(entry, schema.list, `${path}[${index}]`); });
    return;
  }
  if (schema.map) {
    if (!isObject(value)) throw new Error(`${path} must be an object`);
    for (const [key, entry] of Object.entries(value)) if (typeof entry !== "string") throw new Error(`${path}[${JSON.stringify(key)}] must be a string`);
    return;
  }
  if (!isObject(value)) throw new Error(`${path} must be an object`);
  for (const group of schema.oneofs || []) {
    if (group.filter((key) => Object.hasOwn(value, key)).length > 1) throw new Error(`${path} contains multiple oneof fields`);
  }
  for (const [key, entry] of Object.entries(value)) {
    if (!Object.hasOwn(schema.fields, key)) throw new Error(`${path}.${key} is an unknown field`);
    if (entry === null) throw new Error(`${path}.${key} must be omitted instead of null`);
    assertCanonicalScalar(key, entry, `${path}.${key}`);
    validateKnown(entry, schema.fields[key], `${path}.${key}`);
  }
}

function assertSingle(object, names, path, required = true) {
  const found = names.filter((name) => Object.hasOwn(object, name));
  if ((required && found.length !== 1) || (!required && found.length > 1)) {
    throw new Error(`${path} must contain exactly one protocol payload`);
  }
  return found[0];
}

export function decodeFrame(raw) {
  if (typeof raw !== "string") throw new Error("Host WebSocket messages must be text");
  let frame;
  try {
    frame = JSON.parse(raw);
  } catch (error) {
    throw new Error(`invalid Frame JSON: ${error.message}`);
  }
  if (!isObject(frame)) throw new Error("Frame must be an object");
  const payload = assertSingle(frame, FRAME_PAYLOADS, "Frame");
  if (Object.keys(frame).some((key) => !FRAME_PAYLOADS.includes(key))) throw new Error("Frame contains an unknown field");
  if (!isObject(frame[payload])) throw new Error(`Frame.${payload} must be an object`);
  validateCanonicalTree(frame);
  if (payload === "response") {
    const result = assertSingle(frame.response, RESPONSE_RESULTS, "Response");
    const permitted = new Set(["requestId", "respondedAtUnixMs", result]);
    if (Object.keys(frame.response).some((key) => !permitted.has(key))) throw new Error("Response contains an unknown field");
    validateKnown(frame.response.requestId, scalar, "Response.requestId");
    if (Object.hasOwn(frame.response, "respondedAtUnixMs")) validateKnown(frame.response.respondedAtUnixMs, i64, "Response.respondedAtUnixMs");
    validateKnown(frame.response[result], ResponseSchemas[result], `Response.${result}`);
  }
  if (payload === "event") {
    const eventType = assertSingle(frame.event, EVENT_PAYLOADS, "Event");
    const permitted = new Set(["codexId", "eventSeq", "occurredAtUnixMs", "causedByRequestId", "completeness", eventType]);
    if (Object.keys(frame.event).some((key) => !permitted.has(key))) throw new Error("Event contains an unknown field");
    validateKnown(frame.event.codexId, scalar, "Event.codexId");
    validateKnown(frame.event.eventSeq, u64, "Event.eventSeq");
    validateKnown(frame.event.occurredAtUnixMs, i64, "Event.occurredAtUnixMs");
    if (Object.hasOwn(frame.event, "causedByRequestId")) validateKnown(frame.event.causedByRequestId, scalar, "Event.causedByRequestId");
    validateKnown(frame.event[eventType], EventSchemas[eventType], `Event.${eventType}`);
    if (frame.event.completeness) validateKnown(frame.event.completeness, Completeness, "Event.completeness");
  }
  if (payload === "serverHello") validateKnown(frame.serverHello, ServerHello, "ServerHello");
  if (payload === "ping") validateKnown(frame.ping, Ping, "Ping");
  if (payload === "pong") validateKnown(frame.pong, Pong, "Pong");
  if (payload === "close") validateKnown(frame.close, Close, "Close");
  return frame;
}

export function encodeFrame(frame) {
  if (!isObject(frame)) throw new Error("Frame must be an object");
  const payload = assertSingle(frame, FRAME_PAYLOADS, "Frame");
  if (payload === "request") assertSingle(frame.request, REQUEST_PAYLOADS, "Request");
  validateCanonicalTree(frame);
  return JSON.stringify(frame);
}

export function framePayload(frame) {
  return FRAME_PAYLOADS.find((name) => Object.hasOwn(frame, name));
}

export function responseResult(response) {
  return RESPONSE_RESULTS.find((name) => Object.hasOwn(response, name));
}

export function eventPayload(event) {
  return EVENT_PAYLOADS.find((name) => Object.hasOwn(event, name));
}
