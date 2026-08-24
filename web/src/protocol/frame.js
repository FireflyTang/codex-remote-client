import { protocolSchema } from "./schema.generated.js";

const U64_MAX = 18446744073709551615n;
const I64_MIN = -9223372036854775808n;
const I64_MAX = 9223372036854775807n;

function isObject(value) {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

function message(ref) {
  const value = protocolSchema.messages[ref];
  if (!value) throw new Error(`generated protocol schema has no message ${ref}`);
  return value;
}

function oneofFields(ref, oneofName) {
  const group = message(ref).oneofs?.find((oneof) => oneof.name === oneofName);
  if (!group) throw new Error(`generated protocol schema has no ${ref}.${oneofName} oneof`);
  return Object.freeze([...group.fields]);
}

const FRAME_REF = protocolSchema.root;
const FRAME_PAYLOADS = oneofFields(FRAME_REF, "payload");
const REQUEST_REF = message(FRAME_REF).fields.request.type.ref;
const RESPONSE_REF = message(FRAME_REF).fields.response.type.ref;
const EVENT_REF = message(FRAME_REF).fields.event.type.ref;
const REQUEST_PAYLOADS = oneofFields(REQUEST_REF, "request");
const RESPONSE_RESULTS = oneofFields(RESPONSE_REF, "result");
const EVENT_PAYLOADS = oneofFields(EVENT_REF, "event");

function assertCanonicalFieldName(key, path) {
  if (!/^[a-z][A-Za-z0-9]*$/.test(key)) {
    throw new Error(`${path}.${key} is not a canonical lowerCamelCase field`);
  }
}

function canonicalInteger(value, signed, path) {
  const pattern = signed ? /^(0|-?[1-9][0-9]*)$/ : /^(0|[1-9][0-9]*)$/;
  if (typeof value !== "string" || !pattern.test(value)) {
    throw new Error(`${path} must be a quoted canonical ${signed ? "int64" : "uint64"}`);
  }
  const parsed = BigInt(value);
  if ((!signed && (parsed < 0n || parsed > U64_MAX)) || (signed && (parsed < I64_MIN || parsed > I64_MAX))) {
    throw new Error(`${path} is outside the ${signed ? "int64" : "uint64"} range`);
  }
}

function validateScalar(value, scalar, path) {
  if (scalar === "string") {
    if (typeof value !== "string") throw new Error(`${path} must be a string`);
    return;
  }
  if (scalar === "bytes") {
    if (typeof value !== "string" || !/^(?:[A-Za-z0-9+/_-]{4})*(?:[A-Za-z0-9+/_-]{2}==|[A-Za-z0-9+/_-]{3}=)?$/.test(value)) {
      throw new Error(`${path} must be a base64 string`);
    }
    return;
  }
  if (scalar === "bool") {
    if (typeof value !== "boolean") throw new Error(`${path} must be a boolean`);
    return;
  }
  if (scalar === "uint32") {
    if (!Number.isInteger(value) || value < 0 || value > 0xffffffff) throw new Error(`${path} must be a uint32 JSON number`);
    return;
  }
  if (scalar === "int32") {
    if (!Number.isInteger(value) || value < -0x80000000 || value > 0x7fffffff) throw new Error(`${path} must be an int32 JSON number`);
    return;
  }
  if (scalar === "uint64") {
    canonicalInteger(value, false, path);
    return;
  }
  if (scalar === "int64") {
    canonicalInteger(value, true, path);
    return;
  }
  if (scalar === "float" || scalar === "double") {
    if (typeof value !== "number" || !Number.isFinite(value)) throw new Error(`${path} must be a finite JSON number`);
    return;
  }
  throw new Error(`generated protocol schema has unsupported scalar ${scalar} at ${path}`);
}

function validateType(value, type, path) {
  if (type.kind === "scalar") {
    validateScalar(value, type.scalar, path);
    return;
  }
  if (type.kind === "enum") {
    const values = protocolSchema.enums[type.ref];
    if (!values || typeof value !== "string" || !values.includes(value)) throw new Error(`${path} has an invalid enum value`);
    return;
  }
  if (type.kind === "message") {
    validateMessage(value, type.ref, path);
    return;
  }
  if (type.kind === "map") {
    if (!isObject(value)) throw new Error(`${path} must be an object`);
    for (const [key, entry] of Object.entries(value)) {
      validateMapKey(key, type.keyScalar, path);
      if (entry === null) throw new Error(`${path}[${JSON.stringify(key)}] must not be null`);
      validateType(entry, type.value, `${path}[${JSON.stringify(key)}]`);
    }
    return;
  }
  throw new Error(`generated protocol schema has unsupported type ${type.kind} at ${path}`);
}

function validateMapKey(key, scalar, path) {
  if (scalar === "string") return;
  if (scalar === "bool" && /^(true|false)$/.test(key)) return;
  if (scalar === "int32" && /^-?(0|[1-9][0-9]*)$/.test(key)) return;
  if (scalar === "uint32" && /^(0|[1-9][0-9]*)$/.test(key)) return;
  if (scalar === "int64" && /^(0|-?[1-9][0-9]*)$/.test(key)) return;
  if (scalar === "uint64" && /^(0|[1-9][0-9]*)$/.test(key)) return;
  throw new Error(`${path} has an invalid ${scalar} map key ${JSON.stringify(key)}`);
}

function validateMessage(value, ref, path) {
  if (!isObject(value)) throw new Error(`${path} must be an object`);
  const schema = message(ref);
  for (const oneof of schema.oneofs || []) {
    if (oneof.fields.filter((name) => Object.hasOwn(value, name)).length > 1) {
      throw new Error(`${path} contains multiple oneof fields`);
    }
  }
  for (const [key, entry] of Object.entries(value)) {
    assertCanonicalFieldName(key, path);
    const field = schema.fields[key];
    if (!field) throw new Error(`${path}.${key} is an unknown field`);
    if (entry === null) throw new Error(`${path}.${key} must be omitted instead of null`);
    if (field.repeated) {
      if (!Array.isArray(entry)) throw new Error(`${path}.${key} must be an array`);
      entry.forEach((child, index) => {
        if (child === null) throw new Error(`${path}.${key}[${index}] must not be null`);
        validateType(child, field.type, `${path}.${key}[${index}]`);
      });
    } else {
      validateType(entry, field.type, `${path}.${key}`);
    }
  }
}

function assertSingle(object, names, path) {
  if (!isObject(object)) throw new Error(`${path} must be an object`);
  const found = names.filter((name) => Object.hasOwn(object, name));
  if (found.length !== 1) throw new Error(`${path} must contain exactly one protocol payload`);
  return found[0];
}

function validateFrame(frame) {
  const payload = assertSingle(frame, FRAME_PAYLOADS, "Frame");
  validateMessage(frame, FRAME_REF, "Frame");
  if (payload === "request") assertSingle(frame.request, REQUEST_PAYLOADS, "Request");
  if (payload === "response") assertSingle(frame.response, RESPONSE_RESULTS, "Response");
  if (payload === "event") assertSingle(frame.event, EVENT_PAYLOADS, "Event");
  return payload;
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
  validateFrame(frame);
  return frame;
}

export function encodeFrame(frame) {
  if (!isObject(frame)) throw new Error("Frame must be an object");
  validateFrame(frame);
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
